package postgres

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestPostgresConcurrentPreProviderCancellationReleasesHoldOnce(t *testing.T) {
	fixture := newIntegrationFixture(t)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		integrationCommand("idem-job-cancel-concurrent-0001", "cancel before provider"),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture)

	const calls = 32
	requests := make([]jobcontrol.CancelRequest, calls)
	for index := range requests {
		requests[index] = newIntegrationCancelRequest(t, fixture.client, created.Job.ID, created.Job.UpdatedAt)
	}
	start := make(chan struct{})
	errorsChannel := make(chan error, calls)
	var wait sync.WaitGroup
	wait.Add(calls)
	for _, request := range requests {
		go func() {
			defer wait.Done()
			<-start
			errorsChannel <- repository.Cancel(context.Background(), request)
		}()
	}
	close(start)
	wait.Wait()
	close(errorsChannel)
	for cancelErr := range errorsChannel {
		if cancelErr != nil {
			t.Fatalf("Cancel() error = %v", cancelErr)
		}
	}

	jobID, err := databaseID(created.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode Job ID: %v", err)
	}
	var jobStatus string
	var cancelRequested bool
	var cancellationEvents int64
	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    j.cancel_requested,
    (SELECT count(*)
          FROM job_events
         WHERE tenant_id = j.tenant_id
           AND job_id = j.id
           AND type = 'JOB_CANCELED')
FROM jobs AS j
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus, &cancelRequested, &cancellationEvents); err != nil {
		t.Fatalf("read canceled task state: %v", err)
	}
	if jobStatus != string(job.StatusCanceled) || !cancelRequested ||
		cancellationEvents != 1 {
		t.Fatalf("unexpected task state: %v %v %v ", jobStatus, cancelRequested, cancellationEvents)
	}
}

func TestPostgresCancellationBeforeProviderFinalizesJob(t *testing.T) {
	fixture := newIntegrationFixture(t)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		integrationCommand("idem-external-cancel-0001", "cancel external before provider"),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture)
	request := newIntegrationCancelRequest(t, fixture.client, created.Job.ID, created.Job.UpdatedAt)
	if err := repository.Cancel(context.Background(), request); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}

	jobID, err := databaseID(created.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode Job ID: %v", err)
	}
	var jobStatus string

	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status
FROM jobs AS j
JOIN client_keys AS client
  ON client.tenant_id = j.tenant_id AND client.id = j.client_key_id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus); err != nil {
		t.Fatalf("read External cancellation state: %v", err)
	}
	if jobStatus != string(job.StatusCanceled) {
		t.Fatalf("unexpected task state: %v ", jobStatus)
	}
}

func TestCancellationRequiresFinalizationWhenRetryLiabilityIsUnknown(t *testing.T) {
	jobRow := cancellationJobRow{Status: string(job.StatusRetryWait)}
	attemptRow := cancellationAttemptRow{
		Status:  string(attempt.StatusRetryableFailed),
		Failure: []byte(`{"liability":"possible"}`),
	}
	if cancellationCanRelease(jobRow, attemptRow, true) {
		t.Fatal("unknown provider liability must not finalize cancellation without resolving the attempt")
	}
	if !cancellationNeedsFinalization(jobRow, attemptRow, true) {
		t.Fatal("unknown provider liability must stop retry through finalization")
	}
	attemptRow.Failure = []byte(`{"liability":"none"}`)
	if !cancellationCanRelease(jobRow, attemptRow, true) {
		t.Fatal("proven zero provider liability should allow cancellation Release")
	}
	if cancellationNeedsFinalization(jobRow, attemptRow, true) {
		t.Fatal("proven zero provider liability does not require finalization")
	}
}

