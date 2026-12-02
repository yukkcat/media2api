package postgres

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/reconciliation"
)

// A database commit can succeed immediately before the Worker receives an
// error (for example, because the process exits before it acknowledges the
// leased Work Item). These tests exercise that boundary for each durable
// completion step and verify that recovery never creates a second fact set.

func TestPostgresArtifactAvailabilityCommitSurvivesWorkerRestart(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	crashErr := errors.New("simulated Worker crash after Artifact availability commit")
	harness := newArtifactIntegrationHarness(t, fixture, func(repository artifact.Repository) artifact.Repository {
		return newCrashAfterMarkAvailableRepository(t, repository, crashErr)
	})
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  integrationCompletion(t),
	}}
	permits := newIntegrationPermitStore()
	if _, err := harness.module.Submit(context.Background(), plan, executor, permits); !errors.Is(err, crashErr) {
		t.Fatalf("Submit() error = %v, want injected crash", err)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions before restart = %d, want 1", executor.SubmissionCount())
	}
	assertPartialArtifactAvailability(t, fixture, plan.Attempt.ID)
	beforeIDs := loadOutputArtifactIDs(t, fixture)
	if _, _, releases, held := permits.snapshot(plan.Attempt.ID); releases != 0 || !held {
		t.Fatalf("permit state after availability crash = releases:%d held:%t", releases, held)
	}

	// A fresh Processor has no access to the provider Completion stream. It
	// must finish from the durable handoff and the same Object Store only.
	recoveryProcessor := harness.newProcessor(t, harness.repository)
	recoveryModule, err := execution.NewModule(
		fixture.repository,
		idgen.NewULIDGenerator(harness.clock),
		harness.clock,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(recoveryProcessor),
	)
	if err != nil {
		t.Fatalf("New recovery Execution Module: %v", err)
	}
	recoveryPlan := prepareCompletionRecovery(t, artifactIntegrationHarness{
		fixture: fixture, repository: harness.repository, store: harness.store, processor: recoveryProcessor,
		module: recoveryModule, clock: harness.clock,
	}, fixture)
	if recoveryPlan.Action != execution.PlanTransfer || recoveryPlan.Attempt == nil ||
		recoveryPlan.Attempt.Status != attempt.StatusCompletionPending {
		t.Fatalf("availability recovery plan = %+v, want TRANSFER", recoveryPlan)
	}
	recovered, err := recoveryModule.Transfer(context.Background(), recoveryPlan, permits)
	if err != nil {
		t.Fatalf("Transfer() after availability crash error = %v", err)
	}
	if recovered.Plan.Action != execution.PlanFinalize || recovered.Plan.Attempt.Status != attempt.StatusSucceeded {
		t.Fatalf("recovered Completion = %+v, want FINALIZE", recovered)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions during availability recovery = %d, want 1", executor.SubmissionCount())
	}
	if _, _, releases, held := permits.snapshot(plan.Attempt.ID); releases != 1 || held {
		t.Fatalf("permit state after availability recovery = releases:%d held:%t, want one release", releases, held)
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)
	afterIDs := loadOutputArtifactIDs(t, fixture)
	if !reflect.DeepEqual(beforeIDs, afterIDs) {
		t.Fatalf("Artifact identities changed during availability recovery: before=%v after=%v", beforeIDs, afterIDs)
	}
}

