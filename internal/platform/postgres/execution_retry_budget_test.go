package postgres

import (
	"testing"

	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func TestApplyExecutionRetryBudgetRequiresCodesForFrozenJob(t *testing.T) {
	snapshot := execution.JobSnapshot{}
	err := applyExecutionRetryBudget(&snapshot, postgresdb.LockExecutionJobRow{RetryPolicyFrozen: true})
	if err == nil {
		t.Fatal("applyExecutionRetryBudget() accepted a frozen Job without retry status codes")
	}
}

func TestApplyExecutionRetryBudgetAllowsUnfrozenJobWithoutCodes(t *testing.T) {
	snapshot := execution.JobSnapshot{}
	if err := applyExecutionRetryBudget(&snapshot, postgresdb.LockExecutionJobRow{}); err != nil {
		t.Fatalf("applyExecutionRetryBudget() error = %v", err)
	}
	if snapshot.RetryPolicyFrozen || snapshot.RetryStatusCodes != "" {
		t.Fatalf("unfrozen retry budget = %+v", snapshot)
	}
}

func TestApplyExecutionRetryBudgetLoadsFrozenCodes(t *testing.T) {
	codes := "429,503"
	snapshot := execution.JobSnapshot{}
	row := postgresdb.LockExecutionJobRow{RetryPolicyFrozen: true, RetryStatusCodes: &codes}
	if err := applyExecutionRetryBudget(&snapshot, row); err != nil {
		t.Fatalf("applyExecutionRetryBudget() error = %v", err)
	}
	if snapshot.RetryStatusCodes != codes {
		t.Fatalf("retry status codes = %q, want %q", snapshot.RetryStatusCodes, codes)
	}
}
