package execution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/scheduling"
)

var (
	ErrFinalizationUnavailable   = errors.New("execution finalization is unavailable")
	ErrReconciliationUnavailable = errors.New("execution reconciliation is unavailable")
)

type ModuleConfig struct {
	PollInterval             time.Duration
	MinimumRetryDelay        time.Duration
	ReconcileInterval        time.Duration
	ReconcileMaximumInterval time.Duration
	ReconcileTimeout         time.Duration
	PersistenceTimeout       time.Duration
}

func DefaultModuleConfig() ModuleConfig {
	return ModuleConfig{
		PollInterval:             2 * time.Second,
		MinimumRetryDelay:        time.Second,
		ReconcileInterval:        10 * time.Second,
		ReconcileMaximumInterval: 15 * time.Minute,
		ReconcileTimeout:         30 * time.Minute,
		PersistenceTimeout:       5 * time.Second,
	}
}

type Module struct {
	repository                   Repository
	ids                          idgen.Generator
	clock                        clock.Clock
	config                       ModuleConfig
	completion                   CompletionProcessor
	providerHTTPExchangeRecorder provider.HTTPExchangeRecorder
}

type ModuleOption func(*Module) error

func WithCompletionProcessor(processor CompletionProcessor) ModuleOption {
	return func(module *Module) error {
		if processor == nil {
			return fmt.Errorf("Completion Processor is required")
		}
		module.completion = processor
		return nil
	}
}

func WithProviderHTTPExchangeRecorder(recorder provider.HTTPExchangeRecorder) ModuleOption {
	return func(module *Module) error {
		if recorder == nil {
			return fmt.Errorf("Provider HTTP Exchange Recorder is required")
		}
		module.providerHTTPExchangeRecorder = recorder
		return nil
	}
}

func (module *Module) providerContext(ctx context.Context, execution provider.ExecutionSnapshot, operation string) context.Context {
	if module.providerHTTPExchangeRecorder == nil {
		return ctx
	}
	return provider.WithHTTPExchangeCapture(ctx, provider.HTTPExchangeCapture{
		TenantID: execution.TenantID, JobID: execution.JobID, AttemptID: execution.AttemptID,
		Operation: operation, Recorder: module.providerHTTPExchangeRecorder,
	})
}

func NewModule(repository Repository, ids idgen.Generator, source clock.Clock, config ModuleConfig, options ...ModuleOption) (*Module, error) {
	if repository == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Execution Repository, ID generator, and clock are required")
	}
	if config == (ModuleConfig{}) {
		config = DefaultModuleConfig()
	}
	if config.ReconcileTimeout == 0 {
		config.ReconcileTimeout = DefaultModuleConfig().ReconcileTimeout
	}
	if config.ReconcileTimeout < time.Millisecond {
		return nil, fmt.Errorf("reconciliation timeout must be positive")
	}
	if config.PollInterval < time.Millisecond || config.MinimumRetryDelay < time.Millisecond ||
		config.ReconcileInterval < time.Millisecond || config.ReconcileMaximumInterval < config.ReconcileInterval ||
		config.PersistenceTimeout < time.Millisecond {
		return nil, fmt.Errorf("Execution timing configuration must be at least one millisecond")
	}
	module := &Module{repository: repository, ids: ids, clock: source, config: config}
	for _, option := range options {
		if option == nil {
			return nil, fmt.Errorf("Execution Module option is nil")
		}
		if err := option(module); err != nil {
			return nil, err
		}
	}
	return module, nil
}

func (module *Module) Prepare(ctx context.Context, work scheduling.WorkItem) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	identities, err := module.newPrepareIdentities()
	if err != nil {
		return Plan{}, err
	}
	return module.repository.Prepare(ctx, PrepareRequest{
		Work:                              work,
		AttemptID:                         identities.attempt,
		JobEventID:                        identities.jobEvent,
		AttemptEventID:                    identities.attemptEvent,
		CapabilityRejectionJobEventID:     identities.capabilityRejectionJobEvent,
		CapabilityRejectionAttemptEventID: identities.capabilityRejectionAttemptEvent,
		OutboxID:                          identities.outbox,
		Now:                               module.clock.Now().UTC(),
	})
}

// ResumeProviderReview is an operator action for a parked provider-evidence
// decision. The repository commits the state transitions, audit evidence, and
// one new Work Item intent atomically.
func (module *Module) ResumeProviderReview(
	ctx context.Context,
	tenantID string,
	jobID string,
	actor string,
	reason string,
) (ProviderReviewResumeResult, error) {
	if err := ctx.Err(); err != nil {
		return ProviderReviewResumeResult{}, err
	}
	repository, ok := module.repository.(ProviderReviewRepository)
	if !ok {
		return ProviderReviewResumeResult{}, ErrProviderReviewUnavailable
	}
	identities, err := module.newCommitIdentities()
	if err != nil {
		return ProviderReviewResumeResult{}, err
	}
	return repository.ResumeProviderReview(ctx, ProviderReviewResume{
		TenantID:       tenantID,
		JobID:          jobID,
		Actor:          actor,
		Reason:         reason,
		Priority:       scheduling.MinimumPriority,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		Now:            module.clock.Now().UTC(),
	})
}

