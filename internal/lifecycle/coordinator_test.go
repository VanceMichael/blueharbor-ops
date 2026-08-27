package lifecycle

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeComponent struct {
	name     string
	run      func(context.Context) error
	shutdown func(context.Context) error
}

func (f fakeComponent) Name() string                       { return f.name }
func (f fakeComponent) Run(ctx context.Context) error      { return f.run(ctx) }
func (f fakeComponent) Shutdown(ctx context.Context) error { return f.shutdown(ctx) }

func TestCoordinatorCancelsAndShutsDownInReverseOrder(t *testing.T) {
	var mu sync.Mutex
	var order []string
	started := make(chan struct{}, 2)
	component := func(name string) Component {
		return fakeComponent{name: name, run: func(ctx context.Context) error { started <- struct{}{}; <-ctx.Done(); return ctx.Err() }, shutdown: func(context.Context) error { mu.Lock(); order = append(order, name); mu.Unlock(); return nil }}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(time.Second, component("first"), component("second")).Run(ctx) }()
	<-started
	<-started
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != "second" || order[1] != "first" {
		t.Fatalf("order=%v", order)
	}
}

func TestCoordinatorReturnsComponentFailure(t *testing.T) {
	sentinel := errors.New("boom")
	block := fakeComponent{name: "block", run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, shutdown: func(context.Context) error { return nil }}
	fail := fakeComponent{name: "fail", run: func(context.Context) error { return sentinel }, shutdown: func(context.Context) error { return nil }}
	err := New(time.Second, block, fail).Run(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("error=%v", err)
	}
}

func TestCoordinatorCannotStartTwice(t *testing.T) {
	component := fakeComponent{name: "one", run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, shutdown: func(context.Context) error { return nil }}
	coordinator := New(time.Second, component)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- coordinator.Run(ctx) }()
	time.Sleep(time.Millisecond)
	if err := coordinator.Run(context.Background()); err == nil {
		t.Fatal("second start accepted")
	}
	cancel()
	<-done
}

func TestCoordinatorJoinsShutdownErrors(t *testing.T) {
	first := errors.New("first")
	second := errors.New("second")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	makeComponent := func(name string, err error) Component {
		return fakeComponent{name: name, run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, shutdown: func(context.Context) error { return err }}
	}
	err := New(time.Second, makeComponent("a", first), makeComponent("b", second)).Run(ctx)
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("error=%v", err)
	}
}
