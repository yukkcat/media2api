package app

import (
	"fmt"
	"strings"
)

// Role selects which independently scalable process responsibilities run.
type Role string

const (
	RoleAPI        Role = "api"
	RoleWorker     Role = "worker"
	RoleScheduler  Role = "scheduler"
	RoleReconciler Role = "reconciler"
	RoleWebhook    Role = "webhook"
	RoleOperator   Role = "operator"
	RoleAll        Role = "all"
)

var validRoles = map[Role]struct{}{
	RoleAPI:        {},
	RoleWorker:     {},
	RoleScheduler:  {},
	RoleReconciler: {},
	RoleWebhook:    {},
	RoleOperator:   {},
	RoleAll:        {},
}

func ParseRole(value string) (Role, error) {
	role := Role(strings.ToLower(strings.TrimSpace(value)))
	if _, ok := validRoles[role]; !ok {
		return "", fmt.Errorf("unknown role %q", value)
	}

	return role, nil
}

func (r Role) IncludesAPI() bool {
	return r == RoleAPI || r == RoleAll
}

func (r Role) IncludesWorker() bool {
	return r == RoleWorker || r == RoleAll
}

func (r Role) IncludesScheduler() bool {
	return r == RoleScheduler || r == RoleAll
}

func (r Role) IncludesReconciler() bool {
	return r == RoleReconciler || r == RoleAll
}

func (r Role) IncludesWebhook() bool {
	return r == RoleWebhook || r == RoleAll
}

// RoleAll is the default single-process deployment and includes the Operator
// control plane behind its authenticated /operator/v1 prefix.
func (r Role) IncludesOperator() bool {
	return r == RoleOperator || r == RoleAll
}

func (r Role) backgroundRoles() []Role {
	if r != RoleAll {
		if r == RoleAPI || r == RoleOperator {
			return nil
		}
		return []Role{r}
	}

	return []Role{RoleWorker, RoleScheduler, RoleReconciler, RoleWebhook}
}
