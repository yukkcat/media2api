package execution

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestCompletedResponseStartsReconciliationWithoutDelay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	module := newTestModule(t, &recordingRepository{}, testkit.NewManualClock(now))
	submission := provider.Submission{
		Disposition: provider.SubmissionAmbiguous,
		Failure: &provider.Failure{
			Class: provider.FailureProvider, Code: "invalid_native_response",
			Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible,
			Stage: provider.ExchangeResponseCompleted,
		},
	}
	if err := submission.Validate(); err != nil {
		t.Fatal(err)
	}
	if next := module.nextActionAt(now, submission); !next.Equal(now) {
		t.Fatalf("complete response reconciliation = %s, want %s", next, now)
	}
	submission.Remote = &provider.RemoteOperation{ID: "asynchronous-task"}
	if next := module.nextActionAt(now, submission); !next.Equal(now.Add(module.config.ReconcileInterval)) {
		t.Fatalf("asynchronous task lost its recovery delay: %s", next)
	}
	submission.Remote = nil
	submission.Failure.Stage = provider.ExchangeResponseStarted
	if next := module.nextActionAt(now, submission); !next.Equal(now.Add(module.config.ReconcileInterval)) {
		t.Fatalf("interrupted response lost its recovery delay: %s", next)
	}
}

func TestUnrecoverableSubmissionPreservesOriginalProviderFailure(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	module := newTestModule(t, &recordingRepository{}, testkit.NewManualClock(now))
	plan := validReconcilePlan()
	original := provider.Failure{
		Class: provider.FailureProvider, Code: "invalid_native_response", Param: "response",
		Message: "Gemini response has no completion evidence", Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: provider.ExchangeResponseCompleted,
		ExchangeID: "original-request", UpstreamStatus: 200,
		PublicStatus: 502, PublicMessage: "The upstream returned an invalid image response",
	}
	plan.Attempt.Failure = &original
	before := original
	reconciliation := provider.NewReviewRequired("lookup_unavailable", "supplier offers no lookup")
	result := module.boundedReconciliation(now, plan, reconciliation)
	want := original
	want.Retry, want.RetrySuppressed = provider.RetryNone, true
	if *result.Failure != want || original != before || result.Failure == &original || reconciliation.Failure.Code != "lookup_unavailable" {
		t.Fatalf("original failure was lost or mutated: %+v, original=%+v", result.Failure, original)
	}
	reconciliation.Failure.Liability = provider.LiabilityConfirmed
	result = module.boundedReconciliation(now, plan, reconciliation)
	if result.Failure.Liability != provider.LiabilityConfirmed {
		t.Fatalf("confirmed liability was weakened: %+v", result.Failure)
	}
	original.Liability = provider.LiabilityNone
	result = module.boundedReconciliation(now, plan, reconciliation)
	if result.Failure.Code != "lookup_unavailable" || result.Failure.Liability != provider.LiabilityConfirmed {
		t.Fatalf("reused failure from a proven unaccepted submission: %+v", result.Failure)
	}
}

func TestUnrecoverableSubmissionFailsImmediatelyWithoutChangingEvidence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	module := newTestModule(t, &recordingRepository{}, testkit.NewManualClock(now))
	plan := validReconcilePlan()
	plan.Attempt.SubmittedAt = now
	original := provider.NewReviewRequired("no_lookup", "supplier offers no lookup")
	original.Failure.UpstreamStatus = 502
	original.Failure.ExchangeID = "upstream-request-1"
	original.Failure.RetryAfter = time.Minute
	original.RetryAfter = time.Minute
	before := *original.Failure
	result := module.boundedReconciliation(now, plan, original)
	if result.Disposition != provider.ReconciliationFailed || result.RetryAfter != 0 ||
		result.Failure.Retry != provider.RetryNone || result.Failure.RetryAfter != 0 || !result.Failure.RetrySuppressed {
		t.Fatalf("terminal result = %+v", result)
	}
	if result.Failure.Code != before.Code || result.Failure.Message != before.Message ||
		result.Failure.Class != before.Class || result.Failure.Liability != provider.LiabilityPossible ||
		result.Failure.Stage != before.Stage || result.Failure.ExchangeID != before.ExchangeID ||
		result.Failure.UpstreamStatus != before.UpstreamStatus || result.Failure.PublicStatus != 502 {
		t.Fatalf("failure evidence = %+v, original = %+v", result.Failure, before)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if original.Disposition != provider.ReconciliationReviewRequired || original.RetryAfter != time.Minute || *original.Failure != before {
		t.Fatal("mutated original evidence")
	}
	original.Failure.PublicStatus, original.Failure.PublicMessage = 503, "configured public message"
	result = module.boundedReconciliation(now, plan, original)
	if result.Failure.PublicStatus != 503 || result.Failure.PublicMessage != "configured public message" {
		t.Fatalf("lost public response override: %+v", result.Failure)
	}
}

