package attempt

import "testing"

func TestSubmissionOutcomes(t *testing.T) {
	t.Parallel()

	outcomes := []Status{
		StatusAccepted,
		StatusSucceeded,
		StatusRejected,
		StatusRetryableFailed,
		StatusAmbiguous,
		StatusFailed,
	}
	for _, outcome := range outcomes {
		if !StatusSubmitting.CanTransitionTo(outcome) {
			t.Errorf("SUBMITTING should allow outcome %s", outcome)
		}
	}
	if StatusSubmitting.CanTransitionTo(StatusCreated) {
		t.Error("SUBMITTING must not return to CREATED")
	}
}

func TestAmbiguousAttemptMustBeReconciled(t *testing.T) {
	t.Parallel()

	if StatusAmbiguous.IsTerminal() {
		t.Fatal("AMBIGUOUS must remain non-terminal for reconciliation")
	}
	if !StatusAmbiguous.CanTransitionTo(StatusAccepted) {
		t.Fatal("AMBIGUOUS must allow confirmation that the provider accepted")
	}
	if !StatusAmbiguous.CanTransitionTo(StatusRetryableFailed) {
		t.Fatal("AMBIGUOUS must allow confirmation that retry is safe")
	}
}

func TestProviderReviewParksUntilResumeOrCancellation(t *testing.T) {
	t.Parallel()

	if StatusReviewRequired.IsTerminal() {
		t.Fatal("REVIEW_REQUIRED must retain provider liability and remain non-terminal")
	}
	if !StatusAmbiguous.CanTransitionTo(StatusReviewRequired) ||
		!StatusReviewRequired.CanTransitionTo(StatusAmbiguous) ||
		!StatusReviewRequired.CanTransitionTo(StatusCancelRequested) {
		t.Fatal("Provider Review transitions do not support park, resume, and cancellation")
	}
	if StatusReviewRequired.CanTransitionTo(StatusSubmitting) {
		t.Fatal("Provider Review must never authorize Submit")
	}
}

func TestAttemptTerminalStatuses(t *testing.T) {
	t.Parallel()

	terminal := []Status{StatusSucceeded, StatusRejected, StatusRetryableFailed, StatusFailed, StatusCanceled}
	for _, status := range terminal {
		if !status.IsTerminal() {
			t.Errorf("%s should be terminal", status)
		}
		if status.CanTransitionTo(StatusSubmitting) {
			t.Errorf("terminal status %s must not be resubmitted", status)
		}
	}
}