func TestPostgresJobControlIsScopedToClientKey(t *testing.T) {
	fixture := newIntegrationFixture(t)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		integrationCommand("idem-job-scope-0001", "private job"),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture)
	foreignClientKeyID := ulid.Make().String()
	if _, err := fixture.pool.Exec(context.Background(), `
INSERT INTO client_keys (id, tenant_id, key_prefix, secret_hash) VALUES ($1, $2, $3, $4)`,
		foreignClientKeyID,
		fixture.tenantID,
		"foreignkey"+foreignClientKeyID[:8],
		make([]byte, 32),
	); err != nil {
		t.Fatalf("seed foreign Client Key: %v", err)
	}
	foreignClient := intake.AuthenticatedClient{
		TenantID:    fixture.client.TenantID,
		ClientKeyID: mustPublicID(t, foreignClientKeyID, idPrefixClientKey),
	}

	if _, err := repository.GetJob(context.Background(), foreignClient, created.Job.ClientProtocol, created.Job.ID); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("cross-key GetJob() error = %v, want not found", err)
	}
	if _, err := repository.ListArtifacts(context.Background(), foreignClient, created.Job.ClientProtocol, created.Job.ID); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("cross-key ListArtifacts() error = %v, want not found", err)
	}
	request := newIntegrationCancelRequest(t, foreignClient, created.Job.ID, created.Job.UpdatedAt)
	if err := repository.Cancel(context.Background(), request); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("cross-key Cancel() error = %v, want not found", err)
	}

	jobID, err := databaseID(created.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode Job ID: %v", err)
	}
	var jobStatus string
	var cancelRequested bool

	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    j.cancel_requested
FROM jobs AS j
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus, &cancelRequested); err != nil {
		t.Fatalf("read scoped Job state: %v", err)
	}
	if jobStatus != string(job.StatusQueued) || cancelRequested {
		t.Fatalf("unexpected task state: %v %v ", jobStatus, cancelRequested)
	}
}

func TestPostgresJobControlIsScopedToBuiltInClientProtocolIdentity(t *testing.T) {
	fixture := newIntegrationFixture(t)
	command := integrationCommand("idem-job-client-protocol-0001", "private OpenAI Job")
	command.ClientProtocol = intake.ClientProtocolIdentity{
		Protocol: "OPENAI", AdapterRevision: "openai-images-client/v1",
	}
	created, err := fixture.module.CreateJob(context.Background(), fixture.client, command)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture)

	wrongIdentities := []intake.ClientProtocolIdentity{
		{Protocol: "GEMINI", AdapterRevision: "gemini-generate-content-client/v1"},
		{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"},
		{Protocol: "OPENAI", AdapterRevision: "openai-images-client/v2"},
	}
	for _, identity := range wrongIdentities {
		assertIntegrationJobControlHidden(t, repository, fixture.client, identity, created.Job)
	}
	assertIntegrationJobControlUnchanged(t, fixture, created.Job.ID)

	visible, err := repository.GetJob(context.Background(), fixture.client, command.ClientProtocol, created.Job.ID)
	if err != nil {
		t.Fatalf("GetJob() with frozen OpenAI identity: %v", err)
	}
	if visible.Snapshot.ClientProtocol != command.ClientProtocol {
		t.Fatalf("stored Client Protocol identity = %+v, want %+v", visible.Snapshot.ClientProtocol, command.ClientProtocol)
	}
}

func TestPostgresCustomClientTemplateIdentitySurvivesRetirement(t *testing.T) {
	fixture := newIntegrationFixture(t)
	templateA := testClientRepositoryTemplate(t, "client-template-a-v1")
	templateB := testClientRepositoryTemplate(t, "client-template-b-v1")
	for _, template := range []*customin.Template{templateA, templateB} {
		definition, err := template.DefinitionJSON()
		if err != nil {
			t.Fatalf("encode Client Protocol Template %q: %v", template.Revision(), err)
		}
		checksum, err := template.Checksum()
		if err != nil {
			t.Fatalf("checksum Client Protocol Template %q: %v", template.Revision(), err)
		}
		if _, err := fixture.pool.Exec(context.Background(), `
INSERT INTO client_protocol_templates (revision, definition, checksum_sha256)
VALUES ($1, $2::jsonb, $3)`, template.Revision(), string(definition), checksum[:]); err != nil {
			t.Fatalf("insert Client Protocol Template %q: %v", template.Revision(), err)
		}
	}

	identityA := intake.ClientProtocolIdentity{
		Protocol: intake.ClientProtocolCustom, AdapterRevision: customin.AdapterRevision, TemplateRevision: templateA.Revision(),
	}
	identityB := intake.ClientProtocolIdentity{
		Protocol: intake.ClientProtocolCustom, AdapterRevision: customin.AdapterRevision, TemplateRevision: templateB.Revision(),
	}
	command := integrationCommand("idem-job-client-template-0001", "private custom Job")
	command.ClientProtocol = identityA
	created, err := fixture.module.CreateJob(context.Background(), fixture.client, command)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture)

	assertIntegrationJobControlHidden(t, repository, fixture.client, identityB, created.Job)
	assertIntegrationJobControlUnchanged(t, fixture, created.Job.ID)

	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE client_protocol_templates
