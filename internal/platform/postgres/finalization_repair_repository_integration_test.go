package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/finalizationrepair"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const finalizationRepairIntegrationOwner = "finalization-repair-integration"

type finalizationRepairIntegrationFixture struct {
	executionIntegrationFixture
	repository      *FinalizationRepairRepository
	candidate       finalizationrepair.Candidate
	task            finalizationrepair.Task
	currentOutboxID string
	jobVersion      int64
	attemptVersion  int64
}

// The fixture creates a real terminal Attempt through the execution
// repository. That keeps the repair tests focused on recovery while still
// exercising the same Job/Attempt versions and Outbox shape production uses.
func newFinalizationRepairIntegrationFixture(t *testing.T) finalizationRepairIntegrationFixture {
	t.Helper()
	base := newExecutionIntegrationFixture(t)
	plan, err := base.module.Prepare(context.Background(), base.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	rejectedAt := base.now.Add(time.Second)
	committed, err := base.repository.CommitCapabilityRejection(context.Background(), execution.CapabilityRejectionCommit{
		Plan: plan,
		Issue: provider.CapabilityIssue{
			Code:    provider.UnsupportedProviderCapabilityCode,
			Param:   "size",
			Message: "integration fixture deliberately rejects the provider capability",
		},
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            rejectedAt,
	})
	if err != nil {
		t.Fatalf("CommitCapabilityRejection() error = %v", err)
	}
	if committed.Plan.Job.Status != job.StatusFinalizing || committed.Plan.Attempt.Status != attempt.StatusRejected {
		t.Fatalf("terminal fixture plan = %+v", committed.Plan)
	}

	repository, err := NewFinalizationRepairRepository(base.pool, FinalizationRepairRepositoryConfig{
		LockTimeout:      5 * time.Second,
		StatementTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewFinalizationRepairRepository() error = %v", err)
	}
	now := finalizationRepairIntegrationDatabaseNow(t, base.pool)
	// The execution fixture uses a manual clock that is intentionally ahead of
	// the database clock. Leave a generous discovery window for that durable
	// timestamp while keeping the task itself immediately claimable.
	candidates, err := repository.Discover(context.Background(), finalizationrepair.DiscoverRequest{
		EligibleBefore: now.Add(24 * time.Hour),
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	var candidate finalizationrepair.Candidate
	for _, value := range candidates {
		if value.TenantID == base.tenantID && value.JobID == base.jobID {
			candidate = value
			break
		}
	}
	if candidate.JobID != base.jobID || candidate.AttemptID != committed.Plan.Attempt.ID ||
		candidate.JobVersion != committed.Plan.Job.Version || candidate.AttemptVersion != committed.Plan.Attempt.Version {
		t.Fatalf("discovered candidate = %+v, want Job %s/v%d Attempt %s/v%d",
			candidate, base.jobID, committed.Plan.Job.Version, committed.Plan.Attempt.ID, committed.Plan.Attempt.Version)
	}
	task := finalizationRepairIntegrationTask(candidate, now)
	if err := repository.Enqueue(context.Background(), []finalizationrepair.Task{task}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	var outboxID string
	if err := base.pool.QueryRow(context.Background(), `
		SELECT id
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		base.tenantID, base.jobID, candidate.JobVersion).Scan(&outboxID); err != nil {
		t.Fatalf("load current execution Outbox: %v", err)
	}
	return finalizationRepairIntegrationFixture{
		executionIntegrationFixture: base,
		repository:                  repository,
		candidate:                   candidate,
		task:                        task,
		currentOutboxID:             outboxID,
		jobVersion:                  int64(candidate.JobVersion),
		attemptVersion:              int64(candidate.AttemptVersion),
	}
}

func TestPostgresFinalizationRepairDiscoversAndRebuildsMissingOutbox(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	beforeAttempts := finalizationRepairIntegrationAttemptCount(t, fixture)
	if _, err := fixture.pool.Exec(context.Background(), `
		DELETE FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		fixture.tenantID, fixture.jobID, fixture.jobVersion); err != nil {
		t.Fatalf("delete current execution Outbox: %v", err)
	}

	outboxID := ulid.Make().String()
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: outboxID,
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeCompleted {
		t.Fatalf("Repair() = %s, error = %v, want COMPLETED", outcome, err)
	}
	if got := finalizationRepairIntegrationAttemptCount(t, fixture); got != beforeAttempts {
		t.Fatalf("Attempt count after repair = %d, want unchanged %d", got, beforeAttempts)
	}

	state := loadFinalizationRepairOutboxState(t, fixture, fixture.jobVersion)
	if state.ID != outboxID || state.Status != "PENDING" || state.AttemptCount != 0 || state.LeaseOwner != nil || state.LeaseExpiresAt != nil {
		t.Fatalf("rebuilt Outbox = %+v", state)
	}
	item, err := scheduling.DecodeWorkItem(state.Payload)
	if err != nil {
		t.Fatalf("decode rebuilt Work Item: %v", err)
	}
	if item.OutboxID != outboxID || item.JobID != fixture.jobID || item.TenantID != fixture.tenantID ||
		item.JobVersion != uint64(fixture.jobVersion) || item.Action != scheduling.ActionExecute {
		t.Fatalf("rebuilt Work Item = %+v", item)
	}
	taskState := loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusCompleted || taskState.LeaseOwner != nil || taskState.CompletedAt == nil {
		t.Fatalf("completed repair task = %+v", taskState)
	}
}

func TestPostgresFinalizationRepairReusesExistingOutboxID(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE outbox_events
		SET status = 'FAILED', attempt_count = 7, lease_owner = NULL, lease_expires_at = NULL,
		    delivered_at = NULL, last_error = 'worker_crash', updated_at = GREATEST(updated_at, clock_timestamp())
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.currentOutboxID); err != nil {
		t.Fatalf("mark current Outbox failed: %v", err)
	}
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: ulid.Make().String(),
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeCompleted {
		t.Fatalf("Repair() = %s, error = %v, want COMPLETED", outcome, err)
	}
	state := loadFinalizationRepairOutboxState(t, fixture, fixture.jobVersion)
	if state.ID != fixture.currentOutboxID || state.Status != "PENDING" || state.AttemptCount != 0 || state.LastError == nil || *state.LastError != "finalization_repair" {
		t.Fatalf("reused Outbox = %+v, want original ID %s", state, fixture.currentOutboxID)
	}
	var outboxCount int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		fixture.tenantID, fixture.jobID, fixture.jobVersion).Scan(&outboxCount); err != nil {
		t.Fatalf("count current Outbox rows: %v", err)
	}
	if outboxCount != 1 {
		t.Fatalf("current execution Outbox rows = %d, want 1", outboxCount)
	}
	var monotonic, due bool
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT updated_at >= created_at, next_attempt_at <= clock_timestamp()
		FROM outbox_events WHERE id = $1`, fixture.currentOutboxID).Scan(&monotonic, &due); err != nil {
		t.Fatal(err)
	}
	if !monotonic || !due {
		t.Fatalf("repaired future-clock Outbox = monotonic:%t due:%t", monotonic, due)
	}
}

func TestPostgresFinalizationRepairDefersForActiveOutboxLease(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	leaseOwner := "scheduler-integration"
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE outbox_events
		SET status = 'DELIVERING', lease_owner = $1,
		    lease_expires_at = clock_timestamp() + interval '10 minutes', updated_at = GREATEST(updated_at, clock_timestamp())
		WHERE tenant_id = $2 AND id = $3`, leaseOwner, fixture.tenantID, fixture.currentOutboxID); err != nil {
		t.Fatalf("lease current Outbox: %v", err)
	}
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: ulid.Make().String(),
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeDeferred {
		t.Fatalf("Repair() = %s, error = %v, want DEFERRED", outcome, err)
	}
	state := loadFinalizationRepairOutboxState(t, fixture, fixture.jobVersion)
	if state.Status != "DELIVERING" || state.LeaseOwner == nil || *state.LeaseOwner != leaseOwner || state.LeaseExpiresAt == nil {
		t.Fatalf("active Outbox after defer = %+v", state)
	}
	taskState := loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusRepairing || taskState.LeaseOwner == nil || *taskState.LeaseOwner != finalizationRepairIntegrationOwner {
		t.Fatalf("repair task after defer = %+v, want lease retained for Retry", taskState)
	}
	if err := fixture.repository.Retry(context.Background(), finalizationrepair.RetryRequest{
		TaskID: fixture.task.ID, TenantID: fixture.tenantID, Owner: finalizationRepairIntegrationOwner,
		ErrorCode: "execute_outbox_active", ErrorMessage: "active scheduler lease", RetryAfter: time.Minute,
	}); err != nil {
		t.Fatalf("Retry() after defer error = %v", err)
	}
	taskState = loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusRetryWait || taskState.LeaseOwner != nil || taskState.LastErrorCode == nil || *taskState.LastErrorCode != "execute_outbox_active" {
		t.Fatalf("retry-wait task = %+v", taskState)
	}
}

func TestPostgresFinalizationRepairMarksJobVersionChangeForReview(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE jobs
		SET version = version + 1, updated_at = GREATEST(updated_at, clock_timestamp())
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID); err != nil {
		t.Fatalf("change Job version: %v", err)
	}
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: ulid.Make().String(),
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeReviewRequired {
		t.Fatalf("Repair() = %s, error = %v, want REVIEW_REQUIRED", outcome, err)
	}
	taskState := loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusReviewRequired || taskState.LastErrorCode == nil || *taskState.LastErrorCode != "job_version_changed" || taskState.LeaseOwner != nil {
		t.Fatalf("Job version review task = %+v", taskState)
	}
	if got := finalizationRepairIntegrationAttemptCount(t, fixture); got != 1 {
		t.Fatalf("Attempt count after Job version review = %d, want 1", got)
	}
}

func TestPostgresFinalizationRepairMarksAttemptVersionChangeForReview(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE attempts
		SET version = version + 1, updated_at = GREATEST(updated_at, clock_timestamp())
		WHERE tenant_id = $1 AND job_id = $2 AND id = $3`, fixture.tenantID, fixture.jobID, fixture.candidate.AttemptID); err != nil {
		t.Fatalf("change Attempt version: %v", err)
	}
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: ulid.Make().String(),
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeReviewRequired {
		t.Fatalf("Repair() = %s, error = %v, want REVIEW_REQUIRED", outcome, err)
	}
	taskState := loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusReviewRequired || taskState.LastErrorCode == nil || *taskState.LastErrorCode != "attempt_version_changed" || taskState.LeaseOwner != nil {
		t.Fatalf("Attempt version review task = %+v", taskState)
	}
	if got := finalizationRepairIntegrationAttemptCount(t, fixture); got != 1 {
		t.Fatalf("Attempt count after Attempt version review = %d, want 1", got)
	}
}

func TestPostgresFinalizationRepairCompletesTerminalJobWithoutRebuildingOutbox(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	if _, err := fixture.pool.Exec(context.Background(), `
		DELETE FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		fixture.tenantID, fixture.jobID, fixture.jobVersion); err != nil {
		t.Fatalf("delete current execution Outbox: %v", err)
	}
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE jobs
		SET status = 'FAILED', terminal_at = clock_timestamp(), next_action_at = NULL,
		    version = version + 1, updated_at = clock_timestamp()
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID); err != nil {
		t.Fatalf("terminalize Job: %v", err)
	}
	claimed := claimFinalizationRepairIntegrationTask(t, fixture.repository, fixture.task, finalizationRepairIntegrationOwner)
	outcome, err := fixture.repository.Repair(context.Background(), finalizationrepair.RepairRequest{
		Task: claimed, Owner: finalizationRepairIntegrationOwner, OutboxID: ulid.Make().String(),
		Now: finalizationRepairIntegrationDatabaseNow(t, fixture.pool),
	})
	if err != nil || outcome != finalizationrepair.RepairOutcomeCompleted {
		t.Fatalf("Repair() = %s, error = %v, want COMPLETED", outcome, err)
	}
	var outboxCount int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		fixture.tenantID, fixture.jobID, fixture.jobVersion).Scan(&outboxCount); err != nil {
		t.Fatalf("count terminal Job Outbox rows: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("terminal Job execution Outbox rows = %d, want 0", outboxCount)
	}
	taskState := loadFinalizationRepairTaskState(t, fixture, fixture.task.ID)
	if taskState.Status != finalizationrepair.TaskStatusCompleted {
		t.Fatalf("terminal Job repair task = %+v", taskState)
	}
}

