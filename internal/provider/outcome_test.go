package provider

import (
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
)

func TestSubmissionValidate(t *testing.T) {
	t.Parallel()

	completion := validCompletion()
	tests := []struct {
		name       string
		submission Submission
		valid      bool
	}{
		{
			name: "not sent",
			submission: Submission{
				Disposition: SubmissionNotSent,
				Failure:     notSentFailure(),
			},
			valid: true,
		},
		{
			name:       "not sent without evidence",
			submission: Submission{Disposition: SubmissionNotSent},
			valid:      false,
		},
		{
			name: "not sent after request write",
			submission: Submission{
				Disposition: SubmissionNotSent,
				Failure: &Failure{
					Class:     FailureTransport,
					Code:      "timeout",
					Retry:     RetrySameAttempt,
					Liability: LiabilityNone,
					Stage:     ExchangeRequestWriteStarted,
				},
			},
			valid: false,
		},
		{
			name:       "completed",
			submission: Submission{Disposition: SubmissionCompleted, Completion: &completion},
			valid:      true,
		},
		{
			name:       "completed without result",
			submission: Submission{Disposition: SubmissionCompleted},
			valid:      false,
		},
		{
			name: "accepted",
			submission: Submission{
				Disposition: SubmissionAccepted,
				Remote:      &RemoteOperation{ID: "remote_1"},
			},
			valid: true,
		},
		{
			name:       "accepted without remote identity",
			submission: Submission{Disposition: SubmissionAccepted},
			valid:      false,
		},
		{
			name: "rejected safe for new Attempt",
			submission: Submission{
				Disposition: SubmissionRejected,
				Failure:     rejectedFailure(),
			},
			valid: true,
		},
		{
			name: "rejected cannot retry same Attempt",
			submission: Submission{
				Disposition: SubmissionRejected,
				Failure: &Failure{
					Class:     FailureRateLimited,
					Code:      "rate_limited",
					Retry:     RetrySameAttempt,
					Liability: LiabilityNone,
				},
			},
			valid: false,
		},
		{
			name: "ambiguous",
			submission: Submission{
				Disposition: SubmissionAmbiguous,
				Failure:     ambiguousFailure(),
			},
			valid: true,
		},
		{
			name: "ambiguous cannot authorize retry",
			submission: Submission{
				Disposition: SubmissionAmbiguous,
				Failure: &Failure{
					Class:     FailureTransport,
					Code:      "timeout_after_write",
					Retry:     RetryNewAttemptAny,
					Liability: LiabilityPossible,
					Stage:     ExchangeRequestWriteStarted,
				},
			},
			valid: false,
		},
		{name: "unknown", submission: Submission{Disposition: "other"}, valid: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := test.submission.Validate()
			if (err == nil) != test.valid {
				t.Fatalf("Validate() error = %v, valid = %t", err, test.valid)
			}
		})
	}
}

func TestPollAndCancellationValidate(t *testing.T) {
	t.Parallel()

	completion := validCompletion()
	if err := (PollResult{Disposition: PollPending, RetryAfter: time.Second}).Validate(); err != nil {
		t.Fatalf("pending poll rejected: %v", err)
	}
	if err := (PollResult{Disposition: PollCompleted, Completion: &completion}).Validate(); err != nil {
		t.Fatalf("completed poll rejected: %v", err)
	}
	if err := (PollResult{Disposition: PollAmbiguous, Failure: ambiguousFailure()}).Validate(); err != nil {
		t.Fatalf("ambiguous poll rejected: %v", err)
	}
	if err := (PollResult{Disposition: PollAmbiguous, Failure: rejectedFailure()}).Validate(); err == nil {
		t.Fatal("ambiguous poll must not authorize a new Attempt")
	}

	if err := (Cancellation{Disposition: CancellationConfirmed}).Validate(); err != nil {
		t.Fatalf("confirmed cancellation rejected: %v", err)
	}
	if err := (Cancellation{Disposition: CancellationAmbiguous, Failure: ambiguousFailure()}).Validate(); err != nil {
		t.Fatalf("ambiguous cancellation rejected: %v", err)
	}
	if err := (Cancellation{Disposition: CancellationNotSent, Failure: notSentFailure()}).Validate(); err != nil {
		t.Fatalf("not-sent cancellation rejected: %v", err)
	}
}

