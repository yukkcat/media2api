package postgres

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	objectlocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestPostgresSynchronousCompletionMaterializesArtifactsBeforeReleasingPermits(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  integrationCompletion(t),
	}}
	permits := newIntegrationPermitStore()

	result, err := harness.module.Submit(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if result.Completion == nil || result.Completion.Plan.Action != execution.PlanFinalize ||
		result.Completion.Plan.Job.Status != job.StatusFinalizing ||
		result.Completion.Plan.Attempt.Status != attempt.StatusSucceeded ||
		len(result.Completion.Result.Artifacts) != 2 {
		t.Fatalf("synchronous Completion = %+v", result.Completion)
	}
	acquires, newlyAdded, releases, held := permits.snapshot(plan.Attempt.ID)
	if acquires != 2 || newlyAdded != 1 || releases != 1 || held {
		t.Fatalf("permit state = acquires:%d new:%d releases:%d held:%t", acquires, newlyAdded, releases, held)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions = %d, want 1", executor.SubmissionCount())
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)
}

func TestPostgresFinalizeCommitsUsageAndTerminalEventsIdempotently(t *testing.T) {
	fixture, plan := completionFinalizePlan(t, []media.UsageMeasurement{
		{Unit: "image", Quantity: 2},
	})

	for call := range 2 {
		result, err := fixture.module.Finalize(context.Background(), plan)
		if err != nil {
			t.Fatalf("Finalize() call %d error = %v", call+1, err)
		}
		if result.JobStatus != job.StatusSucceeded {
			t.Fatalf("Finalize() call %d result = %+v", call+1, result)
		}
	}
	assertFinalizationFacts(
		t,
		fixture,
		job.StatusSucceeded,
	)
}

