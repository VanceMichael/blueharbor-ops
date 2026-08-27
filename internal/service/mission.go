package service

import (
	"context"
	"strings"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func (s *Service) TransitionMission(ctx context.Context, actor domain.Actor, id string, expectedVersion int, target domain.MissionStatus, notes string) (domain.Mission, error) {
	permission := "mission:progress"
	if target == domain.MissionAccepted {
		permission = "mission:accept"
	}
	if err := actor.Require(permission); err != nil {
		return domain.Mission{}, err
	}
	mission, err := s.repo.FindMission(ctx, id)
	if err != nil {
		return domain.Mission{}, err
	}
	if mission.OperatorID != actor.UserID && actor.Role != domain.RoleCoordinator {
		return domain.Mission{}, apperr.Wrap(apperr.ErrForbidden, "service.TransitionMission", "mission belongs to another operator", nil)
	}
	if mission.Version != expectedVersion {
		return domain.Mission{}, apperr.Conflict("service.TransitionMission", "stale mission version")
	}
	if err := domain.ValidateMissionTransition(mission.Status, target); err != nil {
		return domain.Mission{}, err
	}
	if target == domain.MissionUnderway && s.clock.Now().Before(mission.StartsAt.Add(-30*time.Minute)) {
		return domain.Mission{}, apperr.Conflict("service.TransitionMission", "mission cannot start more than 30 minutes early")
	}
	if target == domain.MissionFailed && strings.TrimSpace(notes) == "" {
		return domain.Mission{}, apperr.Invalid("service.TransitionMission", "failure notes are required")
	}
	if err := s.repo.UpdateMissionStatus(ctx, mission.ID, mission.OperatorID, mission.Status, target, mission.Version, strings.TrimSpace(notes), s.clock.Now()); err != nil {
		return domain.Mission{}, apperr.Flatten("service.TransitionMission persistence", err)
	}
	mission.Status = target
	mission.Version++
	mission.Notes = strings.TrimSpace(notes)
	mission.UpdatedAt = s.clock.Now()
	return mission, nil
}

type EvidenceInput struct {
	Kind, URI, Checksum string
	ObservedAt          time.Time
}

func (s *Service) CompleteMission(ctx context.Context, actor domain.Actor, requestID, id string, expectedVersion int, inputs []EvidenceInput) (domain.Mission, error) {
	if err := actor.Require("evidence:submit"); err != nil {
		return domain.Mission{}, err
	}
	mission, err := s.repo.FindMission(ctx, id)
	if err != nil {
		return domain.Mission{}, err
	}
	if mission.OperatorID != actor.UserID && actor.Role != domain.RoleInspector && actor.Role != domain.RoleCoordinator {
		return domain.Mission{}, apperr.Wrap(apperr.ErrForbidden, "service.CompleteMission", "mission evidence is outside actor scope", nil)
	}
	if mission.Status != domain.MissionEvidencePending || mission.Version != expectedVersion {
		return domain.Mission{}, apperr.Conflict("service.CompleteMission", "mission is not awaiting evidence at expected version")
	}
	if len(inputs) == 0 {
		return domain.Mission{}, apperr.Invalid("service.CompleteMission", "at least one evidence item is required")
	}
	now := s.clock.Now()
	evidence := make([]domain.Evidence, 0, len(inputs))
	checksums := map[string]bool{}
	for _, input := range inputs {
		if input.Kind == "" || input.URI == "" || len(input.Checksum) < 32 {
			return domain.Mission{}, apperr.Invalid("service.CompleteMission", "evidence kind, uri and checksum are required")
		}
		if checksums[input.Checksum] {
			return domain.Mission{}, apperr.Conflict("service.CompleteMission", "duplicate evidence checksum")
		}
		checksums[input.Checksum] = true
		if input.ObservedAt.IsZero() {
			input.ObservedAt = now
		}
		if input.ObservedAt.Before(mission.StartsAt.Add(-time.Hour)) || input.ObservedAt.After(now.Add(5*time.Minute)) {
			return domain.Mission{}, apperr.Invalid("service.CompleteMission", "evidence observation time is outside mission window")
		}
		id, err := s.ids.New("evd")
		if err != nil {
			return domain.Mission{}, err
		}
		evidence = append(evidence, domain.Evidence{ID: id, MissionID: mission.ID, SubmittedBy: actor.UserID, Kind: input.Kind, URI: input.URI, Checksum: input.Checksum, ObservedAt: input.ObservedAt.UTC(), CreatedAt: now})
	}
	mission.UpdatedAt = now
	audit, err := s.makeAudit(actor, requestID, "mission.complete", "mission", mission.ID, "success", map[string]any{"evidence_count": len(evidence)})
	if err != nil {
		return domain.Mission{}, err
	}
	job, err := s.makeJob("mission.completed", mission.ID, map[string]any{"plan_id": mission.PlanID})
	if err != nil {
		return domain.Mission{}, err
	}
	if err := s.repo.CompleteMissionWithEvidence(ctx, mission, evidence, audit, job); err != nil {
		return domain.Mission{}, err
	}
	mission.Status = domain.MissionCompleted
	mission.Version++
	return mission, nil
}

func (s *Service) ListMissions(ctx context.Context, actor domain.Actor, status domain.MissionStatus, page domain.Page) ([]domain.Mission, error) {
	if err := actor.Require("mission:read"); err != nil {
		return nil, err
	}
	operatorID := ""
	if actor.Role == domain.RoleOperator {
		operatorID = actor.UserID
	}
	return s.repo.ListMissions(ctx, operatorID, status, page)
}
