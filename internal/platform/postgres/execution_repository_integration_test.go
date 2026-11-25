package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestPostgresConcurrentPrepareCreatesOneAttempt(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)

	const workers = 32
	type outcome struct {
		plan execution.Plan
		err  error
	}
	start := make(chan struct{})
	results := make(chan outcome, workers)
	var wait sync.WaitGroup
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			<-start
			plan, err := fixture.module.Prepare(context.Background(), fixture.work)
			results <- outcome{plan: plan, err: err}
		}()
	}
	close(start)
	wait.Wait()
	close(results)

	prepared := 0
	superseded := 0
	for result := range results {
		switch {
		case result.err == nil:
			prepared++
			if result.plan.Action != execution.PlanSubmit || result.plan.Attempt == nil {
				t.Errorf("prepared plan = %+v, want Submit with an Attempt", result.plan)
			}
		case errors.Is(result.err, execution.ErrWorkSuperseded):
			superseded++
		default:
			t.Errorf("Prepare() error = %v", result.err)
		}
	}
	if prepared != 1 || superseded != workers-1 {
		t.Fatalf("Prepare outcomes = prepared:%d superseded:%d, want 1 and %d", prepared, superseded, workers-1)
	}

	var attempts, attemptEvents, executionOutbox int
	var status string
	var version int64
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM attempts WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM attempt_events WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 2),
			status,
			version
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&attempts, &attemptEvents, &executionOutbox, &status, &version); err != nil {
		t.Fatalf("read concurrent Prepare state: %v", err)
	}
	if attempts != 1 || attemptEvents != 1 || executionOutbox != 1 || status != string(job.StatusRunning) || version != 2 {
		t.Fatalf("prepared database state = attempts:%d events:%d outbox:%d job:%s/v%d", attempts, attemptEvents, executionOutbox, status, version)
	}
}

