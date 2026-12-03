package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestModuleSubmitAcceptedPersistsBeforeKeepingPermits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote: &provider.RemoteOperation{
			ID:                "remote-task-1",
			ProviderRequestID: "provider-request-1",
		},
	}}
	module := newTestModule(t, repository, clock)

	result, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if result.Submission.Disposition != provider.SubmissionAccepted {
		t.Fatalf("Submission disposition = %s", result.Submission.Disposition)
	}
	if executor.SubmissionCount() != 1 {
		t.Fatalf("provider submissions = %d, want 1", executor.SubmissionCount())
	}
	if permits.acquireCount != 2 || permits.releaseCount != 0 {
		t.Fatalf("permit calls = acquire:%d release:%d", permits.acquireCount, permits.releaseCount)
	}
	commit := repository.lastCommit()
	if commit.Submission.Disposition != provider.SubmissionAccepted {
		t.Fatalf("persisted disposition = %s", commit.Submission.Disposition)
	}
	if commit.Plan.Attempt.Status != attempt.StatusSubmitting || commit.Plan.Attempt.Version != 2 {
		t.Fatalf("persisted authorized Attempt = %+v", commit.Plan.Attempt)
	}
	if want := now.Add(2 * time.Second); !commit.NextActionAt.Equal(want) {
		t.Fatalf("next action = %s, want %s", commit.NextActionAt, want)
	}
}

func TestModuleSubmitNotSentReleasesAfterDurableOutcome(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	order := &callOrder{}
	repository := &recordingRepository{order: order, releaseResult: true}
	permits := &recordingPermits{order: order}
	executor := &recordingExecutor{
		order: order,
		submission: provider.Submission{
			Disposition: provider.SubmissionNotSent,
			Failure: &provider.Failure{
				Class:      provider.FailureTransport,
				Code:       "connect_failed",
				Retry:      provider.RetrySameAttempt,
				RetryAfter: 3 * time.Second,
				Liability:  provider.LiabilityNone,
				Stage:      provider.ExchangeBeforeRequestWrite,
			},
		},
	}
	module := newTestModule(t, repository, clock)

	result, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if !result.Persistent.ReleasePermits || permits.releaseCount != 1 {
		t.Fatalf("terminal permit release = result:%t calls:%d", result.Persistent.ReleasePermits, permits.releaseCount)
	}
	if want := []string{"plan", "acquire", "authorize", "acquire", "submit", "commit", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
	if want := now.Add(3 * time.Second); !repository.lastCommit().NextActionAt.Equal(want) {
		t.Fatalf("retry time = %s, want %s", repository.lastCommit().NextActionAt, want)
	}
}

func TestModuleSubmitPersistenceFailureRetainsPermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{commitErr: errors.New("database unavailable")}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote:      &provider.RemoteOperation{ID: "remote-task-1"},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err == nil || err.Error() != "database unavailable" {
		t.Fatalf("Submit() error = %v", err)
	}
	if permits.releaseCount != 0 {
		t.Fatalf("persistence failure released %d permit sets", permits.releaseCount)
	}
}

func TestModuleSubmitAuthorizationConflictRetainsExistingPermits(t *testing.T) {
	t.Parallel()

	conflict := errors.New("submit authorization conflict")
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{authorizeErr: conflict}
	permits := &recordingPermits{alreadyHeld: true}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote:      &provider.RemoteOperation{ID: "must-not-submit"},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if !errors.Is(err, conflict) {
		t.Fatalf("Submit() error = %v, want authorization conflict", err)
	}
	if executor.SubmissionCount() != 0 {
		t.Fatalf("provider submissions = %d, want 0", executor.SubmissionCount())
	}
	if permits.acquireCount != 1 || permits.releaseCount != 0 {
		t.Fatalf("existing permit calls = acquire:%d release:%d", permits.acquireCount, permits.releaseCount)
	}
}

func TestModuleSubmitAuthorizationConflictRetainsNewPermits(t *testing.T) {
	t.Parallel()

	conflict := errors.New("submit authorization conflict")
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	order := &callOrder{}
	repository := &recordingRepository{order: order, authorizeErr: conflict}
	permits := &recordingPermits{order: order}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote:      &provider.RemoteOperation{ID: "must-not-submit"},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if !errors.Is(err, conflict) {
		t.Fatalf("Submit() error = %v, want authorization conflict", err)
	}
	if executor.SubmissionCount() != 0 {
		t.Fatalf("provider submissions = %d, want 0", executor.SubmissionCount())
	}
	if permits.acquireCount != 1 || permits.releaseCount != 0 {
		t.Fatalf("new permit calls = acquire:%d release:%d", permits.acquireCount, permits.releaseCount)
	}
	if want := []string{"acquire", "authorize"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
}

func TestModuleSubmitEpochChangeAfterAuthorizationPreventsProviderCall(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{
		order:        order,
		acquireErrAt: 2,
		acquireErr:   scheduling.ErrSchedulerEpochNotReady,
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionAccepted,
		Remote:      &provider.RemoteOperation{ID: "must-not-submit"},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("Submit() error = %v, want epoch fence failure", err)
	}
	if executor.SubmissionCount() != 0 || permits.releaseCount != 0 {
		t.Fatalf("fence failure calls = provider:%d release:%d", executor.SubmissionCount(), permits.releaseCount)
	}
	if want := []string{"acquire", "authorize", "acquire"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
}

func TestModuleSubmitIdentityFailureDoesNotAcquirePermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	module, err := NewModule(repository, failingGenerator{}, clock, DefaultModuleConfig())
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	_, err = module.Submit(context.Background(), validSubmitPlan(), &providerfake.Executor{}, permits)
	if err == nil || err.Error() != "generate evt identity: identity source unavailable" {
		t.Fatalf("Submit() error = %v, want identity failure", err)
	}
	if permits.acquireCount != 0 || permits.releaseCount != 0 {
		t.Fatalf("identity failure permit calls = acquire:%d release:%d", permits.acquireCount, permits.releaseCount)
	}
}

func TestModuleCapabilityRejectionCommitsBeforePermitsOrProviderSubmit(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Capability: provider.UnsupportedCapability(
		"negative_prompt",
		"The selected Provider Route cannot encode a negative prompt losslessly",
	)}
	module := newTestModule(t, repository, clock)

	result, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if result.Capability == nil || result.Capability.Code != provider.UnsupportedProviderCapabilityCode ||
		result.Capability.Param != "negative_prompt" {
		t.Fatalf("capability rejection = %+v", result.Capability)
	}
	if result.Persistent.Plan.Action != PlanFinalize ||
		result.Persistent.Plan.Attempt.Status != attempt.StatusRejected ||
		result.Persistent.Plan.Job.Status != job.StatusFinalizing {
		t.Fatalf("persisted rejection = %+v", result.Persistent.Plan)
	}
	if executor.PlanCount() != 1 || executor.SubmissionCount() != 0 {
		t.Fatalf("provider calls = plans:%d submissions:%d", executor.PlanCount(), executor.SubmissionCount())
	}
	if permits.acquireCount != 0 || permits.releaseCount != 0 {
		t.Fatalf("permit calls = acquire:%d release:%d", permits.acquireCount, permits.releaseCount)
	}
	commit := repository.lastCapabilityCommit()
	if commit.Issue.Param != "negative_prompt" || !commit.Now.Equal(clock.Now()) {
		t.Fatalf("capability commit = %+v", commit)
	}
}

