package postgres

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestPostgresOutboxConcurrentClaimHasSingleOwnerPerEvent(t *testing.T) {
	fixture := newIntegrationFixture(t)
	const jobs = 12
	for index := range jobs {
		if _, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand(fmt.Sprintf("idem-outbox-claim-%04d", index), fmt.Sprintf("claim image %d", index))); err != nil {
			t.Fatalf("CreateJob(%d) error = %v", index, err)
		}
	}
	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}

	type ownedBatch struct {
		owner     string
		envelopes []scheduling.OutboxEnvelope
		err       error
	}
	start := make(chan struct{})
	results := make(chan ownedBatch, 4)
	var wait sync.WaitGroup
	for index := range 4 {
		owner := fmt.Sprintf("scheduler-%d", index)
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			envelopes, claimErr := repository.Claim(context.Background(), scheduling.ClaimRequest{
				Owner: owner, Domain: "m2a:{img:000}", BatchSize: jobs, Lease: time.Minute, MaxAttempts: 5,
			})
			results <- ownedBatch{owner: owner, envelopes: envelopes, err: claimErr}
		}()
	}
	close(start)
	wait.Wait()
	close(results)

	seen := make(map[string]string, jobs)
	for result := range results {
		if result.err != nil {
			t.Errorf("Claim(%s) error = %v", result.owner, result.err)
			continue
		}
		ids := make([]string, 0, len(result.envelopes))
		for _, envelope := range result.envelopes {
			if previous, duplicate := seen[envelope.OutboxID]; duplicate {
				t.Errorf("Outbox %s was claimed by %s and %s", envelope.OutboxID, previous, result.owner)
			}
			seen[envelope.OutboxID] = result.owner
			ids = append(ids, envelope.OutboxID)
		}
		if len(ids) != 0 {
			if err := repository.Acknowledge(context.Background(), result.owner, ids); err != nil {
				t.Errorf("Acknowledge(%s) error = %v", result.owner, err)
			}
		}
	}
	if len(seen) != jobs {
		t.Fatalf("unique claimed Outbox rows = %d, want %d", len(seen), jobs)
	}
	var delivered int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_events WHERE status = 'DELIVERED' AND attempt_count = 1`).Scan(&delivered); err != nil {
		t.Fatalf("count delivered Outbox rows: %v", err)
	}
	if delivered != jobs {
		t.Fatalf("delivered Outbox rows = %d, want %d", delivered, jobs)
	}
}

func TestPostgresOutboxLeaseRecoveryStopsAtMaximumAttempts(t *testing.T) {
	fixture := newIntegrationFixture(t)
	if _, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand("idem-outbox-expiry-0001", "lease recovery")); err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}
	claim := func(owner string) []scheduling.OutboxEnvelope {
		t.Helper()
		envelopes, claimErr := repository.Claim(context.Background(), scheduling.ClaimRequest{
			Owner: owner, Domain: "m2a:{img:000}", BatchSize: 10, Lease: time.Minute, MaxAttempts: 2,
		})
		if claimErr != nil {
			t.Fatalf("Claim(%s) error = %v", owner, claimErr)
		}
		return envelopes
	}
	first := claim("scheduler-first")
	if len(first) != 1 || first[0].AttemptCount != 1 {
		t.Fatalf("first claim = %+v", first)
	}
	if _, err := fixture.pool.Exec(context.Background(), `UPDATE outbox_events SET lease_expires_at = clock_timestamp() - interval '1 second'`); err != nil {
		t.Fatalf("expire first lease: %v", err)
	}
	second := claim("scheduler-second")
	if len(second) != 1 || second[0].OutboxID != first[0].OutboxID || second[0].AttemptCount != 2 {
		t.Fatalf("second claim = %+v, want recovered first event", second)
	}
	if _, err := fixture.pool.Exec(context.Background(), `UPDATE outbox_events SET lease_expires_at = clock_timestamp() - interval '1 second'`); err != nil {
		t.Fatalf("expire second lease: %v", err)
	}
	if third := claim("scheduler-third"); len(third) != 0 {
		t.Fatalf("third claim = %+v, want exhausted event to remain closed", third)
	}
	var status, lastError string
	var owner *string
	if err := fixture.pool.QueryRow(context.Background(), `SELECT status, last_error, lease_owner FROM outbox_events`).Scan(&status, &lastError, &owner); err != nil {
		t.Fatalf("read exhausted Outbox row: %v", err)
	}
	if status != "FAILED" || lastError != "delivery_lease_exhausted" || owner != nil {
		t.Fatalf("exhausted Outbox = status %q error %q owner %v", status, lastError, owner)
	}
}

func TestPostgresOutboxRejectSchedulesRetryOrTerminalFailure(t *testing.T) {
	fixture := newIntegrationFixture(t)
	if _, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand("idem-outbox-reject-0001", "retry projection")); err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}
	envelopes, err := repository.Claim(context.Background(), scheduling.ClaimRequest{
		Owner: "scheduler-retry", Domain: "m2a:{img:000}", BatchSize: 10, Lease: time.Minute, MaxAttempts: 3,
	})
	if err != nil || len(envelopes) != 1 {
		t.Fatalf("first Claim() = %+v, error %v", envelopes, err)
	}
	if err := repository.Reject(context.Background(), scheduling.RejectRequest{
		Owner: "scheduler-retry", OutboxID: envelopes[0].OutboxID, ErrorCode: "redis_projection_failed", RetryAfter: time.Hour, MaxAttempts: 3,
	}); err != nil {
		t.Fatalf("Reject(retry) error = %v", err)
	}
	blocked, err := repository.Claim(context.Background(), scheduling.ClaimRequest{
		Owner: "scheduler-too-early", Domain: "m2a:{img:000}", BatchSize: 10, Lease: time.Minute, MaxAttempts: 3,
	})
	if err != nil || len(blocked) != 0 {
		t.Fatalf("early retry Claim() = %+v, error %v", blocked, err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `UPDATE outbox_events SET next_attempt_at = clock_timestamp() - interval '1 second'`); err != nil {
		t.Fatalf("make retry due: %v", err)
	}
	retried, err := repository.Claim(context.Background(), scheduling.ClaimRequest{
		Owner: "scheduler-terminal", Domain: "m2a:{img:000}", BatchSize: 10, Lease: time.Minute, MaxAttempts: 3,
	})
	if err != nil || len(retried) != 1 || retried[0].AttemptCount != 2 {
		t.Fatalf("retry Claim() = %+v, error %v", retried, err)
	}
	if err := repository.Reject(context.Background(), scheduling.RejectRequest{
		Owner: "scheduler-terminal", OutboxID: retried[0].OutboxID, ErrorCode: "invalid_outbox_envelope", RetryAfter: time.Second, MaxAttempts: 3, Terminal: true,
	}); err != nil {
		t.Fatalf("Reject(terminal) error = %v", err)
	}
	var status string
	if err := fixture.pool.QueryRow(context.Background(), `SELECT status FROM outbox_events`).Scan(&status); err != nil {
		t.Fatalf("read rejected Outbox status: %v", err)
	}
	if status != "FAILED" {
		t.Fatalf("terminally rejected Outbox status = %q, want FAILED", status)
	}
}

func TestPostgresSchedulerRebuildLockIsExclusive(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}
	first, acquired, err := repository.AcquireRebuildLock(context.Background(), "m2a:{img:000}")
	if err != nil || !acquired {
		t.Fatalf("first AcquireRebuildLock() = acquired %t error %v", acquired, err)
	}
	if second, secondAcquired, secondErr := repository.AcquireRebuildLock(context.Background(), "m2a:{img:000}"); secondErr != nil || secondAcquired || second != nil {
		t.Fatalf("second AcquireRebuildLock() = lock %v acquired %t error %v", second, secondAcquired, secondErr)
	}
	if err := first.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	afterRelease, acquired, err := repository.AcquireRebuildLock(context.Background(), "m2a:{img:000}")
	if err != nil || !acquired {
		t.Fatalf("AcquireRebuildLock(after release) = acquired %t error %v", acquired, err)
	}
	if err := afterRelease.Release(context.Background()); err != nil {
		t.Fatalf("second Release() error = %v", err)
	}
}

func TestPostgresListsLatestNonterminalOutboxInCursorOrder(t *testing.T) {
	fixture := newIntegrationFixture(t)
	for index := range 2 {
		if _, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand(fmt.Sprintf("idem-outbox-rebuild-%04d", index), fmt.Sprintf("rebuild %d", index))); err != nil {
			t.Fatalf("CreateJob(%d) error = %v", index, err)
		}
	}
	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}
	first, err := repository.ListRebuildPage(context.Background(), "m2a:{img:000}", "", 1)
	if err != nil || len(first) != 1 {
		t.Fatalf("first ListRebuildPage() = %+v, error %v", first, err)
	}
	if _, err := first[0].WorkItem(); err != nil {
		t.Fatalf("first rebuild WorkItem() error = %v", err)
	}
	second, err := repository.ListRebuildPage(context.Background(), "m2a:{img:000}", first[0].JobID, 1)
	if err != nil || len(second) != 1 || second[0].JobID <= first[0].JobID {
		t.Fatalf("second ListRebuildPage() = %+v, error %v", second, err)
	}
}

func TestPostgresListsActiveRemotePermitSnapshotsInCursorOrder(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations)
		VALUES ($1, $2, 'Permit Rebuild Channel', 'FAKE', 13)`, channelID, fixture.tenantID); err != nil {
		t.Fatalf("seed permit rebuild Channel: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name) VALUES ($1, $2, $3, 'Permit Rebuild Credential')`, credentialID, fixture.tenantID, channelID); err != nil {
		t.Fatalf("seed permit rebuild Credential: %v", err)
	}

	testCases := []struct {
		status   attempt.Status
		domain   string
		terminal bool
		want     bool
	}{
		{status: attempt.StatusSubmitting, domain: "m2a:{img:000}", want: true},
		{status: attempt.StatusAccepted, domain: "m2a:{img:000}", want: true},
		{status: attempt.StatusCompletionPending, domain: "m2a:{img:000}", want: true},
		{status: attempt.StatusAmbiguous, domain: "m2a:{img:000}", want: true},
		{status: attempt.StatusCancelRequested, domain: "m2a:{img:000}", want: true},
		{status: attempt.StatusCreated, domain: "m2a:{img:000}"},
		{status: attempt.StatusSubmitRetryWait, domain: "m2a:{img:000}"},
		{status: attempt.StatusFailed, domain: "m2a:{img:000}", terminal: true},
		{status: attempt.StatusAccepted, domain: "m2a:{vid:000}"},
	}
	wantedAttemptIDs := make([]string, 0, 5)
	var sampleJobID string
	for index, testCase := range testCases {
		created, err := fixture.module.CreateJob(
			ctx,
			fixture.client,
			integrationCommand(fmt.Sprintf("idem-permit-rebuild-%04d", index), fmt.Sprintf("permit rebuild %d", index)),
		)
		if err != nil {
			t.Fatalf("CreateJob(%d) error = %v", index, err)
		}
		jobID, err := databaseID(created.Job.ID, idPrefixJob)
		if err != nil {
			t.Fatalf("decode Job ID %d: %v", index, err)
		}
		if sampleJobID == "" {
			sampleJobID = jobID
		}
		if testCase.domain != "m2a:{img:000}" {
			if _, err := fixture.pool.Exec(ctx, `UPDATE jobs SET scheduling_domain_id = $1 WHERE tenant_id = $2 AND id = $3`, testCase.domain, fixture.tenantID, jobID); err != nil {
				t.Fatalf("move Job %d to alternate scheduling domain: %v", index, err)
			}
		}
		attemptID := ulid.Make().String()
		if _, err := fixture.pool.Exec(ctx, `
			INSERT INTO attempts (id, tenant_id, job_id, sequence, status, version, channel_id, credential_id, protocol, upstream_model_id, adapter_revision, template_revision, max_channel_remote_operations, provider_idempotency_key, remote_operation_id, submitted_at, terminal_at, created_at, updated_at) VALUES ($1, $2, $3, 1, $4, 1, $5, $6, 'FAKE', 'fake-image-v1', 'fake/v1', 'fake-template/v1', 13, $7, $8, CASE WHEN $4 = 'CREATED' THEN NULL ELSE statement_timestamp() END, CASE WHEN $9::boolean THEN statement_timestamp() ELSE NULL END, statement_timestamp(), statement_timestamp())`,
			attemptID,
			fixture.tenantID,
			jobID,
			string(testCase.status),
			channelID,
			credentialID,
			"m2a-attempt-"+attemptID,
			"remote-"+attemptID,
			testCase.terminal,
		); err != nil {
			t.Fatalf("seed Attempt %s (%s): %v", attemptID, testCase.status, err)
		}
		if testCase.want {
			wantedAttemptIDs = append(wantedAttemptIDs, attemptID)
		}
	}
	sort.Strings(wantedAttemptIDs)

	repository, err := NewOutboxRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOutboxRepository() error = %v", err)
	}
	var got []scheduling.PermitRequest
	cursor := ""
	for {
		page, err := repository.ListRemotePermitRebuildPage(ctx, "m2a:{img:000}", cursor, 2)
		if err != nil {
			t.Fatalf("ListRemotePermitRebuildPage(%q) error = %v", cursor, err)
		}
		if len(page) == 0 {
			break
		}
		if len(page) > 2 {
			t.Fatalf("permit rebuild page size = %d, want at most 2", len(page))
		}
		if page[0].AttemptID <= cursor {
			t.Fatalf("permit rebuild page did not advance after %q: %+v", cursor, page)
		}
		got = append(got, page...)
		cursor = page[len(page)-1].AttemptID
	}
	if len(got) != len(wantedAttemptIDs) {
		t.Fatalf("active permit snapshots = %d, want %d: %+v", len(got), len(wantedAttemptIDs), got)
	}

	var clientKeyID, publicModelID string
	if err := fixture.pool.QueryRow(ctx, `SELECT client_key_id, public_model_id FROM jobs WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, sampleJobID).Scan(&clientKeyID, &publicModelID); err != nil {
		t.Fatalf("load expected permit scope IDs: %v", err)
	}
	wantPermits := []scheduling.RemotePermit{
		{Scope: scheduling.PermitScopeChannel, ScopeID: channelID, Limit: 13},
		{Scope: scheduling.PermitScopePublicModel, ScopeID: publicModelID, Limit: 0},
		{Scope: scheduling.PermitScopeChannelModel, ScopeID: scheduling.ChannelModelScopeID(channelID, "fake-image-v1"), Limit: 0},
	}
	for index, request := range got {
		if request.AttemptID != wantedAttemptIDs[index] || request.Domain != "m2a:{img:000}" || !reflect.DeepEqual(request.Permits, wantPermits) {
			t.Errorf("permit snapshot %d = %+v, want Attempt %s with %+v", index, request, wantedAttemptIDs[index], wantPermits)
		}
	}
}