func TestPostgresCompletionCommitSurvivesWorkerRestart(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	crashErr := errors.New("simulated Worker crash after Completion commit")
	harness := newArtifactIntegrationHarness(t, fixture, func(repository artifact.Repository) artifact.Repository {
		return newCrashAfterCommitCompletionRepository(t, repository, crashErr)
	})
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	completion := integrationCompletion(t)
	completion.UsageMeasurements = []media.UsageMeasurement{{Unit: "image", Quantity: 2}}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  completion,
	}}
	permits := newIntegrationPermitStore()
	if _, err := harness.module.Submit(context.Background(), plan, executor, permits); !errors.Is(err, crashErr) {
		t.Fatalf("Submit() error = %v, want injected crash", err)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions before restart = %d, want 1", executor.SubmissionCount())
	}
	assertArtifactCompletionFacts(t, fixture, plan.Attempt.ID, 2, 8)
	if _, _, releases, held := permits.snapshot(plan.Attempt.ID); releases != 0 || !held {
		t.Fatalf("permit state after Completion crash = releases:%d held:%t", releases, held)
	}

	restartedRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("New restarted ExecutionRepository: %v", err)
	}
	restartedModule, err := execution.NewModule(
		restartedRepository,
		idgen.NewULIDGenerator(harness.clock),
		harness.clock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("New restarted Execution Module: %v", err)
	}
	finalizePlan, err := restartedModule.Prepare(context.Background(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatalf("Prepare() finalization recovery error = %v", err)
	}
	if finalizePlan.Action != execution.PlanFinalize || finalizePlan.Attempt == nil ||
		finalizePlan.Attempt.Status != attempt.StatusSucceeded || finalizePlan.Job.Status != job.StatusFinalizing {
		t.Fatalf("finalization recovery plan = %+v, want FINALIZE", finalizePlan)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions during finalization recovery Prepare = %d, want 1", executor.SubmissionCount())
	}

	finalized, err := restartedModule.Finalize(context.Background(), finalizePlan)
	if err != nil {
		t.Fatalf("Finalize() after Completion crash error = %v", err)
	}
	if finalized.JobStatus != job.StatusSucceeded {
		t.Fatalf("recovered finalization = %+v", finalized)
	}
	// The finalization Work Item can also be redelivered. It must replay the
	// durable result without creating another Provider Cost row.
	replayed, err := restartedModule.Finalize(context.Background(), finalizePlan)
	if err != nil || replayed.JobStatus != job.StatusSucceeded {
		t.Fatalf("Finalize() replay error = %v", err)
	}

	assertFinalizationFacts(
		t,
		fixture,
		job.StatusSucceeded,
	)

	// Completion committed the Attempt before the Worker could release Redis.
	// The independent PostgreSQL reconciler must safely finish that release.
	reconciliationRepository, err := NewReconciliationRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewReconciliationRepository() error = %v", err)
	}
	claims, err := reconciliationRepository.ClaimPermitReleases(context.Background(), reconciliation.ClaimRequest{
		Owner:     "completion-restart-reconciler",
		Domain:    finalizePlan.Job.SchedulingDomainID,
		BatchSize: 8,
		Lease:     time.Minute,
	})
	if err != nil || len(claims) != 1 {
		t.Fatalf("ClaimPermitReleases() = %+v, error %v", claims, err)
	}
	if err := permits.ReleasePermits(context.Background(), claims[0].Permit); err != nil {
		t.Fatalf("ReleasePermits() after Completion crash: %v", err)
	}
	if err := reconciliationRepository.CompletePermitRelease(context.Background(), claims[0]); err != nil {
		t.Fatalf("CompletePermitRelease() after Completion crash: %v", err)
	}
	if _, _, releases, held := permits.snapshot(plan.Attempt.ID); releases != 1 || held {
		t.Fatalf("reconciled permit state = releases:%d held:%t", releases, held)
	}
	claims, err = reconciliationRepository.ClaimPermitReleases(context.Background(), reconciliation.ClaimRequest{
		Owner:     "completion-restart-reconciler-second",
		Domain:    finalizePlan.Job.SchedulingDomainID,
		BatchSize: 8,
		Lease:     time.Minute,
	})
	if err != nil || len(claims) != 0 {
		t.Fatalf("ClaimPermitReleases() after completion = %+v, error %v", claims, err)
	}
}

func TestPostgresFinalizeCommitSurvivesWorkerRestart(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	completion := integrationCompletion(t)
	completion.UsageMeasurements = []media.UsageMeasurement{{Unit: "image", Quantity: 2}}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion:  completion,
	}}
	submitted, err := harness.module.Submit(context.Background(), plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if submitted.Completion == nil || submitted.Completion.Plan.Action != execution.PlanFinalize {
		t.Fatalf("Completion plan = %+v, want FINALIZE", submitted.Completion)
	}
	finalizePlan := submitted.Completion.Plan
	crashErr := errors.New("simulated Worker crash after finalization commit")
	crashingRepository := &crashAfterFinalizeCommitRepository{
		ExecutionRepository: fixture.repository,
		Err:                 crashErr,
	}
	crashingModule, err := execution.NewModule(
		crashingRepository,
		idgen.NewULIDGenerator(harness.clock),
		harness.clock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("New crashing finalization Module: %v", err)
	}
	if _, err := crashingModule.Finalize(context.Background(), finalizePlan); !errors.Is(err, crashErr) {
		t.Fatalf("Finalize() error = %v, want injected crash", err)
	}

	restartedRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("New restarted ExecutionRepository: %v", err)
	}
	restartedModule, err := execution.NewModule(
		restartedRepository,
		idgen.NewULIDGenerator(harness.clock),
		harness.clock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		t.Fatalf("New restarted Execution Module: %v", err)
	}
	for call := 0; call < 2; call++ {
		result, finalizeErr := restartedModule.Finalize(context.Background(), finalizePlan)
		if finalizeErr != nil {
			t.Fatalf("Finalize() replay call %d error = %v", call+1, finalizeErr)
		}
		if result.JobStatus != job.StatusSucceeded {
			t.Fatalf("Finalize() replay call %d result = %+v", call+1, result)
		}
	}
	assertFinalizationFacts(t, fixture, job.StatusSucceeded)
}