func TestPostgresSuccessfulReconciliationClearsPriorAttemptFailure(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{
		Submission: provider.Submission{
			Disposition: provider.SubmissionAmbiguous,
			Failure: &provider.Failure{
				Class:     provider.FailureTransport,
				Code:      "provider_request_outcome_unknown",
				Message:   "provider response was lost after request write",
				Retry:     provider.RetryReconcile,
				Liability: provider.LiabilityPossible,
				Stage:     provider.ExchangeRequestWriteStarted,
			},
		},
	}
	permits := newIntegrationPermitStore()
	submitted, err := harness.module.Submit(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if submitted.Persistent.Plan.Action != execution.PlanReconcile ||
		submitted.Persistent.Plan.Attempt.Status != attempt.StatusAmbiguous {
		t.Fatalf("ambiguous Submit = %+v, want an Ambiguous Attempt awaiting reconciliation", submitted.Persistent.Plan)
	}

	// The provider later supplies authoritative completion evidence for the same
	// Attempt. Its earlier transport uncertainty is historical and must not be
	// projected as an error after successful artifact completion.
	executor.Reconciliation = provider.Reconciliation{
		Disposition: provider.ReconciliationCompleted,
		Completion:  integrationCompletion(t),
	}
	reconciled, err := harness.module.Reconcile(
		context.Background(), submitted.Persistent.Plan, executor, permits,
	)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if reconciled.Completion == nil || reconciled.Completion.Plan.Attempt.Status != attempt.StatusSucceeded {
		t.Fatalf("completed Reconciliation = %+v, want a successful Attempt", reconciled.Completion)
	}
	if reconciled.Completion.Plan.Attempt.Failure != nil || reconciled.Completion.Plan.Attempt.FailureRetry != "" {
		t.Fatal("successful completion retained prior failure in its execution snapshot")
	}

	var jobStatus, attemptStatus string
	var failure []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT j.status, a.status, a.failure
		FROM jobs AS j
		JOIN attempts AS a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
		WHERE j.tenant_id = $1 AND j.id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID,
	).Scan(&jobStatus, &attemptStatus, &failure); err != nil {
		t.Fatalf("read completed Reconciliation state: %v", err)
	}
	if jobStatus != string(job.StatusFinalizing) || attemptStatus != string(attempt.StatusSucceeded) || len(failure) != 0 {
		t.Fatalf("completed Reconciliation persisted Job:%s Attempt:%s failure:%s; want FINALIZING/SUCCEEDED with no current failure",
			jobStatus, attemptStatus, failure)
	}
	finalized, err := harness.module.Finalize(context.Background(), reconciled.Completion.Plan)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if finalized.JobStatus != job.StatusSucceeded {
		t.Fatalf("Finalize() = %+v, want a successful Job", finalized)
	}
	assertFinalizationFacts(t, fixture, job.StatusSucceeded)

	var ambiguousEvents int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM attempt_events
		WHERE tenant_id = $1 AND attempt_id = $2 AND type = 'ATTEMPT_AMBIGUOUS'
		    AND payload->>'failure_code' = 'provider_request_outcome_unknown'`,
		fixture.tenantID, plan.Attempt.ID,
	).Scan(&ambiguousEvents); err != nil {
		t.Fatal(err)
	}
	if ambiguousEvents != 1 {
		t.Fatalf("historical ambiguity events = %d, want 1 retained diagnostic event", ambiguousEvents)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions = %d, want no duplicate Submit during reconciliation", executor.SubmissionCount())
	}
}

func TestPostgresFinalizePreservesUnknownUsageUnits(t *testing.T) {
	fixture, plan := completionFinalizePlan(t, []media.UsageMeasurement{
		{Unit: "output", Quantity: 2},
	})

	result, err := fixture.module.Finalize(context.Background(), plan)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if result.JobStatus != job.StatusSucceeded {
		t.Fatalf("Finalize() result = %+v", result)
	}
	assertFinalizationFacts(
		t,
		fixture,
		job.StatusSucceeded,
	)
}

func TestPostgresAsynchronousCompletionKeepsPermitUntilPollArtifactsAreDurable(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{
		Submission: provider.Submission{
			Disposition: provider.SubmissionAccepted,
			Remote: &provider.RemoteOperation{
				ID:                "async-image-task-1",
				ProviderRequestID: "async-image-request-1",
			},
		},
		PollResult: provider.PollResult{
			Disposition: provider.PollCompleted,
			Completion:  integrationCompletion(t),
		},
	}
	permits := newIntegrationPermitStore()

	submitted, err := harness.module.Submit(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if submitted.Persistent.Plan.Action != execution.PlanPoll {
		t.Fatalf("accepted next action = %s, want Poll", submitted.Persistent.Plan.Action)
	}
	acquires, newlyAdded, releases, held := permits.snapshot(plan.Attempt.ID)
	if acquires != 2 || newlyAdded != 1 || releases != 0 || !held {
		t.Fatalf("accepted permit state = acquires:%d new:%d releases:%d held:%t", acquires, newlyAdded, releases, held)
	}

	polled, err := harness.module.Poll(context.Background(), submitted.Persistent.Plan, executor, permits)
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if polled.Completion == nil || polled.Completion.Plan.Attempt.Status != attempt.StatusSucceeded ||
		polled.Completion.Result.ProviderTaskID != "async-image-task-1" {
		t.Fatalf("asynchronous Completion = %+v", polled.Completion)
	}
	acquires, newlyAdded, releases, held = permits.snapshot(plan.Attempt.ID)
	if acquires != 2 || newlyAdded != 1 || releases != 1 || held {
		t.Fatalf("completed permit state = acquires:%d new:%d releases:%d held:%t", acquires, newlyAdded, releases, held)
	}
	if executor.SubmissionCount() != 1 || executor.PollCount() != 1 {
		t.Fatalf("provider calls = Submit:%d Poll:%d, want 1 each", executor.SubmissionCount(), executor.PollCount())
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)
}

func TestPostgresCompletionTransferResumesAfterWorkerRestart(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	failingStore := &failFirstPublishStore{StagingStore: harness.store, remaining: 1}
	failingProcessor := newIntegrationArtifactProcessor(t, harness.repository, failingStore, harness.clock)
	failingModule, err := execution.NewModule(
		fixture.repository,
		idgen.NewULIDGenerator(harness.clock),
		harness.clock,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(failingProcessor),
	)
	if err != nil {
		t.Fatalf("New failing Execution Module: %v", err)
	}
	plan, err := failingModule.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  integrationCompletion(t),
	}}
	permits := newIntegrationPermitStore()

	if _, err := failingModule.Submit(context.Background(), plan, executor, permits); err == nil {
		t.Fatal("Submit() unexpectedly completed despite injected publish failure")
	}
	_, _, releases, held := permits.snapshot(plan.Attempt.ID)
	if releases != 0 || !held || executor.SubmissionCount() != 1 {
		t.Fatalf("failed transfer state = releases:%d held:%t submits:%d", releases, held, executor.SubmissionCount())
	}

	recoveryPlan := prepareCompletionRecovery(t, harness, fixture)
	if recoveryPlan.Action != execution.PlanTransfer || recoveryPlan.Attempt.Status != attempt.StatusCompletionPending {
		t.Fatalf("recovery plan = %+v", recoveryPlan)
	}
	recovered, err := harness.module.Transfer(context.Background(), recoveryPlan, permits)
	if err != nil {
		t.Fatalf("Transfer() after Worker restart error = %v", err)
	}
	if recovered.Plan.Action != execution.PlanFinalize || recovered.Plan.Attempt.Status != attempt.StatusSucceeded ||
		executor.SubmissionCount() != 1 {
		t.Fatalf("recovered Completion = %+v submits:%d", recovered, executor.SubmissionCount())
	}
	_, _, releases, held = permits.snapshot(plan.Attempt.ID)
	if releases != 1 || held {
		t.Fatalf("recovered permit state = releases:%d held:%t", releases, held)
	}
	// A failed publication and its recovery add durable transition evidence.
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 10)
}

func prepareCompletionRecovery(t *testing.T, harness artifactIntegrationHarness, fixture executionIntegrationFixture) execution.Plan {
	t.Helper()
	plan, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatalf("Prepare() recovery error = %v", err)
	}
	if plan.Action == execution.PlanWait && plan.Attempt != nil {
		if wait := plan.Attempt.NextActionAt.Sub(harness.clock.Now()); wait > 0 {
			harness.clock.Advance(wait)
		}
		plan, err = harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
		if err != nil {
			t.Fatalf("Prepare() at recovery boundary error = %v", err)
		}
	}
	return plan
}

func TestPostgresCompletionOutboxFailureRollsBackSuccessAndKeepsPermit(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	var collidingOutboxID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2
		ORDER BY aggregate_version
		LIMIT 1`, fixture.tenantID, fixture.jobID).Scan(&collidingOutboxID); err != nil {
		t.Fatalf("load colliding Outbox ID: %v", err)
	}
	mutator := func(repository artifactapp.Repository) artifactapp.Repository {
		return &artifactCommitOutboxCollision{
			Repository: repository,
			outboxID:   collidingOutboxID,
		}
	}
	harness := newArtifactIntegrationHarness(t, fixture, mutator)
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  integrationCompletion(t),
	}}
	permits := newIntegrationPermitStore()

	if _, err := harness.module.Submit(context.Background(), plan, executor, permits); err == nil {
		t.Fatal("Submit() unexpectedly committed with a duplicate final Outbox ID")
	}
	_, _, releases, held := permits.snapshot(plan.Attempt.ID)
	if releases != 0 || !held {
		t.Fatalf("failed Completion permit state = releases:%d held:%t", releases, held)
	}
	assertArtifactPendingFinalCommit(t, fixture, plan.Attempt.ID, 2)

	// Recover from durable staging, just as a replacement Worker does. It must
	// not need to reread the original one-shot provider response.
	recoveryPlan := prepareCompletionRecovery(t, harness, fixture)
	if recoveryPlan.Action != execution.PlanTransfer {
		t.Fatalf("recovery plan = %+v, want TRANSFER", recoveryPlan)
	}
	normalProcessor := harness.newProcessor(t, harness.repository)
	retried, err := normalProcessor.Transfer(context.Background(), recoveryPlan)
	if err != nil {
		t.Fatalf("retry durable Completion error = %v", err)
	}
	if retried.Plan.Attempt.Status != attempt.StatusSucceeded || !retried.ReleasePermits {
		t.Fatalf("retry durable Completion = %+v", retried)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submits after recovery = %d, want 1", executor.SubmissionCount())
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)
}