SET status = 'RETIRED', retired_at = clock_timestamp()
WHERE revision = $1`, templateA.Revision()); err != nil {
		t.Fatalf("retire Client Protocol Template A: %v", err)
	}
	visible, err := repository.GetJob(context.Background(), fixture.client, identityA, created.Job.ID)
	if err != nil {
		t.Fatalf("GetJob() through retired frozen Template A: %v", err)
	}
	if visible.Snapshot.ClientProtocol != identityA {
		t.Fatalf("stored Client Protocol identity = %+v, want %+v", visible.Snapshot.ClientProtocol, identityA)
	}
	if _, err := repository.ListArtifacts(context.Background(), fixture.client, identityA, created.Job.ID); err != nil {
		t.Fatalf("ListArtifacts() through retired frozen Template A: %v", err)
	}
}

func TestPostgresCancellationBeforeSubmitPreventsProviderCall(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	request := newIntegrationCancelRequest(
		t,
		fixture.client,
		mustPublicID(t, fixture.jobID, idPrefixJob),
		fixture.now,
	)
	if err := repository.Cancel(context.Background(), request); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote:      &provider.RemoteOperation{ID: "must-not-submit"},
	}}
	permits := newIntegrationPermitStore()
	if _, err := fixture.module.Submit(context.Background(), plan, executor, permits); !errors.Is(err, execution.ErrStateConflict) {
		t.Fatalf("Submit() error = %v, want state conflict", err)
	}
	if executor.SubmissionCount() != 0 {
		t.Fatalf("provider submissions = %d, want 0", executor.SubmissionCount())
	}

	var jobStatus, attemptStatus string

	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    a.status
FROM jobs AS j
JOIN attempts AS a
  ON a.tenant_id = j.tenant_id AND a.job_id = j.id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).Scan(&jobStatus, &attemptStatus); err != nil {
		t.Fatalf("read pre-submit cancellation state: %v", err)
	}
	if jobStatus != string(job.StatusCanceled) || attemptStatus != string(attempt.StatusCanceled) {
		t.Fatalf("unexpected task state: %v %v ", jobStatus, attemptStatus)
	}
}

func TestPostgresCancellationDuringSubmitPreservesLiabilityAndReconciles(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := newBlockingSubmitExecutor(provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote: &provider.RemoteOperation{
			ID:                "late-provider-operation",
			ProviderRequestID: "late-provider-request",
		},
	})
	permits := newIntegrationPermitStore()
	type submitOutcome struct {
		result execution.SubmitResult
		err    error
	}
	submitDone := make(chan submitOutcome, 1)
	go func() {
		result, submitErr := fixture.module.Submit(context.Background(), plan, executor, permits)
		submitDone <- submitOutcome{result: result, err: submitErr}
	}()
	select {
	case <-executor.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider Submit was not entered")
	}

	repository := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	request := newIntegrationCancelRequest(
		t,
		fixture.client,
		mustPublicID(t, fixture.jobID, idPrefixJob),
		fixture.now,
	)
	if err := repository.Cancel(context.Background(), request); err != nil {
		close(executor.release)
		t.Fatalf("Cancel() error = %v", err)
	}
	close(executor.release)
	outcome := <-submitDone
	if !errors.Is(outcome.err, execution.ErrStateConflict) {
		t.Fatalf("Submit() error = %v, want state conflict", outcome.err)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions = %d, want 1", executor.SubmissionCount())
	}
	acquires, newlyAdded, releases, heldPermit := permits.snapshot(plan.Attempt.ID)
	if acquires != 2 || newlyAdded != 1 || releases != 0 || !heldPermit {
		t.Fatalf("permit state = acquire:%d new:%d release:%d held:%t", acquires, newlyAdded, releases, heldPermit)
	}

	var jobStatus, attemptStatus string
	var remoteOperationID *string

	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    a.status,
    a.remote_operation_id
FROM jobs AS j
JOIN attempts AS a
  ON a.tenant_id = j.tenant_id AND a.job_id = j.id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).Scan(&jobStatus, &attemptStatus, &remoteOperationID); err != nil {
		t.Fatalf("read Submit/cancel race state: %v", err)
	}
	if jobStatus != string(job.StatusCancelRequested) || attemptStatus != string(attempt.StatusCancelRequested) ||
		remoteOperationID != nil {
		t.Fatalf("unexpected task state: %v %v %v ", jobStatus, attemptStatus, remoteOperationID)
	}

	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
SELECT payload
FROM outbox_events
WHERE tenant_id = $1
  AND aggregate_id = $2
  AND aggregate_version = 3
  AND action = 'EXECUTE'`, fixture.tenantID, fixture.jobID).Scan(&payload); err != nil {
		t.Fatalf("load cancellation Work Item: %v", err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("decode cancellation Work Item: %v", err)
	}
	recoveryPlan, err := fixture.module.Prepare(context.Background(), work)
	if err != nil {
		t.Fatalf("Prepare(recovery) error = %v", err)
	}
	if recoveryPlan.Action != execution.PlanReconcile {
		t.Fatalf("recovery action = %s, want RECONCILE", recoveryPlan.Action)
	}
}