func TestModuleSubmitInvalidProviderContractBecomesAmbiguous(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionAccepted}}
	module := newTestModule(t, repository, clock)

	result, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if result.Submission.Disposition != provider.SubmissionAmbiguous {
		t.Fatalf("normalized disposition = %s", result.Submission.Disposition)
	}
	if result.Submission.Failure == nil || result.Submission.Failure.Retry != provider.RetryReconcile ||
		result.Submission.Failure.Liability != provider.LiabilityPossible {
		t.Fatalf("normalized failure = %+v", result.Submission.Failure)
	}
	if permits.releaseCount != 0 {
		t.Fatal("ambiguous provider contract released remote permits")
	}
}

func TestModuleSubmitCompletionFailsClosedUntilArtifactTransfer(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion: &provider.Completion{Outputs: []provider.OutputSource{{
			Kind:      provider.OutputSourceRemoteURL,
			MediaType: "image/png",
			URL:       "https://provider.invalid/output.png",
		}}},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if !errors.Is(err, ErrCompletionTransferRequired) {
		t.Fatalf("Submit() error = %v, want Artifact Transfer requirement", err)
	}
	if len(repository.commits) != 0 || permits.releaseCount != 0 {
		t.Fatalf("completion without transfer committed=%d released=%d", len(repository.commits), permits.releaseCount)
	}
}

func TestModuleCompletionProcessorCannotReleasePermitsBeforeFinalDurableState(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion: &provider.Completion{Outputs: []provider.OutputSource{{
			Kind:      provider.OutputSourceRemoteURL,
			MediaType: "image/png",
			URL:       "https://provider.invalid/output.png",
		}}},
	}}
	processor := completionProcessorFunc(func(_ context.Context, plan Plan, _ provider.Completion) (CompletionProcessingResult, error) {
		return CompletionProcessingResult{Plan: plan, ReleasePermits: true}, nil
	})
	module, err := NewModule(
		repository,
		idgen.NewULIDGenerator(clock),
		clock,
		DefaultModuleConfig(),
		WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	if _, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits); err == nil ||
		!strings.Contains(err.Error(), "invalid durable result") {
		t.Fatalf("Submit() error = %v, want invalid durable Completion", err)
	}
	if permits.releaseCount != 0 {
		t.Fatalf("invalid Completion released %d permit sets", permits.releaseCount)
	}
}

func TestModuleTransferResumesDurableCompletionWithoutProvider(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	plan := validTransferPlan()
	processor := &resumableCompletionProcessor{result: validCompletionResult(plan)}
	module, err := NewModule(
		repository,
		idgen.NewULIDGenerator(clock),
		clock,
		DefaultModuleConfig(),
		WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	result, err := module.Transfer(context.Background(), plan, permits)
	if err != nil {
		t.Fatalf("Transfer() error = %v", err)
	}
	if processor.transferCalls != 1 || permits.acquireCount != 0 || permits.releaseCount != 1 {
		t.Fatalf("Transfer calls = processor:%d acquire:%d release:%d", processor.transferCalls, permits.acquireCount, permits.releaseCount)
	}
	if result.Plan.Action != PlanFinalize || result.Plan.Attempt.Status != attempt.StatusSucceeded {
		t.Fatalf("Transfer() result = %+v", result)
	}
}

func TestModuleTransferClosesIrrecoverableStagingFailureAndReleasesPermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	processor := &resumableCompletionProcessor{err: fmt.Errorf("staging source missing: %w", ErrCompletionTransferIrrecoverable)}
	module, err := NewModule(
		repository,
		idgen.NewULIDGenerator(clock),
		clock,
		DefaultModuleConfig(),
		WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	result, err := module.Transfer(context.Background(), validTransferPlan(), permits)
	if err != nil {
		t.Fatalf("Transfer() error = %v", err)
	}
	if processor.transferCalls != 1 || permits.releaseCount != 1 {
		t.Fatalf("Transfer calls = processor:%d release:%d", processor.transferCalls, permits.releaseCount)
	}
	if len(repository.completionFailureCommits) != 1 {
		t.Fatalf("completion failure commits = %d, want 1", len(repository.completionFailureCommits))
	}
	if result.Plan.Action != PlanFinalize || result.Plan.Job.Status != job.StatusFinalizing || result.Plan.Attempt.Status != attempt.StatusFailed {
		t.Fatalf("Transfer() result = %+v", result)
	}
	if !result.ReleasePermits {
		t.Fatal("Transfer() did not report released permits")
	}
}

func TestModuleSubmitClosesIrrecoverableSourceStagingFailureImmediately(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	transferPlan := validTransferPlan()
	processor := completionProcessorFunc(func(context.Context, Plan, provider.Completion) (CompletionProcessingResult, error) {
		return CompletionProcessingResult{Plan: transferPlan}, fmt.Errorf("%w: fetch provider output URL: unexpected HTTP status 403", ErrCompletionTransferIrrecoverable)
	})
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted,
		Completion: &provider.Completion{
			Outputs: []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.com/dead.png"}},
		},
	}}
	module, err := NewModule(
		repository,
		idgen.NewULIDGenerator(clock),
		clock,
		DefaultModuleConfig(),
		WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	result, err := module.Submit(context.Background(), validSubmitPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Submit() error = %v, want immediate failed transfer closure", err)
	}
	if permits.releaseCount != 1 || len(repository.completionFailureCommits) != 1 {
		t.Fatalf("Submit() releaseCount=%d failureCommits=%d", permits.releaseCount, len(repository.completionFailureCommits))
	}
	if !strings.Contains(repository.completionFailureCommits[0].Diagnostic, "403") {
		t.Fatalf("Submit() diagnostic = %q, want 403 cause preserved", repository.completionFailureCommits[0].Diagnostic)
	}
	if result.Completion == nil || result.Completion.Plan.Action != PlanFinalize || result.Completion.Plan.Attempt.Status != attempt.StatusFailed {
		t.Fatalf("Submit() completion = %+v", result.Completion)
	}
}

func TestModulePollPendingPersistsAndRetainsPermits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{PollResult: provider.PollResult{
		Disposition: provider.PollPending,
		RetryAfter:  4 * time.Second,
	}}
	module := newTestModule(t, repository, clock)

	result, err := module.Poll(context.Background(), validPollPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if executor.PollCount() != 1 || permits.acquireCount != 0 || permits.releaseCount != 0 {
		t.Fatalf("Poll calls = provider:%d acquire:%d release:%d", executor.PollCount(), permits.acquireCount, permits.releaseCount)
	}
	commit := repository.lastPollCommit()
	if commit.Poll.Disposition != provider.PollPending {
		t.Fatalf("persisted Poll disposition = %s", commit.Poll.Disposition)
	}
	if want := now.Add(4 * time.Second); !commit.NextActionAt.Equal(want) {
		t.Fatalf("next Poll action = %s, want %s", commit.NextActionAt, want)
	}
	if result.Persistent.Plan.Action != PlanPoll {
		t.Fatalf("next execution action = %s, want %s", result.Persistent.Plan.Action, PlanPoll)
	}
}