type crashAfterMarkAvailableRepository struct {
	artifact.Repository
	Err  error
	once sync.Once
}

func newCrashAfterMarkAvailableRepository(
	t *testing.T,
	repository artifact.Repository,
	err error,
) *crashAfterMarkAvailableRepository {
	t.Helper()
	return &crashAfterMarkAvailableRepository{
		Repository: repository,
		Err:        err,
	}
}

func (repository *crashAfterMarkAvailableRepository) MarkAvailable(
	ctx context.Context,
	request artifact.MarkAvailableRequest,
) (artifact.Snapshot, error) {
	snapshot, err := repository.Repository.MarkAvailable(ctx, request)
	if err != nil {
		return snapshot, err
	}
	var inject bool
	repository.once.Do(func() { inject = true })
	if inject {
		return snapshot, repository.Err
	}
	return snapshot, nil
}

type crashAfterCommitCompletionRepository struct {
	artifact.Repository
	Err  error
	once sync.Once
}

func newCrashAfterCommitCompletionRepository(
	t *testing.T,
	repository artifact.Repository,
	err error,
) *crashAfterCommitCompletionRepository {
	t.Helper()
	return &crashAfterCommitCompletionRepository{
		Repository: repository,
		Err:        err,
	}
}

func (repository *crashAfterCommitCompletionRepository) CommitCompletion(
	ctx context.Context,
	request artifact.CommitRequest,
) (execution.CompletionProcessingResult, error) {
	result, err := repository.Repository.CommitCompletion(ctx, request)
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

type crashAfterFinalizeCommitRepository struct {
	*ExecutionRepository
	Err  error
	once sync.Once
}

func (repository *crashAfterFinalizeCommitRepository) Finalize(
	ctx context.Context,
	request execution.FinalizeRequest,
) (execution.FinalizeResult, error) {
	result, err := repository.ExecutionRepository.Finalize(ctx, request)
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

func assertPartialArtifactAvailability(t *testing.T, fixture executionIntegrationFixture, attemptID string) {
	t.Helper()
	var jobStatus, attemptStatus string
	var available, reserved int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			j.status,
			a.status,
			(SELECT count(*) FROM artifacts WHERE tenant_id = j.tenant_id AND job_id = j.id AND kind = 'OUTPUT' AND content_status = 'AVAILABLE'),
			(SELECT count(*) FROM artifacts WHERE tenant_id = j.tenant_id AND job_id = j.id AND kind = 'OUTPUT' AND content_status = 'RESERVED')
		FROM jobs AS j
		JOIN attempts AS a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
		WHERE j.tenant_id = $1 AND j.id = $2 AND a.id = $3
	`, fixture.tenantID, fixture.jobID, attemptID).Scan(&jobStatus, &attemptStatus, &available, &reserved); err != nil {
		t.Fatalf("read partial Artifact availability state: %v", err)
	}
	if jobStatus != string(job.StatusStoringArtifacts) || attemptStatus != string(attempt.StatusCompletionPending) ||
		available != 1 || reserved != 1 {
		t.Fatalf("partial Artifact availability = Job:%s Attempt:%s Available:%d Reserved:%d",
			jobStatus, attemptStatus, available, reserved)
	}
}

func loadOutputArtifactIDs(t *testing.T, fixture executionIntegrationFixture) []string {
	t.Helper()
	rows, err := fixture.pool.Query(context.Background(), `
		SELECT id
		FROM artifacts
		WHERE tenant_id = $1 AND job_id = $2 AND kind = 'OUTPUT'
		ORDER BY object_key`, fixture.tenantID, fixture.jobID)
	if err != nil {
		t.Fatalf("load output Artifact IDs: %v", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan output Artifact ID: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate output Artifact IDs: %v", err)
	}
	return ids
}

var _ artifact.Repository = (*crashAfterMarkAvailableRepository)(nil)
var _ artifact.CompletionHandoffRepository = (*crashAfterMarkAvailableRepository)(nil)
var _ artifact.Repository = (*crashAfterCommitCompletionRepository)(nil)
var _ artifact.CompletionHandoffRepository = (*crashAfterCommitCompletionRepository)(nil)
var _ execution.FinalizerRepository = (*crashAfterFinalizeCommitRepository)(nil)