func TestPostgresConcurrentCompletionWritesOneFinalFactSet(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := fixture.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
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

	const workers = 2
	type outcome struct {
		result execution.CompletionProcessingResult
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, workers)
	completions := make([]*provider.Completion, workers)
	for index := range completions {
		completions[index] = integrationCompletion(t)
	}
	var wait sync.WaitGroup
	wait.Add(workers)
	for index := range workers {
		go func(completion *provider.Completion) {
			defer wait.Done()
			defer closeIntegrationCompletion(completion)
			<-start
			result, processErr := harness.processor.Process(context.Background(), authorized, *completion)
			results <- outcome{result: result, err: processErr}
		}(completions[index])
	}
	close(start)
	wait.Wait()
	close(results)

	succeeded := 0
	for result := range results {
		if result.err == nil {
			succeeded++
			continue
		}
		if !errors.Is(result.err, artifactapp.ErrStateConflict) && !errors.Is(result.err, execution.ErrStateConflict) {
			t.Errorf("concurrent Process() error = %v", result.err)
		}
	}
	if succeeded < 1 {
		t.Fatal("no concurrent Completion reached durable success")
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)

	var attemptSucceededEvents, jobFinalizingEvents, finalOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM attempt_events WHERE tenant_id = $1 AND attempt_id = $2 AND type = 'ATTEMPT_SUCCEEDED'),
			(SELECT count(*) FROM job_events WHERE tenant_id = $1 AND job_id = $3 AND type = 'JOB_FINALIZING'),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $3 AND aggregate_version = 4)
	`, fixture.tenantID, plan.Attempt.ID, fixture.jobID).Scan(
		&attemptSucceededEvents, &jobFinalizingEvents, &finalOutbox,
	); err != nil {
		t.Fatalf("read concurrent final facts: %v", err)
	}
	if attemptSucceededEvents != 1 || jobFinalizingEvents != 1 || finalOutbox != 1 {
		t.Fatalf("concurrent final facts = Attempt:%d Job:%d Outbox:%d, want one each",
			attemptSucceededEvents, jobFinalizingEvents, finalOutbox)
	}
}

type artifactIntegrationHarness struct {
	fixture    executionIntegrationFixture
	repository *ArtifactRepository
	store      artifactapp.StagingStore
	processor  *artifactapp.Processor
	module     *execution.Module
	clock      *testkit.ManualClock
}

func newArtifactIntegrationHarness(
	t *testing.T,
	fixture executionIntegrationFixture,
	wrap func(artifactapp.Repository) artifactapp.Repository,
) artifactIntegrationHarness {
	t.Helper()
	repository, err := NewArtifactRepository(fixture.pool, ArtifactRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewArtifactRepository() error = %v", err)
	}
	store, err := objectlocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("new Local Object Store: %v", err)
	}
	clock := testkit.NewManualClock(fixture.now.Add(2 * time.Minute))
	selectedRepository := artifactapp.Repository(repository)
	if wrap != nil {
		selectedRepository = wrap(selectedRepository)
	}
	processor := newIntegrationArtifactProcessor(t, selectedRepository, store, clock)
	module, err := execution.NewModule(
		fixture.repository,
		idgen.NewULIDGenerator(clock),
		clock,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("New Execution Module with Artifact Processor: %v", err)
	}
	return artifactIntegrationHarness{
		fixture:    fixture,
		repository: repository,
		store:      store,
		processor:  processor,
		module:     module,
		clock:      clock,
	}
}

func (harness artifactIntegrationHarness) newProcessor(
	t *testing.T,
	repository artifactapp.Repository,
) *artifactapp.Processor {
	t.Helper()
	return newIntegrationArtifactProcessor(t, repository, harness.store, harness.clock)
}

func newIntegrationArtifactProcessor(
	t *testing.T,
	repository artifactapp.Repository,
	store artifactapp.StagingStore,
	clock *testkit.ManualClock,
) *artifactapp.Processor {
	t.Helper()
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{
		MaxPixels:    16_000_000,
		MaxDimension: 8192,
	})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	processor, err := artifactapp.NewProcessor(
		repository,
		store,
		nil,
		validator,
		idgen.NewULIDGenerator(clock),
		clock,
		artifactapp.ProcessorConfig{
			StoreName:          "local",
			MaxObjectBytes:     4 << 20,
			PersistenceTimeout: 10 * time.Second,
		},
	)
	if err != nil {
		t.Fatalf("New Artifact Processor: %v", err)
	}
	return processor
}

type artifactCommitOutboxCollision struct {
	artifactapp.Repository
	outboxID string
}

type failFirstPublishStore struct {
	artifactapp.StagingStore
	mu        sync.Mutex
	remaining int
}

func (store *failFirstPublishStore) Publish(
	ctx context.Context,
	staged artifactapp.StoredObject,
	destinationKey string,
) (artifactapp.StoredObject, error) {
	store.mu.Lock()
	if store.remaining > 0 {
		store.remaining--
		store.mu.Unlock()
		return artifactapp.StoredObject{}, errors.New("injected publish failure")
	}
	store.mu.Unlock()
	return store.StagingStore.Publish(ctx, staged, destinationKey)
}

func latestExecutionWork(t *testing.T, fixture executionIntegrationFixture) scheduling.WorkItem {
	t.Helper()
	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT payload
		FROM outbox_events
		WHERE tenant_id = $1 AND aggregate_id = $2 AND action = 'EXECUTE'
		ORDER BY aggregate_version DESC
		LIMIT 1`, fixture.tenantID, fixture.jobID).Scan(&payload); err != nil {
		t.Fatalf("load latest execution Work Item: %v", err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("decode latest execution Work Item: %v", err)
	}
	return work
}