func TestModulePollFailureReleasesOnlyAfterDurableOutcome(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	order := &callOrder{}
	repository := &recordingRepository{order: order, releaseResult: true}
	permits := &recordingPermits{order: order}
	executor := &recordingExecutor{order: order, poll: provider.PollResult{
		Disposition: provider.PollFailed,
		Failure: &provider.Failure{
			Class:     provider.FailureProvider,
			Code:      "generation_failed",
			Retry:     provider.RetryNone,
			Liability: provider.LiabilityConfirmed,
			Stage:     provider.ExchangeResponseCompleted,
		},
	}}
	module := newTestModule(t, repository, clock)

	result, err := module.Poll(context.Background(), validPollPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if !result.Persistent.ReleasePermits || permits.releaseCount != 1 {
		t.Fatalf("terminal permit release = result:%t calls:%d", result.Persistent.ReleasePermits, permits.releaseCount)
	}
	if want := []string{"poll", "commit_poll", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
	if !repository.lastPollCommit().NextActionAt.Equal(now) {
		t.Fatalf("terminal next action = %s, want %s", repository.lastPollCommit().NextActionAt, now)
	}
}

func TestModulePollInvalidProviderContractBecomesAmbiguous(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{PollResult: provider.PollResult{Disposition: provider.PollFailed}}
	module := newTestModule(t, repository, clock)

	result, err := module.Poll(context.Background(), validPollPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if result.Poll.Disposition != provider.PollAmbiguous || result.Poll.Failure == nil ||
		result.Poll.Failure.Retry != provider.RetryReconcile {
		t.Fatalf("normalized Poll = %+v", result.Poll)
	}
	if permits.releaseCount != 0 {
		t.Fatal("ambiguous Poll released remote permits")
	}
}

func TestModulePollCanceledPersistsBeforeReleasingPermits(t *testing.T) {
	t.Parallel()

	for _, persistenceFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("persistence_failure=%t", persistenceFails), func(t *testing.T) {
			now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
			order := &callOrder{}
			repository := &recordingRepository{order: order}
			if persistenceFails {
				repository.commitErr = errors.New("database unavailable")
			}
			permits := &recordingPermits{order: order}
			executor := &recordingExecutor{order: order, poll: provider.PollResult{
				Disposition: provider.PollFailed,
				Failure: &provider.Failure{
					Class:     provider.FailureCanceled,
					Code:      "task_canceled",
					Retry:     provider.RetryNone,
					Liability: provider.LiabilityConfirmed,
					Stage:     provider.ExchangeResponseCompleted,
				},
			}}
			module := newTestModule(t, repository, testkit.NewManualClock(now))

			result, err := module.Poll(context.Background(), validPollPlan(), executor, permits)
			wantOrder := []string{"poll", "commit_poll"}
			if persistenceFails {
				if !errors.Is(err, repository.commitErr) || permits.releaseCount != 0 {
					t.Fatalf("failed persistence: error=%v releases=%d", err, permits.releaseCount)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if result.Persistent.Plan.Attempt.Status != attempt.StatusCanceled ||
					result.Persistent.Plan.Job.Status != job.StatusFinalizing ||
					result.Persistent.Plan.Action != PlanFinalize ||
					!result.Persistent.ReleasePermits || permits.releaseCount != 1 {
					t.Fatalf("canceled Poll = %+v, releases=%d", result, permits.releaseCount)
				}
				wantOrder = append(wantOrder, "release")
			}
			if !reflect.DeepEqual(order.values(), wantOrder) || permits.acquireCount != 0 {
				t.Fatalf("call order = %v, want %v; acquisitions=%d", order.values(), wantOrder, permits.acquireCount)
			}
			if !repository.lastPollCommit().NextActionAt.Equal(now) {
				t.Fatalf("terminal action was not scheduled immediately")
			}
		})
	}
}

func TestModulePollCompletionFailsClosedAndClosesInlineOutput(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	stream := &trackingReadCloser{Reader: strings.NewReader("png")}
	executor := &providerfake.Executor{PollResult: provider.PollResult{
		Disposition: provider.PollCompleted,
		Completion: &provider.Completion{Outputs: []provider.OutputSource{{
			Kind:      provider.OutputSourceInline,
			MediaType: "image/png",
			Inline:    stream,
		}}},
	}}
	module := newTestModule(t, repository, clock)

	_, err := module.Poll(context.Background(), validPollPlan(), executor, permits)
	if !errors.Is(err, ErrCompletionTransferRequired) {
		t.Fatalf("Poll() error = %v, want Artifact Transfer requirement", err)
	}
	if !stream.closed {
		t.Fatal("inline provider output was not closed")
	}
	if len(repository.pollCommits) != 0 || permits.releaseCount != 0 {
		t.Fatalf("completion without transfer committed=%d released=%d", len(repository.pollCommits), permits.releaseCount)
	}
}

func TestModuleCancelConfirmedPersistsBeforeReleasingPermits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{order: order}
	executor := &recordingExecutor{
		order:        order,
		cancellation: provider.Cancellation{Disposition: provider.CancellationConfirmed},
	}
	module := newTestModule(t, repository, clock)

	result, err := module.Cancel(context.Background(), validCancelPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	if result.Cancellation.Disposition != provider.CancellationConfirmed ||
		!result.Persistent.ReleasePermits || permits.releaseCount != 1 {
		t.Fatalf("Cancel() result = %#v, releases = %d", result, permits.releaseCount)
	}
	if want := []string{"cancel", "commit_cancel", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
	commit := repository.lastCancellationCommit()
	if !commit.NextActionAt.Equal(now) {
		t.Fatalf("confirmed cancellation next action = %s, want %s", commit.NextActionAt, now)
	}
}

func TestModuleCancelAmbiguousRetainsPermitsForReconciliation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Cancellation: provider.Cancellation{
		Disposition: provider.CancellationAmbiguous,
		Failure: &provider.Failure{
			Class:     provider.FailureTransport,
			Code:      "cancel_response_lost",
			Retry:     provider.RetryReconcile,
			Liability: provider.LiabilityPossible,
			Stage:     provider.ExchangeRequestWriteStarted,
		},
	}}
	module := newTestModule(t, repository, clock)

	result, err := module.Cancel(context.Background(), validCancelPlan(), executor, permits)
	if err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	if result.Persistent.ReleasePermits || permits.releaseCount != 0 {
		t.Fatalf("ambiguous cancellation released permits: result=%t calls=%d", result.Persistent.ReleasePermits, permits.releaseCount)
	}
	if result.Persistent.Plan.Action != PlanReconcile || result.Persistent.Plan.Attempt.Status != attempt.StatusAmbiguous {
		t.Fatalf("ambiguous cancellation plan = %#v", result.Persistent.Plan)
	}
	if want := now.Add(DefaultModuleConfig().ReconcileInterval); !repository.lastCancellationCommit().NextActionAt.Equal(want) {
		t.Fatalf("reconciliation time = %s, want %s", repository.lastCancellationCommit().NextActionAt, want)
	}
}

func TestModuleUnconfirmedCancellationResumesPollAndRetainsPermits(t *testing.T) {
	t.Parallel()

	for _, disposition := range []provider.CancellationDisposition{
		provider.CancellationRequested, provider.CancellationNotSupported, provider.CancellationTooLate,
	} {
		t.Run(string(disposition), func(t *testing.T) {
			now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
			order := &callOrder{}
			repository := &recordingRepository{order: order}
			permits := &recordingPermits{order: order}
			retryAfter := DefaultModuleConfig().PollInterval + time.Second
			executor := &recordingExecutor{order: order, cancellation: provider.Cancellation{
				Disposition: disposition,
				RetryAfter:  retryAfter,
			}}
			module := newTestModule(t, repository, testkit.NewManualClock(now))

			result, err := module.Cancel(context.Background(), validCancelPlan(), executor, permits)
			if err != nil {
				t.Fatal(err)
			}
			if result.Persistent.ReleasePermits || permits.releaseCount != 0 || permits.acquireCount != 0 {
				t.Fatalf("unconfirmed cancellation changed permits: result=%t acquire=%d release=%d", result.Persistent.ReleasePermits, permits.acquireCount, permits.releaseCount)
			}
			if result.Persistent.Plan.Action != PlanPoll ||
				result.Persistent.Plan.Attempt.Status != attempt.StatusAccepted ||
				result.Persistent.Plan.Job.Status != job.StatusProviderPending ||
				result.Persistent.Plan.Attempt.RemoteOperationID != "remote-task-1" {
				t.Fatalf("cancellation did not resume existing task: %+v", result.Persistent.Plan)
			}
			if !repository.lastCancellationCommit().NextActionAt.Equal(now.Add(retryAfter)) {
				t.Fatalf("next poll ignored upstream retry delay")
			}
			if want := []string{"cancel", "commit_cancel"}; !reflect.DeepEqual(order.values(), want) {
				t.Fatalf("call order = %v, want %v", order.values(), want)
			}
		})
	}
}

func TestModuleCancelPersistenceFailureRetainsPermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{commitErr: errors.New("database unavailable")}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Cancellation: provider.Cancellation{Disposition: provider.CancellationConfirmed}}
	module := newTestModule(t, repository, clock)

	_, err := module.Cancel(context.Background(), validCancelPlan(), executor, permits)
	if err == nil {
		t.Fatal("Cancel() unexpectedly succeeded")
	}
	if permits.releaseCount != 0 {
		t.Fatal("cancellation persistence failure released remote permits")
	}
}

