package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
)

type Repository interface {
	CreateZone(context.Context, domain.Zone) error
	FindZone(context.Context, string) (domain.Zone, error)
	CreateAsset(context.Context, domain.Asset) error
	CreateSurveyAndIncident(context.Context, domain.Survey, *domain.Incident, domain.AuditEvent, *domain.Job) error
	FindIncident(context.Context, string) (domain.Incident, error)
	UpdateIncidentStatus(context.Context, string, domain.IncidentStatus, domain.IncidentStatus, int, time.Time) error
	ListIncidents(context.Context, domain.IncidentStatus, string, domain.Page) ([]domain.Incident, error)
	CreatePlan(context.Context, domain.ResponsePlan, domain.AuditEvent) error
	FindPlan(context.Context, string) (domain.ResponsePlan, error)
	ApprovePlanHeader(context.Context, domain.ResponsePlan) error
	CreateMissionsAndArtifacts(context.Context, domain.ResponsePlan, []domain.Mission, domain.AuditEvent, []domain.Job) error
	ApprovePlanAndCreateMissions(context.Context, domain.ResponsePlan, []domain.Mission, domain.AuditEvent, []domain.Job) error
	FindMission(context.Context, string) (domain.Mission, error)
	UpdateMissionStatus(context.Context, string, string, domain.MissionStatus, domain.MissionStatus, int, string, time.Time) error
	CompleteMissionWithEvidence(context.Context, domain.Mission, []domain.Evidence, domain.AuditEvent, domain.Job) error
	ListMissions(context.Context, string, domain.MissionStatus, domain.Page) ([]domain.Mission, error)
}

type Service struct {
	repo        Repository
	ids         identity.Generator
	clock       clock.Clock
	maxAttempts int
}

func New(repo Repository, ids identity.Generator, clk clock.Clock, maxAttempts int) *Service {
	return &Service{repo: repo, ids: ids, clock: clk, maxAttempts: maxAttempts}
}

type SurveyInput struct {
	ZoneID     string    `json:"zone_id"`
	ObservedAt time.Time `json:"observed_at"`
	Severity   int       `json:"severity"`
	Category   string    `json:"category"`
	Summary    string    `json:"summary"`
}

type SurveyResult struct {
	Survey   domain.Survey    `json:"survey"`
	Incident *domain.Incident `json:"incident,omitempty"`
}

func (s *Service) RecordSurvey(ctx context.Context, actor domain.Actor, requestID string, input SurveyInput) (SurveyResult, error) {
	if err := actor.Require("survey:create"); err != nil {
		return SurveyResult{}, err
	}
	if strings.TrimSpace(input.ZoneID) == "" || strings.TrimSpace(input.Category) == "" || strings.TrimSpace(input.Summary) == "" {
		return SurveyResult{}, apperr.Invalid("service.RecordSurvey", "zone, category and summary are required")
	}
	if input.Severity < 1 || input.Severity > 5 {
		return SurveyResult{}, apperr.Invalid("service.RecordSurvey", "severity must be between 1 and 5")
	}
	now := s.clock.Now()
	if input.ObservedAt.IsZero() {
		input.ObservedAt = now
	}
	if input.ObservedAt.After(now.Add(5*time.Minute)) || input.ObservedAt.Before(now.Add(-30*24*time.Hour)) {
		return SurveyResult{}, apperr.Invalid("service.RecordSurvey", "observation time is outside accepted window")
	}
	if _, err := s.repo.FindZone(ctx, input.ZoneID); err != nil {
		return SurveyResult{}, err
	}
	surveyID, err := s.ids.New("srv")
	if err != nil {
		return SurveyResult{}, err
	}
	survey := domain.Survey{ID: surveyID, ZoneID: input.ZoneID, InspectorID: actor.UserID, ObservedAt: input.ObservedAt.UTC(), Severity: input.Severity, Category: strings.TrimSpace(input.Category), Summary: strings.TrimSpace(input.Summary), CreatedAt: now}
	var incident *domain.Incident
	var job *domain.Job
	if input.Severity >= 3 {
		incidentID, err := s.ids.New("inc")
		if err != nil {
			return SurveyResult{}, err
		}
		incident = &domain.Incident{ID: incidentID, ZoneID: input.ZoneID, SurveyID: surveyID, Status: domain.IncidentReported, Severity: input.Severity, Title: input.Category + " response", Description: input.Summary, Version: 1, OpenedAt: now, UpdatedAt: now}
		jobValue, err := s.makeJob("incident.reported", incidentID, map[string]any{"severity": input.Severity})
		if err != nil {
			return SurveyResult{}, err
		}
		job = &jobValue
	}
	audit, err := s.makeAudit(actor, requestID, "survey.record", "survey", surveyID, "success", map[string]any{"incident_created": incident != nil})
	if err != nil {
		return SurveyResult{}, err
	}
	if err := s.repo.CreateSurveyAndIncident(ctx, survey, incident, audit, job); err != nil {
		return SurveyResult{}, fmt.Errorf("record survey transaction: %w", err)
	}
	return SurveyResult{Survey: survey, Incident: incident}, nil
}

