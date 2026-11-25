package app

import "testing"

func TestParseRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input string
		want  Role
		ok    bool
	}{
		{input: "api", want: RoleAPI, ok: true},
		{input: " WORKER ", want: RoleWorker, ok: true},
		{input: "reconciler", want: RoleReconciler, ok: true},
		{input: "operator", want: RoleOperator, ok: true},
		{input: "all", want: RoleAll, ok: true},
		{input: "unknown", ok: false},
		{input: "", ok: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.input, func(t *testing.T) {
			t.Parallel()
			got, err := ParseRole(test.input)
			if (err == nil) != test.ok {
				t.Fatalf("ParseRole(%q) error = %v", test.input, err)
			}
			if got != test.want {
				t.Fatalf("ParseRole(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestRoleOperatorIsIncludedInSingleProcessRuntime(t *testing.T) {
	t.Parallel()

	if !RoleOperator.IncludesOperator() {
		t.Fatal("operator role must include the Operator control plane")
	}
	if !RoleAll.IncludesOperator() || RoleAPI.IncludesOperator() {
		t.Fatal("all must include the Operator control plane while api remains isolated")
	}
	if roles := RoleOperator.backgroundRoles(); len(roles) != 0 {
		t.Fatalf("Operator background roles = %v", roles)
	}
}

func TestRoleIncludesAPI(t *testing.T) {
	t.Parallel()

	if !RoleAPI.IncludesAPI() || !RoleAll.IncludesAPI() {
		t.Fatal("api and all roles must include the API server")
	}
	if RoleWorker.IncludesAPI() {
		t.Fatal("worker role must not include the API server")
	}
}

func TestRoleIncludesScheduler(t *testing.T) {
	t.Parallel()

	if !RoleScheduler.IncludesScheduler() || !RoleAll.IncludesScheduler() {
		t.Fatal("scheduler and all roles must include the Scheduler")
	}
	if RoleAPI.IncludesScheduler() {
		t.Fatal("api role must not include the Scheduler")
	}
}

func TestRoleIncludesWorker(t *testing.T) {
	t.Parallel()

	if !RoleWorker.IncludesWorker() || !RoleAll.IncludesWorker() {
		t.Fatal("worker and all roles must include the Worker")
	}
	if RoleAPI.IncludesWorker() {
		t.Fatal("api role must not include the Worker")
	}
}

func TestRoleIncludesReconciler(t *testing.T) {
	t.Parallel()

	if !RoleReconciler.IncludesReconciler() || !RoleAll.IncludesReconciler() {
		t.Fatal("reconciler and all roles must include the Reconciler")
	}
	if RoleAPI.IncludesReconciler() {
		t.Fatal("api role must not include the Reconciler")
	}
}