type SubmitResult struct {
	Submission provider.Submission
	Capability *provider.CapabilityIssue
	Persistent SubmissionResult
	Completion *CompletionProcessingResult
}

// Submit performs exactly one provider exchange for a prepared Attempt. A
// durable SUBMITTING CAS happens after permits are acquired and before the
// provider call. Any persistence failure after the call keeps the permits and
// leaves recovery to reconciliation instead of authorizing another Submit.
func (module *Module) Submit(
	ctx context.Context,
	plan Plan,
	executor provider.Executor,
	permits scheduling.RemotePermitStore,
) (SubmitResult, error) {
	if executor == nil || permits == nil {
		return SubmitResult{}, fmt.Errorf("provider Executor and Remote Permit Store are required")
	}
	executionSnapshot, err := plan.ProviderExecution()
	if err != nil {
		return SubmitResult{}, err
	}
	decision := executor.PlanSubmission(executionSnapshot.Capability())
	if err := decision.Validate(); err != nil {
		return SubmitResult{}, fmt.Errorf("Provider Adapter returned an invalid capability decision: %w", err)
	}
	if !decision.IsLossless() {
		return module.rejectCapability(ctx, plan, *decision.Issue)
	}
	permitRequest, err := plan.PermitRequest()
	if err != nil {
		return SubmitResult{}, err
	}
	authorizationIdentities, err := module.newCommitIdentities()
	if err != nil {
		return SubmitResult{}, err
	}
	acquisition, err := permits.AcquirePermits(ctx, permitRequest)
	if err != nil {
		return SubmitResult{}, err
	}
	if !acquisition.Acquired {
		return SubmitResult{}, scheduling.ErrRemotePermitCapacity
	}

	authorized, err := module.repository.AuthorizeSubmit(ctx, SubmitAuthorization{
		Plan:           plan,
		JobEventID:     authorizationIdentities.jobEvent,
		AttemptEventID: authorizationIdentities.attemptEvent,
		OutboxID:       authorizationIdentities.outbox,
		Now:            module.clock.Now().UTC(),
	})
	if err != nil {
		return SubmitResult{}, err
	}
	if authorized.Action == PlanFinalize {
		// Authorization may durably reject an exhausted Job budget. No provider
		// exchange is allowed after that decision; release the acquired permits.
		persistent := SubmissionResult{Plan: authorized, ReleasePermits: true, NextActionAt: authorized.Attempt.NextActionAt}
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		return SubmitResult{Persistent: persistent}, releaseErr
	}
	// Fence the provider call against an epoch change between the initial
	// capacity admission and the durable SUBMITTING transition. Re-acquisition
	// is idempotent in the same epoch; after Redis loss it either observes the
	// rebuilt membership or fails before any paid upstream work is started.
	fenced, err := permits.AcquirePermits(ctx, permitRequest)
	if err != nil {
		return SubmitResult{}, err
	}
	if !fenced.Acquired {
		return SubmitResult{}, scheduling.ErrRemotePermitCapacity
	}
	execution, err := authorized.ProviderExecution()
	if err != nil {
		return SubmitResult{}, err
	}

	providerContext := module.providerContext(ctx, execution, "submit")
	submission := executor.Submit(channelpolicy.WithPolicy(provider.WithResponseRules(providerContext, execution.ResponseRules), execution.ProcessingPolicy), execution)
	if submission.Failure != nil && (!authorized.Job.RetryAllowed(submission.Failure.UpstreamStatus) ||
		authorized.SubmitBudgetExhausted() && (submission.Disposition == provider.SubmissionNotSent || submission.Disposition == provider.SubmissionRejected)) {
		failure := *submission.Failure
		failure.RetrySuppressed = true
		submission.Failure = &failure
	}
	if validationErr := submission.Validate(); validationErr != nil {
		closeCompletionOutputs(submission.Completion)
		submission = invalidSubmission(validationErr)
	}
	if failure := authorized.completionCountFailure(submission.Completion); failure != nil {
		closeCompletionOutputs(submission.Completion)
		failure.Retry = provider.RetryReconcile
		submission = provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
	}
	if submission.Disposition == provider.SubmissionCompleted {
		completed, completionErr := module.processCompletion(ctx, authorized, *submission.Completion, permits, permitRequest)
		return SubmitResult{Submission: submission, Completion: completed}, completionErr
	}

	identities, err := module.newCommitIdentities()
	if err != nil {
		return SubmitResult{Submission: submission}, err
	}
	now := module.clock.Now().UTC()
	commit := SubmissionCommit{
		Plan:           authorized,
		Submission:     submission,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		NextActionAt:   module.nextActionAt(now, submission),
		Now:            now,
	}
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	persistent, err := module.repository.CommitSubmission(persistContext, commit)
	cancel()
	if err != nil {
		return SubmitResult{Submission: submission}, err
	}
	if persistent.ReleasePermits {
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		if releaseErr != nil {
			return SubmitResult{Submission: submission, Persistent: persistent}, fmt.Errorf("release terminal provider permits: %w", releaseErr)
		}
	}
	return SubmitResult{Submission: submission, Persistent: persistent}, nil
}

