package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func TestPlanApprovalConflictPreservesDraftAndResources(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := f.clock.Now()
	createTriagedIncident := func(category string) domain.Incident {
		result, err := f.service.RecordSurvey(ctx, f.inspector, "survey-"+category, SurveyInput{
			ZoneID: f.zone.ID, ObservedAt: now, Severity: 4, Category: category, Summary: "coastal response required",
		})
		if err != nil || result.Incident == nil {
			t.Fatalf("record %s survey: incident=%+v err=%v", category, result.Incident, err)
		}
		incident, err := f.service.TransitionIncident(ctx, f.coordinator, result.Incident.ID, result.Incident.Version, domain.IncidentTriaged)
		if err != nil {
			t.Fatalf("triage %s incident: %v", category, err)
		}
		return incident
	}
	start := now.Add(time.Hour)
	for _, asset := range []domain.Asset{
		{ID: "free-boat", Name: "Free Boat", Kind: "boat", Capacity: 4, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "blocked-drone", Name: "Blocked Drone", Kind: "drone", Capacity: 1, Active: true, Version: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := f.repo.CreateAsset(ctx, asset); err != nil {
			t.Fatal(err)
		}
	}
	blockerIncident := createTriagedIncident("navigation hazard")
	blockerPlan, err := f.service.CreatePlan(ctx, f.coordinator, "blocker-plan", PlanInput{
		IncidentID: blockerIncident.ID, Objective: "survey navigation hazard", StartsAt: start, EndsAt: start.Add(3 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApprovePlan(ctx, f.coordinator, "blocker-approve", blockerPlan.ID, blockerPlan.Version, []MissionAssignment{{
		AssetID: "blocked-drone", OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(2 * time.Hour), Notes: "aerial scan",
	}}); err != nil {
		t.Fatalf("seed occupied asset: %v", err)
	}
	targetIncident := createTriagedIncident("oil sheen")
	targetPlan, err := f.service.CreatePlan(ctx, f.coordinator, "target-plan", PlanInput{
		IncidentID: targetIncident.ID, Objective: "protect mangrove shoreline", StartsAt: start, EndsAt: start.Add(4 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var missionsBefore, auditsBefore, jobsBefore int
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM missions`).Scan(&missionsBefore); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM audit_events`).Scan(&auditsBefore); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs`).Scan(&jobsBefore); err != nil {
		t.Fatal(err)
	}
	assignments := []MissionAssignment{
		{AssetID: "free-boat", OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(time.Hour), Notes: "shore patrol"},
		{AssetID: "blocked-drone", OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(time.Hour), Notes: "aerial scan"},
	}
	if _, err := f.service.ApprovePlan(ctx, f.coordinator, "target-approve", targetPlan.ID, targetPlan.Version, assignments); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("approval error=%v", err)
	}
	gotPlan, err := f.repo.FindPlan(ctx, targetPlan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPlan.Status != domain.PlanDraft || gotPlan.Version != targetPlan.Version {
		t.Fatalf("plan changed after conflict: %+v", gotPlan)
	}
	var missionsAfter, auditsAfter, jobsAfter int
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM missions`).Scan(&missionsAfter); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM audit_events`).Scan(&auditsAfter); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DB().QueryRow(`SELECT COUNT(1) FROM outbox_jobs`).Scan(&jobsAfter); err != nil {
		t.Fatal(err)
	}
	if missionsAfter != missionsBefore || auditsAfter != auditsBefore || jobsAfter != jobsBefore {
		t.Fatalf("partial approval persisted: missions=%d/%d audits=%d/%d jobs=%d/%d", missionsAfter, missionsBefore, auditsAfter, auditsBefore, jobsAfter, jobsBefore)
	}
	approved, err := f.service.ApprovePlan(ctx, f.coordinator, "target-retry", targetPlan.ID, targetPlan.Version, []MissionAssignment{{
		AssetID: "free-boat", OperatorID: f.operator.UserID, StartsAt: start, EndsAt: start.Add(time.Hour), Notes: "shore patrol",
	}})
	if err != nil || len(approved) != 1 {
		t.Fatalf("non-conflicting retry missions=%+v err=%v", approved, err)
	}
}