func TestPostgresConcurrentSubmitCallsProviderOnceAndPersistsRemoteOperation(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote: &provider.RemoteOperation{
			ID:                "fake-remote-operation-1",
			ProviderRequestID: "fake-provider-request-1",
		},
	}}
	permits := newIntegrationPermitStore()

	const workers = 2
	type outcome struct {
		result execution.SubmitResult
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, workers)
	var wait sync.WaitGroup
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			<-start
			result, submitErr := fixture.module.Submit(context.Background(), plan, executor, permits)
			results <- outcome{result: result, err: submitErr}
		}()
	}
	close(start)
	wait.Wait()
	close(results)

	committed := 0
	conflicted := 0
	for result := range results {
		switch {
		case result.err == nil:
			committed++
			if result.result.Persistent.Plan.Action != execution.PlanPoll {
				t.Errorf("committed next action = %s, want Poll", result.result.Persistent.Plan.Action)
			}
		case errors.Is(result.err, execution.ErrStateConflict):
			conflicted++
		default:
			t.Errorf("Submit() error = %v", result.err)
		}
	}
	if committed != 1 || conflicted != 1 || executor.SubmissionCount() != 1 {
		t.Fatalf("Submit outcomes = committed:%d conflicted:%d provider calls:%d", committed, conflicted, executor.SubmissionCount())
	}
	acquires, newlyAdded, releases, held := permits.snapshot(plan.Attempt.ID)
	if acquires != workers+1 || newlyAdded != 1 || releases != 0 || !held {
		t.Fatalf("permit state = acquires:%d new:%d releases:%d held:%t", acquires, newlyAdded, releases, held)
	}

	var attemptStatus, remoteOperationID, providerRequestID, jobStatus string
	var attemptVersion, jobVersion int64
	var attemptAcceptedEvents, jobPendingEvents, pendingOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			a.version,
			a.remote_operation_id,
			a.provider_request_id,
			j.status,
			j.version,
			(SELECT count(*) FROM attempt_events WHERE tenant_id = a.tenant_id AND attempt_id = a.id AND type = 'ATTEMPT_ACCEPTED'),
			(SELECT count(*) FROM job_events WHERE tenant_id = j.tenant_id AND job_id = j.id AND type = 'JOB_PROVIDER_PENDING'),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id AND aggregate_version = j.version AND action = 'EXECUTE')
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2`, fixture.tenantID, fixture.jobID).
		Scan(
			&attemptStatus, &attemptVersion, &remoteOperationID, &providerRequestID,
			&jobStatus, &jobVersion, &attemptAcceptedEvents, &jobPendingEvents, &pendingOutbox,
		); err != nil {
		t.Fatalf("read accepted Submit state: %v", err)
	}
	if attemptStatus != string(attempt.StatusAccepted) || attemptVersion != 3 ||
		remoteOperationID != "fake-remote-operation-1" || providerRequestID != "fake-provider-request-1" ||
		jobStatus != string(job.StatusProviderPending) || jobVersion != 3 ||
		attemptAcceptedEvents != 1 || jobPendingEvents != 1 || pendingOutbox != 1 {
		t.Fatalf("accepted database state = attempt:%s/v%d remote:%q request:%q job:%s/v%d events:%d/%d outbox:%d",
			attemptStatus, attemptVersion, remoteOperationID, providerRequestID, jobStatus, jobVersion,
			attemptAcceptedEvents, jobPendingEvents, pendingOutbox)
	}
	var healthCount int
	var healthScope, healthSignal, healthStatus string
	var healthRetryAfter int64
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*),
		       COALESCE(max(scope), ''),
		       COALESCE(max(signal), ''),
		       COALESCE(max(status), ''),
		       COALESCE(max(retry_after_milliseconds), 0)
		FROM provider_health_observations
		WHERE tenant_id = $1 AND job_id = $2 AND attempt_id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).
		Scan(&healthCount, &healthScope, &healthSignal, &healthStatus, &healthRetryAfter); err != nil {
		t.Fatalf("read accepted Provider Health Observation: %v", err)
	}
	if healthCount != 1 || healthScope != string(providerhealth.ScopeRoute) ||
		healthSignal != string(providerhealth.SignalRecovered) || healthStatus != "PENDING" || healthRetryAfter != 0 {
		t.Fatalf("accepted Provider Health Observation = count:%d scope:%s signal:%s status:%s retry:%d",
			healthCount, healthScope, healthSignal, healthStatus, healthRetryAfter)
	}
}

// A Worker can disappear after CommitSubmission has durably recorded provider
// acceptance but before it acknowledges the Redis reservation. Recovery must
// resume from the durable accepted Attempt and must never submit the same
// provider operation a second time.
func TestPostgresProviderAcceptanceCommitSurvivesWorkerRestart(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}

	clock := testkit.NewManualClock(fixture.now)
	providerExecutor := &providerfake.Executor{
		Submission: provider.Submission{
			Disposition: provider.SubmissionAccepted,
			Remote: &provider.RemoteOperation{
				ID:                "restart-remote-operation",
				ProviderRequestID: "restart-provider-request",
			},
		},
		PollResult: provider.PollResult{
			Disposition: provider.PollFailed,
			Failure: &provider.Failure{
				Class:     provider.FailureProvider,
				Code:      "upstream_failed_after_acceptance",
				Retry:     provider.RetryNone,
				Liability: provider.LiabilityConfirmed,
				Stage:     provider.ExchangeResponseCompleted,
			},
		},
	}
	permits := newIntegrationPermitStore()
	crashErr := errors.New("simulated Worker crash after submission commit")
	crashingRepository := &crashAfterCommitExecutionRepository{
		ExecutionRepository: fixture.repository,
		Err:                 crashErr,
	}
	crashedModule, err := execution.NewModule(
		crashingRepository,
		idgen.NewULIDGenerator(clock),
		clock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("New crashed Execution Module error = %v", err)
	}

	if _, err := crashedModule.Submit(context.Background(), plan, providerExecutor, permits); !errors.Is(err, crashErr) {
		t.Fatalf("crashed Submit() error = %v, want injected crash", err)
	}
	if providerExecutor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions before restart = %d, want 1", providerExecutor.SubmissionCount())
	}
	acquires, newlyAdded, releases, held := permits.snapshot(plan.Attempt.ID)
	if acquires != 2 || newlyAdded != 1 || releases != 0 || !held {
		t.Fatalf("permit state after simulated crash = acquires:%d new:%d releases:%d held:%t", acquires, newlyAdded, releases, held)
	}

	var attemptStatus, jobStatus string
	var remoteOperationID, providerRequestID *string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT a.status, a.remote_operation_id, a.provider_request_id, j.status
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).
		Scan(&attemptStatus, &remoteOperationID, &providerRequestID, &jobStatus); err != nil {
		t.Fatalf("read committed acceptance after simulated crash: %v", err)
	}
	if attemptStatus != string(attempt.StatusAccepted) || jobStatus != string(job.StatusProviderPending) ||
		remoteOperationID == nil || *remoteOperationID != "restart-remote-operation" ||
		providerRequestID == nil || *providerRequestID != "restart-provider-request" {
		t.Fatalf("durable acceptance = attempt:%s remote:%v request:%v job:%s", attemptStatus, remoteOperationID, providerRequestID, jobStatus)
	}

	// The accepted Submit schedules Poll after the module interval. Advancing a
	// fresh clock models the restarted process reaching that durable deadline.
	clock.Advance(3 * time.Second)
	restartedRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("New restarted ExecutionRepository error = %v", err)
	}
	restartedModule, err := execution.NewModule(
		restartedRepository,
		idgen.NewULIDGenerator(clock),
		clock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("New restarted Execution Module error = %v", err)
	}
	recoveryWork := latestExecutionWork(t, fixture)
	recoveryPlan, err := restartedModule.Prepare(context.Background(), recoveryWork)
	if err != nil {
		t.Fatalf("Prepare() after restart error = %v", err)
	}
	if recoveryPlan.Action != execution.PlanPoll || recoveryPlan.Attempt == nil ||
		recoveryPlan.Attempt.RemoteOperationID != "restart-remote-operation" {
		t.Fatalf("recovery plan = %+v, want Poll for the committed remote operation", recoveryPlan)
	}
	if providerExecutor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions during recovery Prepare = %d, want 1", providerExecutor.SubmissionCount())
	}
	if _, _, releases, held = permits.snapshot(plan.Attempt.ID); releases != 0 || !held {
		t.Fatalf("permit state before recovery Poll = releases:%d held:%t", releases, held)
	}

	pollResult, err := restartedModule.Poll(context.Background(), recoveryPlan, providerExecutor, permits)
	if err != nil {
		t.Fatalf("Poll() after restart error = %v", err)
	}
	if pollResult.Persistent.Plan.Action != execution.PlanFinalize || !pollResult.Persistent.ReleasePermits {
		t.Fatalf("recovery Poll result = %+v, want terminal Finalize and permit release", pollResult.Persistent)
	}
	if providerExecutor.SubmissionCount() != 1 || providerExecutor.PollCount() != 1 {
		t.Fatalf("provider calls after recovery = submit:%d poll:%d, want 1/1", providerExecutor.SubmissionCount(), providerExecutor.PollCount())
	}
	if _, _, releases, held = permits.snapshot(plan.Attempt.ID); releases != 1 || held {
		t.Fatalf("permit state after recovery Poll = releases:%d held:%t, want one release", releases, held)
	}
}

func TestPostgresSubmissionCommitRollsBackEveryWriteWhenOutboxInsertFails(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	authorizedAt := fixture.now.Add(time.Second)
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            authorizedAt,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	var existingOutboxID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 2`, fixture.tenantID, fixture.jobID).
		Scan(&existingOutboxID); err != nil {
		t.Fatalf("load existing execution Outbox ID: %v", err)
	}

	commit := execution.SubmissionCommit{
		Plan: authorized,
		Submission: provider.Submission{
			Disposition: provider.SubmissionAccepted,
			Remote: &provider.RemoteOperation{
				ID:                "fake-rollback-operation",
				ProviderRequestID: "fake-rollback-request",
			},
		},
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       existingOutboxID,
		Now:            authorizedAt.Add(time.Second),
		NextActionAt:   authorizedAt.Add(3 * time.Second),
	}
	if _, err := fixture.repository.CommitSubmission(context.Background(), commit); err == nil {
		t.Fatal("CommitSubmission() unexpectedly succeeded with a duplicate Outbox ID")
	}

	assertSubmittingState(t, fixture, authorized.Attempt.ID, 2, 2, 2)

	commit.JobEventID = ulid.Make().String()
	commit.AttemptEventID = ulid.Make().String()
	commit.OutboxID = ulid.Make().String()
	result, err := fixture.repository.CommitSubmission(context.Background(), commit)
	if err != nil {
		t.Fatalf("CommitSubmission(retry) error = %v", err)
	}
	if result.Plan.Action != execution.PlanPoll || result.Plan.Attempt.RemoteOperationID != "fake-rollback-operation" {
		t.Fatalf("CommitSubmission(retry) result = %+v", result)
	}

	stale := commit
	stale.JobEventID = ulid.Make().String()
	stale.AttemptEventID = ulid.Make().String()
	stale.OutboxID = ulid.Make().String()
	if _, err := fixture.repository.CommitSubmission(context.Background(), stale); !errors.Is(err, execution.ErrStateConflict) {
		t.Fatalf("CommitSubmission(stale) error = %v, want state conflict", err)
	}
	var attemptEvents, jobEvents, outbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM attempt_events WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM job_events WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $2)`, fixture.tenantID, fixture.jobID).
		Scan(&attemptEvents, &jobEvents, &outbox); err != nil {
		t.Fatalf("read post-CAS state: %v", err)
	}
	if attemptEvents != 3 || jobEvents != 3 || outbox != 3 {
		t.Fatalf("post-CAS row counts = attempt events:%d job events:%d outbox:%d, want 3 each", attemptEvents, jobEvents, outbox)
	}
}

func TestPostgresReconciliationCommitIsAtomicAndRejectsStalePlan(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	authorizedAt := fixture.now.Add(time.Second)
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            authorizedAt,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	reconcilePlan := copyExecutionPlanForAssertion(authorized)
	reconcilePlan.Action = execution.PlanReconcile
	reconcileInput := copyExecutionPlanForAssertion(reconcilePlan)

	var existingOutboxID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 2`, fixture.tenantID, fixture.jobID).
		Scan(&existingOutboxID); err != nil {
		t.Fatalf("load existing execution Outbox ID: %v", err)
	}
	notAccepted := provider.Reconciliation{
		Disposition: provider.ReconciliationNotAccepted,
		Failure: &provider.Failure{
			Class:          provider.FailureProvider,
			Code:           "submission_not_found",
			Message:        "provider returned an authoritative not-found response",
			UpstreamStatus: 404,
			Retry:          provider.RetrySameAttempt,
			Liability:      provider.LiabilityNone,
			Stage:          provider.ExchangeResponseCompleted,
		},
	}
	commit := execution.ReconciliationCommit{
		Plan:           reconcilePlan,
		Reconciliation: notAccepted,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       existingOutboxID,
		Now:            authorizedAt.Add(time.Second),
		NextActionAt:   authorizedAt.Add(3 * time.Second),
	}
	if _, err := fixture.repository.CommitReconciliation(context.Background(), commit); err == nil {
		t.Fatal("CommitReconciliation() unexpectedly succeeded with a duplicate Outbox ID")
	}
	assertExecutionPlanUnchanged(t, reconcilePlan, reconcileInput, "CommitReconciliation rollback")
	assertSubmittingState(t, fixture, authorized.Attempt.ID, 2, 2, 2)

	commit.JobEventID = ulid.Make().String()
	commit.AttemptEventID = ulid.Make().String()
	commit.OutboxID = ulid.Make().String()
	result, err := fixture.repository.CommitReconciliation(context.Background(), commit)
	if err != nil {
		t.Fatalf("CommitReconciliation(retry) error = %v", err)
	}
	assertExecutionPlanUnchanged(t, reconcilePlan, reconcileInput, "CommitReconciliation")
	if result.Plan.Action != execution.PlanSubmit ||
		result.Plan.Attempt.Status != attempt.StatusSubmitRetryWait ||
		result.Plan.Job.Status != job.StatusRetryWait || !result.ReleasePermits {
		t.Fatalf("CommitReconciliation(retry) result = %+v", result)
	}

	stale := commit
	stale.JobEventID = ulid.Make().String()
	stale.AttemptEventID = ulid.Make().String()
	stale.OutboxID = ulid.Make().String()
	if _, err := fixture.repository.CommitReconciliation(context.Background(), stale); !errors.Is(err, execution.ErrStateConflict) {
		t.Fatalf("CommitReconciliation(stale) error = %v, want state conflict", err)
	}

	var attemptStatus, jobStatus string
	var attemptVersion, jobVersion int64
	var reconciliationEvents, retryEvents, outbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			a.version,
			j.status,
			j.version,
			(SELECT count(*) FROM attempt_events WHERE tenant_id = a.tenant_id AND attempt_id = a.id AND type = 'ATTEMPT_RECONCILIATION_NOT_ACCEPTED'),
			(SELECT count(*) FROM job_events WHERE tenant_id = j.tenant_id AND job_id = j.id AND type = 'JOB_RETRY_WAIT'),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id AND aggregate_version = j.version)
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`, fixture.tenantID, fixture.jobID, authorized.Attempt.ID).
		Scan(&attemptStatus, &attemptVersion, &jobStatus, &jobVersion, &reconciliationEvents, &retryEvents, &outbox); err != nil {
		t.Fatalf("read reconciled execution state: %v", err)
	}
	if attemptStatus != string(attempt.StatusSubmitRetryWait) || attemptVersion != 3 ||
		jobStatus != string(job.StatusRetryWait) || jobVersion != 3 ||
		reconciliationEvents != 1 || retryEvents != 1 || outbox != 1 {
		t.Fatalf("reconciled database state = attempt:%s/v%d job:%s/v%d events:%d/%d outbox:%d",
			attemptStatus, attemptVersion, jobStatus, jobVersion, reconciliationEvents, retryEvents, outbox)
	}
}

func TestPostgresProviderReviewParksAndResumesAtomically(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)

	parked := parkExecutionForProviderReview(t, fixture)
	if parked.Plan.Action != execution.PlanWait ||
		parked.Plan.Job.Status != job.StatusReviewRequired ||
		parked.Plan.Attempt.Status != attempt.StatusReviewRequired ||
		parked.ReleasePermits || !parked.NextActionAt.IsZero() {
		t.Fatalf("parked reconciliation result = %+v", parked)
	}

	var attemptStatus, jobStatus string
	var attemptVersion, jobVersion, reconciliationAttempts int64
	var attemptNextAction, jobNextAction *time.Time

	var currentVersionOutbox, totalOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT a.status,
    a.version,
    a.reconciliation_attempt_count,
    a.next_action_at,
    j.status,
    j.version,
    j.next_action_at,
    (SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id AND aggregate_version = j.version),
    (SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id)
FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		JOIN client_keys AS client
		  ON client.tenant_id = j.tenant_id AND client.id = j.client_key_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, parked.Plan.Attempt.ID).
		Scan(&attemptStatus, &attemptVersion, &reconciliationAttempts, &attemptNextAction, &jobStatus, &jobVersion, &jobNextAction, &currentVersionOutbox, &totalOutbox); err != nil {
		t.Fatalf("read parked Provider Review state: %v", err)
	}
	if attemptStatus != string(attempt.StatusReviewRequired) || attemptVersion != 3 || reconciliationAttempts != 1 ||
		attemptNextAction != nil || jobStatus != string(job.StatusReviewRequired) || jobVersion != 3 || jobNextAction != nil ||
		currentVersionOutbox != 0 || totalOutbox != 2 {
		t.Fatalf("unexpected task state: %v %v %v %v %v %v %v %v %v ", attemptStatus, attemptVersion, reconciliationAttempts, attemptNextAction,
			jobStatus, jobVersion, jobNextAction,
			currentVersionOutbox, totalOutbox,
		)
	}

	var existingOutboxID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2
		ORDER BY aggregate_version
		LIMIT 1`, fixture.tenantID, fixture.jobID).Scan(&existingOutboxID); err != nil {
		t.Fatalf("load existing Outbox ID: %v", err)
	}
	resumedAt := parked.Plan.Job.UpdatedAt.Add(time.Second)
	resume := execution.ProviderReviewResume{
		TenantID:       fixture.tenantID,
		JobID:          fixture.jobID,
		Actor:          "operator-1",
		Reason:         "adapter lookup repaired",
		Priority:       scheduling.MinimumPriority,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       existingOutboxID,
		Now:            resumedAt,
	}
	if _, err := fixture.repository.ResumeProviderReview(context.Background(), resume); err == nil {
		t.Fatal("ResumeProviderReview() unexpectedly committed with a duplicate Outbox ID")
	}
	assertParkedProviderReview(t, fixture, parked.Plan.Attempt.ID, 3, 3, 2)

	resume.OutboxID = ulid.Make().String()
	resumed, err := fixture.repository.ResumeProviderReview(context.Background(), resume)
	if err != nil {
		t.Fatalf("ResumeProviderReview() error = %v", err)
	}
	if resumed.JobID != fixture.jobID || resumed.AttemptID != parked.Plan.Attempt.ID ||
		resumed.JobStatus != job.StatusReconciling || resumed.AttemptStatus != attempt.StatusAmbiguous ||
		resumed.JobVersion != 4 || resumed.AttemptVersion != 4 || resumed.CancelRequested ||
		!resumed.ResumedAt.Equal(resumedAt) {
		t.Fatalf("ResumeProviderReview() result = %+v", resumed)
	}

	var attemptActor, attemptReason, jobActor, jobReason string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			ae.payload ->> 'actor',
			ae.payload ->> 'reason',
			je.payload ->> 'actor',
			je.payload ->> 'reason'
		FROM attempt_events AS ae
		JOIN job_events AS je
		  ON je.tenant_id = ae.tenant_id AND je.job_id = ae.job_id
		WHERE ae.tenant_id = $1 AND ae.job_id = $2 AND ae.attempt_id = $3
		  AND ae.type = 'ATTEMPT_PROVIDER_REVIEW_RESUMED'
		  AND je.type = 'JOB_PROVIDER_REVIEW_RESUMED'`, fixture.tenantID, fixture.jobID, parked.Plan.Attempt.ID).
		Scan(&attemptActor, &attemptReason, &jobActor, &jobReason); err != nil {
		t.Fatalf("read Provider Review audit evidence: %v", err)
	}
	if attemptActor != resume.Actor || attemptReason != resume.Reason ||
		jobActor != resume.Actor || jobReason != resume.Reason {
		t.Fatalf("Provider Review audit = attempt:%q/%q job:%q/%q", attemptActor, attemptReason, jobActor, jobReason)
	}

	var resumedAttemptStatus, resumedJobStatus string
	var resumedAttemptVersion, resumedJobVersion, resumedReconciliations int64
	var resumedAttemptNextAction, resumedJobNextAction time.Time
	var resumedOutbox, resumedTotalOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			a.version,
			a.reconciliation_attempt_count,
			a.next_action_at,
			j.status,
			j.version,
			j.next_action_at,
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id AND aggregate_version = j.version),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id)
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, parked.Plan.Attempt.ID).
		Scan(
			&resumedAttemptStatus,
			&resumedAttemptVersion,
			&resumedReconciliations,
			&resumedAttemptNextAction,
			&resumedJobStatus,
			&resumedJobVersion,
			&resumedJobNextAction,
			&resumedOutbox,
			&resumedTotalOutbox,
		); err != nil {
		t.Fatalf("read resumed Provider Review state: %v", err)
	}
	if resumedAttemptStatus != string(attempt.StatusAmbiguous) || resumedAttemptVersion != 4 || resumedReconciliations != 1 ||
		!resumedAttemptNextAction.Equal(resumedAt) || resumedJobStatus != string(job.StatusReconciling) || resumedJobVersion != 4 ||
		!resumedJobNextAction.Equal(resumedAt) || resumedOutbox != 1 || resumedTotalOutbox != 3 {
		t.Fatalf(
			"resumed database state = attempt:%s/v%d reconciliations:%d next:%s job:%s/v%d next:%s outbox:%d/%d",
			resumedAttemptStatus, resumedAttemptVersion, resumedReconciliations, resumedAttemptNextAction,
			resumedJobStatus, resumedJobVersion, resumedJobNextAction, resumedOutbox, resumedTotalOutbox,
		)
	}
	if _, err := fixture.repository.ResumeProviderReview(context.Background(), resume); !errors.Is(err, execution.ErrProviderReviewNotRequired) {
		t.Fatalf("second ResumeProviderReview() error = %v, want Provider Review not required", err)
	}
}

func TestPostgresProviderReviewAcceptsClientCancellationWithoutReleasingSpend(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	parked := parkExecutionForProviderReview(t, fixture)

	control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	request := newIntegrationCancelRequest(
		t,
		fixture.client,
		mustPublicID(t, fixture.jobID, idPrefixJob),
		parked.Plan.Job.UpdatedAt.Add(time.Second),
	)
	if err := control.Cancel(context.Background(), request); err != nil {
		t.Fatalf("Cancel() parked Provider Review error = %v", err)
	}

	var attemptStatus, jobStatus string
	var cancelRequested bool
	var attemptNextAction, jobNextAction time.Time

	var currentVersionOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT a.status,
    a.next_action_at,
    j.status,
    j.cancel_requested,
    j.next_action_at,
    (SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id AND aggregate_version = j.version)
FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		JOIN client_keys AS client
		  ON client.tenant_id = j.tenant_id AND client.id = j.client_key_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, parked.Plan.Attempt.ID).
		Scan(&attemptStatus, &attemptNextAction, &jobStatus, &cancelRequested, &jobNextAction, &currentVersionOutbox); err != nil {
		t.Fatalf("read canceled Provider Review state: %v", err)
	}
	if attemptStatus != string(attempt.StatusCancelRequested) || !attemptNextAction.Equal(request.Now) ||
		jobStatus != string(job.StatusCancelRequested) || !cancelRequested || !jobNextAction.Equal(request.Now) ||
		currentVersionOutbox != 1 {
		t.Fatalf("unexpected task state: %v %v %v %v %v %v ", attemptStatus, attemptNextAction, jobStatus, cancelRequested, jobNextAction,
			currentVersionOutbox,
		)
	}

	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT payload
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 4`, fixture.tenantID, fixture.jobID).
		Scan(&payload); err != nil {
		t.Fatalf("load cancellation Work Item: %v", err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("decode cancellation Work Item: %v", err)
	}
	dueClock := testkit.NewManualClock(request.Now)
	dueModule, err := execution.NewModule(
		fixture.repository,
		idgen.NewULIDGenerator(dueClock),
		dueClock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("build due execution Module: %v", err)
	}
	plan, err := dueModule.Prepare(context.Background(), work)
	if err != nil {
		t.Fatalf("Prepare(canceled Provider Review) error = %v", err)
	}
	if plan.Action != execution.PlanReconcile || plan.Job.Status != job.StatusCancelRequested ||
		plan.Attempt.Status != attempt.StatusCancelRequested || !plan.Job.CancelRequested ||
		plan.Attempt.RemoteOperationID != "" {
		t.Fatalf("canceled Provider Review plan = %+v", plan)
	}
}