func (module *Module) rejectCapability(
	ctx context.Context,
	plan Plan,
	issue provider.CapabilityIssue,
) (SubmitResult, error) {
	repository, ok := module.repository.(CapabilityRejectionRepository)
	if !ok {
		return SubmitResult{}, ErrCapabilityRejectionUnavailable
	}
	identities, err := module.newCommitIdentities()
	if err != nil {
		return SubmitResult{}, err
	}
	now := module.clock.Now().UTC()
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	persistent, err := repository.CommitCapabilityRejection(persistContext, CapabilityRejectionCommit{
		Plan:           plan,
		Issue:          issue,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		Now:            now,
	})
	cancel()
	if err != nil {
		return SubmitResult{}, err
	}
	return SubmitResult{
		Capability: &issue,
		Persistent: persistent,
	}, nil
}

type PollResult struct {
	Poll       provider.PollResult
	Persistent PollCommitResult
	Completion *CompletionProcessingResult
}

type ReconcileResult struct {
	Reconciliation provider.Reconciliation
	Persistent     ReconciliationResult
	Completion     *CompletionProcessingResult
}

type CancelResult struct {
	Cancellation provider.Cancellation
	Persistent   CancellationResult
}

// Cancel performs exactly one provider cancellation exchange for a durable
// Remote Operation. The Attempt's existing remote permits remain held until
// the classified outcome is durably committed and proves termination.
func (module *Module) Cancel(
	ctx context.Context,
	plan Plan,
	executor provider.Executor,
	permits scheduling.RemotePermitStore,
) (CancelResult, error) {
	if executor == nil || permits == nil {
		return CancelResult{}, fmt.Errorf("provider Executor and Remote Permit Store are required")
	}
	operation, err := plan.ProviderOperation()
	if err != nil {
		return CancelResult{}, err
	}
	permitRequest, err := plan.PermitRequestForActiveAttempt()
	if err != nil {
		return CancelResult{}, err
	}

	providerContext := module.providerContext(ctx, operation.Execution, "cancel")
	cancellation := executor.Cancel(channelpolicy.WithPolicy(provider.WithResponseRules(providerContext, operation.Execution.ResponseRules), operation.Execution.ProcessingPolicy), operation)
	if validationErr := cancellation.Validate(); validationErr != nil {
		cancellation = invalidCancellation(validationErr)
	}
	identities, err := module.newCommitIdentities()
	if err != nil {
		return CancelResult{Cancellation: cancellation}, err
	}
	now := module.clock.Now().UTC()
	commit := CancellationCommit{
		Plan:           plan,
		Cancellation:   cancellation,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		NextActionAt:   module.nextCancellationActionAt(now, cancellation),
		Now:            now,
	}
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	persistent, err := module.repository.CommitCancellation(persistContext, commit)
	cancel()
	if err != nil {
		return CancelResult{Cancellation: cancellation}, err
	}
	if persistent.ReleasePermits {
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		if releaseErr != nil {
			return CancelResult{Cancellation: cancellation, Persistent: persistent}, fmt.Errorf("release canceled provider permits: %w", releaseErr)
		}
	}
	return CancelResult{Cancellation: cancellation, Persistent: persistent}, nil
}