func (s *Service) TransitionIncident(ctx context.Context, actor domain.Actor, id string, expectedVersion int, target domain.IncidentStatus) (domain.Incident, error) {
	if err := actor.Require("incident:manage"); err != nil {
		return domain.Incident{}, err
	}
	incident, err := s.repo.FindIncident(ctx, id)
	if err != nil {
		return domain.Incident{}, err
	}
	if incident.Version != expectedVersion {
		return domain.Incident{}, apperr.Conflict("service.TransitionIncident", "stale incident version")
	}
	if err := domain.ValidateIncidentTransition(incident.Status, target); err != nil {
		return domain.Incident{}, err
	}
	if err := s.repo.UpdateIncidentStatus(ctx, id, incident.Status, target, expectedVersion, s.clock.Now()); err != nil {
		return domain.Incident{}, err
	}
	incident.Status = target
	incident.Version++
	incident.UpdatedAt = s.clock.Now()
	return incident, nil
}

func (s *Service) ListIncidents(ctx context.Context, actor domain.Actor, status domain.IncidentStatus, zone string, page domain.Page) ([]domain.Incident, error) {
	if err := actor.Require("incident:read"); err != nil {
		return nil, err
	}
	return s.repo.ListIncidents(ctx, status, zone, page)
}

type PlanInput struct {
	IncidentID, Objective string
	StartsAt, EndsAt      time.Time
}

