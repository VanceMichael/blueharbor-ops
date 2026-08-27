package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Component interface {
	Name() string
	Run(context.Context) error
	Shutdown(context.Context) error
}

type Coordinator struct {
	components []Component
	timeout    time.Duration
	mu         sync.Mutex
	started    bool
}

func New(timeout time.Duration, components ...Component) *Coordinator {
	return &Coordinator{components: append([]Component(nil), components...), timeout: timeout}
}

func (c *Coordinator) Run(ctx context.Context) error {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return fmt.Errorf("lifecycle coordinator already started")
	}
	c.started = true
	c.mu.Unlock()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errorsChannel := make(chan error, len(c.components))
	var group sync.WaitGroup
	for _, component := range c.components {
		component := component
		group.Add(1)
		go func() {
			defer group.Done()
			if err := component.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
				errorsChannel <- fmt.Errorf("%s: %w", component.Name(), err)
				cancel()
			}
		}()
	}
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		cancel()
	case err := <-errorsChannel:
		cancel()
		<-done
		return err
	case <-done:
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), c.timeout)
	defer shutdownCancel()
	var combined error
	for index := len(c.components) - 1; index >= 0; index-- {
		if err := c.components[index].Shutdown(shutdownCtx); err != nil {
			combined = errors.Join(combined, fmt.Errorf("shutdown %s: %w", c.components[index].Name(), err))
		}
	}
	<-done
	return combined
}