func TestModuleReconcileFallsBackToPollWithoutSubmitting(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{order: order}
	executor := &recordingExecutor{
		order: order,
		poll:  provider.PollResult{Disposition: provider.PollPending, RetryAfter: 4 * time.Second},
	}
	module := newTestModule(t, repository, clock)

	result, err := module.Reconcile(context.Background(), validReconcilePlan(), executor, permits)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.Reconciliation.Disposition != provider.ReconciliationPending || result.Persistent.ReleasePermits {
		t.Fatalf("Reconcile() result = %#v", result)
	}
	if want := []string{"poll", "commit_reconcile"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
	if permits.acquireCount != 0 || permits.releaseCount != 0 {
		t.Fatalf("reconciliation changed permits: acquire=%d release=%d", permits.acquireCount, permits.releaseCount)
	}
	if want := now.Add(4 * time.Second); !repository.lastReconciliationCommit().NextActionAt.Equal(want) {
		t.Fatalf("next action = %s, want %s", repository.lastReconciliationCommit().NextActionAt, want)
	}
}

func TestModuleReconcileExpiredUnknownFailsWithoutResubmitting(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{order: order}
	executor := &recordingExecutor{order: order}
	module := newTestModule(t, repository, clock)
	plan := validReconcilePlan()
	plan.Job.Status = job.StatusRunning
	plan.Attempt.Status = attempt.StatusSubmitting
	plan.Attempt.RemoteOperationID = ""

	result, err := module.Reconcile(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.Reconciliation.Disposition != provider.ReconciliationFailed ||
		result.Persistent.Plan.Attempt.Status != attempt.StatusFailed ||
		result.Persistent.Plan.Job.Status != job.StatusFinalizing ||
		result.Persistent.Plan.Action != PlanFinalize ||
		result.Persistent.NextActionAt.IsZero() || !result.Persistent.ReleasePermits {
		t.Fatalf("Reconcile() result = %#v", result)
	}
	commit := repository.lastReconciliationCommit()
	if commit.OutboxID == "" || commit.NextActionAt.IsZero() {
		t.Fatalf("failed delivery was not scheduled for finalization: %+v", commit)
	}
	if want := []string{"commit_reconcile", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("provider was called or commit missing: calls=%v", order.values())
	}
}

func TestReconciliationBackoffIsBoundedDeterministicAndHonorsProviderDelay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	module := newTestModule(t, &recordingRepository{}, testkit.NewManualClock(now))
	result := provider.Reconciliation{
		Disposition: provider.ReconciliationUnknown,
		Failure: &provider.Failure{
			Class:     provider.FailureTransport,
			Code:      "lookup_timeout",
			Retry:     provider.RetryReconcile,
			Liability: provider.LiabilityPossible,
			Stage:     provider.ExchangeRequestWriteStarted,
		},
	}
	plan := validReconcilePlan()
	plan.Attempt.SubmittedAt = now

	first := module.nextReconciliationActionAt(now, plan, result).Sub(now)
	if first < module.config.ReconcileInterval || first > module.config.ReconcileInterval+module.config.ReconcileInterval/10 {
		t.Fatalf("first reconciliation delay = %s", first)
	}
	if repeated := module.nextReconciliationActionAt(now, plan, result).Sub(now); repeated != first {
		t.Fatalf("deterministic delay changed from %s to %s", first, repeated)
	}
	plan.Attempt.ReconciliationAttempts = 1
	second := module.nextReconciliationActionAt(now, plan, result).Sub(now)
	base := 2 * module.config.ReconcileInterval
	if second < base || second > base+base/10 {
		t.Fatalf("second reconciliation delay = %s", second)
	}
	plan.Attempt.ReconciliationAttempts = 100
	if capped := module.nextReconciliationActionAt(now, plan, result).Sub(now); capped != module.config.ReconcileMaximumInterval {
		t.Fatalf("capped reconciliation delay = %s, want %s", capped, module.config.ReconcileMaximumInterval)
	}
	result.RetryAfter = 2 * module.config.ReconcileMaximumInterval
	if delayed := module.nextReconciliationActionAt(now, plan, result).Sub(now); delayed != result.RetryAfter {
		t.Fatalf("provider-directed delay = %s, want %s", delayed, result.RetryAfter)
	}
	if parked := module.nextReconciliationActionAt(now, plan, provider.NewReviewRequired("manual", "operator decision required")); !parked.IsZero() {
		t.Fatalf("review-required reconciliation scheduled at %s", parked)
	}
}

func TestReconciliationCommitRequiresParkedReviewAndScheduledUnknown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	base := ReconciliationCommit{
		Plan:           validReconcilePlan(),
		Reconciliation: provider.NewReviewRequired("manual", "operator decision required"),
		JobEventID:     testIDs[6],
		AttemptEventID: testIDs[7],
		Now:            now,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("parked review Validate() error = %v", err)
	}
	invalidReview := base
	invalidReview.OutboxID = testIDs[5]
	invalidReview.NextActionAt = now.Add(time.Second)
	if err := invalidReview.Validate(); err == nil {
		t.Fatal("review reconciliation accepted an automatic Outbox")
	}
	unknown := base
	unknown.Reconciliation.Disposition = provider.ReconciliationUnknown
	if err := unknown.Validate(); err == nil {
		t.Fatal("unknown reconciliation accepted no Outbox")
	}
	unknown.OutboxID = testIDs[5]
	unknown.NextActionAt = now.Add(time.Second)
	if err := unknown.Validate(); err != nil {
		t.Fatalf("scheduled unknown Validate() error = %v", err)
	}
}