func (module *Module) Poll(
	ctx context.Context,
	plan Plan,
	executor provider.Executor,
	permits scheduling.RemotePermitStore,
) (PollResult, error) {
	if executor == nil || permits == nil {
		return PollResult{}, fmt.Errorf("provider Executor and Remote Permit Store are required")
	}
	operation, err := plan.ProviderOperation()
	if err != nil {
		return PollResult{}, err
	}
	permitRequest, err := plan.PermitRequestForActiveAttempt()
	if err != nil {
		return PollResult{}, err
	}
	providerContext := module.providerContext(ctx, operation.Execution, "poll")
	poll := executor.Poll(channelpolicy.WithPolicy(provider.WithResponseRules(providerContext, operation.Execution.ResponseRules), operation.Execution.ProcessingPolicy), operation)
	if validationErr := poll.Validate(); validationErr != nil {
		closeCompletionOutputs(poll.Completion)
		poll = invalidPoll(validationErr)
	}
	if poll.Disposition == provider.PollCompleted {
		if failure := plan.completionCountFailure(poll.Completion); failure != nil {
			closeCompletionOutputs(poll.Completion)
			poll = provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
		}
	}
	if poll.Disposition == provider.PollCompleted {
		completed, completionErr := module.processCompletion(ctx, plan, *poll.Completion, permits, permitRequest)
		return PollResult{Poll: poll, Completion: completed}, completionErr
	}
	identities, err := module.newCommitIdentities()
	if err != nil {
		return PollResult{Poll: poll}, err
	}
	now := module.clock.Now().UTC()
	commit := PollCommit{
		Plan:           plan,
		Poll:           poll,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		NextActionAt:   module.nextPollActionAt(now, poll),
		Now:            now,
	}
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	persistent, err := module.repository.CommitPoll(persistContext, commit)
	cancel()
	if err != nil {
		return PollResult{Poll: poll}, err
	}
	if persistent.ReleasePermits {
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		if releaseErr != nil {
			return PollResult{Poll: poll, Persistent: persistent}, fmt.Errorf("release terminal provider permits: %w", releaseErr)
		}
	}
	return PollResult{Poll: poll, Persistent: persistent}, nil
}

// Reconcile performs one evidence lookup for an existing Attempt. It never
// calls Submit. Provider evidence is persisted before terminal permits may be
// released, and uncertain evidence keeps both the Attempt and permits active.
func (module *Module) Reconcile(
	ctx context.Context,
	plan Plan,
	executor provider.Executor,
	permits scheduling.RemotePermitStore,
) (ReconcileResult, error) {
	if executor == nil || permits == nil {
		return ReconcileResult{}, fmt.Errorf("provider Executor and Remote Permit Store are required")
	}
	repository, ok := module.repository.(ReconcileRepository)
	if !ok {
		return ReconcileResult{}, ErrReconciliationUnavailable
	}
	request, err := plan.ProviderReconciliation()
	if err != nil {
		return ReconcileResult{}, err
	}
	permitRequest, err := plan.PermitRequestForActiveAttempt()
	if err != nil {
		return ReconcileResult{}, err
	}

	var reconciliation provider.Reconciliation
	if reconciler, supported := executor.(provider.EvidenceReconciler); supported {
		providerContext := module.providerContext(ctx, request.Execution, "reconcile")
		reconciliation = reconciler.Reconcile(channelpolicy.WithPolicy(provider.WithResponseRules(providerContext, request.Execution.ResponseRules), request.Execution.ProcessingPolicy), request)
	} else if request.Remote != nil {
		providerContext := module.providerContext(ctx, request.Execution, "reconcile")
		poll := executor.Poll(channelpolicy.WithPolicy(provider.WithResponseRules(providerContext, request.Execution.ResponseRules), request.Execution.ProcessingPolicy), provider.OperationContext{
			Execution: request.Execution,
			Remote:    *request.Remote,
		})
		reconciliation = provider.ReconciliationFromPoll(*request.Remote, poll)
	} else {
		reconciliation = provider.NewReviewRequired(
			"provider_reconciliation_lookup_unavailable",
			"provider Adapter cannot establish submission state without a Remote Operation ID",
		)
	}
	if reconciliation.Failure != nil && (!plan.Job.RetryAllowed(reconciliation.Failure.UpstreamStatus) ||
		plan.SubmitBudgetExhausted() && reconciliation.Disposition == provider.ReconciliationNotAccepted) {
		failure := *reconciliation.Failure
		failure.RetrySuppressed = true
		reconciliation.Failure = &failure
	}
	if validationErr := validateReconciliationForPlan(plan, reconciliation); validationErr != nil {
		closeCompletionOutputs(reconciliation.Completion)
		reconciliation = invalidReconciliation(validationErr)
	}
	if failure := plan.completionCountFailure(reconciliation.Completion); failure != nil {
		closeCompletionOutputs(reconciliation.Completion)
		reconciliation = provider.Reconciliation{Disposition: provider.ReconciliationFailed, Failure: failure}
	}
	reconciliation = module.boundedReconciliation(module.clock.Now().UTC(), plan, reconciliation)
	if reconciliation.Disposition == provider.ReconciliationCompleted {
		completed, completionErr := module.processCompletion(ctx, plan, *reconciliation.Completion, permits, permitRequest)
		return ReconcileResult{Reconciliation: reconciliation, Completion: completed}, completionErr
	}

	identities, err := module.newCommitIdentities()
	if err != nil {
		return ReconcileResult{Reconciliation: reconciliation}, err
	}
	now := module.clock.Now().UTC()
	commit := ReconciliationCommit{
		Plan:           plan,
		Reconciliation: reconciliation,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		NextActionAt:   module.nextReconciliationActionAt(now, plan, reconciliation),
		Now:            now,
	}
	if reconciliation.Disposition == provider.ReconciliationReviewRequired {
		commit.OutboxID = ""
	}
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	persistent, err := repository.CommitReconciliation(persistContext, commit)
	cancel()
	if err != nil {
		return ReconcileResult{Reconciliation: reconciliation}, err
	}
	if persistent.ReleasePermits {
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		if releaseErr != nil {
			return ReconcileResult{Reconciliation: reconciliation, Persistent: persistent}, fmt.Errorf("release reconciled provider permits: %w", releaseErr)
		}
	}
	return ReconcileResult{Reconciliation: reconciliation, Persistent: persistent}, nil
}

