package domain

import (
	"errors"
	"testing"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
)

func TestParseRoleAcceptsBusinessRoles(t *testing.T) {
	for _, value := range []string{"coordinator", "inspector", "operator"} {
		role, err := ParseRole(value)
		if err != nil {
			t.Fatalf("ParseRole(%q): %v", value, err)
		}
		if string(role) != value {
			t.Fatalf("role=%q want %q", role, value)
		}
	}
}

func TestParseRoleRejectsUnknownRole(t *testing.T) {
	_, err := ParseRole("viewer")
	if !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("error=%v want invalid", err)
	}
}

func TestActorPermissionsFollowRoleBoundaries(t *testing.T) {
	tests := []struct {
		role       Role
		permission string
		want       bool
	}{
		{RoleCoordinator, "plan:approve", true},
		{RoleInspector, "survey:create", true},
		{RoleInspector, "plan:approve", false},
		{RoleOperator, "mission:accept", true},
		{RoleOperator, "survey:create", false},
	}
	for _, test := range tests {
		t.Run(string(test.role)+"_"+test.permission, func(t *testing.T) {
			got := test.role.Can(test.permission)
			if got != test.want {
				t.Fatalf("Can=%v want %v", got, test.want)
			}
		})
	}
}

func TestActorRequireDistinguishesLoginAndPermission(t *testing.T) {
	if err := (Actor{}).Require("incident:read"); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatalf("anonymous error=%v", err)
	}
	actor := Actor{UserID: "u1", Role: RoleOperator}
	if err := actor.Require("plan:approve"); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("permission error=%v", err)
	}
	if err := actor.Require("mission:read"); err != nil {
		t.Fatalf("allowed permission: %v", err)
	}
}

func TestIncidentTransitions(t *testing.T) {
	allowed := [][2]IncidentStatus{{IncidentReported, IncidentTriaged}, {IncidentTriaged, IncidentPlanned}, {IncidentPlanned, IncidentActive}, {IncidentActive, IncidentResolved}, {IncidentResolved, IncidentClosed}, {IncidentResolved, IncidentActive}}
	for _, pair := range allowed {
		if err := ValidateIncidentTransition(pair[0], pair[1]); err != nil {
			t.Fatalf("%s -> %s: %v", pair[0], pair[1], err)
		}
	}
	for _, pair := range [][2]IncidentStatus{{IncidentReported, IncidentClosed}, {IncidentTriaged, IncidentResolved}, {IncidentClosed, IncidentActive}} {
		if err := ValidateIncidentTransition(pair[0], pair[1]); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("%s -> %s error=%v", pair[0], pair[1], err)
		}
	}
}

func TestPlanTransitions(t *testing.T) {
	for _, pair := range [][2]PlanStatus{{PlanDraft, PlanApproved}, {PlanDraft, PlanCancelled}, {PlanApproved, PlanDispatched}, {PlanApproved, PlanCancelled}, {PlanDispatched, PlanCompleted}} {
		if err := ValidatePlanTransition(pair[0], pair[1]); err != nil {
			t.Fatalf("%s -> %s: %v", pair[0], pair[1], err)
		}
	}
	for _, pair := range [][2]PlanStatus{{PlanDraft, PlanCompleted}, {PlanCompleted, PlanDraft}, {PlanCancelled, PlanApproved}} {
		if err := ValidatePlanTransition(pair[0], pair[1]); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("%s -> %s error=%v", pair[0], pair[1], err)
		}
	}
}

func TestMissionTransitions(t *testing.T) {
	allowed := [][2]MissionStatus{{MissionAssigned, MissionAccepted}, {MissionAssigned, MissionFailed}, {MissionAccepted, MissionUnderway}, {MissionUnderway, MissionEvidencePending}, {MissionEvidencePending, MissionCompleted}, {MissionEvidencePending, MissionUnderway}}
	for _, pair := range allowed {
		if err := ValidateMissionTransition(pair[0], pair[1]); err != nil {
			t.Fatalf("%s -> %s: %v", pair[0], pair[1], err)
		}
	}
	for _, pair := range [][2]MissionStatus{{MissionAssigned, MissionCompleted}, {MissionAccepted, MissionCompleted}, {MissionCompleted, MissionFailed}} {
		if err := ValidateMissionTransition(pair[0], pair[1]); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("%s -> %s error=%v", pair[0], pair[1], err)
		}
	}
}

func TestPageNormalize(t *testing.T) {
	tests := []struct {
		in   Page
		want Page
	}{
		{Page{}, Page{Limit: 20, Sort: "newest"}},
		{Page{Limit: 200, Offset: -4, Sort: "oldest"}, Page{Limit: 100, Sort: "oldest"}},
		{Page{Limit: 8, Offset: 3, Sort: "anything"}, Page{Limit: 8, Offset: 3, Sort: "newest"}},
	}
	for _, test := range tests {
		got := test.in.Normalize()
		if got != test.want {
			t.Fatalf("Normalize(%+v)=%+v want %+v", test.in, got, test.want)
		}
	}
}
