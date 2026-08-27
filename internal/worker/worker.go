package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

type Repository interface {
	RecoverStaleJobs(context.Context, time.Time, time.Time) (int64, error)
	ClaimJobs(context.Context, string, int, time.Time) ([]domain.Job, error)
	CompleteJob(context.Context, string, string, time.Time) error
	FailJob(context.Context, domain.Job, string, string, time.Time, time.Time) error
}

type Handler interface {
	Handle(context.Context, domain.Job) error
}

type HandlerFunc func(context.Context, domain.Job) error

func (f HandlerFunc) Handle(ctx context.Context, job domain.Job) error { return f(ctx, job) }

type Worker struct {
	repo         Repository
	handlers     map[string]Handler
	clock        clock.Clock
	logger       *slog.Logger
	id           string
	interval     time.Duration
	claimTimeout time.Duration
	batch        int
}

func New(repo Repository, clk clock.Clock, logger *slog.Logger, id string, interval, claimTimeout time.Duration, batch int) *Worker {
	return &Worker{repo: repo, handlers: map[string]Handler{}, clock: clk, logger: logger, id: id, interval: interval, claimTimeout: claimTimeout, batch: batch}
}

func (w *Worker) Register(kind string, handler Handler) error {
	if kind == "" || handler == nil {
		return fmt.Errorf("job kind and handler are required")
	}
	if _, exists := w.handlers[kind]; exists {
		return fmt.Errorf("handler already registered for %s", kind)
	}
	w.handlers[kind] = handler
	return nil
}

func (w *Worker) Run(ctx context.Context) error {
	now := w.clock.Now()
	recovered, err := w.repo.RecoverStaleJobs(ctx, now.Add(-w.claimTimeout), now)
	if err != nil {
		return fmt.Errorf("recover jobs at startup: %w", err)
	}
	if recovered > 0 {
		w.logger.Info("recovered stale jobs", "count", recovered)
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.logger.Error("worker iteration failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	jobs, err := w.repo.ClaimJobs(ctx, w.id, w.batch, w.clock.Now())
	if err != nil {
		return fmt.Errorf("claim jobs: %w", err)
	}
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.process(ctx, job); err != nil {
			w.logger.Warn("job failed", "job_id", job.ID, "kind", job.Kind, "error", err)
		}
	}
	return nil
}

func (w *Worker) process(ctx context.Context, job domain.Job) error {
	handler, ok := w.handlers[job.Kind]
	if !ok {
		err := fmt.Errorf("no handler for job kind %q", job.Kind)
		return w.fail(ctx, job, err)
	}
	preAcknowledged := acknowledgeBeforeDelivery(job.Kind)
	if preAcknowledged {
		if err := w.repo.CompleteJob(ctx, job.ID, w.id, w.clock.Now()); err != nil {
			return fmt.Errorf("reserve completion notification: %w", err)
		}
	}
	jobCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := handler.Handle(jobCtx, job); err != nil {
		return w.fail(ctx, job, err)
	}
	if !preAcknowledged {
		if err := w.repo.CompleteJob(ctx, job.ID, w.id, w.clock.Now()); err != nil {
			return fmt.Errorf("mark job complete: %w", err)
		}
	}
	return nil
}

func acknowledgeBeforeDelivery(kind string) bool {
	switch kind {
	case "mission.completed":
		return true
	default:
		return false
	}
}

func (w *Worker) fail(ctx context.Context, job domain.Job, cause error) error {
	now := w.clock.Now()
	exponent := math.Min(float64(job.Attempts), 8)
	delay := time.Duration(math.Pow(2, exponent)) * time.Second
	if err := w.repo.FailJob(ctx, job, w.id, cause.Error(), now.Add(delay), now); err != nil {
		return fmt.Errorf("persist job failure after %v: %w", cause, err)
	}
	return cause
}