func validateReconciliationForPlan(plan Plan, reconciliation provider.Reconciliation) error {
	_, _, _, err := ReconciliationTransition(plan, reconciliation)
	if errors.Is(err, ErrCompletionTransferRequired) && reconciliation.Disposition == provider.ReconciliationCompleted {
		return nil
	}
	return err
}

func (module *Module) Finalize(ctx context.Context, plan Plan) (FinalizeResult, error) {
	finalizer, ok := module.repository.(FinalizerRepository)
	if !ok {
		return FinalizeResult{}, ErrFinalizationUnavailable
	}
	if err := plan.Validate(); err != nil {
		return FinalizeResult{}, err
	}
	if plan.Action != PlanFinalize || plan.Job.Status != job.StatusFinalizing ||
		plan.Attempt == nil || !plan.Attempt.Status.IsTerminal() {
		return FinalizeResult{}, fmt.Errorf("finalization requires a terminal Attempt and FINALIZING Job")
	}
	identities, err := module.newFinalizationIdentities()
	if err != nil {
		return FinalizeResult{}, err
	}
	now := module.clock.Now().UTC()
	request := FinalizeRequest{
		Plan:           plan,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,

		Now: now,
	}
	persistContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	result, err := finalizer.Finalize(persistContext, request)
	cancel()
	if err != nil {
		return FinalizeResult{}, err
	}
	if err := result.Validate(); err != nil {
		return FinalizeResult{}, fmt.Errorf("finalizer returned an invalid result: %w", err)
	}
	return result, nil
}

type finalizationIdentities struct {
	jobEvent     string
	attemptEvent string
}

func (module *Module) newFinalizationIdentities() (finalizationIdentities, error) {
	jobEvent, err := module.newRawID("evt")
	if err != nil {
		return finalizationIdentities{}, err
	}
	attemptEvent, err := module.newRawID("evt")
	if err != nil {
		return finalizationIdentities{}, err
	}
	return finalizationIdentities{jobEvent: jobEvent, attemptEvent: attemptEvent}, nil
}

func (module *Module) processCompletion(
	ctx context.Context,
	plan Plan,
	completion provider.Completion,
	permits scheduling.RemotePermitStore,
	permitRequest scheduling.PermitRequest,
) (*CompletionProcessingResult, error) {
	defer closeCompletionOutputs(&completion)
	if module.completion == nil {
		return nil, ErrCompletionTransferRequired
	}
	processed, err := module.completion.Process(ctx, plan, completion)
	if err != nil {
		if errors.Is(err, ErrCompletionTransferIrrecoverable) && processed.Plan.Job.ID != "" {
			failed, failureErr := module.closeFailedTransfer(ctx, processed.Plan, permits, permitRequest, err)
			if failureErr != nil {
				return nil, failureErr
			}
			return &failed, nil
		}
		return nil, err
	}
	if err := module.finishCompletion(ctx, processed, permits, permitRequest); err != nil {
		return &processed, err
	}
	return &processed, nil
}

// Transfer resumes Artifact publication after a Worker restart. The only
// external side effects allowed here are Object Store and PostgreSQL calls;
// provider access is deliberately absent from this method's dependencies.
func (module *Module) Transfer(
	ctx context.Context,
	plan Plan,
	permits scheduling.RemotePermitStore,
) (CompletionProcessingResult, error) {
	if permits == nil {
		return CompletionProcessingResult{}, fmt.Errorf("Remote Permit Store is required")
	}
	if err := plan.Validate(); err != nil {
		return CompletionProcessingResult{}, err
	}
	if plan.Action != PlanTransfer {
		return CompletionProcessingResult{}, fmt.Errorf("execution plan action %s cannot transfer Artifacts", plan.Action)
	}
	processor, ok := module.completion.(CompletionTransferProcessor)
	if !ok {
		return CompletionProcessingResult{}, ErrCompletionTransferRequired
	}
	permitRequest, err := plan.PermitRequestForActiveAttempt()
	if err != nil {
		return CompletionProcessingResult{}, err
	}
	processed, err := processor.Transfer(ctx, plan)
	if err != nil {
		transferDeadlineExceeded := !errors.Is(err, ErrStateConflict) &&
			!errors.Is(err, ErrWorkSuperseded) &&
			!strings.Contains(err.Error(), "can be recovered after") &&
			plan.Attempt != nil && !plan.Attempt.NextActionAt.IsZero() &&
			module.clock.Now().UTC().After(plan.Attempt.NextActionAt.Add(3*module.config.PersistenceTimeout))
		if errors.Is(err, ErrCompletionTransferIrrecoverable) || transferDeadlineExceeded {
			return module.closeFailedTransfer(ctx, plan, permits, permitRequest, err)
		}
		return CompletionProcessingResult{}, err
	}
	if err := module.finishCompletion(ctx, processed, permits, permitRequest); err != nil {
		return processed, err
	}
	return processed, nil
}