func TestPostgresFinalizationRepairClaimsTaskExclusivelyAcrossReconcilers(t *testing.T) {
	fixture := newFinalizationRepairIntegrationFixture(t)
	secondRepository, err := NewFinalizationRepairRepository(fixture.pool, FinalizationRepairRepositoryConfig{
		LockTimeout: 5 * time.Second, StatementTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewFinalizationRepairRepository(second) error = %v", err)
	}
	type claimResult struct {
		tasks []finalizationrepair.Task
		err   error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		<-start
		tasks, claimErr := fixture.repository.Claim(context.Background(), finalizationrepair.ClaimRequest{
			Owner: finalizationRepairIntegrationOwner, BatchSize: 1, Lease: time.Minute,
		})
		results <- claimResult{tasks: tasks, err: claimErr}
	}()
	go func() {
		defer wait.Done()
		<-start
		tasks, claimErr := secondRepository.Claim(context.Background(), finalizationrepair.ClaimRequest{
			Owner: "finalization-repair-second", BatchSize: 1, Lease: time.Minute,
		})
		results <- claimResult{tasks: tasks, err: claimErr}
	}()
	close(start)
	wait.Wait()
	close(results)

	claimed := 0
	for result := range results {
		if result.err != nil {
			t.Errorf("concurrent Claim() error = %v", result.err)
			continue
		}
		if len(result.tasks) > 1 {
			t.Fatalf("concurrent Claim() returned %d tasks", len(result.tasks))
		}
		claimed += len(result.tasks)
	}
	if claimed != 1 {
		t.Fatalf("concurrent claims = %d, want exactly one", claimed)
	}
	var status string
	var attemptCount int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT status, attempt_count FROM finalization_repair_tasks WHERE tenant_id = $1 AND id = $2`,
		fixture.tenantID, fixture.task.ID).Scan(&status, &attemptCount); err != nil {
		t.Fatalf("read exclusively claimed task: %v", err)
	}
	if status != finalizationrepair.TaskStatusRepairing || attemptCount != 1 {
		t.Fatalf("exclusively claimed task = status:%s attempts:%d", status, attemptCount)
	}
}

func finalizationRepairIntegrationTask(candidate finalizationrepair.Candidate, now time.Time) finalizationrepair.Task {
	createdAt := now.Add(-time.Minute)
	return finalizationrepair.Task{
		ID:             ulid.Make().String(),
		TenantID:       candidate.TenantID,
		JobID:          candidate.JobID,
		AttemptID:      candidate.AttemptID,
		JobVersion:     candidate.JobVersion,
		AttemptVersion: candidate.AttemptVersion,
		Reason:         candidate.Reason,
		Status:         finalizationrepair.TaskStatusPending,
		NextAttemptAt:  createdAt,
		CreatedAt:      createdAt,
		UpdatedAt:      createdAt,
	}
}

func claimFinalizationRepairIntegrationTask(
	t *testing.T,
	repository *FinalizationRepairRepository,
	task finalizationrepair.Task,
	owner string,
) finalizationrepair.Task {
	t.Helper()
	claims, err := repository.Claim(context.Background(), finalizationrepair.ClaimRequest{
		Owner: owner, BatchSize: 1, Lease: time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if len(claims) != 1 || claims[0].ID != task.ID {
		t.Fatalf("Claim() = %+v, want task %s", claims, task.ID)
	}
	return claims[0]
}

func finalizationRepairIntegrationDatabaseNow(t *testing.T, pool *pgxpool.Pool) time.Time {
	t.Helper()
	var now time.Time
	if err := pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatalf("read Finalization Repair database clock: %v", err)
	}
	return now.UTC()
}

type finalizationRepairTaskState struct {
	Status           string
	AttemptCount     int
	LeaseOwner       *string
	LeaseExpiresAt   *time.Time
	LastErrorCode    *string
	LastErrorMessage *string
	CompletedAt      *time.Time
}

func loadFinalizationRepairTaskState(t *testing.T, fixture finalizationRepairIntegrationFixture, taskID string) finalizationRepairTaskState {
	t.Helper()
	var state finalizationRepairTaskState
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT status, attempt_count, lease_owner, lease_expires_at,
		       last_error_code, last_error_message, completed_at
		FROM finalization_repair_tasks
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, taskID).Scan(
		&state.Status, &state.AttemptCount, &state.LeaseOwner, &state.LeaseExpiresAt,
		&state.LastErrorCode, &state.LastErrorMessage, &state.CompletedAt,
	); err != nil {
		t.Fatalf("read Finalization Repair task: %v", err)
	}
	return state
}

type finalizationRepairOutboxState struct {
	ID                 string
	Status             string
	AggregateVersion   int64
	SchedulingDomainID string
	Action             string
	Payload            []byte
	AttemptCount       int
	LeaseOwner         *string
	LeaseExpiresAt     *time.Time
	LastError          *string
}

func loadFinalizationRepairOutboxState(t *testing.T, fixture finalizationRepairIntegrationFixture, version int64) finalizationRepairOutboxState {
	t.Helper()
	var state finalizationRepairOutboxState
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id, status, aggregate_version, scheduling_domain_id, action, payload,
		       attempt_count, lease_owner, lease_expires_at, last_error
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = $3 AND action = 'EXECUTE'`,
		fixture.tenantID, fixture.jobID, version).Scan(
		&state.ID, &state.Status, &state.AggregateVersion, &state.SchedulingDomainID, &state.Action,
		&state.Payload, &state.AttemptCount, &state.LeaseOwner, &state.LeaseExpiresAt, &state.LastError,
	); err != nil {
		t.Fatalf("read Finalization Repair Outbox: %v", err)
	}
	return state
}

func finalizationRepairIntegrationAttemptCount(t *testing.T, fixture finalizationRepairIntegrationFixture) int {
	t.Helper()
	var count int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM attempts WHERE tenant_id = $1 AND job_id = $2`, fixture.tenantID, fixture.jobID).Scan(&count); err != nil {
		t.Fatalf("count execution Attempts: %v", err)
	}
	return count
}