func TestRecoverableUnknownSubmissionRetainsDeadlineWithoutReplay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	module := newTestModule(t, &recordingRepository{}, testkit.NewManualClock(now))
	plan := validReconcilePlan()
	plan.Attempt.SubmittedAt = now
	original := provider.NewReviewRequired("lookup_timeout", "supplier lookup timed out")
	original.Disposition = provider.ReconciliationUnknown
	original.Remote = &provider.RemoteOperation{ID: plan.Attempt.RemoteOperationID}
	original.RetryAfter = time.Second
	waiting := module.boundedReconciliation(now, plan, original)
	if waiting.Disposition != provider.ReconciliationUnknown || waiting.RetryAfter != time.Second || waiting.Remote != original.Remote {
		t.Fatalf("waiting = %+v", waiting)
	}
	if err := waiting.Validate(); err != nil {
		t.Fatal(err)
	}
	if original.Disposition != provider.ReconciliationUnknown || original.Failure.Retry != provider.RetryReconcile {
		t.Fatal("mutated original evidence")
	}
	expired := module.boundedReconciliation(now.Add(30*time.Minute), plan, original)
	if expired.Disposition != provider.ReconciliationFailed || expired.Failure.Retry != provider.RetryNone || expired.Failure.Liability != provider.LiabilityPossible || !expired.Failure.RetrySuppressed {
		t.Fatalf("expired = %+v", expired)
	}
	if err := expired.Validate(); err != nil {
		t.Fatal(err)
	}
	if expired.Failure.PublicStatus != 504 || original.Failure.Code != "lookup_timeout" {
		t.Fatal("mutated original failure")
	}
}

func TestUnrecoverableSubmissionSchedulesImmediateFinalizationWithoutReplay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	order := &callOrder{}
	repo := &recordingRepository{order: order}
	module := newTestModule(t, repo, testkit.NewManualClock(now))
	plan := validReconcilePlan()
	plan.Attempt.SubmittedAt = now
	plan.Attempt.RemoteOperationID = ""
	permits := &recordingPermits{order: order}
	result, err := module.Reconcile(context.Background(), plan, &recordingExecutor{order: order}, permits)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Persistent.ReleasePermits || permits.releaseCount != 1 ||
		result.Persistent.Plan.Action != PlanFinalize || !result.Persistent.NextActionAt.Equal(now) ||
		result.Persistent.Plan.Attempt.Status != attempt.StatusFailed || result.Persistent.Plan.Job.Status != job.StatusFinalizing {
		t.Fatalf("result = %+v", result)
	}
	if repo.lastReconciliationCommit().OutboxID == "" {
		t.Fatal("missing durable finalization")
	}
	if want := []string{"commit_reconcile", "release"}; !reflect.DeepEqual(order.values(), want) {
		t.Fatalf("unexpected provider operation: %v", order.values())
	}
	if failure := result.Reconciliation.Failure; failure.Retry != provider.RetryNone ||
		!failure.RetrySuppressed || failure.Liability != provider.LiabilityPossible {
		t.Fatalf("unsafe finalization evidence: %+v", failure)
	}
}
