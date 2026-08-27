package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func TestRunOnceGivesEachClaimedJobAnIndependentContextBudget(t *testing.T) {
	background, repo, clk := workerFixture(t)
	background.claimTimeout = 30 * time.Millisecond
	enqueue(t, repo, clk, "batch-1-slow", "notify-batch", 3)
	enqueue(t, repo, clk, "batch-2-fast", "notify-batch", 3)

	var fastHandled atomic.Bool
	if err := background.Register("notify-batch", HandlerFunc(func(ctx context.Context, job domain.Job) error {
		switch job.ID {
		case "batch-1-slow":
			time.Sleep(60 * time.Millisecond)
			return nil
		case "batch-2-fast":
			if err := ctx.Err(); err != nil {
				return err
			}
			fastHandled.Store(true)
			return nil
		default:
			t.Fatalf("unexpected job: %+v", job)
			return nil
		}
	})); err != nil {
		t.Fatal(err)
	}

	if err := background.RunOnce(context.Background()); err != nil {
		t.Fatalf("run claimed batch: %v", err)
	}
	if !fastHandled.Load() {
		t.Fatal("second notification never received an active handler context")
	}
	for _, id := range []string{"batch-1-slow", "batch-2-fast"} {
		job, err := repo.FindJob(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != "done" {
			t.Fatalf("job %s status=%s last_error=%q", id, job.Status, job.LastError)
		}
	}
}
