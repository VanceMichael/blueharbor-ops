package idempotency

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

func fixture(t *testing.T) (*Service, *clock.Fixed) {
	t.Helper()
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "idempotency.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	clk := clock.NewFixed(time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC))
	return New(repo, clk, time.Hour), clk
}

func TestScopeSeparatesUserMethodAndPath(t *testing.T) {
	got, err := Scope("user-1", "post", "/api/v1/surveys")
	if err != nil {
		t.Fatal(err)
	}
	if got != "user-1:POST:/api/v1/surveys" {
		t.Fatalf("scope=%q", got)
	}
	for _, input := range [][3]string{{"", "POST", "/x"}, {"u", "", "/x"}, {"u", "POST", ""}, {"u\n", "POST", "/x"}} {
		if _, err := Scope(input[0], input[1], input[2]); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("input=%v error=%v", input, err)
		}
	}
}

func TestReservationReplayLifecycle(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	scope, _ := Scope("u", "POST", "/surveys")
	reservation, err := s.Reserve(ctx, scope, "request-0001", []byte(`{"severity":4}`))
	if err != nil || !reservation.Owned {
		t.Fatalf("reservation=%+v err=%v", reservation, err)
	}
	if _, err := s.Reserve(ctx, scope, "request-0001", []byte(`{"severity":4}`)); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("in progress error=%v", err)
	}
	if err := s.Complete(ctx, reservation, 201, []byte(`{"id":"survey"}`)); err != nil {
		t.Fatal(err)
	}
	replay, err := s.Reserve(ctx, scope, "request-0001", []byte(`{"severity":4}`))
	if err != nil {
		t.Fatal(err)
	}
	if replay.Owned || replay.ReplayStatus != 201 || replay.ReplayBody != `{"id":"survey"}` {
		t.Fatalf("replay=%+v", replay)
	}
}

func TestReservationRejectsKeyReuseWithDifferentPayload(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	scope, _ := Scope("u", "POST", "/surveys")
	if _, err := s.Reserve(ctx, scope, "request-0002", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reserve(ctx, scope, "request-0002", []byte("second")); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("error=%v", err)
	}
}

func TestReservationValidatesKeyAndCompletion(t *testing.T) {
	s, _ := fixture(t)
	scope, _ := Scope("u", "POST", "/x")
	if _, err := s.Reserve(context.Background(), scope, "tiny", nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("key error=%v", err)
	}
	if err := s.Complete(context.Background(), Reservation{}, 200, nil); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("ownership error=%v", err)
	}
	owned, err := s.Reserve(context.Background(), scope, "request-valid", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(context.Background(), owned, 99, nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("status error=%v", err)
	}
}

func TestExpiredUnfinishedReservationDoesNotReplay(t *testing.T) {
	s, clk := fixture(t)
	scope, _ := Scope("u", "POST", "/x")
	if _, err := s.Reserve(context.Background(), scope, "request-expired", nil); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if _, err := s.Reserve(context.Background(), scope, "request-expired", nil); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("expired error=%v", err)
	}
}