func (repository *artifactCommitOutboxCollision) CommitCompletion(
	ctx context.Context,
	request artifactapp.CommitRequest,
) (execution.CompletionProcessingResult, error) {
	request.OutboxID = repository.outboxID
	return repository.Repository.CommitCompletion(ctx, request)
}

func integrationCompletion(t *testing.T) *provider.Completion {
	t.Helper()
	first := integrationPNG(t, 3, 2, color.RGBA{R: 255, A: 255})
	second := integrationPNG(t, 2, 4, color.RGBA{B: 255, A: 255})
	return &provider.Completion{
		Outputs: []provider.OutputSource{
			{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(first))},
			{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(second))},
		},
		RevisedPrompt:     "durable integration image",
		ProviderRequestID: "completion-request-1",
		Usage:             media.Usage{InputUnits: 11, OutputUnits: 22},
		UsageMeasurements: []media.UsageMeasurement{
			{Unit: "output", Quantity: 2},
		},
		Warnings: []string{"integration-warning"},
	}
}

func integrationPNG(t *testing.T, width, height int, fill color.RGBA) []byte {
	t.Helper()
	value := image.NewRGBA(image.Rect(0, 0, width, height))
	value.Set(0, 0, fill)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, value); err != nil {
		t.Fatalf("encode integration PNG: %v", err)
	}
	return buffer.Bytes()
}

