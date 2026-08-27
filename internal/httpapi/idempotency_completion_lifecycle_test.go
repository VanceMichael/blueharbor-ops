package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/idempotency"
	"github.com/VanceMichael/blueharbor-ops/internal/middleware"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

type blockingIdempotencyRepository struct {
	mu              sync.Mutex
	record          store.IdempotencyRecord
	reserved        bool
	completionStart chan struct{}
	release         chan struct{}
	startOnce       sync.Once
}

func newBlockingIdempotencyRepository() *blockingIdempotencyRepository {
	return &blockingIdempotencyRepository{
		completionStart: make(chan struct{}),
		release:         make(chan struct{}),
	}
}

func (r *blockingIdempotencyRepository) ReserveIdempotency(_ context.Context, record store.IdempotencyRecord) (store.IdempotencyRecord, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.reserved {
		r.record = record
		r.reserved = true
		return record, true, nil
	}
	return r.record, false, nil
}

func (r *blockingIdempotencyRepository) CompleteIdempotency(ctx context.Context, _, _ string, status int, body string) error {
	r.startOnce.Do(func() { close(r.completionStart) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.release:
	}
	r.mu.Lock()
	r.record.ResponseStatus = status
	r.record.ResponseBody = body
	r.mu.Unlock()
	return nil
}

func TestIdempotentResponseWaitsForDurableCompletion(t *testing.T) {
	repo := newBlockingIdempotencyRepository()
	clk := clock.NewFixed(time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC))
	server := &Server{
		idempotency: idempotency.New(repo, clk, time.Hour),
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	handler := server.requireIdempotency(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"survey_id":"survey-1"}`)
	}))

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/surveys", nil).WithContext(
		middleware.WithActor(ctx, domain.Actor{UserID: "inspector-1", Role: domain.RoleInspector}),
	)
	req.Header.Set("Idempotency-Key", "survey-request-003")
	first := httptest.NewRecorder()
	requestDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(first, req)
		cancel()
		close(requestDone)
	}()

	select {
	case <-repo.completionStart:
	case <-time.After(time.Second):
		t.Fatal("idempotency completion did not start")
	}
	select {
	case <-requestDone:
		close(repo.release)
		t.Fatal("response was acknowledged before idempotency completion became durable")
	case <-time.After(50 * time.Millisecond):
	}
	close(repo.release)
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("response remained blocked after durable completion")
	}
	if first.Code != http.StatusCreated || first.Body.String() != `{"survey_id":"survey-1"}` {
		t.Fatalf("first response status=%d body=%s", first.Code, first.Body.String())
	}

	retry := httptest.NewRequest(http.MethodPost, "/api/v1/surveys", nil)
	retry = retry.WithContext(middleware.WithActor(retry.Context(), domain.Actor{UserID: "inspector-1", Role: domain.RoleInspector}))
	retry.Header.Set("Idempotency-Key", "survey-request-003")
	replayed := httptest.NewRecorder()
	handler.ServeHTTP(replayed, retry)
	if replayed.Code != http.StatusCreated || replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("retry status=%d replay=%q body=%s", replayed.Code, replayed.Header().Get("Idempotency-Replayed"), replayed.Body.String())
	}
	if replayed.Body.String() != first.Body.String() {
		t.Fatalf("retry body=%s want=%s", replayed.Body.String(), first.Body.String())
	}
}
