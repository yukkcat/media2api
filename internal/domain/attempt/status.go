package attempt

import "fmt"

type Status string

const (
	StatusCreated           Status = "CREATED"
	StatusSubmitting        Status = "SUBMITTING"
	StatusSubmitRetryWait   Status = "SUBMIT_RETRY_WAIT"
	StatusAccepted          Status = "ACCEPTED"
	StatusCompletionPending Status = "COMPLETION_PENDING"
	StatusAmbiguous         Status = "AMBIGUOUS"
	StatusReviewRequired    Status = "REVIEW_REQUIRED"
	StatusCancelRequested   Status = "CANCEL_REQUESTED"
	StatusSucceeded         Status = "SUCCEEDED"
	StatusRejected          Status = "REJECTED"
	StatusRetryableFailed   Status = "RETRYABLE_FAILED"
	StatusFailed            Status = "FAILED"
	StatusCanceled          Status = "CANCELED"
)

var transitions = map[Status]map[Status]struct{}{
	StatusCreated: {
		StatusSubmitting: {},
		StatusRejected:   {},
		StatusCanceled:   {},
	},
	StatusSubmitting: {
		StatusAccepted:          {},
		StatusCompletionPending: {},
		StatusSucceeded:         {},
		StatusSubmitRetryWait:   {},
		StatusRejected:          {},
		StatusRetryableFailed:   {},
		StatusAmbiguous:         {},
		StatusReviewRequired:    {},
		StatusFailed:            {},
		StatusCancelRequested:   {},
		StatusCanceled:          {},
	},
	StatusSubmitRetryWait: {
		StatusSubmitting: {},
		StatusRejected:   {},
		StatusCanceled:   {},
	},
	StatusAccepted: {
		StatusCompletionPending: {},
		StatusSucceeded:         {},
		StatusAmbiguous:         {},
		StatusReviewRequired:    {},
		StatusCancelRequested:   {},
		StatusFailed:            {},
	},
	StatusAmbiguous: {
		StatusAccepted:          {},
		StatusCompletionPending: {},
		StatusSucceeded:         {},
		StatusSubmitRetryWait:   {},
		StatusRejected:          {},
		StatusRetryableFailed:   {},
		StatusCancelRequested:   {},
		StatusFailed:            {},
		StatusCanceled:          {},
		StatusReviewRequired:    {},
	},
	StatusReviewRequired: {
		StatusAmbiguous:       {},
		StatusCancelRequested: {},
	},
	StatusCancelRequested: {
		StatusAccepted:          {},
		StatusCanceled:          {},
		StatusCompletionPending: {},
		StatusSucceeded:         {},
		StatusAmbiguous:         {},
		StatusReviewRequired:    {},
		StatusFailed:            {},
	},
	StatusCompletionPending: {
		StatusSucceeded: {},
		StatusFailed:    {},
	},
}

func (s Status) CanTransitionTo(next Status) bool {
	_, ok := transitions[s][next]
	return ok
}

func (s Status) ValidateTransition(next Status) error {
	if !s.CanTransitionTo(next) {
		return fmt.Errorf("attempt status cannot transition from %s to %s", s, next)
	}
	return nil
}

func (s Status) IsTerminal() bool {
	switch s {
	case StatusSucceeded, StatusRejected, StatusRetryableFailed, StatusFailed, StatusCanceled:
		return true
	default:
		return false
	}
}