func TestModuleResumeProviderReviewBuildsAuditedRequest(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	repository := &recordingRepository{reviewResult: ProviderReviewResumeResult{
		JobID:          testIDs[0],
		AttemptID:      testIDs[5],
		JobStatus:      job.StatusReconciling,
		AttemptStatus:  attempt.StatusAmbiguous,
		JobVersion:     8,
		AttemptVersion: 9,
		ResumedAt:      now,
	}}
	module := newTestModule(t, repository, testkit.NewManualClock(now))

	result, err := module.ResumeProviderReview(context.Background(), testIDs[1], testIDs[0], "operator-1", "adapter lookup repaired")
	if err != nil {
		t.Fatalf("ResumeProviderReview() error = %v", err)
	}
	if result != repository.reviewResult {
		t.Fatalf("ResumeProviderReview() result = %+v", result)
	}
	request := repository.lastReviewResume()
	if request.TenantID != testIDs[1] || request.JobID != testIDs[0] ||
		request.Actor != "operator-1" || request.Reason != "adapter lookup repaired" ||
		request.Priority != scheduling.MinimumPriority || !request.Now.Equal(now) ||
		!canonicalULID(request.JobEventID) || !canonicalULID(request.AttemptEventID) || !canonicalULID(request.OutboxID) {
		t.Fatalf("Provider Review resume request = %+v", request)
	}
}

func TestModuleReconcileNotAcceptedPersistsBeforeReleasingPermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{order: order}
	executor := &recordingReconciler{
		recordingExecutor: recordingExecutor{order: order},
		reconciliation: provider.Reconciliation{
			Disposition: provider.ReconciliationNotAccepted,
			Failure: &provider.Failure{
				Class:     provider.FailureProvider,
				Code:      "submission_not_found",
				Retry:     provider.RetrySameAttempt,
				Liability: provider.LiabilityNone,
				Stage:     provider.ExchangeResponseCompleted,
			},
		},
	}
	module := newTestModule(t, repository, clock)
	plan := validReconcilePlan()
	plan.Job.Status = job.StatusRunning
	plan.Attempt.Status = attempt.StatusSubmitting
	plan.Attempt.RemoteOperationID = ""

	result, err := module.Reconcile(context.Background(), plan, executor, permits)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if !result.Persistent.ReleasePermits || result.Persistent.Plan.Action != PlanSubmit ||
		result.Persistent.Plan.Attempt.Status != attempt.StatusSubmitRetryWait {
		t.Fatalf("Reconcile() result = %#v", result)
	}
	if want := []string{"reconcile", "commit_reconcile", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
}

func TestModuleReconcilePersistenceFailureRetainsPermits(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC))
	repository := &recordingRepository{commitErr: errors.New("database unavailable")}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Reconciliation: provider.Reconciliation{
		Disposition: provider.ReconciliationCanceled,
		Remote:      &provider.RemoteOperation{ID: "remote-task-1"},
	}}
	module := newTestModule(t, repository, clock)

	if _, err := module.Reconcile(context.Background(), validReconcilePlan(), executor, permits); err == nil {
		t.Fatal("Reconcile() unexpectedly succeeded")
	}
	if permits.releaseCount != 0 {
		t.Fatal("reconciliation persistence failure released remote permits")
	}
	if executor.SubmissionCount() != 0 {
		t.Fatal("reconciliation called Submit")
	}
}

func TestModuleReconcileCanceledPersistsBeforeReleasingPermits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	order := &callOrder{}
	repository := &recordingRepository{order: order}
	permits := &recordingPermits{order: order}
	executor := &recordingReconciler{
		recordingExecutor: recordingExecutor{order: order},
		reconciliation: provider.Reconciliation{
			Disposition: provider.ReconciliationCanceled,
			Remote:      &provider.RemoteOperation{ID: "remote-task-1"},
		},
	}
	module := newTestModule(t, repository, testkit.NewManualClock(now))

	result, err := module.Reconcile(context.Background(), validReconcilePlan(), executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if result.Persistent.Plan.Attempt.Status != attempt.StatusCanceled ||
		result.Persistent.Plan.Job.Status != job.StatusFinalizing ||
		result.Persistent.Plan.Action != PlanFinalize ||
		!result.Persistent.ReleasePermits || permits.releaseCount != 1 || permits.acquireCount != 0 {
		t.Fatalf("canceled reconciliation = %+v, acquire=%d release=%d", result, permits.acquireCount, permits.releaseCount)
	}
	if want := []string{"reconcile", "commit_reconcile", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("call order = %v, want %v", order.values(), want)
	}
	if !repository.lastReconciliationCommit().NextActionAt.Equal(now) {
		t.Fatal("canceled reconciliation did not schedule finalization immediately")
	}
}

