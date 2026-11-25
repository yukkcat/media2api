package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/reconciliation"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const integrationSchedulingDomain = "m2a:{img:000}"

func TestPostgresReconciliationClaimsRetriesAndCompletesPermitRelease(t *testing.T) {
	fixture := newTerminalPermitReleaseFixture(t)
	repository, err := NewReconciliationRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewReconciliationRepository() error = %v", err)
	}

	claimRequest := reconciliation.ClaimRequest{
		Owner:     "reconciler-first",
		Domain:    integrationSchedulingDomain,
		BatchSize: 8,
		Lease:     time.Minute,
	}
	claims, err := repository.ClaimPermitReleases(context.Background(), claimRequest)
	if err != nil || len(claims) != 1 {
		t.Fatalf("ClaimPermitReleases() = %+v, error %v", claims, err)
	}
	claim := claims[0]
	if claim.TenantID != fixture.tenantID || claim.JobID != fixture.jobID ||
		claim.Permit.AttemptID != fixture.attemptID || claim.Owner != claimRequest.Owner || claim.Attempt != 1 {
		t.Fatalf("claimed release = %+v", claim)
	}
	assertIntegrationPermitVector(t, claim.Permit)

	blocked, err := repository.ClaimPermitReleases(context.Background(), reconciliation.ClaimRequest{
		Owner: "reconciler-blocked", Domain: integrationSchedulingDomain, BatchSize: 8, Lease: time.Minute,
	})
	if err != nil || len(blocked) != 0 {
		t.Fatalf("concurrent ClaimPermitReleases() = %+v, error %v", blocked, err)
	}

	if err := repository.RetryPermitRelease(context.Background(), reconciliation.RetryRequest{
		TenantID:   claim.TenantID,
		JobID:      claim.JobID,
		AttemptID:  claim.Permit.AttemptID,
		Owner:      claim.Owner,
		ErrorCode:  "scheduler_epoch_not_ready",
		RetryAfter: time.Hour,
	}); err != nil {
		t.Fatalf("RetryPermitRelease() error = %v", err)
	}
	blocked, err = repository.ClaimPermitReleases(context.Background(), reconciliation.ClaimRequest{
		Owner: "reconciler-too-early", Domain: integrationSchedulingDomain, BatchSize: 8, Lease: time.Minute,
	})
	if err != nil || len(blocked) != 0 {
		t.Fatalf("early retry ClaimPermitReleases() = %+v, error %v", blocked, err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE attempts
		SET remote_permit_release_next_attempt_at = statement_timestamp() - interval '1 second'
		WHERE tenant_id = $1 AND job_id = $2 AND id = $3`, fixture.tenantID, fixture.jobID, fixture.attemptID); err != nil {
		t.Fatalf("make Permit release retry due: %v", err)
	}

	secondOwner := "reconciler-second"
	retried, err := repository.ClaimPermitReleases(context.Background(), reconciliation.ClaimRequest{
		Owner: secondOwner, Domain: integrationSchedulingDomain, BatchSize: 8, Lease: time.Minute,
	})
	if err != nil || len(retried) != 1 || retried[0].Attempt != 2 || retried[0].Owner != secondOwner {
		t.Fatalf("retry ClaimPermitReleases() = %+v, error %v", retried, err)
	}
	if err := repository.CompletePermitRelease(context.Background(), claim); !errors.Is(err, reconciliation.ErrPermitReleaseLeaseLost) {
		t.Fatalf("CompletePermitRelease(stale owner) error = %v, want lease lost", err)
	}
	if err := repository.CompletePermitRelease(context.Background(), retried[0]); err != nil {
		t.Fatalf("CompletePermitRelease() error = %v", err)
	}
	if err := repository.CompletePermitRelease(context.Background(), retried[0]); !errors.Is(err, reconciliation.ErrPermitReleaseLeaseLost) {
		t.Fatalf("CompletePermitRelease(repeat) error = %v, want lease lost", err)
	}

	var releasedAt *time.Time
	var owner, retryCode *string
	var leaseUntil, nextAttemptAt *time.Time
	var attemptCount int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT remote_permits_released_at,
		       remote_permit_release_lease_owner,
		       remote_permit_release_lease_until,
		       remote_permit_release_attempt_count,
		       remote_permit_release_next_attempt_at,
		       remote_permit_release_last_error_code
		FROM attempts
		WHERE tenant_id = $1 AND job_id = $2 AND id = $3`, fixture.tenantID, fixture.jobID, fixture.attemptID).
		Scan(&releasedAt, &owner, &leaseUntil, &attemptCount, &nextAttemptAt, &retryCode); err != nil {
		t.Fatalf("read completed Permit release: %v", err)
	}
	if releasedAt == nil || owner != nil || leaseUntil != nil || attemptCount != 2 || nextAttemptAt != nil || retryCode != nil {
		t.Fatalf("completed Permit release = released:%v owner:%v lease:%v attempts:%d next:%v error:%v",
			releasedAt, owner, leaseUntil, attemptCount, nextAttemptAt, retryCode)
	}
}

type terminalPermitReleaseFixture struct {
	executionIntegrationFixture
	attemptID string
}

func newTerminalPermitReleaseFixture(t *testing.T) terminalPermitReleaseFixture {
	t.Helper()
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE attempts
		SET status = $1,
		    terminal_at = $5,
		    next_action_at = NULL,
		    updated_at = $5
		WHERE tenant_id = $2 AND job_id = $3 AND id = $4`,
		string(attempt.StatusFailed), fixture.tenantID, fixture.jobID, plan.Attempt.ID,
		plan.Attempt.CreatedAt.Add(time.Second)); err != nil {
		t.Fatalf("make Attempt terminal: %v", err)
	}
	return terminalPermitReleaseFixture{executionIntegrationFixture: fixture, attemptID: plan.Attempt.ID}
}

func assertIntegrationPermitVector(t *testing.T, request scheduling.PermitRequest) {
	t.Helper()
	wantLimits := map[scheduling.PermitScope]int{
		scheduling.PermitScopePublicModel:  0,
		scheduling.PermitScopeChannelModel: 0,
		scheduling.PermitScopeChannel:      13,
	}
	if len(request.Permits) != len(wantLimits) {
		t.Fatalf("Permit vector length = %d, want %d", len(request.Permits), len(wantLimits))
	}
	for _, permit := range request.Permits {
		if want, ok := wantLimits[permit.Scope]; !ok || permit.Limit != want {
			t.Fatalf("Permit = %+v, want limit %d (known scope %t)", permit, want, ok)
		}
	}
}