func TestReconciliationValidate(t *testing.T) {
	t.Parallel()

	completion := validCompletion()
	remote := &RemoteOperation{ID: "remote_1", ProviderRequestID: "request_1"}
	notAccepted := &Failure{
		Class:     FailureProvider,
		Code:      "submission_not_found",
		Retry:     RetrySameAttempt,
		Liability: LiabilityNone,
		Stage:     ExchangeResponseCompleted,
	}
	terminal := &Failure{
		Class:     FailureProvider,
		Code:      "remote_failed",
		Retry:     RetryNone,
		Liability: LiabilityConfirmed,
		Stage:     ExchangeResponseCompleted,
	}
	canceled := &Failure{
		Class:     FailureCanceled,
		Code:      "remote_canceled",
		Retry:     RetryNone,
		Liability: LiabilityPossible,
		Stage:     ExchangeResponseCompleted,
	}
	tests := []struct {
		name   string
		result Reconciliation
		valid  bool
	}{
		{name: "accepted", result: Reconciliation{Disposition: ReconciliationAccepted, Remote: remote}, valid: true},
		{name: "pending", result: Reconciliation{Disposition: ReconciliationPending, Remote: remote}, valid: true},
		{name: "accepted requires remote", result: Reconciliation{Disposition: ReconciliationAccepted}, valid: false},
		{name: "completed", result: Reconciliation{Disposition: ReconciliationCompleted, Remote: remote, Completion: &completion}, valid: true},
		{name: "completed requires result", result: Reconciliation{Disposition: ReconciliationCompleted}, valid: false},
		{name: "not accepted", result: Reconciliation{Disposition: ReconciliationNotAccepted, Failure: notAccepted}, valid: true},
		{name: "not accepted cannot be ambiguous", result: Reconciliation{Disposition: ReconciliationNotAccepted, Failure: ambiguousFailure()}, valid: false},
		{name: "not accepted requires complete response", result: Reconciliation{Disposition: ReconciliationNotAccepted, Failure: notSentFailure()}, valid: false},
		{name: "failed", result: Reconciliation{Disposition: ReconciliationFailed, Remote: remote, Failure: terminal}, valid: true},
		{name: "failed cannot retry", result: Reconciliation{Disposition: ReconciliationFailed, Failure: ambiguousFailure()}, valid: false},
		{name: "canceled", result: Reconciliation{Disposition: ReconciliationCanceled, Remote: remote, Failure: canceled}, valid: true},
		{name: "canceled may lack cost evidence", result: Reconciliation{Disposition: ReconciliationCanceled, Remote: remote}, valid: true},
		{name: "canceled rejects non-cancel failure", result: Reconciliation{Disposition: ReconciliationCanceled, Failure: terminal}, valid: false},
		{name: "unknown", result: Reconciliation{Disposition: ReconciliationUnknown, Remote: remote, Failure: ambiguousFailure()}, valid: true},
		{name: "review required", result: NewReviewRequired("manual_lookup", "lookup unavailable"), valid: true},
		{name: "unknown cannot authorize retry", result: Reconciliation{Disposition: ReconciliationUnknown, Failure: notAccepted}, valid: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := test.result.Validate()
			if (err == nil) != test.valid {
				t.Fatalf("Validate() error = %v, valid = %t", err, test.valid)
			}
		})
	}
}

func TestReconciliationFromPollPreservesRemoteEvidence(t *testing.T) {
	t.Parallel()

	remote := RemoteOperation{ID: "remote_1", ProviderRequestID: "request_1"}
	result := ReconciliationFromPoll(remote, PollResult{Disposition: PollPending, RetryAfter: 3 * time.Second})
	if err := result.Validate(); err != nil {
		t.Fatalf("ReconciliationFromPoll() result invalid: %v", err)
	}
	if result.Disposition != ReconciliationPending || result.Remote == nil || *result.Remote != remote || result.RetryAfter != 3*time.Second {
		t.Fatalf("ReconciliationFromPoll() = %#v", result)
	}
}

func validCompletion() Completion {
	return Completion{
		Outputs: []OutputSource{{
			Kind:      OutputSourceRemoteURL,
			MediaType: "image/png",
			URL:       "https://provider.example/output.png",
		}},
		UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: 1}},
	}
}

func notSentFailure() *Failure {
	return &Failure{
		Class:     FailureTransport,
		Code:      "connect_failed",
		Retry:     RetrySameAttempt,
		Liability: LiabilityNone,
		Stage:     ExchangeBeforeRequestWrite,
	}
}

func rejectedFailure() *Failure {
	return &Failure{
		Class:      FailureRateLimited,
		Code:       "rate_limited",
		Retry:      RetryNewAttemptRoute,
		RetryAfter: time.Second,
		Liability:  LiabilityNone,
		Stage:      ExchangeResponseCompleted,
	}
}

func ambiguousFailure() *Failure {
	return &Failure{
		Class:     FailureTransport,
		Code:      "timeout_after_write",
		Retry:     RetryReconcile,
		Liability: LiabilityPossible,
		Stage:     ExchangeRequestWriteStarted,
	}
}