func TestModuleReconcileCompletionUsesArtifactProcessor(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	repository := &recordingRepository{}
	permits := &recordingPermits{}
	executor := &providerfake.Executor{Reconciliation: provider.Reconciliation{
		Disposition: provider.ReconciliationCompleted,
		Remote:      &provider.RemoteOperation{ID: "remote-task-1"},
		Completion: &provider.Completion{Outputs: []provider.OutputSource{{
			Kind:      provider.OutputSourceRemoteURL,
			MediaType: "image/png",
			URL:       "https://provider.invalid/output.png",
		}}},
	}}
	processorCalled := false
	processor := completionProcessorFunc(func(_ context.Context, plan Plan, _ provider.Completion) (CompletionProcessingResult, error) {
		processorCalled = true
		processed := clonePlan(plan)
		processed.Action = PlanFinalize
		processed.Job.Status = job.StatusFinalizing
		processed.Job.Version++
		processed.Job.UpdatedAt = now
		processed.Attempt.Status = attempt.StatusSucceeded
		processed.Attempt.Version++
		processed.Attempt.TerminalAt = now
		processed.Attempt.UpdatedAt = now
		return CompletionProcessingResult{
			Plan: processed,
			Result: media.Result{Artifacts: []media.ArtifactResult{{
				ArtifactID: testIDs[7],
				MediaType:  "image/png",
				Width:      1024,
				Height:     1024,
				SizeBytes:  128,
			}}},
			ReleasePermits: true,
		}, nil
	})
	module, err := NewModule(repository, idgen.NewULIDGenerator(clock), clock, DefaultModuleConfig(), WithCompletionProcessor(processor))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	result, err := module.Reconcile(context.Background(), validReconcilePlan(), executor, permits)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if !processorCalled || result.Completion == nil || permits.releaseCount != 1 || len(repository.reconcileCommits) != 0 {
		t.Fatalf("completion path: called=%t result=%#v releases=%d commits=%d", processorCalled, result.Completion, permits.releaseCount, len(repository.reconcileCommits))
	}
	if executor.SubmissionCount() != 0 {
		t.Fatal("completed reconciliation called Submit")
	}
}

func TestReconciliationTransitionHonorsCancellationIntent(t *testing.T) {
	t.Parallel()

	plan := validReconcilePlan()
	plan.Job.Status = job.StatusCancelRequested
	plan.Job.CancelRequested = true
	plan.Attempt.Status = attempt.StatusSubmitting
	plan.Attempt.RemoteOperationID = ""
	accepted := provider.Reconciliation{
		Disposition: provider.ReconciliationAccepted,
		Remote:      &provider.RemoteOperation{ID: "remote-task-1"},
	}
	attemptStatus, jobStatus, release, err := ReconciliationTransition(plan, accepted)
	if err != nil {
		t.Fatalf("accepted transition error = %v", err)
	}
	if attemptStatus != attempt.StatusCancelRequested || jobStatus != job.StatusCancelRequested || release {
		t.Fatalf("accepted cancellation transition = %s/%s release=%t", attemptStatus, jobStatus, release)
	}

	notAccepted := provider.Reconciliation{
		Disposition: provider.ReconciliationNotAccepted,
		Failure: &provider.Failure{
			Class:     provider.FailureProvider,
			Code:      "submission_not_found",
			Retry:     provider.RetrySameAttempt,
			Liability: provider.LiabilityNone,
			Stage:     provider.ExchangeResponseCompleted,
		},
	}
	attemptStatus, jobStatus, release, err = ReconciliationTransition(plan, notAccepted)
	if err != nil {
		t.Fatalf("not-accepted transition error = %v", err)
	}
	if attemptStatus != attempt.StatusCanceled || jobStatus != job.StatusFinalizing || !release {
		t.Fatalf("not-accepted cancellation transition = %s/%s release=%t", attemptStatus, jobStatus, release)
	}
}

func TestPlanPermitRequestFreezesEveryRemoteDimension(t *testing.T) {
	t.Parallel()

	plan := validSubmitPlan()
	request, err := plan.PermitRequest()
	if err != nil {
		t.Fatalf("PermitRequest() error = %v", err)
	}
	if len(request.Permits) != 3 {
		t.Fatalf("permit dimensions = %d, want 3", len(request.Permits))
	}
	want := map[scheduling.PermitScope]int{
		scheduling.PermitScopePublicModel:  0,
		scheduling.PermitScopeChannelModel: 0,
		scheduling.PermitScopeChannel:      3,
	}
	for _, permit := range request.Permits {
		if permit.Limit != want[permit.Scope] {
			t.Fatalf("permit %s limit = %d, want %d", permit.Scope, permit.Limit, want[permit.Scope])
		}
	}
}

func newTestModule(t *testing.T, repository Repository, clock *testkit.ManualClock) *Module {
	t.Helper()
	module, err := NewModule(repository, idgen.NewULIDGenerator(clock), clock, DefaultModuleConfig())
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func validSubmitPlan() Plan {
	now := time.Date(2026, 8, 30, 11, 0, 0, 0, time.UTC)
	jobID := testIDs[0]
	attemptID := testIDs[5]
	retentionHours := 0
	return Plan{
		Action:   PlanSubmit,
		Priority: 1,
		Job: JobSnapshot{
			ID:          jobID,
			TenantID:    testIDs[1],
			ClientKeyID: testIDs[2],

			PublicModelID:      testIDs[3],
			ModelRevisionID:    testIDs[4],
			SchedulingDomainID: "m2a:{img:000}",
			Status:             job.StatusRunning,
			Version:            2,

			PartialOutputPolicy: media.PartialRequireAll,
			ExpectedOutputs:     1,
			CreatedAt:           now,
			UpdatedAt:           now,
			Request: media.Request{
				RequestID:     "req_test",
				Kind:          media.KindImage,
				Operation:     media.OperationGenerate,
				PublicModelID: "image-pro",
				Prompt:        "durable image",
				Output:        media.OutputOptions{Count: 1},
			},
		},
		Attempt: &AttemptSnapshot{
			ID:                     attemptID,
			JobID:                  jobID,
			Sequence:               1,
			Status:                 attempt.StatusCreated,
			Version:                1,
			ProviderIdempotencyKey: "m2a-attempt-" + attemptID,
			NextActionAt:           now,
			CreatedAt:              now,
			UpdatedAt:              now,
			Route: RouteSnapshot{
				Protocol:        "FAKE",
				ChannelID:       testIDs[6],
				CredentialID:    testIDs[7],
				UpstreamModelID: "fake-image-v1",
				AdapterRevision: "fake/v1",
				ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{
					ReferenceTransport: "AUTO", Delivery: "FORCE_URL", OutputFormat: "NONE",
					Storage: "LOCAL", UploadTimeoutSeconds: 30,
					OutputSaveMode: channelpolicy.SaveManaged, OutputRetentionHours: &retentionHours, ArtifactURLTTLSeconds: 900,
				}},

				MaxChannelRemoteOperations: 3,
			},
		},
	}
}

func validPollPlan() Plan {
	plan := validSubmitPlan()
	plan.Action = PlanPoll
	plan.Job.Status = job.StatusProviderPending
	plan.Job.Version = 3
	plan.Attempt.Status = attempt.StatusAccepted
	plan.Attempt.Version = 3
	plan.Attempt.RemoteOperationID = "remote-task-1"
	return plan
}

func validTransferPlan() Plan {
	plan := validPollPlan()
	plan.Action = PlanTransfer
	plan.Job.Status = job.StatusStoringArtifacts
	plan.Job.Version = 4
	plan.Attempt.Status = attempt.StatusCompletionPending
	plan.Attempt.Version = 4
	return plan
}