func parkExecutionForProviderReview(t *testing.T, fixture executionIntegrationFixture) execution.ReconciliationResult {
	t.Helper()
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	authorizedAt := fixture.now.Add(time.Second)
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            authorizedAt,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	reconcilePlan := authorized
	reconcilePlan.Action = execution.PlanReconcile
	result, err := fixture.repository.CommitReconciliation(context.Background(), execution.ReconciliationCommit{
		Plan: reconcilePlan,
		Reconciliation: provider.NewReviewRequired(
			"provider_reconciliation_lookup_unavailable",
			"provider Adapter cannot establish submission state without a Remote Operation ID",
		),
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		Now:            authorizedAt.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("CommitReconciliation(review) error = %v", err)
	}
	return result
}

func assertParkedProviderReview(
	t *testing.T,
	fixture executionIntegrationFixture,
	attemptID string,
	wantAttemptVersion int64,
	wantJobVersion int64,
	wantOutbox int,
) {
	t.Helper()
	var attemptStatus, jobStatus string
	var attemptVersion, jobVersion int64
	var attemptNextAction, jobNextAction *time.Time
	var resumedAttemptEvents, resumedJobEvents, outbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			a.version,
			a.next_action_at,
			j.status,
			j.version,
			j.next_action_at,
			(SELECT count(*) FROM attempt_events WHERE tenant_id = a.tenant_id AND attempt_id = a.id AND type = 'ATTEMPT_PROVIDER_REVIEW_RESUMED'),
			(SELECT count(*) FROM job_events WHERE tenant_id = j.tenant_id AND job_id = j.id AND type = 'JOB_PROVIDER_REVIEW_RESUMED'),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id)
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`, fixture.tenantID, fixture.jobID, attemptID).
		Scan(
			&attemptStatus,
			&attemptVersion,
			&attemptNextAction,
			&jobStatus,
			&jobVersion,
			&jobNextAction,
			&resumedAttemptEvents,
			&resumedJobEvents,
			&outbox,
		); err != nil {
		t.Fatalf("read rolled-back Provider Review state: %v", err)
	}
	if attemptStatus != string(attempt.StatusReviewRequired) || attemptVersion != wantAttemptVersion || attemptNextAction != nil ||
		jobStatus != string(job.StatusReviewRequired) || jobVersion != wantJobVersion || jobNextAction != nil ||
		resumedAttemptEvents != 0 || resumedJobEvents != 0 || outbox != wantOutbox {
		t.Fatalf(
			"rolled-back Provider Review = attempt:%s/v%d/%v job:%s/v%d/%v events:%d/%d outbox:%d",
			attemptStatus, attemptVersion, attemptNextAction, jobStatus, jobVersion, jobNextAction,
			resumedAttemptEvents, resumedJobEvents, outbox,
		)
	}
}

func TestPostgresExecutionRepositoryDoesNotMutateInputPlans(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}

	authorizationInput := copyExecutionPlanForAssertion(plan)
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            fixture.now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	assertExecutionPlanUnchanged(t, plan, authorizationInput, "AuthorizeSubmit")

	submissionInput := copyExecutionPlanForAssertion(authorized)
	submitted, err := fixture.repository.CommitSubmission(context.Background(), execution.SubmissionCommit{
		Plan: authorized,
		Submission: provider.Submission{
			Disposition: provider.SubmissionAccepted,
			Remote: &provider.RemoteOperation{
				ID:                "immutable-plan-operation",
				ProviderRequestID: "immutable-plan-request",
			},
		},
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            fixture.now.Add(2 * time.Second),
		NextActionAt:   fixture.now.Add(3 * time.Second),
	})
	if err != nil {
		t.Fatalf("CommitSubmission() error = %v", err)
	}
	assertExecutionPlanUnchanged(t, authorized, submissionInput, "CommitSubmission")

	pollInput := copyExecutionPlanForAssertion(submitted.Plan)
	if _, err := fixture.repository.CommitPoll(context.Background(), execution.PollCommit{
		Plan: submitted.Plan,
		Poll: provider.PollResult{
			Disposition: provider.PollPending,
		},
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            fixture.now.Add(4 * time.Second),
		NextActionAt:   fixture.now.Add(5 * time.Second),
	}); err != nil {
		t.Fatalf("CommitPoll() error = %v", err)
	}
	assertExecutionPlanUnchanged(t, submitted.Plan, pollInput, "CommitPoll")
}

func TestPostgresFinalizeReleasesRejectedAttemptIdempotently(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	rejectedAt := fixture.now.Add(time.Second)
	identities := func() (string, string, string) {
		return ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	}
	jobEvent, attemptEvent, outbox := identities()
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     jobEvent,
		AttemptEventID: attemptEvent,
		OutboxID:       outbox,
		Now:            rejectedAt,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	jobEvent, attemptEvent, outbox = identities()
	submissionResult, err := fixture.repository.CommitSubmission(context.Background(), execution.SubmissionCommit{
		Plan: authorized,
		Submission: provider.Submission{
			Disposition: provider.SubmissionRejected,
			Failure: &provider.Failure{
				Class:     provider.FailureRateLimited,
				Code:      "rate_limited",
				Retry:     provider.RetryNone,
				Liability: provider.LiabilityNone,
				Stage:     provider.ExchangeResponseCompleted,
			},
		},
		JobEventID:     jobEvent,
		AttemptEventID: attemptEvent,
		OutboxID:       outbox,
		Now:            rejectedAt.Add(time.Second),
		NextActionAt:   rejectedAt.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("CommitSubmission() error = %v", err)
	}
	finalizePlan := submissionResult.Plan
	if finalizePlan.Action != execution.PlanFinalize {
		t.Fatalf("finalize plan action = %s, want FINALIZE", finalizePlan.Action)
	}

	const calls = 8
	results := make(chan execution.FinalizeResult, calls)
	errorsChannel := make(chan error, calls)
	var wait sync.WaitGroup
	wait.Add(calls)
	for range calls {
		go func() {
			defer wait.Done()
			result, finalizeErr := fixture.module.Finalize(context.Background(), finalizePlan)
			if finalizeErr != nil {
				errorsChannel <- finalizeErr
				return
			}
			results <- result
		}()
	}
	wait.Wait()
	close(results)
	close(errorsChannel)
	for finalizeErr := range errorsChannel {
		t.Fatalf("Finalize() error = %v", finalizeErr)
	}
	for result := range results {
		if result.JobStatus != job.StatusFailed {
			t.Fatalf("Finalize() result = %+v", result)
		}
	}

}

func TestPostgresExternalFinalizeReleasesProviderSpendWhenCostIsNone(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionRejected,
		Failure: &provider.Failure{
			Class:     provider.FailureRateLimited,
			Code:      "rate_limited",
			Retry:     provider.RetryNone,
			Liability: provider.LiabilityNone,
			Stage:     provider.ExchangeResponseCompleted,
		},
	}}
	submitted, err := fixture.module.Submit(context.Background(), plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if submitted.Persistent.Plan.Action != execution.PlanFinalize {
		t.Fatalf("rejected next action = %s, want FINALIZE", submitted.Persistent.Plan.Action)
	}
	var healthCount int
	var healthScope, healthSignal, healthStatus string
	var healthRetryAfter int64
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*),
		       COALESCE(max(scope), ''),
		       COALESCE(max(signal), ''),
		       COALESCE(max(status), ''),
		       COALESCE(max(retry_after_milliseconds), 0)
		FROM provider_health_observations
		WHERE tenant_id = $1 AND job_id = $2 AND attempt_id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).
		Scan(&healthCount, &healthScope, &healthSignal, &healthStatus, &healthRetryAfter); err != nil {
		t.Fatalf("read rate-limited Provider Health Observation: %v", err)
	}
	if healthCount != 1 || healthScope != string(providerhealth.ScopeCredential) ||
		healthSignal != string(providerhealth.SignalRateLimited) || healthStatus != "PENDING" || healthRetryAfter != 0 {
		t.Fatalf("rate-limited Provider Health Observation = count:%d scope:%s signal:%s status:%s retry:%d",
			healthCount, healthScope, healthSignal, healthStatus, healthRetryAfter)
	}
	result, err := fixture.module.Finalize(context.Background(), submitted.Persistent.Plan)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if result.JobStatus != job.StatusFailed {
		t.Fatalf("Finalize() result = %+v", result)
	}
	assertFinalizationFacts(
		t,
		fixture,
		job.StatusFailed,
	)
}

func TestPostgresCapabilityRejectionSkipsRemoteCapacityAndFinalizesExternalSpend(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Capability: provider.UnsupportedCapability(
		"output.width",
		"The selected Provider Route cannot preserve exact output dimensions",
	)}
	permits := &countingPermitStore{}
	submitted, err := fixture.module.Submit(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if submitted.Capability == nil || submitted.Capability.Param != "output.width" ||
		submitted.Persistent.Plan.Action != execution.PlanFinalize {
		t.Fatalf("capability result = %+v", submitted)
	}
	if executor.SubmissionCount() != 0 || permits.acquires != 0 || permits.releases != 0 {
		t.Fatalf("external calls = submissions:%d acquire:%d release:%d", executor.SubmissionCount(), permits.acquires, permits.releases)
	}

	var attemptStatus, jobStatus, failureCode, failureParam string
	var submittedAt *time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT a.status,
    a.submitted_at,
    a.failure->>'code',
    a.failure->>'param',
    j.status
FROM jobs AS j
JOIN attempts AS a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).Scan(&attemptStatus, &submittedAt, &failureCode, &failureParam, &jobStatus); err != nil {
		t.Fatalf("read capability rejection facts: %v", err)
	}
	if attemptStatus != string(attempt.StatusRejected) || submittedAt != nil ||
		failureCode != provider.UnsupportedProviderCapabilityCode || failureParam != "output.width" ||
		jobStatus != string(job.StatusFinalizing) {
		t.Fatalf("unexpected task state: %v %v %v %v %v ", attemptStatus, submittedAt, failureCode, failureParam, jobStatus)
	}

	result, err := fixture.module.Finalize(context.Background(), submitted.Persistent.Plan)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if result.JobStatus != job.StatusFailed {
		t.Fatalf("finalized capability rejection = %+v", result)
	}
	assertFinalizationFacts(
		t, fixture, job.StatusFailed,
	)
}

type countingPermitStore struct {
	acquires int
	releases int
}

func (store *countingPermitStore) AcquirePermits(context.Context, scheduling.PermitRequest) (scheduling.PermitAcquisition, error) {
	store.acquires++
	return scheduling.PermitAcquisition{Acquired: true, NewlyAdded: true}, nil
}

func (store *countingPermitStore) ReleasePermits(context.Context, scheduling.PermitRequest) error {
	store.releases++
	return nil
}

func assertExecutionPlanUnchanged(t *testing.T, actual, expected execution.Plan, operation string) {
	t.Helper()
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("%s mutated its input Plan\nactual:   %+v\nexpected: %+v", operation, actual, expected)
	}
}

func copyExecutionPlanForAssertion(source execution.Plan) execution.Plan {
	clone := source
	clone.Job.Request.Inputs = append([]media.ArtifactReference(nil), source.Job.Request.Inputs...)
	if source.Job.Request.Mask != nil {
		mask := *source.Job.Request.Mask
		clone.Job.Request.Mask = &mask
	}
	if source.Job.Request.ProviderOptions != nil {
		clone.Job.Request.ProviderOptions = make(map[string]json.RawMessage, len(source.Job.Request.ProviderOptions))
		for key, value := range source.Job.Request.ProviderOptions {
			clone.Job.Request.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	if source.Attempt != nil {
		attempt := *source.Attempt
		clone.Attempt = &attempt
	}
	return clone
}

type executionIntegrationFixture struct {
	integrationFixture
	repository *ExecutionRepository
	module     *execution.Module
	work       scheduling.WorkItem
	jobID      string
	now        time.Time
}

func newExecutionIntegrationFixture(t *testing.T) executionIntegrationFixture {
	t.Helper()
	return newExecutionIntegrationFixtureWithBase(t, newIntegrationFixture(t))
}

func newExecutionIntegrationFixtureWithBase(t *testing.T, base integrationFixture) executionIntegrationFixture {
	t.Helper()
	ctx := context.Background()
	created, err := base.module.CreateJob(ctx, base.client, integrationCommand("idem-execution-fixture-0001", "durable execution image"))
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID, err := databaseID(created.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode created Job ID: %v", err)
	}
	modelRevisionID, err := databaseID(created.Job.ModelRevisionID, idPrefixModelRevision)
	if err != nil {
		t.Fatalf("decode created Model Revision ID: %v", err)
	}
	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	statements := []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations)
			 VALUES ($1, $2, 'Fake Integration Channel', 'FAKE', 13)`,
			[]any{channelID, base.tenantID},
		},
		{
			`INSERT INTO provider_credentials (id, tenant_id, channel_id, name) VALUES ($1, $2, $3, 'Fake Integration Credential')`,
			[]any{credentialID, base.tenantID, channelID},
		},
		{
			`INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, 0, $3, 'fake-image-v1', 'fake/v1', '')`,
			[]any{base.tenantID, modelRevisionID, channelID},
		},
	}
	for _, statement := range statements {
		if _, err := base.pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed execution route: %v", err)
		}
	}
	var payload []byte
	if err := base.pool.QueryRow(ctx, `
		SELECT payload
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 1 AND action = 'EXECUTE'`, base.tenantID, jobID).
		Scan(&payload); err != nil {
		t.Fatalf("load initial execution Work Item: %v", err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("decode initial execution Work Item: %v", err)
	}
	repository, err := NewExecutionRepository(base.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewExecutionRepository() error = %v", err)
	}
	now := created.Job.UpdatedAt.Add(time.Minute).UTC()
	clock := testkit.NewManualClock(now)
	module, err := execution.NewModule(repository, idgen.NewULIDGenerator(clock), clock, execution.DefaultModuleConfig())
	if err != nil {
		t.Fatalf("New Execution Module error = %v", err)
	}
	return executionIntegrationFixture{
		integrationFixture: base,
		repository:         repository,
		module:             module,
		work:               work,
		jobID:              jobID,
		now:                now,
	}
}

