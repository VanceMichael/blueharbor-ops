package domain

import "github.com/VanceMichael/blueharbor-ops/internal/apperr"

type IncidentStatus string

const (
	IncidentReported IncidentStatus = "reported"
	IncidentTriaged  IncidentStatus = "triaged"
	IncidentPlanned  IncidentStatus = "planned"
	IncidentActive   IncidentStatus = "active"
	IncidentResolved IncidentStatus = "resolved"
	IncidentClosed   IncidentStatus = "closed"
)

var incidentTransitions = map[IncidentStatus]map[IncidentStatus]bool{
	IncidentReported: {IncidentTriaged: true},
	IncidentTriaged:  {IncidentPlanned: true},
	IncidentPlanned:  {IncidentActive: true},
	IncidentActive:   {IncidentResolved: true},
	IncidentResolved: {IncidentClosed: true, IncidentActive: true},
}

func ValidateIncidentTransition(from, to IncidentStatus) error {
	if !incidentTransitions[from][to] {
		return apperr.Conflict("domain.ValidateIncidentTransition", "incident transition is not allowed")
	}
	return nil
}

type PlanStatus string

const (
	PlanDraft      PlanStatus = "draft"
	PlanApproved   PlanStatus = "approved"
	PlanDispatched PlanStatus = "dispatched"
	PlanCompleted  PlanStatus = "completed"
	PlanCancelled  PlanStatus = "cancelled"
)

func ValidatePlanTransition(from, to PlanStatus) error {
	allowed := map[PlanStatus]map[PlanStatus]bool{
		PlanDraft:      {PlanApproved: true, PlanCancelled: true},
		PlanApproved:   {PlanDispatched: true, PlanCancelled: true},
		PlanDispatched: {PlanCompleted: true, PlanCancelled: true},
	}
	if !allowed[from][to] {
		return apperr.Conflict("domain.ValidatePlanTransition", "plan transition is not allowed")
	}
	return nil
}

type MissionStatus string

const (
	MissionAssigned        MissionStatus = "assigned"
	MissionAccepted        MissionStatus = "accepted"
	MissionUnderway        MissionStatus = "underway"
	MissionEvidencePending MissionStatus = "evidence_pending"
	MissionCompleted       MissionStatus = "completed"
	MissionFailed          MissionStatus = "failed"
)

func ValidateMissionTransition(from, to MissionStatus) error {
	allowed := map[MissionStatus]map[MissionStatus]bool{
		MissionAssigned:        {MissionAccepted: true, MissionFailed: true},
		MissionAccepted:        {MissionUnderway: true, MissionFailed: true},
		MissionUnderway:        {MissionEvidencePending: true, MissionFailed: true},
		MissionEvidencePending: {MissionCompleted: true, MissionUnderway: true},
	}
	if !allowed[from][to] {
		return apperr.Conflict("domain.ValidateMissionTransition", "mission transition is not allowed")
	}
	return nil
}
