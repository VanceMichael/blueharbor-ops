package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func testJob(id string, now time.Time) domain.Job {
	return domain.Job{ID: id, Kind: "notify", AggregateID: "inc", Payload: "{}", Status: "pending", MaxAttempts: 3, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
}

func TestJobClaimCompleteLifecycle(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	job := testJob("j1", now)
	if err := s.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimJobs(ctx, "worker-a", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Attempts != 1 || claimed[0].ClaimedBy != "worker-a" {
		t.Fatalf("claimed=%+v", claimed)
	}
	if err := s.CompleteJob(ctx, job.ID, "worker-b", now); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("foreign complete=%v", err)
	}
	if err := s.CompleteJob(ctx, job.ID, "worker-a", now); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "done" || got.ClaimedAt != nil || got.ClaimedBy != "" {
		t.Fatalf("job=%+v", got)
	}
}

func TestJobFailureRetriesThenPermanentlyFails(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	job := testJob("j2", now)
	job.MaxAttempts = 2
	if err := s.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimJobs(ctx, "w", 1, now)
	if err != nil {
		t.Fatal(err)
	}
	first := claimed[0]
	if err := s.FailJob(ctx, first, "w", "temporary", now.Add(time.Second), now); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "retry" || got.LastError != "temporary" {
		t.Fatalf("first failure=%+v", got)
	}
	claimed, err = s.ClaimJobs(ctx, "w", 1, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	second := claimed[0]
	if second.Attempts != 2 {
		t.Fatalf("attempts=%d", second.Attempts)
	}
	if err := s.FailJob(ctx, second, "w", "permanent", now.Add(time.Minute), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" || got.LastError != "permanent" {
		t.Fatalf("final failure=%+v", got)
	}
}

func TestStaleJobRecoverySupportsRestart(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	job := testJob("restart-job", now)
	if err := s.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimJobs(ctx, "dead-worker", 1, now)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claimed=%+v err=%v", claimed, err)
	}
	recovered, err := s.RecoverStaleJobs(ctx, now.Add(time.Minute), now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered=%d", recovered)
	}
	claimed, err = s.ClaimJobs(ctx, "new-worker", 1, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ClaimedBy != "new-worker" || claimed[0].Attempts != 2 {
		t.Fatalf("claimed=%+v", claimed)
	}
}

func TestConcurrentClaimDoesNotDuplicateOwnership(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	for i := 0; i < 10; i++ {
		if err := s.EnqueueJob(ctx, testJob(string(rune('a'+i)), now)); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan []domain.Job, 2)
	errs := make(chan error, 2)
	var group sync.WaitGroup
	for _, id := range []string{"w1", "w2"} {
		id := id
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			jobs, err := s.ClaimJobs(ctx, id, 10, now)
			results <- jobs
			errs <- err
		}()
	}
	close(start)
	group.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	owners := map[string]string{}
	for jobs := range results {
		for _, job := range jobs {
			if previous := owners[job.ID]; previous != "" {
				t.Fatalf("job %s claimed by %s and %s", job.ID, previous, job.ClaimedBy)
			}
			owners[job.ID] = job.ClaimedBy
		}
	}
	if len(owners) != 10 {
		t.Fatalf("claimed jobs=%d", len(owners))
	}
}

func TestIdempotencyLifecycleAndPayloadConflict(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	record := IdempotencyRecord{Scope: "u:POST:/surveys", Key: "request-123", RequestHash: "aaa", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	got, owned, err := s.ReserveIdempotency(ctx, record)
	if err != nil || !owned || got.Key != record.Key {
		t.Fatalf("got=%+v owned=%v err=%v", got, owned, err)
	}
	got, owned, err = s.ReserveIdempotency(ctx, record)
	if err != nil || owned {
		t.Fatalf("replay before complete got=%+v owned=%v err=%v", got, owned, err)
	}
	if err := s.CompleteIdempotency(ctx, record.Scope, record.Key, 201, `{"id":"s1"}`); err != nil {
		t.Fatal(err)
	}
	got, owned, err = s.ReserveIdempotency(ctx, record)
	if err != nil || owned || got.ResponseStatus != 201 || got.ResponseBody != `{"id":"s1"}` {
		t.Fatalf("replay got=%+v owned=%v err=%v", got, owned, err)
	}
	conflict := record
	conflict.RequestHash = "bbb"
	if _, _, err := s.ReserveIdempotency(ctx, conflict); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("payload conflict=%v", err)
	}
}

func TestMissionCompletionCommitsEvidenceAuditJobAndPlan(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, incident := seedIncident(t, s, domain.IncidentReported)
	now := testTime()
	coord := seedUser(t, s, "coord", domain.RoleCoordinator)
	op := seedUser(t, s, "operator", domain.RoleOperator)
	if err := s.UpdateIncidentStatus(ctx, incident.ID, domain.IncidentReported, domain.IncidentTriaged, 1, now); err != nil {
		t.Fatal(err)
	}
	plan := domain.ResponsePlan{ID: "plan", IncidentID: incident.ID, Coordinator: coord.ID, Status: domain.PlanDraft, Objective: "cleanup", StartsAt: now, EndsAt: now.Add(3 * time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	createAudit := domain.AuditEvent{ID: "create-plan", ActorID: coord.ID, Action: "create", ObjectType: "plan", ObjectID: plan.ID, Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := s.CreatePlan(ctx, plan, createAudit); err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{ID: "asset", Name: "Boat", Kind: "boat", Capacity: 4, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	mission := domain.Mission{ID: "mission", PlanID: plan.ID, AssetID: asset.ID, OperatorID: op.ID, Status: domain.MissionAssigned, StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	approveAudit := domain.AuditEvent{ID: "approve-plan", ActorID: coord.ID, Action: "approve", ObjectType: "plan", ObjectID: plan.ID, Result: "success", RequestID: "r2", Metadata: "{}", CreatedAt: now}
	assignJob := testJob("assignment", now)
	assignJob.AggregateID = mission.ID
	if err := s.ApprovePlanAndCreateMissions(ctx, plan, []domain.Mission{mission}, approveAudit, []domain.Job{assignJob}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE missions SET status='evidence_pending',version=4 WHERE id=?`, mission.ID); err != nil {
		t.Fatal(err)
	}
	mission.Status = domain.MissionEvidencePending
	mission.Version = 4
	mission.UpdatedAt = now.Add(time.Hour)
	evidence := []domain.Evidence{{ID: "e1", MissionID: mission.ID, SubmittedBy: op.ID, Kind: "photo", URI: "https://example.test/e1", Checksum: "checksum-11111111111111111111111111111111", ObservedAt: now.Add(30 * time.Minute), CreatedAt: now.Add(time.Hour)}}
	audit := domain.AuditEvent{ID: "complete-audit", ActorID: op.ID, Action: "complete", ObjectType: "mission", ObjectID: mission.ID, Result: "success", RequestID: "r3", Metadata: "{}", CreatedAt: now.Add(time.Hour)}
	job := testJob("complete-job", now.Add(time.Hour))
	job.AggregateID = mission.ID
	if err := s.CompleteMissionWithEvidence(ctx, mission, evidence, audit, job); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindMission(ctx, mission.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.MissionCompleted || got.Version != 5 {
		t.Fatalf("mission=%+v", got)
	}
	items, err := s.EvidenceForMission(ctx, mission.ID)
	if err != nil || len(items) != 1 || items[0].Checksum != evidence[0].Checksum {
		t.Fatalf("evidence=%+v err=%v", items, err)
	}
	gotPlan, err := s.FindPlan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPlan.Status != domain.PlanCompleted {
		t.Fatalf("plan=%+v", gotPlan)
	}
}

func TestMissionCompletionRollsBackWhenEvidenceConflicts(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := testTime()
	coord := seedUser(t, s, "coord", domain.RoleCoordinator)
	op := seedUser(t, s, "op", domain.RoleOperator)
	zone := seedZone(t, s, "zone")
	survey := domain.Survey{ID: "s", ZoneID: zone.ID, InspectorID: coord.ID, ObservedAt: now, Severity: 3, Category: "x", Summary: "x", CreatedAt: now}
	incident := domain.Incident{ID: "i", ZoneID: zone.ID, SurveyID: survey.ID, Status: domain.IncidentTriaged, Severity: 3, Title: "x", Description: "x", Version: 1, OpenedAt: now, UpdatedAt: now}
	audit0 := domain.AuditEvent{ID: "a0", ActorID: coord.ID, Action: "x", ObjectType: "survey", ObjectID: "s", Result: "success", RequestID: "r", Metadata: "{}", CreatedAt: now}
	if err := s.CreateSurveyAndIncident(ctx, survey, &incident, audit0, nil); err != nil {
		t.Fatal(err)
	}
	plan := domain.ResponsePlan{ID: "p", IncidentID: "i", Coordinator: coord.ID, Status: domain.PlanDraft, Objective: "x", StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit1 := audit0
	audit1.ID = "a1"
	audit1.ObjectType = "plan"
	audit1.ObjectID = "p"
	if err := s.CreatePlan(ctx, plan, audit1); err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{ID: "asset", Name: "asset", Kind: "boat", Capacity: 1, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	mission := domain.Mission{ID: "m", PlanID: "p", AssetID: "asset", OperatorID: op.ID, Status: domain.MissionAssigned, StartsAt: now, EndsAt: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	audit2 := audit0
	audit2.ID = "a2"
	job := testJob("assign", now)
	if err := s.ApprovePlanAndCreateMissions(ctx, plan, []domain.Mission{mission}, audit2, []domain.Job{job}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE missions SET status='evidence_pending',version=4 WHERE id='m'`); err != nil {
		t.Fatal(err)
	}
	mission.Status = domain.MissionEvidencePending
	mission.Version = 4
	duplicate := domain.Evidence{ID: "e", MissionID: "m", SubmittedBy: op.ID, Kind: "photo", URI: "https://x", Checksum: "same", ObservedAt: now, CreatedAt: now}
	if _, err := s.db.Exec(`INSERT INTO evidence(id,mission_id,submitted_by,kind,uri,checksum,observed_at,created_at) VALUES(?,?,?,?,?,?,?,?)`, duplicate.ID, duplicate.MissionID, duplicate.SubmittedBy, duplicate.Kind, duplicate.URI, duplicate.Checksum, formatTime(now), formatTime(now)); err != nil {
		t.Fatal(err)
	}
	audit3 := audit0
	audit3.ID = "a3"
	completeJob := testJob("complete", now)
	duplicate.ID = "e2"
	if err := s.CompleteMissionWithEvidence(ctx, mission, []domain.Evidence{duplicate}, audit3, completeJob); err == nil {
		t.Fatal("expected evidence conflict")
	}
	got, err := s.FindMission(ctx, "m")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.MissionEvidencePending || got.Version != 4 {
		t.Fatalf("mission changed=%+v", got)
	}
}