func assertSubmittingState(t *testing.T, fixture executionIntegrationFixture, attemptID string, wantAttemptEvents, wantJobEvents, wantOutbox int) {
	t.Helper()
	var attemptStatus, jobStatus string
	var attemptVersion, jobVersion int64
	var remoteOperationID *string
	var attemptEvents, jobEvents, outbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			a.version,
			a.remote_operation_id,
			j.status,
			j.version,
			(SELECT count(*) FROM attempt_events WHERE tenant_id = a.tenant_id AND job_id = a.job_id),
			(SELECT count(*) FROM job_events WHERE tenant_id = j.tenant_id AND job_id = j.id),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id)
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`, fixture.tenantID, fixture.jobID, attemptID).
		Scan(&attemptStatus, &attemptVersion, &remoteOperationID, &jobStatus, &jobVersion, &attemptEvents, &jobEvents, &outbox); err != nil {
		t.Fatalf("read submitting transaction state: %v", err)
	}
	if attemptStatus != string(attempt.StatusSubmitting) || attemptVersion != 2 || remoteOperationID != nil ||
		jobStatus != string(job.StatusRunning) || jobVersion != 2 ||
		attemptEvents != wantAttemptEvents || jobEvents != wantJobEvents || outbox != wantOutbox {
		t.Fatalf("submitting transaction state = attempt:%s/v%d remote:%v job:%s/v%d rows:%d/%d/%d",
			attemptStatus, attemptVersion, remoteOperationID, jobStatus, jobVersion, attemptEvents, jobEvents, outbox)
	}
}

type integrationPermitStore struct {
	mu         sync.Mutex
	held       map[string]struct{}
	acquires   int
	newlyAdded int
	releases   int
}

// crashAfterCommitExecutionRepository makes the database commit succeed and
// then reports a process failure to the caller. It models the narrow window in
// which a Worker can die after durable provider acceptance but before its
// scheduling acknowledgement reaches Redis.
type crashAfterCommitExecutionRepository struct {
	*ExecutionRepository
	Err  error
	once sync.Once
}

func (repository *crashAfterCommitExecutionRepository) CommitSubmission(
	ctx context.Context,
	commit execution.SubmissionCommit,
) (execution.SubmissionResult, error) {
	result, err := repository.ExecutionRepository.CommitSubmission(ctx, commit)
	if err != nil {
		return result, err
	}
	var inject bool
	repository.once.Do(func() { inject = true })
	if inject {
		return result, repository.Err
	}
	return result, nil
}

func newIntegrationPermitStore() *integrationPermitStore {
	return &integrationPermitStore{held: make(map[string]struct{})}
}

func (store *integrationPermitStore) AcquirePermits(_ context.Context, request scheduling.PermitRequest) (scheduling.PermitAcquisition, error) {
	if err := request.Validate(); err != nil {
		return scheduling.PermitAcquisition{}, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	store.acquires++
	if _, exists := store.held[request.AttemptID]; exists {
		return scheduling.PermitAcquisition{Acquired: true}, nil
	}
	store.held[request.AttemptID] = struct{}{}
	store.newlyAdded++
	return scheduling.PermitAcquisition{Acquired: true, NewlyAdded: true}, nil
}

func (store *integrationPermitStore) ReleasePermits(_ context.Context, request scheduling.PermitRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	store.releases++
	delete(store.held, request.AttemptID)
	return nil
}

func (store *integrationPermitStore) snapshot(attemptID string) (acquires, newlyAdded, releases int, held bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	_, held = store.held[attemptID]
	return store.acquires, store.newlyAdded, store.releases, held
}

var _ scheduling.RemotePermitStore = (*integrationPermitStore)(nil)
