package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifactcleanup"
)

// These tests are intentionally database-gated in the same way as the other
// PostgreSQL integration tests. They exercise the transaction boundaries that
// the in-memory cleanup tests cannot prove: row locks, lease predicates, and
// the independent Artifact retention axis.
func TestPostgresArtifactCleanupLifecycle(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))

	candidates, err := repository.Discover(context.Background(), artifactcleanup.DiscoverRequest{
		EligibleBefore: now,
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	var candidate artifactcleanup.Candidate
	for _, value := range candidates {
		if value.ArtifactID == artifactID {
			candidate = value
			break
		}
	}
	if candidate.ArtifactID != artifactID || candidate.ObjectKey != objectKey || candidate.Store != "local" {
		t.Fatalf("expired Artifact candidate = %+v", candidate)
	}

	task := cleanupIntegrationTask(candidate, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 10, Lease: time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if len(claims) != 1 || claims[0].ID != task.ID || claims[0].Status != artifactcleanup.TaskStatusDeleting {
		t.Fatalf("claims = %+v", claims)
	}
	claimed := claims[0]

	if err := repository.Prepare(context.Background(), claimed); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETING", "DELETING")
	if err := repository.Complete(context.Background(), claimed); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETED", "DELETED")
}

func TestPostgresArtifactCleanupRetryMarksArtifactAndCanResume(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindArtifact, ArtifactID: artifactID, Reason: "expired_artifact",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	claimed := claims[0]
	if err := repository.Prepare(context.Background(), claimed); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := repository.Retry(context.Background(), artifactcleanup.RetryRequest{
		ID: task.ID, Owner: cleanupIntegrationOwner, ErrorCode: "object_delete_failed",
		ErrorMessage: "temporary object-store outage", RetryAfter: time.Second,
	}); err != nil {
		t.Fatalf("Retry() error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETE_FAILED", "DELETE_FAILED")

	// Make the retry immediately eligible without sleeping in an integration
	// test. Claim must move the same task back to DELETING and Prepare must be
	// able to authorize the already-failed Artifact again.
	if _, err := fixture.pool.Exec(context.Background(),
		`UPDATE artifact_cleanup_tasks SET next_attempt_at = clock_timestamp() WHERE id = $1`, task.ID); err != nil {
		t.Fatalf("make cleanup retry eligible: %v", err)
	}
	claims, err = repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("second Claim() = %+v, error = %v", claims, err)
	}
	if err := repository.Prepare(context.Background(), claims[0]); err != nil {
		t.Fatalf("second Prepare() error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETING", "DELETING")
}

func TestPostgresArtifactCleanupDeferClearsLeaseAndCanBeReclaimed(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindArtifact, ArtifactID: artifactID, Reason: "expired_artifact",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	claimed := claims[0]
	if err := repository.Defer(context.Background(), artifactcleanup.DeferRequest{
		ID: claimed.ID, Owner: cleanupIntegrationOwner, RetryAfter: time.Minute,
	}); err != nil {
		t.Fatalf("Defer() error = %v", err)
	}

	var status string
	var leaseOwner *string
	var leaseExpires *time.Time
	var nextAttempt time.Time
	var errorCode, errorMessage *string
	if err := fixture.pool.QueryRow(context.Background(), `
SELECT status, lease_owner, lease_expires_at, next_attempt_at, last_error_code, last_error_message
FROM artifact_cleanup_tasks
WHERE id = $1`, task.ID).Scan(&status, &leaseOwner, &leaseExpires, &nextAttempt, &errorCode, &errorMessage); err != nil {
		t.Fatalf("read deferred cleanup task: %v", err)
	}
	if status != artifactcleanup.TaskStatusPending || leaseOwner != nil || leaseExpires != nil {
		t.Fatalf("deferred lease state = status:%q owner:%v expires:%v", status, leaseOwner, leaseExpires)
	}
	if errorCode != nil || errorMessage != nil {
		t.Fatalf("deferred error state = code:%v message:%v, want both NULL", errorCode, errorMessage)
	}
	if !nextAttempt.After(now) {
		t.Fatalf("deferred next_attempt_at = %s, want after %s", nextAttempt, now)
	}

	// Avoid sleeping: once the durable delay is elapsed, the same task must be
	// claimable again with a fresh DELETING lease.
	if _, err := fixture.pool.Exec(context.Background(),
		`UPDATE artifact_cleanup_tasks SET next_attempt_at = clock_timestamp() WHERE id = $1`, task.ID); err != nil {
		t.Fatalf("make deferred cleanup task eligible: %v", err)
	}
	reclaimed, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(reclaimed) != 1 {
		t.Fatalf("reclaim Claim() = %+v, error = %v", reclaimed, err)
	}
	if reclaimed[0].ID != task.ID || reclaimed[0].Status != artifactcleanup.TaskStatusDeleting ||
		reclaimed[0].LeaseOwner != cleanupIntegrationOwner || reclaimed[0].LeaseExpiresAt.IsZero() {
		t.Fatalf("reclaimed task = %+v", reclaimed[0])
	}
}

func TestPostgresArtifactCleanupDiscoversInterruptedRetentionStates(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	wantStatuses := []string{"RETAINED", "DELETE_PENDING", "DELETE_FAILED", "DELETING"}
	wantIDs := make(map[string]struct{}, len(wantStatuses))
	for _, status := range wantStatuses {
		artifactID := ulid.Make().String()
		objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
		insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
		if status != "RETAINED" {
			if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifacts
SET retention_status = $1, version = version + 1, updated_at = clock_timestamp()
WHERE tenant_id = $2 AND id = $3`, status, fixture.tenantID, artifactID); err != nil {
				t.Fatalf("set Artifact retention status %q: %v", status, err)
			}
		}
		wantIDs[artifactID] = struct{}{}
	}

	candidates, err := repository.Discover(context.Background(), artifactcleanup.DiscoverRequest{
		EligibleBefore: now, Limit: 20,
	})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	found := make(map[string]artifactcleanup.Candidate, len(candidates))
	for _, candidate := range candidates {
		if candidate.ArtifactID != "" {
			found[candidate.ArtifactID] = candidate
		}
	}
	for artifactID := range wantIDs {
		candidate, ok := found[artifactID]
		if !ok {
			t.Errorf("Discover() did not recover Artifact %s", artifactID)
			continue
		}
		if candidate.ObjectKind != artifactcleanup.ObjectKindArtifact || candidate.Store != "local" {
			t.Errorf("recovered candidate = %+v", candidate)
		}
	}
}

func TestPostgresArtifactCleanupDiscoversTerminalCompletionHandoffAsStaging(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture.integrationFixture)
	ctx := context.Background()

	// Create one real Attempt so the handoff row exercises the same foreign-key
	// and terminal-state joins used by the reconciler. The test then models a
	// crash after a terminal Provider completion but before the handoff is
	// cleaned up; the staging candidate must carry only its object identity.
	plan, err := fixture.module.Prepare(ctx, fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	// Execution plans use the canonical database ULID for Attempt IDs.
	attemptID := plan.Attempt.ID
	// The execution fixture uses a manual clock, so derive terminal timestamps
	// from the rows that PostgreSQL actually created. This keeps the test valid
	// even when the database wall clock lags that manual clock.
	var attemptCreatedAt, jobCreatedAt time.Time
	if err := fixture.pool.QueryRow(ctx, `
	SELECT a.created_at, j.created_at
	FROM attempts AS a
	JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
	WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, attemptID).Scan(&attemptCreatedAt, &jobCreatedAt); err != nil {
		t.Fatalf("load execution creation times: %v", err)
	}
	terminalAt := attemptCreatedAt.UTC().Add(time.Hour)
	if candidate := jobCreatedAt.UTC().Add(time.Hour); candidate.After(terminalAt) {
		terminalAt = candidate
	}
	if _, err := fixture.pool.Exec(ctx, `
UPDATE attempts
SET status = 'FAILED', terminal_at = $1, next_action_at = NULL,
    updated_at = $1, version = version + 1
WHERE tenant_id = $2 AND job_id = $3 AND id = $4`,
		terminalAt, fixture.tenantID, fixture.jobID, attemptID); err != nil {
		t.Fatalf("mark terminal Attempt: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
UPDATE jobs
SET status = 'FAILED', terminal_at = $1, next_action_at = NULL,
    updated_at = $1, version = version + 1
WHERE tenant_id = $2 AND id = $3`, terminalAt, fixture.tenantID, fixture.jobID); err != nil {
		t.Fatalf("mark terminal Job: %v", err)
	}

	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/completion-staging/" + ulid.Make().String()
	document, err := json.Marshal(map[string]any{
		"outputs": []map[string]any{{
			"position":           0,
			"artifact_id":        artifactID,
			"store":              "local",
			"staging_object_key": objectKey,
		}},
	})
	if err != nil {
		t.Fatalf("encode handoff document: %v", err)
	}
	createdAt := terminalAt.Add(-time.Minute)
	if _, err := fixture.pool.Exec(ctx, `
INSERT INTO artifact_completion_handoffs (
    tenant_id, job_id, attempt_id, status, version, document, created_at, updated_at
) VALUES ($1, $2, $3, 'STAGING', 1, $4, $5, $5)`,
		fixture.tenantID, fixture.jobID, attemptID, document, createdAt); err != nil {
		t.Fatalf("insert terminal completion handoff: %v", err)
	}

	candidates, err := repository.Discover(ctx, artifactcleanup.DiscoverRequest{
		EligibleBefore: createdAt.Add(time.Second),
		Limit:          100,
	})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	var found *artifactcleanup.Candidate
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.Reason == "terminal_provider_completion_handoff_staging" && candidate.ObjectKey == objectKey {
			found = candidate
			break
		}
	}
	if found == nil {
		t.Fatalf("Discover() did not return terminal handoff staging candidate; candidates=%v", candidates)
	}
	if err := found.Validate(); err != nil {
		t.Fatalf("terminal handoff candidate validation error = %v; candidate=%+v", err, *found)
	}
	if found.ObjectKind != artifactcleanup.ObjectKindStaging || found.Store != "local" ||
		found.ArtifactID != "" || found.UploadID != "" {
		t.Fatalf("terminal handoff candidate identity = %+v, want STAGING without ArtifactID/UploadID", *found)
	}
	if found.TenantID != fixture.tenantID {
		t.Fatalf("terminal handoff candidate tenant = %q, want %q", found.TenantID, fixture.tenantID)
	}
}

func TestPostgresArtifactCleanupClaimScopesStagingReferencesByStore(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	sessionID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/input-staging/" + ulid.Make().String()
	if _, err := fixture.pool.Exec(t.Context(), `INSERT INTO object_store_profiles(id,name,provider,endpoint,bucket)
		VALUES ('cleanup-cloud','Cleanup cloud','S3','https://storage.example','media')`); err != nil {
		t.Fatal(err)
	}
	insertCleanupIntegrationArtifactInStore(t, fixture, artifactID, "profile:cleanup-cloud", "tenants/"+fixture.tenantID+"/artifact-records/"+artifactID, now.Add(time.Hour), now.Add(-2*time.Hour))
	insertCleanupIntegrationIngressSession(t, fixture, sessionID, artifactID, objectKey, now)
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindStaging, Reason: "orphan_staging_object",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if len(claims) != 1 || claims[0].ID != task.ID {
		t.Fatalf("claims = %+v, want the local-store task despite the cloud profile reference", claims)
	}
}

func TestPostgresArtifactCleanupRechecksStagingReferences(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	sessionID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/input-staging/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, "tenants/"+fixture.tenantID+"/artifact-records/"+artifactID, now.Add(time.Hour), now.Add(-2*time.Hour))
	insertCleanupIntegrationIngressSession(t, fixture, sessionID, artifactID, objectKey, now)
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindStaging, Reason: "expired_ingress_staging",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	claimed := claims[0]

	// The candidate was claimed while the session was terminal. A new intake
	// writer can make the staging object live again before the object-store
	// delete starts; Prepare must observe that reference and refuse deletion.
	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifact_ingress_sessions
SET status = 'OPEN', completed_at = NULL, error_code = NULL, version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, sessionID); err != nil {
		t.Fatalf("reopen ingress session: %v", err)
	}
	if err := repository.Prepare(context.Background(), claimed); !errors.Is(err, artifactcleanup.ErrNotEligible) {
		t.Fatalf("Prepare() error = %v, want ErrNotEligible", err)
	}

	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifact_ingress_sessions
SET status = 'COMPLETED', completed_at = clock_timestamp(), version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, sessionID); err != nil {
		t.Fatalf("close ingress session: %v", err)
	}
	if err := repository.Prepare(context.Background(), claimed); err != nil {
		t.Fatalf("Prepare() after reference removal error = %v", err)
	}
	if err := repository.Complete(context.Background(), claimed); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "RETAINED", "DELETED")
}

func TestPostgresArtifactCleanupRechecksArtifactReferencesAtCompletion(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	sessionID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/input-staging/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
	insertCleanupIntegrationIngressSession(t, fixture, sessionID, artifactID, objectKey, now)
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindArtifact, ArtifactID: artifactID, Reason: "expired_artifact",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	claimed := claims[0]
	if err := repository.Prepare(context.Background(), claimed); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}

	// The reference becomes active after the destructive object-store step.
	// Completion must re-check it before committing DELETED.
	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifact_ingress_sessions
SET status = 'OPEN', completed_at = NULL, error_code = NULL, version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, sessionID); err != nil {
		t.Fatalf("reopen ingress session: %v", err)
	}
	if err := repository.Complete(context.Background(), claimed); !errors.Is(err, artifactcleanup.ErrNotEligible) {
		t.Fatalf("Complete() error = %v, want ErrNotEligible", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETING", "DELETING")

	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifact_ingress_sessions
SET status = 'COMPLETED', completed_at = clock_timestamp(), version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, sessionID); err != nil {
		t.Fatalf("close ingress session: %v", err)
	}
	if err := repository.Complete(context.Background(), claimed); err != nil {
		t.Fatalf("Complete() after reference removal error = %v", err)
	}
	assertCleanupIntegrationState(t, fixture, artifactID, task.ID, "DELETED", "DELETED")
}

func TestPostgresArtifactCleanupFinalizesMissingArtifact(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindArtifact, ArtifactID: artifactID, Reason: "orphan_artifact",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if _, err := fixture.pool.Exec(context.Background(),
		`DELETE FROM artifacts WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, artifactID); err != nil {
		t.Fatalf("delete stale Artifact row: %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	if err := repository.Prepare(context.Background(), claims[0]); err != nil {
		t.Fatalf("Prepare() missing Artifact error = %v", err)
	}
	if err := repository.Complete(context.Background(), claims[0]); err != nil {
		t.Fatalf("Complete() missing Artifact error = %v", err)
	}
	var taskStatus string
	if err := fixture.pool.QueryRow(context.Background(),
		`SELECT status FROM artifact_cleanup_tasks WHERE id = $1`, task.ID).Scan(&taskStatus); err != nil {
		t.Fatalf("read orphan cleanup task: %v", err)
	}
	if taskStatus != artifactcleanup.TaskStatusDeleted {
		t.Fatalf("orphan cleanup task status = %s, want DELETED", taskStatus)
	}
}

func TestPostgresArtifactCleanupFinalizesAlreadyDeletedArtifact(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newCleanupIntegrationRepository(t, fixture)
	now := cleanupIntegrationNow(t, fixture)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/artifacts/" + artifactID
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))
	task := cleanupIntegrationTask(artifactcleanup.Candidate{
		TenantID: fixture.tenantID, Store: "local", ObjectKey: objectKey,
		ObjectKind: artifactcleanup.ObjectKindArtifact, ArtifactID: artifactID, Reason: "stale_cleanup_task",
	}, now)
	if err := repository.Enqueue(context.Background(), []artifactcleanup.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE artifacts SET retention_status = 'DELETED', version = version + 1, updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, artifactID); err != nil {
		t.Fatalf("mark Artifact deleted: %v", err)
	}
	claims, err := repository.Claim(context.Background(), artifactcleanup.ClaimRequest{
		Owner: cleanupIntegrationOwner, Store: "local", BatchSize: 1, Lease: time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim() = %+v, error = %v", claims, err)
	}
	if err := repository.Prepare(context.Background(), claims[0]); err != nil {
		t.Fatalf("Prepare() already-deleted Artifact error = %v", err)
	}
	if err := repository.Complete(context.Background(), claims[0]); err != nil {
		t.Fatalf("Complete() already-deleted Artifact error = %v", err)
	}
	var taskStatus string
	if err := fixture.pool.QueryRow(context.Background(),
		`SELECT status FROM artifact_cleanup_tasks WHERE id = $1`, task.ID).Scan(&taskStatus); err != nil {
		t.Fatalf("read already-deleted cleanup task: %v", err)
	}
	if taskStatus != artifactcleanup.TaskStatusDeleted {
		t.Fatalf("already-deleted cleanup task status = %s, want DELETED", taskStatus)
	}
}

const cleanupIntegrationOwner = "artifact-cleanup-integration"

func newCleanupIntegrationRepository(t *testing.T, fixture integrationFixture) *ArtifactCleanupRepository {
	t.Helper()
	repository, err := NewArtifactCleanupRepository(fixture.pool, ArtifactCleanupRepositoryConfig{
		LockTimeout: 5 * time.Second, StatementTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewArtifactCleanupRepository() error = %v", err)
	}
	return repository
}

func cleanupIntegrationNow(t *testing.T, fixture integrationFixture) time.Time {
	t.Helper()
	var now time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatalf("read database clock: %v", err)
	}
	return now.UTC()
}

func cleanupIntegrationTask(candidate artifactcleanup.Candidate, now time.Time) artifactcleanup.Task {
	return artifactcleanup.Task{
		ID: ulid.Make().String(), TenantID: candidate.TenantID, Store: candidate.Store,
		ObjectKey: candidate.ObjectKey, ObjectKind: candidate.ObjectKind,
		UploadID: candidate.UploadID, ArtifactID: candidate.ArtifactID, Reason: candidate.Reason,
		Status: artifactcleanup.TaskStatusPending, AttemptCount: 0,
		NextAttemptAt: now.Add(-time.Minute), CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
}

func insertCleanupIntegrationArtifact(t *testing.T, fixture integrationFixture, artifactID, objectKey string, expiresAt, createdAt time.Time) {
	t.Helper()
	insertCleanupIntegrationArtifactInStore(t, fixture, artifactID, "local", objectKey, expiresAt, createdAt)
}

func insertCleanupIntegrationArtifactInStore(
	t *testing.T,
	fixture integrationFixture,
	artifactID, store, objectKey string,
	expiresAt, createdAt time.Time,
) {
	t.Helper()
	if _, err := fixture.pool.Exec(context.Background(), `
INSERT INTO artifacts (
    id, tenant_id, kind, content_status, retention_status, version, store, object_key,
    media_type, size_bytes, checksum_sha256, width, height, metadata, expires_at,
    created_at, updated_at
) VALUES ($1, $2, 'INPUT', 'AVAILABLE', 'RETAINED', 1, $3, $4,
          'image/png', 1, $5, 1, 1, '{}'::jsonb, $6, $7, $7)`,
		artifactID, fixture.tenantID, store, objectKey, make([]byte, 32), expiresAt, createdAt); err != nil {
		t.Fatalf("insert cleanup Artifact: %v", err)
	}
}

func insertCleanupIntegrationIngressSession(t *testing.T, fixture integrationFixture, sessionID, artifactID, objectKey string, now time.Time) {
	t.Helper()
	createdAt := now.Add(-time.Hour)
	clientKeyID, err := databaseID(fixture.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatalf("decode cleanup Client Key ID: %v", err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `
INSERT INTO artifact_ingress_sessions (
    id, tenant_id, client_key_id, artifact_id, idempotency_scope, idempotency_key,
    fingerprint_version, payload_hash, status, encoding, media_kind, declared_media_type,
    staging_object_key, max_bytes, version, expires_at, completed_at, created_at, updated_at
) VALUES ($1, $2, $3, $4, '/v1/artifacts/ingress', 'cleanup-ingress-0001',
          'sha256-v1', $5, 'COMPLETED', 'RAW', 'image', 'image/png', $6, 1048576, 1,
			$7, $8, $9, $9)`,
		sessionID, fixture.tenantID, clientKeyID, artifactID, make([]byte, 32),
		objectKey, now.Add(time.Hour), now, createdAt); err != nil {
		t.Fatalf("insert cleanup Ingress session: %v", err)
	}
}

func assertCleanupIntegrationState(t *testing.T, fixture integrationFixture, artifactID, taskID, wantArtifact, wantTask string) {
	t.Helper()
	var artifactStatus, taskStatus string
	if err := fixture.pool.QueryRow(context.Background(),
		`SELECT retention_status FROM artifacts WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, artifactID).Scan(&artifactStatus); err != nil {
		t.Fatalf("read Artifact retention status: %v", err)
	}
	if err := fixture.pool.QueryRow(context.Background(),
		`SELECT status FROM artifact_cleanup_tasks WHERE id = $1`, taskID).Scan(&taskStatus); err != nil {
		t.Fatalf("read cleanup task status: %v", err)
	}
	if artifactStatus != wantArtifact || taskStatus != wantTask {
		t.Fatalf("cleanup states = Artifact:%s task:%s, want Artifact:%s task:%s", artifactStatus, taskStatus, wantArtifact, wantTask)
	}
}
