package job

import "fmt"

type Status string

const (
	StatusCreated          Status = "CREATED"
	StatusPreparingInputs  Status = "PREPARING_INPUTS"
	StatusQueued           Status = "QUEUED"
	StatusRunning          Status = "RUNNING"
	StatusProviderPending  Status = "PROVIDER_PENDING"
	StatusStoringArtifacts Status = "STORING_ARTIFACTS"
	StatusFinalizing       Status = "FINALIZING"
	StatusRetryWait        Status = "RETRY_WAIT"
	StatusReconciling      Status = "RECONCILING"
	StatusReviewRequired   Status = "REVIEW_REQUIRED"
	StatusCancelRequested  Status = "CANCEL_REQUESTED"
	StatusSucceeded        Status = "SUCCEEDED"
	StatusFailed           Status = "FAILED"
	StatusCanceled         Status = "CANCELED"
)

var transitions = map[Status]map[Status]struct{}{
	StatusCreated: {
		StatusPreparingInputs: {},
		StatusQueued:          {},
		StatusCanceled:        {},
	},
	StatusPreparingInputs: {
		StatusQueued:   {},
		StatusCanceled: {},
		StatusFailed:   {},
	},
	StatusQueued: {
		StatusRunning:  {},
		StatusCanceled: {},
	},
	StatusRunning: {
		StatusProviderPending:  {},
		StatusStoringArtifacts: {},
		StatusFinalizing:       {},
		StatusRetryWait:        {},
		StatusReconciling:      {},
		StatusReviewRequired:   {},
		StatusCancelRequested:  {},
		StatusFailed:           {},
		StatusCanceled:         {},
	},
	StatusProviderPending: {
		StatusRunning:          {},
		StatusStoringArtifacts: {},
		StatusFinalizing:       {},
		StatusRetryWait:        {},
		StatusReconciling:      {},
		StatusReviewRequired:   {},
		StatusCancelRequested:  {},
		StatusFailed:           {},
	},
	StatusStoringArtifacts: {
		StatusFinalizing: {},
		StatusRunning:    {},
		StatusFailed:     {},
	},
	StatusFinalizing: {
		StatusSucceeded: {},
		StatusFailed:    {},
		StatusCanceled:  {},
	},
	StatusRetryWait: {
		StatusQueued:     {},
		StatusRunning:    {},
		StatusFinalizing: {},
		StatusCanceled:   {},
	},
	StatusReconciling: {
		StatusProviderPending:  {},
		StatusStoringArtifacts: {},
		StatusRetryWait:        {},
		StatusCancelRequested:  {},
		StatusFailed:           {},
		StatusFinalizing:       {},
		StatusReviewRequired:   {},
	},
	StatusReviewRequired: {
		StatusReconciling:     {},
		StatusCancelRequested: {},
	},
	StatusCancelRequested: {
		StatusProviderPending:  {},
		StatusReconciling:      {},
		StatusReviewRequired:   {},
		StatusCanceled:         {},
		StatusStoringArtifacts: {},
		StatusFinalizing:       {},
		StatusFailed:           {},
	},
}

func (s Status) CanTransitionTo(next Status) bool {
	_, ok := transitions[s][next]
	return ok
}

func (s Status) ValidateTransition(next Status) error {
	if !s.CanTransitionTo(next) {
		return fmt.Errorf("job status cannot transition from %s to %s", s, next)
	}
	return nil
}

func (s Status) IsTerminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCanceled
}
