package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

func TestMissionCompletionNotificationFailureRemainsRetryable(t *testing.T) {
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "worker.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	now := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	job := domain.Job{
		ID: "mission-completed-005", Kind: "mission.completed", AggregateID: "mission-5",
		Payload: `{"plan_id":"plan-5"}`, Status: "pending", MaxAttempts: 3,
		AvailableAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.EnqueueJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	w := New(repo, clk, slog.New(slog.NewTextHandler(io.Discard, nil)), "worker-5", time.Second, time.Minute, 1)
	downstream := errors.New("notification gateway unavailable")
	if err := w.Register("mission.completed", HandlerFunc(func(context.Context, domain.Job) error {
		return downstream
	})); err != nil {
		t.Fatal(err)
	}

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindJob(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "retry" {
		t.Fatalf("failed mission completion notification status=%q want retry", got.Status)
	}
	if got.LastError != downstream.Error() || got.ClaimedBy != "" || got.ClaimedAt != nil {
		t.Fatalf("retry metadata not persisted: %+v", got)
	}
}