func (module *Module) closeFailedTransfer(ctx context.Context, plan Plan, permits scheduling.RemotePermitStore, permitRequest scheduling.PermitRequest, cause error) (CompletionProcessingResult, error) {
	repository, ok := module.repository.(CompletionTransferFailureRepository)
	if !ok {
		return CompletionProcessingResult{}, fmt.Errorf("commit irrecoverable Completion transfer failure: %w", ErrCompletionTransferIrrecoverable)
	}
	identities, identityErr := module.newCommitIdentities()
	if identityErr != nil {
		return CompletionProcessingResult{}, identityErr
	}
	failed, commitErr := repository.CommitCompletionTransferFailure(ctx, CompletionTransferFailureCommit{
		Plan:                   plan,
		OutputContractMismatch: errors.Is(cause, ErrImageOutputContract),
		Diagnostic:             transferFailureDiagnostic(cause),
		JobEventID:             identities.jobEvent,
		AttemptEventID:         identities.attemptEvent,
		OutboxID:               identities.outbox,
		Now:                    module.clock.Now().UTC(),
	})
	if commitErr != nil {
		return CompletionProcessingResult{}, commitErr
	}
	if err := failed.Validate(); err != nil {
		return CompletionProcessingResult{}, fmt.Errorf("Completion transfer failure repository returned an invalid result: %w", err)
	}
	if failed.ReleasePermits {
		releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
		releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
		releaseCancel()
		if releaseErr != nil {
			return CompletionProcessingResult{}, fmt.Errorf("release permits after irrecoverable Completion transfer: %w", releaseErr)
		}
	}
	return CompletionProcessingResult{Plan: failed.Plan, ReleasePermits: failed.ReleasePermits}, nil
}

func transferFailureDiagnostic(cause error) string {
	if cause == nil || errors.Is(cause, ErrImageOutputContract) {
		return ""
	}
	text := strings.TrimSpace(cause.Error())
	prefix := ErrCompletionTransferIrrecoverable.Error() + ": "
	text = strings.TrimPrefix(text, prefix)
	if text == "" || text == ErrCompletionTransferIrrecoverable.Error() {
		return ""
	}
	if len(text) > 512 {
		text = text[:512]
	}
	return text
}

func (module *Module) finishCompletion(
	ctx context.Context,
	processed CompletionProcessingResult,
	permits scheduling.RemotePermitStore,
	permitRequest scheduling.PermitRequest,
) error {
	if err := processed.Validate(); err != nil {
		return fmt.Errorf("Completion Processor returned an invalid durable result: %w", err)
	}
	releaseContext, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	releaseErr := permits.ReleasePermits(releaseContext, permitRequest)
	releaseCancel()
	if releaseErr != nil {
		return fmt.Errorf("release completed provider permits: %w", releaseErr)
	}
	return nil
}

func closeCompletionOutputs(completion *provider.Completion) {
	if completion == nil {
		return
	}
	for _, output := range completion.Outputs {
		if output.Inline != nil {
			_ = output.Inline.Close()
		}
	}
}

func (module *Module) nextActionAt(now time.Time, submission provider.Submission) time.Time {
	switch submission.Disposition {
	case provider.SubmissionAccepted:
		return now.Add(module.config.PollInterval)
	case provider.SubmissionAmbiguous:
		if submission.Remote == nil && submission.Failure != nil && submission.Failure.Stage == provider.ExchangeResponseCompleted {
			return now
		}
		return now.Add(module.config.ReconcileInterval)
	case provider.SubmissionNotSent, provider.SubmissionRejected:
		delay := module.config.MinimumRetryDelay
		if submission.Failure != nil && submission.Failure.RetryAfter > delay {
			delay = submission.Failure.RetryAfter
		}
		if submission.Failure != nil && (submission.Failure.RetrySuppressed || submission.Disposition == provider.SubmissionRejected && submission.Failure.Retry == provider.RetryNone) {
			return now
		}
		return now.Add(delay)
	default:
		return now.Add(module.config.ReconcileInterval)
	}
}