func validCompletionResult(source Plan) CompletionProcessingResult {
	plan := clonePlan(source)
	plan.Action = PlanFinalize
	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version++
	plan.Attempt.Status = attempt.StatusSucceeded
	plan.Attempt.Version++
	plan.Attempt.TerminalAt = plan.Job.UpdatedAt.Add(time.Second)
	return CompletionProcessingResult{
		Plan: plan,
		Result: media.Result{Artifacts: []media.ArtifactResult{{
			ArtifactID: testIDs[7],
			MediaType:  "image/png",
			Width:      4,
			Height:     3,
			SizeBytes:  128,
		}}},
		ReleasePermits: true,
	}
}

func validCancelPlan() Plan {
	plan := validPollPlan()
	plan.Action = PlanCancel
	plan.Job.Status = job.StatusCancelRequested
	plan.Job.Version = 4
	plan.Job.CancelRequested = true
	plan.Attempt.Status = attempt.StatusCancelRequested
	plan.Attempt.Version = 4
	return plan
}

func validReconcilePlan() Plan {
	plan := validPollPlan()
	plan.Action = PlanReconcile
	plan.Job.Status = job.StatusReconciling
	plan.Job.Version = 4
	plan.Attempt.Status = attempt.StatusAmbiguous
	plan.Attempt.Version = 4
	return plan
}

var testIDs = [...]string{
	"01J6FH8K9M7N2Q4R6S8T0V1W3X",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Y",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	"01J6FH8K9M7N2Q4R6S8T0V1W30",
	"01J6FH8K9M7N2Q4R6S8T0V1W31",
	"01J6FH8K9M7N2Q4R6S8T0V1W32",
	"01J6FH8K9M7N2Q4R6S8T0V1W33",
	"01J6FH8K9M7N2Q4R6S8T0V1W34",
}

type recordingRepository struct {
	mu                       sync.Mutex
	order                    *callOrder
	releaseResult            bool
	authorizeErr             error
	commitErr                error
	commits                  []SubmissionCommit
	capabilityCommits        []CapabilityRejectionCommit
	pollCommits              []PollCommit
	cancelCommits            []CancellationCommit
	reconcileCommits         []ReconciliationCommit
	completionFailureCommits []CompletionTransferFailureCommit
	reviewResumes            []ProviderReviewResume
	reviewResult             ProviderReviewResumeResult
}

func (repository *recordingRepository) CommitCapabilityRejection(
	_ context.Context,
	commit CapabilityRejectionCommit,
) (SubmissionResult, error) {
	repository.mu.Lock()
	repository.capabilityCommits = append(repository.capabilityCommits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return SubmissionResult{}, repository.commitErr
	}
	plan := clonePlan(commit.Plan)
	plan.Action = PlanFinalize
	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version++
	plan.Job.UpdatedAt = commit.Now
	plan.Attempt.Status = attempt.StatusRejected
	plan.Attempt.Version++
	plan.Attempt.NextActionAt = commit.Now
	plan.Attempt.TerminalAt = commit.Now
	plan.Attempt.UpdatedAt = commit.Now
	return SubmissionResult{Plan: plan, NextActionAt: commit.Now}, nil
}

func (repository *recordingRepository) CommitCompletionTransferFailure(
	_ context.Context,
	commit CompletionTransferFailureCommit,
) (CompletionTransferFailureResult, error) {
	repository.mu.Lock()
	repository.completionFailureCommits = append(repository.completionFailureCommits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return CompletionTransferFailureResult{}, repository.commitErr
	}
	plan := clonePlan(commit.Plan)
	plan.Action = PlanFinalize
	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version++
	plan.Job.UpdatedAt = commit.Now
	plan.Attempt.Status = attempt.StatusFailed
	plan.Attempt.Version++
	plan.Attempt.NextActionAt = commit.Now
	plan.Attempt.TerminalAt = commit.Now
	plan.Attempt.UpdatedAt = commit.Now
	return CompletionTransferFailureResult{Plan: plan, ReleasePermits: true}, nil
}

func (repository *recordingRepository) Prepare(context.Context, PrepareRequest) (Plan, error) {
	return Plan{}, errors.New("unexpected Prepare call")
}

func (repository *recordingRepository) AuthorizeSubmit(_ context.Context, authorization SubmitAuthorization) (Plan, error) {
	if repository.order != nil {
		repository.order.add("authorize")
	}
	if repository.authorizeErr != nil {
		return Plan{}, repository.authorizeErr
	}
	plan := clonePlan(authorization.Plan)
	plan.Attempt.Status = attempt.StatusSubmitting
	plan.Attempt.Version++
	plan.Attempt.SubmittedAt = authorization.Now
	plan.Attempt.UpdatedAt = authorization.Now
	return plan, nil
}

func (repository *recordingRepository) CommitSubmission(_ context.Context, commit SubmissionCommit) (SubmissionResult, error) {
	if repository.order != nil {
		repository.order.add("commit")
	}
	repository.mu.Lock()
	repository.commits = append(repository.commits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return SubmissionResult{}, repository.commitErr
	}
	return SubmissionResult{Plan: commit.Plan, ReleasePermits: repository.releaseResult, NextActionAt: commit.NextActionAt}, nil
}

func (repository *recordingRepository) CommitPoll(_ context.Context, commit PollCommit) (PollCommitResult, error) {
	if repository.order != nil {
		repository.order.add("commit_poll")
	}
	repository.mu.Lock()
	repository.pollCommits = append(repository.pollCommits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return PollCommitResult{}, repository.commitErr
	}
	attemptStatus, jobStatus, releasePermits, err := PollTransition(commit.Poll)
	if err != nil {
		return PollCommitResult{}, err
	}
	plan := clonePlan(commit.Plan)
	plan.Attempt.Status = attemptStatus
	plan.Attempt.Version++
	plan.Attempt.NextActionAt = commit.NextActionAt
	plan.Attempt.UpdatedAt = commit.Now
	plan.Job.Status = jobStatus
	plan.Job.Version++
	plan.Job.UpdatedAt = commit.Now
	plan.Action, err = PlanActionFor(jobStatus, attemptStatus)
	if err != nil {
		return PollCommitResult{}, err
	}
	return PollCommitResult{Plan: plan, ReleasePermits: releasePermits, NextActionAt: commit.NextActionAt}, nil
}

func (repository *recordingRepository) CommitCancellation(_ context.Context, commit CancellationCommit) (CancellationResult, error) {
	if repository.order != nil {
		repository.order.add("commit_cancel")
	}
	repository.mu.Lock()
	repository.cancelCommits = append(repository.cancelCommits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return CancellationResult{}, repository.commitErr
	}
	attemptStatus, jobStatus, releasePermits, err := CancellationTransition(commit.Cancellation)
	if err != nil {
		return CancellationResult{}, err
	}
	plan := clonePlan(commit.Plan)
	plan.Attempt.Status = attemptStatus
	plan.Attempt.Version++
	plan.Attempt.NextActionAt = commit.NextActionAt
	plan.Attempt.UpdatedAt = commit.Now
	if attemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now
	}
	plan.Job.Status = jobStatus
	plan.Job.Version++
	plan.Job.UpdatedAt = commit.Now
	plan.Action, err = PlanActionFor(jobStatus, attemptStatus)
	if err != nil {
		return CancellationResult{}, err
	}
	return CancellationResult{Plan: plan, ReleasePermits: releasePermits, NextActionAt: commit.NextActionAt}, nil
}

