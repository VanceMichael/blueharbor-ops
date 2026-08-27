package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func testTime() time.Time { return time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC) }

func seedUser(t *testing.T, s *Store, id string, role domain.Role) domain.User {
	t.Helper()
	now := testTime()
	user := domain.User{ID: id, Email: id + "@example.test", PasswordHash: "hash", Role: role, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	return user
}

func seedZone(t *testing.T, s *Store, id string) domain.Zone {
	t.Helper()
	now := testTime()
	zone := domain.Zone{ID: id, Name: "Zone " + id, CoastlineKM: 12.5, Timezone: "Asia/Shanghai", ResponseTier: 2, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateZone(context.Background(), zone); err != nil {
		t.Fatal(err)
	}
	return zone
}

func seedIncident(t *testing.T, s *Store, status domain.IncidentStatus) (domain.Survey, domain.Incident) {
	t.Helper()
	ctx := context.Background()
	now := testTime()
	inspector := seedUser(t, s, "inspector", domain.RoleInspector)
	zone := seedZone(t, s, "zone")
	survey := domain.Survey{ID: "survey", ZoneID: zone.ID, InspectorID: inspector.ID, ObservedAt: now, Severity: 4, Category: "spill", Summary: "oily sheen", CreatedAt: now}
	incident := domain.Incident{ID: "incident", ZoneID: zone.ID, SurveyID: survey.ID, Status: status, Severity: 4, Title: "Spill response", Description: "oily sheen", Version: 1, OpenedAt: now, UpdatedAt: now}
	audit := domain.AuditEvent{ID: "audit_seed", ActorID: inspector.ID, Action: "survey.record", ObjectType: "survey", ObjectID: survey.ID, Result: "success", RequestID: "req", Metadata: "{}", CreatedAt: now}
	if err := s.CreateSurveyAndIncident(ctx, survey, &incident, audit, nil); err != nil {
		t.Fatal(err)
	}
	return survey, incident
}

func TestMigrationCreatesRelatedTablesAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	first, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := first.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("migrations=%d", count)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("migrations after restart=%d", count)
	}
	for _, table := range []string{"users", "sessions", "zones", "surveys", "incidents", "response_plans", "assets", "missions", "evidence", "idempotency_keys", "outbox_jobs", "audit_events"} {
		var name string
		if err := second.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("table %s: %v", table, err)
		}
	}
}

func TestUserSessionLifecyclePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity.db")
	ctx := context.Background()
	now := testTime()
	first, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	user := domain.User{ID: "u1", Email: "coordinator@example.test", PasswordHash: "hash", Role: domain.RoleCoordinator, CreatedAt: now, UpdatedAt: now}
	if err := first.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	session := domain.Session{ID: "s1", UserID: user.ID, TokenHash: "tokenhash", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := first.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	gotSession, gotUser, err := second.FindSessionByTokenHash(ctx, "tokenhash")
	if err != nil {
		t.Fatal(err)
	}
	if gotSession.ID != "s1" || gotUser.Email != user.Email {
		t.Fatalf("session=%+v user=%+v", gotSession, gotUser)
	}
	revoked, err := second.RevokeSession(ctx, "tokenhash", now.Add(time.Minute))
	if err != nil || !revoked {
		t.Fatalf("revoked=%v err=%v", revoked, err)
	}
	gotSession, _, err = second.FindSessionByTokenHash(ctx, "tokenhash")
	if err != nil {
		t.Fatal(err)
	}
	if gotSession.RevokedAt == nil {
		t.Fatal("revocation was not stored")
	}
}

func TestUniqueEmailAndZoneReturnBusinessErrors(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, s, "one", domain.RoleInspector)
	user.ID = "two"
	if err := s.CreateUser(ctx, user); !errors.Is(err, apperr.ErrAlreadyExists) {
		t.Fatalf("duplicate user error=%v", err)
	}
	zone := seedZone(t, s, "z1")
	zone.ID = "z2"
	if err := s.CreateZone(ctx, zone); !errors.Is(err, apperr.ErrAlreadyExists) {
		t.Fatalf("duplicate zone error=%v", err)
	}
}

