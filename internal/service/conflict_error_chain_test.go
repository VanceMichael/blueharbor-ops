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

type conflictMissionRepository struct {
	Repository
	mission     domain.Mission
	updateCalls int
}

func (r *conflictMissionRepository) FindMission(context.Context, string) (domain.Mission, error) {
	return r.mission, nil
}

func (r *conflictMissionRepository) UpdateMissionStatus(context.Context, string, string, domain.MissionStatus, domain.MissionStatus, int, string, time.Time) error {
	r.updateCalls++
	return apperr.Conflict("store.UpdateMissionStatus", "mission changed concurrently")
}

func TestConcurrentMissionConflictKeepsPublicClassification(t *testing.T) {
	now := time.Date(2026, 8, 27, 9, 0, 0, 0, time.UTC)
	repo := &conflictMissionRepository{mission: domain.Mission{
		ID:         "mission-conflict",
		OperatorID: "operator-6",
		Status:     domain.MissionAssigned,
		StartsAt:   now.Add(time.Hour),
		EndsAt:     now.Add(2 * time.Hour),
		Version:    4,
	}}
	service := New(repo, &identity.Sequence{}, clock.NewFixed(now), 5)
	actor := domain.Actor{UserID: "operator-6", Role: domain.RoleOperator}

	_, err := service.TransitionMission(context.Background(), actor, repo.mission.ID, repo.mission.Version, domain.MissionAccepted, "")
	if repo.updateCalls != 1 {
		t.Fatalf("repository update calls=%d want 1", repo.updateCalls)
	}
	if !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("concurrent update error=%v want conflict identity", err)
	}
	if status := apperr.HTTPStatus(err); status != 409 {
		t.Fatalf("concurrent update HTTP status=%d want 409", status)
	}
}