func (repository *recordingRepository) CommitReconciliation(_ context.Context, commit ReconciliationCommit) (ReconciliationResult, error) {
	if repository.order != nil {
		repository.order.add("commit_reconcile")
	}
	repository.mu.Lock()
	repository.reconcileCommits = append(repository.reconcileCommits, commit)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return ReconciliationResult{}, repository.commitErr
	}
	attemptStatus, jobStatus, releasePermits, err := ReconciliationTransition(commit.Plan, commit.Reconciliation)
	if err != nil {
		return ReconciliationResult{}, err
	}
	plan := clonePlan(commit.Plan)
	plan.Attempt.Status = attemptStatus
	plan.Attempt.Version++
	plan.Attempt.ReconciliationAttempts++
	plan.Attempt.NextActionAt = commit.NextActionAt
	plan.Attempt.UpdatedAt = commit.Now
	if commit.Reconciliation.Remote != nil {
		plan.Attempt.RemoteOperationID = commit.Reconciliation.Remote.ID
		if commit.Reconciliation.Remote.ProviderRequestID != "" {
			plan.Attempt.ProviderRequestID = commit.Reconciliation.Remote.ProviderRequestID
		}
	}
	if attemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now
	}
	plan.Job.Status = jobStatus
	plan.Job.Version++
	plan.Job.UpdatedAt = commit.Now
	plan.Action, err = PlanActionFor(jobStatus, attemptStatus)
	if err != nil {
		return ReconciliationResult{}, err
	}
	return ReconciliationResult{Plan: plan, ReleasePermits: releasePermits, NextActionAt: commit.NextActionAt}, nil
}

func (repository *recordingRepository) ResumeProviderReview(_ context.Context, request ProviderReviewResume) (ProviderReviewResumeResult, error) {
	repository.mu.Lock()
	repository.reviewResumes = append(repository.reviewResumes, request)
	repository.mu.Unlock()
	if repository.commitErr != nil {
		return ProviderReviewResumeResult{}, repository.commitErr
	}
	return repository.reviewResult, nil
}

func (repository *recordingRepository) lastCommit() SubmissionCommit {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.commits[len(repository.commits)-1]
}

func (repository *recordingRepository) lastCapabilityCommit() CapabilityRejectionCommit {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.capabilityCommits[len(repository.capabilityCommits)-1]
}

func (repository *recordingRepository) lastPollCommit() PollCommit {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.pollCommits[len(repository.pollCommits)-1]
}

func (repository *recordingRepository) lastCancellationCommit() CancellationCommit {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.cancelCommits[len(repository.cancelCommits)-1]
}

func (repository *recordingRepository) lastReconciliationCommit() ReconciliationCommit {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.reconcileCommits[len(repository.reconcileCommits)-1]
}

func (repository *recordingRepository) lastReviewResume() ProviderReviewResume {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.reviewResumes[len(repository.reviewResumes)-1]
}

type recordingPermits struct {
	mu           sync.Mutex
	order        *callOrder
	alreadyHeld  bool
	acquireErrAt int
	acquireErr   error
	acquireCount int
	releaseCount int
}

func (store *recordingPermits) AcquirePermits(context.Context, scheduling.PermitRequest) (scheduling.PermitAcquisition, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.acquireCount++
	if store.order != nil {
		store.order.add("acquire")
	}
	if store.acquireCount == store.acquireErrAt {
		return scheduling.PermitAcquisition{}, store.acquireErr
	}
	return scheduling.PermitAcquisition{Acquired: true, NewlyAdded: !store.alreadyHeld}, nil
}

func (store *recordingPermits) ReleasePermits(context.Context, scheduling.PermitRequest) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.releaseCount++
	if store.order != nil {
		store.order.add("release")
	}
	return nil
}

type recordingExecutor struct {
	order        *callOrder
	submission   provider.Submission
	poll         provider.PollResult
	cancellation provider.Cancellation
}

func (executor *recordingExecutor) PlanSubmission(provider.CapabilitySnapshot) provider.CapabilityDecision {
	executor.order.add("plan")
	return provider.LosslessCapability()
}

type recordingReconciler struct {
	recordingExecutor
	reconciliation provider.Reconciliation
}

func (executor *recordingReconciler) Reconcile(context.Context, provider.ReconciliationRequest) provider.Reconciliation {
	executor.order.add("reconcile")
	return executor.reconciliation
}

type failingGenerator struct{}

func (failingGenerator) New(string) (string, error) {
	return "", errors.New("identity source unavailable")
}

func (executor *recordingExecutor) Submit(context.Context, provider.ExecutionSnapshot) provider.Submission {
	executor.order.add("submit")
	return executor.submission
}

func (executor *recordingExecutor) Poll(context.Context, provider.OperationContext) provider.PollResult {
	executor.order.add("poll")
	return executor.poll
}

func (executor *recordingExecutor) Cancel(context.Context, provider.OperationContext) provider.Cancellation {
	executor.order.add("cancel")
	return executor.cancellation
}

type callOrder struct {
	mu    sync.Mutex
	calls []string
}

func (order *callOrder) add(value string) {
	order.mu.Lock()
	defer order.mu.Unlock()
	order.calls = append(order.calls, value)
}

func (order *callOrder) values() []string {
	order.mu.Lock()
	defer order.mu.Unlock()
	return append([]string(nil), order.calls...)
}

func clonePlan(plan Plan) Plan {
	clone := plan
	if plan.Attempt != nil {
		attempt := *plan.Attempt
		clone.Attempt = &attempt
	}
	return clone
}

type trackingReadCloser struct {
	io.Reader
	closed bool
}

type completionProcessorFunc func(context.Context, Plan, provider.Completion) (CompletionProcessingResult, error)

func (processor completionProcessorFunc) Process(
	ctx context.Context,
	plan Plan,
	completion provider.Completion,
) (CompletionProcessingResult, error) {
	return processor(ctx, plan, completion)
}

type resumableCompletionProcessor struct {
	result        CompletionProcessingResult
	err           error
	transferCalls int
}

func (processor *resumableCompletionProcessor) Process(
	context.Context,
	Plan,
	provider.Completion,
) (CompletionProcessingResult, error) {
	return CompletionProcessingResult{}, errors.New("unexpected transient Completion processing")
}

func (processor *resumableCompletionProcessor) Transfer(
	context.Context,
	Plan,
) (CompletionProcessingResult, error) {
	processor.transferCalls++
	return processor.result, processor.err
}

func (stream *trackingReadCloser) Close() error {
	stream.closed = true
	return nil
}
