package postgres

import (
	"context"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/domain/job"
)

func TestPostgresUsageLogSuppressesLegacyFailureOnlyForSuccessfulAttempt(t *testing.T) {
	fixture, plan := completionFinalizePlan(t, nil)
	ctx := context.Background()
	if _, err := fixture.module.Finalize(ctx, plan); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	// Historical completions may have retained an earlier transport failure.
	// Keep that evidence in storage, but do not display it as a current error.
	const failureCode = "provider_request_outcome_unknown"
	const failureMessage = "provider response was lost after request write"
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE attempts SET sequence = 2,
		    failure = jsonb_build_object('code', $1::text, 'message', $2::text)
		WHERE tenant_id = $3 AND id = $4`,
		failureCode, failureMessage, fixture.tenantID, plan.Attempt.ID,
	); err != nil {
		t.Fatalf("prepare historical successful Attempt: %v", err)
	}

	// An earlier failed route is still useful diagnostic evidence even when the
	// Job ultimately succeeds through a different Attempt.
	failedID := ulid.Make().String()
	cloneIntegrationAttempt(t, fixture.pool, fixture.tenantID, plan.Attempt.ID, map[string]any{
		"id": failedID, "sequence": 1, "provider_idempotency_key": "usage-failed-route",
		"status": "FAILED", "completion": nil,
	})

	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := repository.GetUsageLog(ctx, fixture.tenantID, fixture.jobID)
	if err != nil {
		t.Fatalf("GetUsageLog() error = %v", err)
	}
	if detail.Status != string(job.StatusSucceeded) || len(detail.Attempts) != 2 {
		t.Fatalf("usage detail = %+v, want a successful Job with two Attempts", detail)
	}
	failed, succeeded := detail.Attempts[0], detail.Attempts[1]
	if failed.ID != failedID || failed.Status != "FAILED" ||
		failed.ErrorCode != failureCode || failed.ErrorMessage != failureMessage {
		t.Errorf("failed Attempt = %+v, want its original diagnostic failure", failed)
	}
	if succeeded.ID != plan.Attempt.ID || succeeded.Status != "SUCCEEDED" ||
		succeeded.ErrorCode != "" || succeeded.ErrorMessage != "" {
		t.Errorf("successful Attempt = %+v, want no current error", succeeded)
	}

	var storedCode, storedMessage string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT failure->>'code', failure->>'message' FROM attempts
		WHERE tenant_id = $1 AND id = $2`,
		fixture.tenantID, plan.Attempt.ID,
	).Scan(&storedCode, &storedMessage); err != nil {
		t.Fatal(err)
	}
	if storedCode != failureCode || storedMessage != failureMessage {
		t.Fatalf("stored historical failure = %q / %q, want unchanged evidence", storedCode, storedMessage)
	}
}