func TestSurveyIncidentTransactionCommitsAllEntities(t *testing.T) {
	s := openTestStore(t)
	survey, incident := seedIncident(t, s, domain.IncidentReported)
	got, err := s.FindIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SurveyID != survey.ID || got.Status != domain.IncidentReported || got.Severity != 4 {
		t.Fatalf("incident=%+v", got)
	}
	var audits int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM audit_events WHERE object_id=?`, survey.ID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("audits=%d", audits)
	}
}

func TestSurveyIncidentTransactionRollsBackOnAuditFailure(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	user := seedUser(t, s, "i", domain.RoleInspector)
	zone := seedZone(t, s, "z")
	survey := domain.Survey{ID: "s", ZoneID: zone.ID, InspectorID: user.ID, ObservedAt: now, Severity: 4, Category: "spill", Summary: "x", CreatedAt: now}
	incident := domain.Incident{ID: "i", ZoneID: zone.ID, SurveyID: survey.ID, Status: domain.IncidentReported, Severity: 4, Title: "t", Description: "d", Version: 1, OpenedAt: now, UpdatedAt: now}
	badAudit := domain.AuditEvent{ID: "a", ActorID: user.ID, Action: "x", ObjectType: "survey", ObjectID: survey.ID, Result: "success", RequestID: "", Metadata: "{}", CreatedAt: now}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_empty_request BEFORE INSERT ON audit_events WHEN NEW.request_id='' BEGIN SELECT RAISE(ABORT,'request required'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSurveyAndIncident(ctx, survey, &incident, badAudit, nil); err == nil {
		t.Fatal("expected failure")
	}
	for _, table := range []string{"surveys", "incidents"} {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM ` + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s count=%d", table, count)
		}
	}
}

func TestIncidentOptimisticLockRejectsStaleVersion(t *testing.T) {
	s := openTestStore(t)
	_, incident := seedIncident(t, s, domain.IncidentReported)
	ctx := context.Background()
	now := testTime().Add(time.Hour)
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("stale error=%v", err)
	}
	got, err := s.FindIncident(ctx, incident.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.IncidentTriaged || got.Version != 2 {
		t.Fatalf("got=%+v", got)
	}
}