func closeIntegrationCompletion(completion *provider.Completion) {
	if completion == nil {
		return
	}
	for _, output := range completion.Outputs {
		if output.Inline != nil {
			_ = output.Inline.Close()
		}
	}
}

func completionFinalizePlan(
	t *testing.T,
	measurements []media.UsageMeasurement,
) (executionIntegrationFixture, execution.Plan) {
	t.Helper()
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	completion := integrationCompletion(t)
	completion.UsageMeasurements = append([]media.UsageMeasurement(nil), measurements...)
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  completion,
	}}
	result, err := harness.module.Submit(context.Background(), plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if result.Completion == nil || result.Completion.Plan.Action != execution.PlanFinalize {
		t.Fatalf("Completion plan = %+v", result.Completion)
	}
	return fixture, result.Completion.Plan
}

func assertFinalizationFacts(t *testing.T, fixture executionIntegrationFixture, want job.Status) {
	t.Helper()
	var status string
	var jobEvents, attemptEvents int
	err := fixture.pool.QueryRow(context.Background(), `SELECT j.status,
        (SELECT count(*) FROM job_events WHERE tenant_id=j.tenant_id AND job_id=j.id AND type='JOB_' || j.status),
        (SELECT count(*) FROM attempt_events WHERE tenant_id=j.tenant_id AND job_id=j.id AND type='ATTEMPT_FINALIZED')
        FROM jobs j WHERE j.tenant_id=$1 AND j.id=$2`, fixture.tenantID, fixture.jobID).Scan(&status, &jobEvents, &attemptEvents)
	if err != nil {
		t.Fatal(err)
	}
	if status != string(want) || jobEvents != 1 || attemptEvents != 1 {
		t.Fatalf("finalization facts = %s/%d/%d", status, jobEvents, attemptEvents)
	}
}

