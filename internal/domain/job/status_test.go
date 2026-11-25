package job

import "testing"

func TestStatusTransitions(t *testing.T) {
	t.Parallel()

	allowed := [][2]Status{
		{StatusCreated, StatusPreparingInputs},
		{StatusPreparingInputs, StatusQueued},
		{StatusCreated, StatusQueued},
		{StatusQueued, StatusRunning},
		{StatusRunning, StatusProviderPending},
		{StatusRunning, StatusReconciling},
		{StatusReconciling, StatusReviewRequired},
		{StatusReviewRequired, StatusReconciling},
		{StatusReviewRequired, StatusCancelRequested},
		{StatusProviderPending, StatusRunning},
		{StatusStoringArtifacts, StatusFinalizing},
		{StatusFinalizing, StatusSucceeded},
		{StatusFinalizing, StatusCanceled},
		{StatusRetryWait, StatusQueued},
		{StatusCancelRequested, StatusCanceled},
	}
	for _, transition := range allowed {
		if err := transition[0].ValidateTransition(transition[1]); err != nil {
			t.Errorf("expected %s -> %s to be allowed: %v", transition[0], transition[1], err)
		}
	}

	denied := [][2]Status{
		{StatusCreated, StatusSucceeded},
		{StatusQueued, StatusSucceeded},
		{StatusRunning, StatusSucceeded},
		{StatusSucceeded, StatusQueued},
		{StatusFailed, StatusQueued},
		{StatusCanceled, StatusRunning},
	}
	for _, transition := range denied {
		if err := transition[0].ValidateTransition(transition[1]); err == nil {
			t.Errorf("expected %s -> %s to be denied", transition[0], transition[1])
		}
	}
}

func TestTerminalStatusCannotTransition(t *testing.T) {
	t.Parallel()

	all := []Status{
		StatusCreated, StatusPreparingInputs, StatusQueued, StatusRunning, StatusProviderPending,
		StatusStoringArtifacts, StatusFinalizing, StatusRetryWait,
		StatusReconciling, StatusReviewRequired, StatusCancelRequested, StatusSucceeded,
		StatusFailed, StatusCanceled,
	}
	for _, terminal := range []Status{StatusSucceeded, StatusFailed, StatusCanceled} {
		if !terminal.IsTerminal() {
			t.Errorf("%s should be terminal", terminal)
		}
		for _, next := range all {
			if terminal.CanTransitionTo(next) {
				t.Errorf("terminal status %s unexpectedly transitions to %s", terminal, next)
			}
		}
	}
}
