package domain

import "github.com/VanceMichael/blueharbor-ops/internal/apperr"

type Role string

const (
	RoleCoordinator Role = "coordinator"
	RoleInspector   Role = "inspector"
	RoleOperator    Role = "operator"
)

func ParseRole(value string) (Role, error) {
	r := Role(value)
	switch r {
	case RoleCoordinator, RoleInspector, RoleOperator:
		return r, nil
	default:
		return "", apperr.Invalid("domain.ParseRole", "unknown role")
	}
}

func (r Role) Can(permission string) bool {
	switch r {
	case RoleCoordinator:
		return true
	case RoleInspector:
		return permission == "survey:create" || permission == "incident:read" || permission == "evidence:submit" || permission == "mission:read"
	case RoleOperator:
		return permission == "incident:read" || permission == "mission:read" || permission == "mission:accept" || permission == "mission:progress" || permission == "evidence:submit"
	default:
		return false
	}
}

type Actor struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
	Role   Role   `json:"role"`
}

func (a Actor) Require(permission string) error {
	if a.UserID == "" {
		return apperr.Wrap(apperr.ErrUnauthorized, "domain.Actor.Require", "login required", nil)
	}
	if !a.Role.Can(permission) {
		return apperr.Wrap(apperr.ErrForbidden, "domain.Actor.Require", "permission denied", nil)
	}
	return nil
}