func TestIncidentListFiltersAndPaginates(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	inspector := seedUser(t, s, "ins", domain.RoleInspector)
	zone := seedZone(t, s, "zone")
	for i := 0; i < 5; i++ {
		survey := domain.Survey{ID: fmt.Sprintf("s%d", i), ZoneID: zone.ID, InspectorID: inspector.ID, ObservedAt: now.Add(time.Duration(i) * time.Minute), Severity: 3, Category: "debris", Summary: "debris", CreatedAt: now}
		incident := domain.Incident{ID: fmt.Sprintf("i%d", i), ZoneID: zone.ID, SurveyID: survey.ID, Status: domain.IncidentReported, Severity: 3, Title: "Debris", Description: "d", Version: 1, OpenedAt: now, UpdatedAt: now.Add(time.Duration(i) * time.Minute)}
		audit := domain.AuditEvent{ID: fmt.Sprintf("a%d", i), ActorID: inspector.ID, Action: "record", ObjectType: "survey", ObjectID: survey.ID, Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
		if err := s.CreateSurveyAndIncident(ctx, survey, &incident, audit, nil); err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.ListIncidents(ctx, domain.IncidentReported, zone.ID, domain.Page{Limit: 2, Offset: 1, Sort: "newest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "i3" || items[1].ID != "i2" {
		t.Fatalf("items=%+v", items)
	}
}

func TestCreatePlanRequiresTriagedIncidentAndEnforcesSingleOpenPlan(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, incident := seedIncident(t, s, domain.IncidentReported)
	coordinator := seedUser(t, s, "coord", domain.RoleCoordinator)
	now := testTime()
	plan := domain.ResponsePlan{ID: "p1", IncidentID: incident.ID, Coordinator: coordinator.ID, Status: domain.PlanDraft, Objective: "contain spill", StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit := domain.AuditEvent{ID: "plan-audit", ActorID: coordinator.ID, Action: "create", ObjectType: "plan", ObjectID: plan.ID, Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := s.CreatePlan(ctx, plan, audit); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("untriaged error=%v", err)
	}
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePlan(ctx, plan, audit); err != nil {
		t.Fatal(err)
	}
	plan.ID = "p2"
	audit.ID = "plan-audit-2"
	audit.ObjectID = plan.ID
	if err := s.CreatePlan(ctx, plan, audit); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("duplicate plan error=%v", err)
	}
}

func TestPlanApprovalCreatesMissionsJobsAndAuditAtomically(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, incident := seedIncident(t, s, domain.IncidentReported)
	now := testTime()
	coord := seedUser(t, s, "coord", domain.RoleCoordinator)
	op := seedUser(t, s, "op", domain.RoleOperator)
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); err != nil {
		t.Fatal(err)
	}
	plan := domain.ResponsePlan{ID: "p", IncidentID: incident.ID, Coordinator: coord.ID, Status: domain.PlanDraft, Objective: "respond", StartsAt: now, EndsAt: now.Add(2 * time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit := domain.AuditEvent{ID: "pa", ActorID: coord.ID, Action: "create", ObjectType: "plan", ObjectID: "p", Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := s.CreatePlan(ctx, plan, audit); err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{ID: "asset", Name: "Response Boat", Kind: "boat", Capacity: 5, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	mission := domain.Mission{ID: "mission", PlanID: plan.ID, AssetID: asset.ID, OperatorID: op.ID, Status: domain.MissionAssigned, StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	approvalAudit := domain.AuditEvent{ID: "approve", ActorID: coord.ID, Action: "approve", ObjectType: "plan", ObjectID: plan.ID, Result: "success", RequestID: "r2", Metadata: "{}", CreatedAt: now}
	job := domain.Job{ID: "job", Kind: "mission.assigned", AggregateID: mission.ID, Payload: "{}", Status: "pending", MaxAttempts: 5, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
	if err := s.ApprovePlanAndCreateMissions(ctx, plan, []domain.Mission{mission}, approvalAudit, []domain.Job{job}); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindMission(ctx, mission.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.MissionAssigned {
		t.Fatalf("mission=%+v", got)
	}
	gotPlan, err := s.FindPlan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPlan.Status != domain.PlanApproved || gotPlan.Version != 2 {
		t.Fatalf("plan=%+v", gotPlan)
	}
	gotJob, err := s.FindJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotJob.Status != "pending" {
		t.Fatalf("job=%+v", gotJob)
	}
}

func TestPlanApprovalRollsBackOnAssetWindowConflict(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, incident := seedIncident(t, s, domain.IncidentReported)
	now := testTime()
	coord := seedUser(t, s, "coord", domain.RoleCoordinator)
	op := seedUser(t, s, "op", domain.RoleOperator)
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); err != nil {
		t.Fatal(err)
	}
	plan := domain.ResponsePlan{ID: "p", IncidentID: incident.ID, Coordinator: coord.ID, Status: domain.PlanDraft, Objective: "respond", StartsAt: now, EndsAt: now.Add(3 * time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit := domain.AuditEvent{ID: "pa", ActorID: coord.ID, Action: "create", ObjectType: "plan", ObjectID: "p", Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := s.CreatePlan(ctx, plan, audit); err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{ID: "asset", Name: "Drone", Kind: "drone", Capacity: 1, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	existing := domain.Mission{ID: "existing", PlanID: plan.ID, AssetID: asset.ID, OperatorID: op.ID, Status: domain.MissionAssigned, StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	if _, err := s.db.Exec(`INSERT INTO missions(id,plan_id,asset_id,operator_id,status,starts_at,ends_at,version,notes,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, existing.ID, existing.PlanID, existing.AssetID, existing.OperatorID, existing.Status, formatTime(existing.StartsAt), formatTime(existing.EndsAt), 1, "", formatTime(now), formatTime(now)); err != nil {
		t.Fatal(err)
	}
	candidate := existing
	candidate.ID = "candidate"
	candidate.StartsAt = now.Add(30 * time.Minute)
	candidate.EndsAt = now.Add(90 * time.Minute)
	approvalAudit := audit
	approvalAudit.ID = "approve"
	job := domain.Job{ID: "job", Kind: "mission.assigned", AggregateID: candidate.ID, Payload: "{}", Status: "pending", MaxAttempts: 5, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
	if err := s.ApprovePlanAndCreateMissions(ctx, plan, []domain.Mission{candidate}, approvalAudit, []domain.Job{job}); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("conflict error=%v", err)
	}
	gotPlan, err := s.FindPlan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPlan.Status != domain.PlanDraft || gotPlan.Version != 1 {
		t.Fatalf("plan changed=%+v", gotPlan)
	}
	if _, err := s.FindJob(ctx, "job"); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("job error=%v", err)
	}
}

func TestConcurrentIncidentUpdateAllowsOneWinner(t *testing.T) {
	s := openTestStore(t)
	_, incident := seedIncident(t, s, domain.IncidentReported)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, testTime().Add(time.Hour))
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, apperr.ErrConflict) {
			conflict++
		} else {
			t.Fatalf("unexpected error=%v", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
}
