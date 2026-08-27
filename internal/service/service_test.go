package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

type serviceFixture struct {
	service                          *Service
	repo                             *store.Store
	clock                            *clock.Fixed
	ids                              *identity.Sequence
	coordinator, inspector, operator domain.Actor
	zone                             domain.Zone
}

func newFixture(t *testing.T) *serviceFixture {
	t.Helper()
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	clk := clock.NewFixed(time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC))
	ids := &identity.Sequence{}
	fixture := &serviceFixture{repo: repo, clock: clk, ids: ids, service: New(repo, ids, clk, 5), coordinator: domain.Actor{UserID: "coordinator", Email: "c@example.test", Role: domain.RoleCoordinator}, inspector: domain.Actor{UserID: "inspector", Email: "i@example.test", Role: domain.RoleInspector}, operator: domain.Actor{UserID: "operator", Email: "o@example.test", Role: domain.RoleOperator}}
	for _, actor := range []domain.Actor{fixture.coordinator, fixture.inspector, fixture.operator} {
		user := domain.User{ID: actor.UserID, Email: actor.Email, PasswordHash: "hash", Role: actor.Role, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
		if err := repo.CreateUser(context.Background(), user); err != nil {
			t.Fatal(err)
		}
	}
	fixture.zone = domain.Zone{ID: "zone", Name: "Eastern Bay", CoastlineKM: 42, Timezone: "Asia/Shanghai", ResponseTier: 3, Version: 1, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
	if err := repo.CreateZone(context.Background(), fixture.zone); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func recordIncident(t *testing.T, f *serviceFixture) domain.Incident {
	t.Helper()
	result, err := f.service.RecordSurvey(context.Background(), f.inspector, "request-survey", SurveyInput{ZoneID: f.zone.ID, ObservedAt: f.clock.Now(), Severity: 4, Category: "oil sheen", Summary: "surface contamination near habitat"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Incident == nil {
		t.Fatal("incident was not created")
	}
	return *result.Incident
}

func triageIncident(t *testing.T, f *serviceFixture, incident domain.Incident) domain.Incident {
	t.Helper()
	got, err := f.service.TransitionIncident(context.Background(), f.coordinator, incident.ID, incident.Version, domain.IncidentTriaged)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRecordLowSeveritySurveyDoesNotOpenIncident(t *testing.T) {
	f := newFixture(t)
	result, err := f.service.RecordSurvey(context.Background(), f.inspector, "req", SurveyInput{ZoneID: f.zone.ID, ObservedAt: f.clock.Now(), Severity: 2, Category: "debris", Summary: "small debris patch"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Incident != nil {
		t.Fatalf("incident=%+v", result.Incident)
	}
	var surveys, incidents, jobs int
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM surveys`).Scan(&surveys)
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM incidents`).Scan(&incidents)
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs`).Scan(&jobs)
	if surveys != 1 || incidents != 0 || jobs != 0 {
		t.Fatalf("survey=%d incidents=%d jobs=%d", surveys, incidents, jobs)
	}
}

func TestRecordSevereSurveyCreatesIncidentAuditAndJob(t *testing.T) {
	f := newFixture(t)
	incident := recordIncident(t, f)
	if incident.Status != domain.IncidentReported || incident.Severity != 4 {
		t.Fatalf("incident=%+v", incident)
	}
	var audits, jobs int
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM audit_events`).Scan(&audits)
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs WHERE aggregate_id=?`, incident.ID).Scan(&jobs)
	if audits != 1 || jobs != 1 {
		t.Fatalf("audits=%d jobs=%d", audits, jobs)
	}
}

func TestRecordSurveyValidatesRoleDataAndTime(t *testing.T) {
	f := newFixture(t)
	valid := SurveyInput{ZoneID: f.zone.ID, ObservedAt: f.clock.Now(), Severity: 3, Category: "spill", Summary: "visible spill"}
	tests := []struct {
		name   string
		actor  domain.Actor
		mutate func(*SurveyInput)
		kind   error
	}{{"role", f.operator, func(*SurveyInput) {}, apperr.ErrForbidden}, {"zone", f.inspector, func(i *SurveyInput) { i.ZoneID = "" }, apperr.ErrInvalid}, {"severity", f.inspector, func(i *SurveyInput) { i.Severity = 6 }, apperr.ErrInvalid}, {"future", f.inspector, func(i *SurveyInput) { i.ObservedAt = f.clock.Now().Add(time.Hour) }, apperr.ErrInvalid}, {"old", f.inspector, func(i *SurveyInput) { i.ObservedAt = f.clock.Now().Add(-31 * 24 * time.Hour) }, apperr.ErrInvalid}, {"missing-zone", f.inspector, func(i *SurveyInput) { i.ZoneID = "missing" }, apperr.ErrNotFound}}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := valid
			test.mutate(&input)
			if _, err := f.service.RecordSurvey(context.Background(), test.actor, "req", input); !errors.Is(err, test.kind) {
				t.Fatalf("error=%v want %v", err, test.kind)
			}
		})
	}
}

func TestIncidentTransitionRequiresCoordinatorAndVersion(t *testing.T) {
	f := newFixture(t)
	incident := recordIncident(t, f)
	if _, err := f.service.TransitionIncident(context.Background(), f.operator, incident.ID, 1, domain.IncidentTriaged); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("operator error=%v", err)
	}
	triaged := triageIncident(t, f, incident)
	if triaged.Status != domain.IncidentTriaged || triaged.Version != 2 {
		t.Fatalf("triaged=%+v", triaged)
	}
	if _, err := f.service.TransitionIncident(context.Background(), f.coordinator, incident.ID, 1, domain.IncidentPlanned); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("stale error=%v", err)
	}
	if _, err := f.service.TransitionIncident(context.Background(), f.coordinator, incident.ID, 2, domain.IncidentClosed); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("illegal transition=%v", err)
	}
}

func TestCreatePlanRequiresTriageAndValidWindow(t *testing.T) {
	f := newFixture(t)
	incident := recordIncident(t, f)
	input := PlanInput{IncidentID: incident.ID, Objective: "contain and recover", StartsAt: f.clock.Now(), EndsAt: f.clock.Now().Add(2 * time.Hour)}
	if _, err := f.service.CreatePlan(context.Background(), f.coordinator, "req", input); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("untriaged error=%v", err)
	}
	incident = triageIncident(t, f, incident)
	input.IncidentID = incident.ID
	plan, err := f.service.CreatePlan(context.Background(), f.coordinator, "req", input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != domain.PlanDraft || plan.Version != 1 {
		t.Fatalf("plan=%+v", plan)
	}
	input.EndsAt = input.StartsAt
	if _, err := f.service.CreatePlan(context.Background(), f.coordinator, "req2", input); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("window error=%v", err)
	}
}

func TestApprovePlanCreatesIndependentMissions(t *testing.T) {
	f := newFixture(t)
	incident := triageIncident(t, f, recordIncident(t, f))
	start := f.clock.Now().Add(time.Hour)
	plan, err := f.service.CreatePlan(context.Background(), f.coordinator, "req-plan", PlanInput{IncidentID: incident.ID, Objective: "contain and sample", StartsAt: start, EndsAt: start.Add(4 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	assetA := domain.Asset{ID: "boat", Name: "Boat One", Kind: "boat", Capacity: 6, Active: true, Version: 1, CreatedAt: f.clock.Now(), UpdatedAt: f.clock.Now()}
	assetB := domain.Asset{ID: "drone", Name: "Drone One", Kind: "drone", Capacity: 1, Active: true, Version: 1, CreatedAt: f.clock.Now(), UpdatedAt: f.clock.Now()}
	for _, asset := range []domain.Asset{assetA, assetB} {
		if err := f.repo.CreateAsset(context.Background(), asset); err != nil {
			t.Fatal(err)
		}
	}
	assignments := []MissionAssignment{{AssetID: assetA.ID, OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(2 * time.Hour), Notes: "containment"}, {AssetID: assetB.ID, OperatorID: f.operator.UserID, StartsAt: start.Add(2 * time.Hour), EndsAt: start.Add(3 * time.Hour), Notes: "survey"}}
	missions, err := f.service.ApprovePlan(context.Background(), f.coordinator, "req-approve", plan.ID, 1, assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(missions) != 2 || missions[0].ID == missions[1].ID {
		t.Fatalf("missions=%+v", missions)
	}
	for _, mission := range missions {
		if mission.Status != domain.MissionAssigned || mission.Version != 1 {
			t.Fatalf("mission=%+v", mission)
		}
	}
	var jobs int
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs WHERE kind='mission.assigned'`).Scan(&jobs)
	if jobs != 2 {
		t.Fatalf("jobs=%d", jobs)
	}
}

func TestApprovePlanRejectsDuplicateAssetsAndInvalidWindows(t *testing.T) {
	f := newFixture(t)
	incident := triageIncident(t, f, recordIncident(t, f))
	start := f.clock.Now().Add(time.Hour)
	plan, err := f.service.CreatePlan(context.Background(), f.coordinator, "r", PlanInput{IncidentID: incident.ID, Objective: "response", StartsAt: start, EndsAt: start.Add(4 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	assign := MissionAssignment{AssetID: "asset", OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(time.Hour)}
	if _, err := f.service.ApprovePlan(context.Background(), f.coordinator, "r", plan.ID, 1, []MissionAssignment{assign, assign}); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("duplicate error=%v", err)
	}
	assign.EndsAt = start.Add(5 * time.Hour)
	if _, err := f.service.ApprovePlan(context.Background(), f.coordinator, "r", plan.ID, 1, []MissionAssignment{assign}); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("window error=%v", err)
	}
	if _, err := f.service.ApprovePlan(context.Background(), f.operator, "r", plan.ID, 1, []MissionAssignment{assign}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("role error=%v", err)
	}
}

func TestMissionTransitionEnforcesOwnershipTimingAndFailureNotes(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now()
	other := domain.Actor{UserID: "other", Email: "other@example.test", Role: domain.RoleOperator}
	if err := f.repo.CreateUser(context.Background(), domain.User{ID: other.UserID, Email: other.Email, PasswordHash: "h", Role: other.Role, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	seedMissionDirect(t, f, "mission", f.operator.UserID, domain.MissionAssigned, now.Add(time.Hour), now.Add(2*time.Hour), 1)
	if _, err := f.service.TransitionMission(context.Background(), other, "mission", 1, domain.MissionAccepted, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("owner error=%v", err)
	}
	accepted, err := f.service.TransitionMission(context.Background(), f.operator, "mission", 1, domain.MissionAccepted, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.TransitionMission(context.Background(), f.operator, "mission", accepted.Version, domain.MissionUnderway, ""); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("early start error=%v", err)
	}
	f.clock.Advance(40 * time.Minute)
	underway, err := f.service.TransitionMission(context.Background(), f.operator, "mission", accepted.Version, domain.MissionUnderway, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.TransitionMission(context.Background(), f.operator, "mission", underway.Version, domain.MissionFailed, ""); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("failure notes error=%v", err)
	}
}

func seedMissionDirect(t *testing.T, f *serviceFixture, id, operator string, status domain.MissionStatus, start, end time.Time, version int) {
	t.Helper()
	now := f.clock.Now()
	zone := f.zone
	survey := domain.Survey{ID: id + "-survey", ZoneID: zone.ID, InspectorID: f.inspector.UserID, ObservedAt: now, Severity: 3, Category: "x", Summary: "x", CreatedAt: now}
	incident := domain.Incident{ID: id + "-incident", ZoneID: zone.ID, SurveyID: survey.ID, Status: domain.IncidentTriaged, Severity: 3, Title: "x", Description: "x", Version: 1, OpenedAt: now, UpdatedAt: now}
	audit := domain.AuditEvent{ID: id + "-a0", ActorID: f.inspector.UserID, Action: "x", ObjectType: "survey", ObjectID: survey.ID, Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := f.repo.CreateSurveyAndIncident(context.Background(), survey, &incident, audit, nil); err != nil {
		t.Fatal(err)
	}
	plan := domain.ResponsePlan{ID: id + "-plan", IncidentID: incident.ID, Coordinator: f.coordinator.UserID, Status: domain.PlanDraft, Objective: "x", StartsAt: start.Add(-time.Hour), EndsAt: end.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit.ID = id + "-a1"
	if err := f.repo.CreatePlan(context.Background(), plan, audit); err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{ID: id + "-asset", Name: id + " asset", Kind: "boat", Capacity: 1, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := f.repo.CreateAsset(context.Background(), asset); err != nil {
		t.Fatal(err)
	}
	mission := domain.Mission{ID: id, PlanID: plan.ID, AssetID: asset.ID, OperatorID: operator, Status: domain.MissionAssigned, StartsAt: start, EndsAt: end, Version: 1, CreatedAt: now, UpdatedAt: now}
	audit.ID = id + "-a2"
	job := domain.Job{ID: id + "-job", Kind: "mission.assigned", AggregateID: id, Payload: "{}", Status: "pending", MaxAttempts: 5, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.repo.ApprovePlanAndCreateMissions(context.Background(), plan, []domain.Mission{mission}, audit, []domain.Job{job}); err != nil {
		t.Fatal(err)
	}
	if status != domain.MissionAssigned || version != 1 {
		if _, err := f.repo.DB().Exec(`UPDATE missions SET status=?,version=? WHERE id=?`, status, version, id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompleteMissionValidatesEvidenceAndCommits(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now()
	seedMissionDirect(t, f, "complete", f.operator.UserID, domain.MissionEvidencePending, now.Add(-time.Hour), now.Add(time.Hour), 4)
	input := []EvidenceInput{{Kind: "photo", URI: "https://evidence.example.test/photo", Checksum: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ObservedAt: now}}
	mission, err := f.service.CompleteMission(context.Background(), f.operator, "req-complete", "complete", 4, input)
	if err != nil {
		t.Fatal(err)
	}
	if mission.Status != domain.MissionCompleted || mission.Version != 5 {
		t.Fatalf("mission=%+v", mission)
	}
	items, err := f.repo.EvidenceForMission(context.Background(), "complete")
	if err != nil || len(items) != 1 {
		t.Fatalf("evidence=%+v err=%v", items, err)
	}
	var jobs int
	f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs WHERE kind='mission.completed'`).Scan(&jobs)
	if jobs != 1 {
		t.Fatalf("jobs=%d", jobs)
	}
}

func TestCompleteMissionRejectsWrongStateVersionAndEvidence(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now()
	seedMissionDirect(t, f, "pending", f.operator.UserID, domain.MissionUnderway, now.Add(-time.Hour), now.Add(time.Hour), 3)
	valid := []EvidenceInput{{Kind: "photo", URI: "https://x", Checksum: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ObservedAt: now}}
	if _, err := f.service.CompleteMission(context.Background(), f.operator, "r", "pending", 3, valid); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("state error=%v", err)
	}
	seedMissionDirect(t, f, "awaiting", f.operator.UserID, domain.MissionEvidencePending, now.Add(-time.Hour), now.Add(time.Hour), 4)
	if _, err := f.service.CompleteMission(context.Background(), f.operator, "r", "awaiting", 3, valid); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("version error=%v", err)
	}
	if _, err := f.service.CompleteMission(context.Background(), f.operator, "r", "awaiting", 4, nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("empty evidence=%v", err)
	}
	duplicate := append(valid, valid[0])
	if _, err := f.service.CompleteMission(context.Background(), f.operator, "r", "awaiting", 4, duplicate); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("duplicate error=%v", err)
	}
}

func TestListMissionsScopesOperatorButCoordinatorSeesAll(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now()
	seedMissionDirect(t, f, "mine", f.operator.UserID, domain.MissionAssigned, now, now.Add(time.Hour), 1)
	other := domain.Actor{UserID: "other", Email: "other@example.test", Role: domain.RoleOperator}
	if err := f.repo.CreateUser(context.Background(), domain.User{ID: other.UserID, Email: other.Email, PasswordHash: "h", Role: other.Role, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	seedMissionDirect(t, f, "theirs", other.UserID, domain.MissionAssigned, now.Add(2*time.Hour), now.Add(3*time.Hour), 1)
	mine, err := f.service.ListMissions(context.Background(), f.operator, "", domain.Page{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 1 || mine[0].ID != "mine" {
		t.Fatalf("mine=%+v", mine)
	}
	all, err := f.service.ListMissions(context.Background(), f.coordinator, "", domain.Page{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all=%+v", all)
	}
}

func TestContextCancellationPropagatesToRepository(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.service.RecordSurvey(ctx, f.inspector, "r", SurveyInput{ZoneID: f.zone.ID, ObservedAt: f.clock.Now(), Severity: 3, Category: "x", Summary: "x"})
	if err == nil {
		t.Fatal("cancelled request succeeded")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error chain lost context cancellation: %v", err)
	}
}