func (s *Service) CreatePlan(ctx context.Context, actor domain.Actor, requestID string, input PlanInput) (domain.ResponsePlan, error) {
	if err := actor.Require("plan:create"); err != nil {
		return domain.ResponsePlan{}, err
	}
	if input.IncidentID == "" || strings.TrimSpace(input.Objective) == "" {
		return domain.ResponsePlan{}, apperr.Invalid("service.CreatePlan", "incident and objective are required")
	}
	if !input.EndsAt.After(input.StartsAt) || input.EndsAt.Sub(input.StartsAt) > 14*24*time.Hour {
		return domain.ResponsePlan{}, apperr.Invalid("service.CreatePlan", "plan window must be positive and no longer than 14 days")
	}
	id, err := s.ids.New("pln")
	if err != nil {
		return domain.ResponsePlan{}, err
	}
	now := s.clock.Now()
	plan := domain.ResponsePlan{ID: id, IncidentID: input.IncidentID, Coordinator: actor.UserID, Status: domain.PlanDraft, Objective: strings.TrimSpace(input.Objective), StartsAt: input.StartsAt.UTC(), EndsAt: input.EndsAt.UTC(), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit, err := s.makeAudit(actor, requestID, "plan.create", "response_plan", id, "success", map[string]any{"incident_id": input.IncidentID})
	if err != nil {
		return domain.ResponsePlan{}, err
	}
	if err := s.repo.CreatePlan(ctx, plan, audit); err != nil {
		return domain.ResponsePlan{}, err
	}
	return plan, nil
}

type MissionAssignment struct {
	AssetID, OperatorID, Notes string
	StartsAt, EndsAt           time.Time
}

func (s *Service) ApprovePlan(ctx context.Context, actor domain.Actor, requestID, planID string, expectedVersion int, assignments []MissionAssignment) ([]domain.Mission, error) {
	if err := actor.Require("plan:approve"); err != nil {
		return nil, err
	}
	if len(assignments) == 0 {
		return nil, apperr.Invalid("service.ApprovePlan", "at least one mission assignment is required")
	}
	plan, err := s.repo.FindPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if plan.Version != expectedVersion || plan.Status != domain.PlanDraft {
		return nil, apperr.Conflict("service.ApprovePlan", "plan is not an expected draft")
	}
	now := s.clock.Now()
	missions := make([]domain.Mission, 0, len(assignments))
	jobs := make([]domain.Job, 0, len(assignments))
	seenAssets := map[string]bool{}
	for _, assignment := range assignments {
		if assignment.AssetID == "" || assignment.OperatorID == "" {
			return nil, apperr.Invalid("service.ApprovePlan", "asset and operator are required")
		}
		if seenAssets[assignment.AssetID] {
			return nil, apperr.Conflict("service.ApprovePlan", "an asset cannot be assigned twice in one plan")
		}
		seenAssets[assignment.AssetID] = true
		if assignment.StartsAt.Before(plan.StartsAt) || assignment.EndsAt.After(plan.EndsAt) || !assignment.EndsAt.After(assignment.StartsAt) {
			return nil, apperr.Invalid("service.ApprovePlan", "mission window must fit within plan window")
		}
		id, err := s.ids.New("mis")
		if err != nil {
			return nil, err
		}
		mission := domain.Mission{ID: id, PlanID: plan.ID, AssetID: assignment.AssetID, OperatorID: assignment.OperatorID, Status: domain.MissionAssigned, StartsAt: assignment.StartsAt.UTC(), EndsAt: assignment.EndsAt.UTC(), Version: 1, Notes: assignment.Notes, CreatedAt: now, UpdatedAt: now}
		missions = append(missions, mission)
		job, err := s.makeJob("mission.assigned", id, map[string]any{"operator_id": assignment.OperatorID})
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	plan.UpdatedAt = now
	audit, err := s.makeAudit(actor, requestID, "plan.approve", "response_plan", plan.ID, "success", map[string]any{"mission_count": len(missions)})
	if err != nil {
		return nil, err
	}
	if err := s.repo.ApprovePlanHeader(ctx, plan); err != nil {
		return nil, err
	}
	if err := s.repo.CreateMissionsAndArtifacts(ctx, plan, missions, audit, jobs); err != nil {
		return nil, err
	}
	return missions, nil
}

func (s *Service) makeAudit(actor domain.Actor, requestID, action, objectType, objectID, result string, metadata map[string]any) (domain.AuditEvent, error) {
	id, err := s.ids.New("aud")
	if err != nil {
		return domain.AuditEvent{}, err
	}
	payload, err := json.Marshal(metadata)
	if err != nil {
		return domain.AuditEvent{}, fmt.Errorf("encode audit metadata: %w", err)
	}
	return domain.AuditEvent{ID: id, ActorID: actor.UserID, Action: action, ObjectType: objectType, ObjectID: objectID, Result: result, RequestID: requestID, Metadata: string(payload), CreatedAt: s.clock.Now()}, nil
}

func (s *Service) makeJob(kind, aggregate string, payload any) (domain.Job, error) {
	id, err := s.ids.New("job")
	if err != nil {
		return domain.Job{}, err
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.Job{}, fmt.Errorf("encode job payload: %w", err)
	}
	now := s.clock.Now()
	return domain.Job{ID: id, Kind: kind, AggregateID: aggregate, Payload: string(encoded), Status: "pending", MaxAttempts: s.maxAttempts, AvailableAt: now, CreatedAt: now, UpdatedAt: now}, nil
}