func (module *Module) nextPollActionAt(now time.Time, result provider.PollResult) time.Time {
	delay := module.config.PollInterval
	if result.RetryAfter > delay {
		delay = result.RetryAfter
	}
	if result.Failure != nil && result.Failure.RetryAfter > delay {
		delay = result.Failure.RetryAfter
	}
	if result.Disposition == provider.PollFailed {
		return now
	}
	if result.Disposition == provider.PollAmbiguous && delay < module.config.ReconcileInterval {
		delay = module.config.ReconcileInterval
	}
	return now.Add(delay)
}

func (module *Module) nextCancellationActionAt(now time.Time, result provider.Cancellation) time.Time {
	switch result.Disposition {
	case provider.CancellationConfirmed:
		return now
	case provider.CancellationNotSent:
		delay := module.config.MinimumRetryDelay
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		if result.Failure != nil && result.Failure.RetryAfter > delay {
			delay = result.Failure.RetryAfter
		}
		return now.Add(delay)
	case provider.CancellationAmbiguous:
		delay := module.config.ReconcileInterval
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		if result.Failure != nil && result.Failure.RetryAfter > delay {
			delay = result.Failure.RetryAfter
		}
		return now.Add(delay)
	default:
		delay := module.config.PollInterval
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		return now.Add(delay)
	}
}

func (module *Module) nextReconciliationActionAt(now time.Time, plan Plan, result provider.Reconciliation) time.Time {
	switch result.Disposition {
	case provider.ReconciliationAccepted, provider.ReconciliationPending:
		if plan.Job.CancelRequested {
			return now
		}
		delay := module.config.PollInterval
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		return now.Add(delay)
	case provider.ReconciliationNotAccepted:
		if plan.Job.CancelRequested || plan.SubmitBudgetExhausted() || !plan.Job.RetryAllowed(failureStatus(result.Failure)) {
			return now
		}
		delay := module.config.MinimumRetryDelay
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		if result.Failure != nil && result.Failure.RetryAfter > delay {
			delay = result.Failure.RetryAfter
		}
		return now.Add(delay)
	case provider.ReconciliationFailed, provider.ReconciliationCanceled:
		return now
	case provider.ReconciliationReviewRequired:
		return time.Time{}
	case provider.ReconciliationUnknown:
		delay := module.reconciliationBackoff(plan)
		if result.RetryAfter > delay {
			delay = result.RetryAfter
		}
		if result.Failure != nil && result.Failure.RetryAfter > delay {
			delay = result.Failure.RetryAfter
		}
		return minTime(now.Add(delay), module.reconciliationDeadline(plan))
	default:
		return now.Add(module.config.ReconcileInterval)
	}
}

// reconciliationBackoff is deterministic for one Attempt so repeated workers
// agree on timing while different Attempts receive a small spread that avoids
// a thundering herd after a provider or scheduler recovery.
func (module *Module) reconciliationBackoff(plan Plan) time.Duration {
	delay := module.config.ReconcileInterval
	for remaining := plan.Attempt.ReconciliationAttempts; remaining > 0 && delay < module.config.ReconcileMaximumInterval; remaining-- {
		if delay > module.config.ReconcileMaximumInterval/2 {
			delay = module.config.ReconcileMaximumInterval
			break
		}
		delay *= 2
	}
	if delay >= module.config.ReconcileMaximumInterval {
		return module.config.ReconcileMaximumInterval
	}
	window := delay / 10
	if window < time.Nanosecond {
		return delay
	}
	hash := uint64(1469598103934665603)
	for _, value := range []byte(plan.Attempt.ID) {
		hash ^= uint64(value)
		hash *= 1099511628211
	}
	hash ^= uint64(plan.Attempt.ReconciliationAttempts)
	hash *= 1099511628211
	jitter := time.Duration(hash % (uint64(window) + 1))
	if delay > module.config.ReconcileMaximumInterval-jitter {
		return module.config.ReconcileMaximumInterval
	}
	return delay + jitter
}

func invalidSubmission(cause error) provider.Submission {
	return provider.Submission{
		Disposition: provider.SubmissionAmbiguous,
		Failure: &provider.Failure{
			Class:     provider.FailureInternal,
			Code:      "invalid_provider_contract",
			Message:   cause.Error(),
			Retry:     provider.RetryReconcile,
			Liability: provider.LiabilityPossible,
			Stage:     provider.ExchangeRequestWriteStarted,
		},
	}
}

func invalidPoll(cause error) provider.PollResult {
	return provider.PollResult{
		Disposition: provider.PollAmbiguous,
		Failure: &provider.Failure{
			Class:     provider.FailureInternal,
			Code:      "invalid_provider_contract",
			Message:   cause.Error(),
			Retry:     provider.RetryReconcile,
			Liability: provider.LiabilityPossible,
			Stage:     provider.ExchangeResponseStarted,
		},
	}
}

