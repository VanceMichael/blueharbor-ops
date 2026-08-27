package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

func workerFixture(t *testing.T) (*Worker, *store.Store, *clock.Fixed) {
	t.Helper()
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "worker.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	clk := clock.NewFixed(time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(repo, clk, logger, "worker", time.Millisecond, time.Minute, 10), repo, clk
}

func enqueue(t *testing.T, repo *store.Store, clk *clock.Fixed, id, kind string, max int) {
	t.Helper()
	now := clk.Now()
	job := domain.Job{ID: id, Kind: kind, AggregateID: "aggregate", Payload: `{"target":"team"}`, Status: "pending", MaxAttempts: max, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
	if err := repo.EnqueueJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
}

func TestRunOnceProcessesAndCompletesJob(t *testing.T) {
	worker, repo, clk := workerFixture(t)
	enqueue(t, repo, clk, "j1", "notify", 3)
	var calls atomic.Int32
	if err := worker.Register("notify", HandlerFunc(func(ctx context.Context, job domain.Job) error {
		calls.Add(1)
		if job.ID != "j1" {
			t.Fatalf("job=%+v", job)
		}
		return nil
	})); err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
	job, err := repo.FindJob(context.Background(), "j1")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "done" {
		t.Fatalf("job=%+v", job)
	}
}

func TestRunOnceRetriesHandlerFailure(t *testing.T) {
	worker, repo, clk := workerFixture(t)
	enqueue(t, repo, clk, "j2", "notify", 3)
	sentinel := errors.New("downstream unavailable")
	if err := worker.Register("notify", HandlerFunc(func(context.Context, domain.Job) error { return sentinel })); err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, err := repo.FindJob(context.Background(), "j2")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "retry" || job.Attempts != 1 || job.LastError != sentinel.Error() {
		t.Fatalf("job=%+v", job)
	}
	clk.Advance(3 * time.Second)
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, err = repo.FindJob(context.Background(), "j2")
	if err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 2 {
		t.Fatalf("job=%+v", job)
	}
}

func TestMissingHandlerBecomesPersistedFailure(t *testing.T) {
	worker, repo, clk := workerFixture(t)
	enqueue(t, repo, clk, "missing", "unregistered", 1)
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, err := repo.FindJob(context.Background(), "missing")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "failed" || job.LastError == "" {
		t.Fatalf("job=%+v", job)
	}
}

func TestRegisterValidatesAndRejectsDuplicates(t *testing.T) {
	worker, _, _ := workerFixture(t)
	handler := HandlerFunc(func(context.Context, domain.Job) error { return nil })
	if err := worker.Register("", handler); err == nil {
		t.Fatal("empty kind accepted")
	}
	if err := worker.Register("x", nil); err == nil {
		t.Fatal("nil handler accepted")
	}
	if err := worker.Register("x", handler); err != nil {
		t.Fatal(err)
	}
	if err := worker.Register("x", handler); err == nil {
		t.Fatal("duplicate handler accepted")
	}
}

func TestRunStopsOnContextCancellation(t *testing.T) {
	worker, _, _ := workerFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestRunRecoversClaimOwnedByDeadWorker(t *testing.T) {
	worker, repo, clk := workerFixture(t)
	enqueue(t, repo, clk, "stale", "notify", 3)
	claimed, err := repo.ClaimJobs(context.Background(), "dead", 1, clk.Now())
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claimed=%+v err=%v", claimed, err)
	}
	clk.Advance(2 * time.Minute)
	var called atomic.Bool
	if err := worker.Register("notify", HandlerFunc(func(context.Context, domain.Job) error { called.Store(true); return nil })); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	deadline := time.After(time.Second)
	for !called.Load() {
		select {
		case <-deadline:
			t.Fatal("recovered job was not processed")
		case <-time.After(time.Millisecond):
		}
	}
	for {
		job, err := repo.FindJob(context.Background(), "stale")
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == "done" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("recovered job did not complete: %+v", job)
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
	job, err := repo.FindJob(context.Background(), "stale")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "done" || job.Attempts != 2 {
		t.Fatalf("job=%+v", job)
	}
}

func TestNotificationHandlerHonorsContextAndPayload(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewNotificationHandler(logger)
	job := domain.Job{Kind: "notify", AggregateID: "a", Payload: `{"x":1}`}
	if err := handler.Handle(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	job.Payload = "{"
	if err := handler.Handle(context.Background(), job); err == nil {
		t.Fatal("bad payload accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := handler.Handle(ctx, domain.Job{Payload: "{}"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
}

func TestCompositeHandlerStopsAtFailure(t *testing.T) {
	var sequence []int
	failure := errors.New("stop")
	handler := NewCompositeHandler(HandlerFunc(func(context.Context, domain.Job) error { sequence = append(sequence, 1); return nil }), HandlerFunc(func(context.Context, domain.Job) error { sequence = append(sequence, 2); return failure }), HandlerFunc(func(context.Context, domain.Job) error { sequence = append(sequence, 3); return nil }))
	err := handler.Handle(context.Background(), domain.Job{})
	if !errors.Is(err, failure) {
		t.Fatalf("error=%v", err)
	}
	if len(sequence) != 2 || sequence[0] != 1 || sequence[1] != 2 {
		t.Fatalf("sequence=%v", sequence)
	}
}