func assertArtifactCompletionFacts(
	t *testing.T,
	fixture executionIntegrationFixture,
	attemptID string,
	wantArtifacts, wantArtifactEvents int,
) {
	t.Helper()
	var jobStatus, attemptStatus string
	var artifacts, available, artifactEvents int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			j.status,
			a.status,
			(SELECT count(*) FROM attempt_output_artifacts WHERE tenant_id = j.tenant_id AND attempt_id = a.id),
			(SELECT count(*) FROM artifacts WHERE tenant_id = j.tenant_id AND job_id = j.id AND kind = 'OUTPUT' AND content_status = 'AVAILABLE'),
			(SELECT count(*) FROM artifact_events WHERE tenant_id = j.tenant_id AND attempt_id = a.id)
		FROM jobs AS j
		JOIN attempts AS a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
		WHERE j.tenant_id = $1 AND j.id = $2 AND a.id = $3
	`, fixture.tenantID, fixture.jobID, attemptID).Scan(
		&jobStatus, &attemptStatus, &artifacts, &available, &artifactEvents,
	); err != nil {
		t.Fatalf("read durable Artifact Completion facts: %v", err)
	}
	if jobStatus != string(job.StatusFinalizing) || attemptStatus != string(attempt.StatusSucceeded) ||
		artifacts != wantArtifacts || available != wantArtifacts || artifactEvents != wantArtifactEvents {
		t.Fatalf("durable Completion facts = Job:%s Attempt:%s Artifacts:%d Available:%d Events:%d",
			jobStatus, attemptStatus, artifacts, available, artifactEvents)
	}
}

func assertArtifactPendingFinalCommit(
	t *testing.T,
	fixture executionIntegrationFixture,
	attemptID string,
	wantAvailable int,
) {
	t.Helper()
	var jobStatus, attemptStatus string
	var available, succeededEvents int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			j.status,
			a.status,
			(SELECT count(*) FROM artifacts WHERE tenant_id = j.tenant_id AND job_id = j.id AND kind = 'OUTPUT' AND content_status = 'AVAILABLE'),
			(SELECT count(*) FROM attempt_events WHERE tenant_id = a.tenant_id AND attempt_id = a.id AND type = 'ATTEMPT_SUCCEEDED')
		FROM jobs AS j
		JOIN attempts AS a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
		WHERE j.tenant_id = $1 AND j.id = $2 AND a.id = $3
	`, fixture.tenantID, fixture.jobID, attemptID).Scan(
		&jobStatus, &attemptStatus, &available, &succeededEvents,
	); err != nil {
		t.Fatalf("read pending final Completion facts: %v", err)
	}
	if jobStatus != string(job.StatusStoringArtifacts) || attemptStatus != string(attempt.StatusCompletionPending) ||
		available != wantAvailable || succeededEvents != 0 {
		t.Fatalf("pending final Completion = Job:%s Attempt:%s Available:%d SucceededEvents:%d",
			jobStatus, attemptStatus, available, succeededEvents)
	}
}

var _ artifactapp.Repository = (*artifactCommitOutboxCollision)(nil)