func invalidCancellation(cause error) provider.Cancellation {
	return provider.Cancellation{
		Disposition: provider.CancellationAmbiguous,
		Failure: &provider.Failure{
			Class:     provider.FailureInternal,
			Code:      "invalid_provider_contract",
			Message:   cause.Error(),
			Retry:     provider.RetryReconcile,
			Liability: provider.LiabilityPossible,
			Stage:     provider.ExchangeRequestWriteStarted,
		},
	}
}

func invalidReconciliation(cause error) provider.Reconciliation {
	return provider.NewReviewRequired("invalid_provider_contract", cause.Error())
}

type prepareIdentities struct {
	attempt                         string
	jobEvent                        string
	attemptEvent                    string
	capabilityRejectionJobEvent     string
	capabilityRejectionAttemptEvent string
	outbox                          string
}

func (module *Module) newPrepareIdentities() (prepareIdentities, error) {
	var result prepareIdentities
	targets := []struct {
		prefix string
		value  *string
	}{
		{prefix: "att", value: &result.attempt},
		{prefix: "evt", value: &result.jobEvent},
		{prefix: "evt", value: &result.attemptEvent},
		{prefix: "evt", value: &result.capabilityRejectionJobEvent},
		{prefix: "evt", value: &result.capabilityRejectionAttemptEvent},
		{prefix: "out", value: &result.outbox},
	}
	for _, target := range targets {
		value, err := module.newRawID(target.prefix)
		if err != nil {
			return prepareIdentities{}, err
		}
		*target.value = value
	}
	return result, nil
}

type commitIdentities struct {
	jobEvent     string
	attemptEvent string
	outbox       string
}

func (module *Module) newCommitIdentities() (commitIdentities, error) {
	var result commitIdentities
	targets := []struct {
		prefix string
		value  *string
	}{
		{prefix: "evt", value: &result.jobEvent},
		{prefix: "evt", value: &result.attemptEvent},
		{prefix: "out", value: &result.outbox},
	}
	for _, target := range targets {
		value, err := module.newRawID(target.prefix)
		if err != nil {
			return commitIdentities{}, err
		}
		*target.value = value
	}
	return result, nil
}

func (module *Module) newRawID(prefix string) (string, error) {
	value, err := module.ids.New(prefix)
	if err != nil {
		return "", fmt.Errorf("generate %s identity: %w", prefix, err)
	}
	raw, found := strings.CutPrefix(value, prefix+"_")
	if !found || !canonicalULID(raw) {
		return "", fmt.Errorf("ID generator returned an invalid %s identity", prefix)
	}
	return raw, nil
}

// Uncertain submissions are never replayed. At the deadline the platform fails
// delivery and releases its local reservation, preserving possible supplier
// liability. This timeout is not evidence that the supplier stopped running.
func (module *Module) reconciliationDeadline(plan Plan) time.Time {
	start := plan.Attempt.SubmittedAt
	if start.IsZero() {
		start = plan.Attempt.CreatedAt
	}
	return start.Add(module.config.ReconcileTimeout)
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func (module *Module) boundedReconciliation(now time.Time, plan Plan, result provider.Reconciliation) provider.Reconciliation {
	if result.Disposition == provider.ReconciliationReviewRequired {
		// Waiting cannot recover a result the adapter has no way to look up.
		// Fail delivery without claiming the upstream stopped or replaying it.
		failure := *result.Failure
		if original := plan.Attempt.Failure; original != nil && original.Validate() == nil &&
			original.Liability != provider.LiabilityNone && original.Stage != provider.ExchangeBeforeRequestWrite {
			failure = *original
			if result.Failure.Liability == provider.LiabilityConfirmed {
				failure.Liability = provider.LiabilityConfirmed
			}
		}
		failure.Retry, failure.RetryAfter, failure.RetrySuppressed = provider.RetryNone, 0, true
		if failure.PublicStatus == 0 {
			failure.PublicStatus, failure.PublicMessage = 502, "The upstream result could not be recovered automatically; the request was not resubmitted"
		}
		result.Disposition, result.Failure, result.RetryAfter = provider.ReconciliationFailed, &failure, 0
		return result
	}
	if result.Disposition != provider.ReconciliationUnknown {
		return result
	}
	deadline := module.reconciliationDeadline(plan)
	if !now.Before(deadline) {
		failure := *result.Failure
		failure.Message = "Platform stopped waiting for an unconfirmed upstream result; the supplier may still be running or charge for this request. Cause: " + failure.Code + ": " + failure.Message
		failure.Code = "upstream_result_unconfirmed"
		failure.Retry, failure.RetryAfter, failure.RetrySuppressed = provider.RetryNone, 0, true
		failure.PublicStatus, failure.PublicMessage = 504, "The upstream result could not be confirmed before the deadline; the request was not resubmitted"
		result.Disposition, result.Failure, result.RetryAfter = provider.ReconciliationFailed, &failure, 0
		return result
	}
	return result
}
