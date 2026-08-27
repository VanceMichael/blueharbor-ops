package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
)

type cancelledPlanRepository struct {
	Repository
	seen context.Context
}

func (r *cancelledPlanRepository) CreatePlan(ctx context.Context, _ domain.ResponsePlan, _ domain.AuditEvent) error {
	r.seen = ctx
	return ctx.Err()
}
func (r *cancelledPlanRepository) FindIncident(context.Context, string) (domain.Incident, error) {
	return domain.Incident{ID: "inc-8", Status: domain.IncidentTriaged}, nil
}

func TestCancelledPlanCreationDoesNotPersist(t *testing.T) {
	repo := &cancelledPlanRepository{}
	clk := clock.NewFixed(time.Date(2026, 8, 27, 11, 0, 0, 0, time.UTC))
	s := New(repo, &identity.Sequence{}, clk, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	actor := domain.Actor{UserID: "coord-8", Role: domain.RoleCoordinator}
	_, err := s.CreatePlan(ctx, actor, "req-8", PlanInput{IncidentID: "inc-8", Objective: "contain spill", StartsAt: clk.Now(), EndsAt: clk.Now().Add(time.Hour)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request error=%v want context cancellation", err)
	}
	if repo.seen == nil {
		t.Fatal("cancelled request reached no persistence boundary")
	}
	if repo.seen.Err() == nil {
		t.Fatal("cancelled request was persisted with live context")
	}
	if errors.Is(err, apperr.ErrConflict) {
		t.Fatal("cancelled request was misclassified as conflict")
	}
}