func TestPostgresCancellationStopsUnsafeRetryThroughFinalization(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            fixture.now,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	retryAt := fixture.now.Add(time.Hour)
	retried, err := fixture.repository.CommitSubmission(context.Background(), execution.SubmissionCommit{
		Plan: authorized,
		Submission: provider.Submission{
			Disposition: provider.SubmissionRejected,
			Failure: &provider.Failure{
				Class:          provider.FailureRateLimited,
				Code:           "rate_limited",
				Retry:          provider.RetryNewAttemptRoute,
				Liability:      provider.LiabilityNone,
				Stage:          provider.ExchangeResponseCompleted,
				UpstreamStatus: http.StatusTooManyRequests,
			},
		},
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		NextActionAt:   retryAt,
		Now:            fixture.now,
	})
	if err != nil {
		t.Fatalf("CommitSubmission() error = %v", err)
	}
	if retried.Plan.Job.Status != job.StatusRetryWait || retried.Plan.Attempt.Status != attempt.StatusRetryableFailed {
		t.Fatalf("retry plan = job:%s attempt:%s", retried.Plan.Job.Status, retried.Plan.Attempt.Status)
	}
	// This models future reconciliation evidence that stops a retry without
	// proving the upstream incurred no cost. Cancellation must fail closed.
	if _, err := fixture.pool.Exec(context.Background(), `
UPDATE attempts
SET failure = jsonb_set(failure, '{liability}', '"possible"'::jsonb)
WHERE tenant_id = $1 AND job_id = $2 AND id = $3`, fixture.tenantID, fixture.jobID, retried.Plan.Attempt.ID); err != nil {
		t.Fatalf("seed possible provider liability: %v", err)
	}
	repository := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	request := newIntegrationCancelRequest(t, fixture.client, mustPublicID(t, fixture.jobID, idPrefixJob), fixture.now)
	if err := repository.Cancel(context.Background(), request); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}

	var jobStatus, attemptStatus string
	var cancelRequested bool
	var attemptNextAction *time.Time

	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    j.cancel_requested,
    a.status,
    a.next_action_at
