package worker

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

type cancelDeliveryRepo struct {
	Repository
	job       domain.Job
	completed bool
}

func (r *cancelDeliveryRepo) RecoverStaleJobs(context.Context, time.Time, time.Time) (int64, error) {
	return 0, nil
}
func (r *cancelDeliveryRepo) ClaimJobs(context.Context, string, int, time.Time) ([]domain.Job, error) {
	return []domain.Job{r.job}, nil
}
func (r *cancelDeliveryRepo) CompleteJob(context.Context, string, string, time.Time) error {
	r.completed = true
	return nil
}
func (r *cancelDeliveryRepo) FailJob(context.Context, domain.Job, string, string, time.Time, time.Time) error {
	return nil
}

func TestCancelledDeliveryStopsBeforeAcknowledgement(t *testing.T) {
	repo := &cancelDeliveryRepo{job: domain.Job{ID: "job-cancel-7", Kind: "mission.completed", Attempts: 1, MaxAttempts: 3}}
	started := make(chan struct{})
	stopped := make(chan struct{})
	w := New(repo, clock.NewFixed(time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)), slog.Default(), "worker-7", time.Millisecond, time.Second, 1)
	if err := w.Register("mission.completed", HandlerFunc(func(ctx context.Context, _ domain.Job) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.RunOnce(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("cancelled delivery kept running")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not return after cancellation")
	}
	if repo.completed {
		t.Fatal("cancelled delivery was acknowledged")
	}
}
