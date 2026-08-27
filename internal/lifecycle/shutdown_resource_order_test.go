package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"
)

type drainingLifecycleComponent struct {
	started         chan struct{}
	cancelObserved  chan struct{}
	releaseRun      chan struct{}
	runExited       chan struct{}
	shutdownStarted chan struct{}
}

func newDrainingLifecycleComponent() *drainingLifecycleComponent {
	return &drainingLifecycleComponent{
		started:         make(chan struct{}),
		cancelObserved:  make(chan struct{}),
		releaseRun:      make(chan struct{}),
		runExited:       make(chan struct{}),
		shutdownStarted: make(chan struct{}),
	}
}

func (*drainingLifecycleComponent) Name() string { return "database-worker" }

func (c *drainingLifecycleComponent) Run(ctx context.Context) error {
	close(c.started)
	<-ctx.Done()
	close(c.cancelObserved)
	<-c.releaseRun
	close(c.runExited)
	return ctx.Err()
}

func (c *drainingLifecycleComponent) Shutdown(context.Context) error {
	close(c.shutdownStarted)
	select {
	case <-c.runExited:
		return nil
	default:
		return errors.New("shared resource closed while Run was still draining")
	}
}

func TestCoordinatorWaitsForRunExitBeforeShutdown(t *testing.T) {
	component := newDrainingLifecycleComponent()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(time.Second, component).Run(ctx) }()

	<-component.started
	cancel()
	<-component.cancelObserved
	select {
	case <-component.shutdownStarted:
		close(component.releaseRun)
		<-done
		t.Fatal("component shutdown started before its Run method finished draining")
	case <-time.After(50 * time.Millisecond):
	}

	close(component.releaseRun)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("coordinator returned after orderly drain: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("coordinator did not finish after the component drained")
	}
	select {
	case <-component.shutdownStarted:
	default:
		t.Fatal("component was not shut down after Run exited")
	}
}