FROM jobs AS j
JOIN attempts AS a
  ON a.tenant_id = j.tenant_id AND a.job_id = j.id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).Scan(&jobStatus, &cancelRequested, &attemptStatus, &attemptNextAction); err != nil {
		t.Fatalf("read stopped retry state: %v", err)
	}
	if jobStatus != string(job.StatusFinalizing) || !cancelRequested ||
		attemptStatus != string(attempt.StatusRetryableFailed) || attemptNextAction != nil {
		t.Fatalf("unexpected task state: %v %v %v %v ", jobStatus, cancelRequested, attemptStatus, attemptNextAction)
	}

	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
SELECT payload
FROM outbox_events
WHERE tenant_id = $1 AND aggregate_id = $2 AND aggregate_version = 4 AND action = 'EXECUTE'`, fixture.tenantID, fixture.jobID).Scan(&payload); err != nil {
		t.Fatalf("load stopped retry Work Item: %v", err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("decode stopped retry Work Item: %v", err)
	}
	finalizePlan, err := fixture.module.Prepare(context.Background(), work)
	if err != nil {
		t.Fatalf("Prepare(finalize) error = %v", err)
	}
	if finalizePlan.Action != execution.PlanFinalize {
		t.Fatalf("stopped retry action = %s, want FINALIZE", finalizePlan.Action)
	}
}

func TestPostgresConcurrentCancelAndFinalizePreservesTerminalState(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	authorized, err := fixture.repository.AuthorizeSubmit(context.Background(), execution.SubmitAuthorization{
		Plan:           plan,
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		Now:            fixture.now,
	})
	if err != nil {
		t.Fatalf("AuthorizeSubmit() error = %v", err)
	}
	submitted, err := fixture.repository.CommitSubmission(context.Background(), execution.SubmissionCommit{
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
		JobEventID:     ulid.Make().String(),
		AttemptEventID: ulid.Make().String(),
		OutboxID:       ulid.Make().String(),
		NextActionAt:   fixture.now,
		Now:            fixture.now,
	})
	if err != nil {
		t.Fatalf("CommitSubmission() error = %v", err)
	}
	if submitted.Plan.Action != execution.PlanFinalize {
		t.Fatalf("terminal action = %s, want FINALIZE", submitted.Plan.Action)
	}

	jobRepository := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	publicJobID := mustPublicID(t, fixture.jobID, idPrefixJob)
	const finalizers = 8
	const cancellations = 8
	cancelRequests := make([]jobcontrol.CancelRequest, cancellations)
	for index := range cancelRequests {
		cancelRequests[index] = newIntegrationCancelRequest(t, fixture.client, publicJobID, fixture.now)
	}
	start := make(chan struct{})
	errorsChannel := make(chan error, finalizers+cancellations)
	var wait sync.WaitGroup
	wait.Add(finalizers + cancellations)
	for range finalizers {
		go func() {
			defer wait.Done()
			<-start
			_, finalizeErr := fixture.module.Finalize(context.Background(), submitted.Plan)
			errorsChannel <- finalizeErr
		}()
	}
	for _, request := range cancelRequests {
		go func() {
			defer wait.Done()
			<-start
			errorsChannel <- jobRepository.Cancel(context.Background(), request)
		}()
	}
	close(start)
	wait.Wait()
	close(errorsChannel)
	for operationErr := range errorsChannel {
		if operationErr != nil {
			t.Fatalf("concurrent cancel/finalize error = %v", operationErr)
		}
	}

	var jobStatus string
	var cancelRequested bool

	var jobCancelEvents, attemptCancelEvents int64
	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    j.cancel_requested,
    (SELECT count(*)
          FROM job_events
         WHERE tenant_id = j.tenant_id
           AND job_id = j.id
           AND type = 'JOB_CANCEL_REQUESTED'),
    (SELECT count(*)
          FROM attempt_events
         WHERE tenant_id = j.tenant_id
           AND job_id = j.id
           AND type = 'ATTEMPT_CANCEL_REQUESTED')
FROM jobs AS j
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).Scan(&jobStatus, &cancelRequested, &jobCancelEvents, &attemptCancelEvents); err != nil {
		t.Fatalf("read cancel/finalize state: %v", err)
	}
	if jobStatus != string(job.StatusFailed) || cancelRequested ||
		jobCancelEvents != 0 || attemptCancelEvents != 0 {
		t.Fatalf("unexpected task state: %v %v %v %v ", jobStatus, cancelRequested,
			jobCancelEvents, attemptCancelEvents,
		)
	}
}

func assertIntegrationJobControlHidden(
	t *testing.T,
	repository *JobControlRepository,
	client intake.AuthenticatedClient,
	identity intake.ClientProtocolIdentity,
	created intake.JobSnapshot,
) {
	t.Helper()
	if _, err := repository.GetJob(context.Background(), client, identity, created.ID); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("GetJob() with Client Protocol identity %+v error = %v, want not found", identity, err)
	}
	if _, err := repository.ListArtifacts(context.Background(), client, identity, created.ID); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("ListArtifacts() with Client Protocol identity %+v error = %v, want not found", identity, err)
	}
	request := newIntegrationCancelRequest(t, client, created.ID, created.UpdatedAt)
	request.ClientProtocol = identity
	if err := repository.Cancel(context.Background(), request); !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatalf("Cancel() with Client Protocol identity %+v error = %v, want not found", identity, err)
	}
}

func assertIntegrationJobControlUnchanged(t *testing.T, fixture integrationFixture, publicJobID string) {
	t.Helper()
	jobID, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode Job ID: %v", err)
	}
	var jobStatus string
	var cancelRequested bool
	var cancellationEvents int64
	if err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    j.cancel_requested,
    (SELECT count(*)
          FROM job_events
         WHERE tenant_id = j.tenant_id
           AND job_id = j.id
           AND type IN ('JOB_CANCELED', 'JOB_CANCEL_REQUESTED'))
FROM jobs AS j
JOIN client_keys AS client
  ON client.tenant_id = j.tenant_id AND client.id = j.client_key_id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus, &cancelRequested, &cancellationEvents); err != nil {
		t.Fatalf("read Client Protocol-scoped Job state: %v", err)
	}
	if jobStatus != string(job.StatusQueued) || cancelRequested ||
		cancellationEvents != 0 {
		t.Fatalf("unexpected task state: %v %v %v ", jobStatus, cancelRequested, cancellationEvents)
	}
}

func newIntegrationJobControlRepository(t *testing.T, fixture integrationFixture) *JobControlRepository {
	t.Helper()
	repository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewJobControlRepository() error = %v", err)
	}
	return repository
}

func newIntegrationCancelRequest(
	t *testing.T,
	client intake.AuthenticatedClient,
	jobID string,
	now time.Time,
) jobcontrol.CancelRequest {
	t.Helper()
	return jobcontrol.CancelRequest{
		Client:         client,
		ClientProtocol: integrationClientProtocolIdentity(),
		JobID:          jobID,

		JobEventID:     mustPublicID(t, ulid.Make().String(), idPrefixEvent),
		AttemptEventID: mustPublicID(t, ulid.Make().String(), idPrefixEvent),
		OutboxID:       mustPublicID(t, ulid.Make().String(), idPrefixOutbox),
		Now:            now.UTC(),
	}
}

type blockingSubmitExecutor struct {
	submission provider.Submission
	entered    chan struct{}
	release    chan struct{}
	enterOnce  sync.Once
	calls      atomic.Int32
}

func newBlockingSubmitExecutor(submission provider.Submission) *blockingSubmitExecutor {
	return &blockingSubmitExecutor{
		submission: submission,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
}

func (*blockingSubmitExecutor) PlanSubmission(provider.CapabilitySnapshot) provider.CapabilityDecision {
	return provider.LosslessCapability()
}

func (executor *blockingSubmitExecutor) Submit(context.Context, provider.ExecutionSnapshot) provider.Submission {
	executor.calls.Add(1)
	executor.enterOnce.Do(func() { close(executor.entered) })
	<-executor.release
	return executor.submission
}

func (*blockingSubmitExecutor) Poll(context.Context, provider.OperationContext) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollPending}
}

func (*blockingSubmitExecutor) Cancel(context.Context, provider.OperationContext) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationRequested}
}

func (executor *blockingSubmitExecutor) SubmissionCount() int {
	return int(executor.calls.Load())
}

var _ provider.Executor = (*blockingSubmitExecutor)(nil)
