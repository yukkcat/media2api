package providerhealth

import (
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/provider"
)

func TestRecordFromSubmissionMapsOnlySubmitHealthSignals(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	tests := []struct {
		name       string
		submission provider.Submission
		want       bool
		scope      Scope
		signal     Signal
	}{
		{name: "accepted", submission: acceptedSubmission(), want: true, scope: ScopeRoute, signal: SignalRecovered},
		{name: "completed", submission: completedSubmission(), want: true, scope: ScopeRoute, signal: SignalRecovered},
		{name: "rate limited", submission: rejectedSubmission(provider.FailureRateLimited), want: true, scope: ScopeCredential, signal: SignalRateLimited},
		{name: "authentication", submission: rejectedSubmission(provider.FailureAuthentication), want: true, scope: ScopeCredential, signal: SignalAuthentication},
		{name: "transport", submission: notSentSubmission(provider.FailureTransport), want: true, scope: ScopeChannel, signal: SignalTransport},
		{name: "provider", submission: rejectedSubmission(provider.FailureProvider), want: true, scope: ScopeChannel, signal: SignalProvider},
		{name: "internal", submission: notSentSubmission(provider.FailureInternal), want: true, scope: ScopeChannel, signal: SignalInternal},
		{name: "invalid request", submission: rejectedSubmission(provider.FailureInvalidRequest), want: false},
		{name: "canceled", submission: rejectedSubmission(provider.FailureCanceled), want: false},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			record, observed, err := RecordFromSubmission(
				ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
				ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
				true, "", 0, test.submission, now,
			)
			if err != nil || observed != test.want {
				t.Fatalf("RecordFromSubmission() observed = %t, error = %v", observed, err)
			}
			if observed && (record.Scope != test.scope || record.Signal != test.signal) {
				t.Fatalf("record = %+v, want scope %s signal %s", record, test.scope, test.signal)
			}
		})
	}
}

func TestRecordFromSubmissionUsesExplicitCooldownStatuses(t *testing.T) {
	t.Parallel()
	cooldownCodes := "400,429"
	for _, test := range []struct {
		name         string
		status       int
		wantRecord   bool
		wantDisabled bool
	}{
		{name: "explicitly selected invalid request", status: 400, wantRecord: true},
		{name: "unselected provider response", status: 503, wantRecord: true, wantDisabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			submission := rejectedSubmission(provider.FailureInvalidRequest)
			submission.Failure.UpstreamStatus = test.status
			record, observed, err := RecordFromSubmission(
				ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
				ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
				true, cooldownCodes, 0, submission, time.Now().UTC(),
			)
			if err != nil || observed != test.wantRecord {
				t.Fatalf("RecordFromSubmission() observed = %t, error = %v", observed, err)
			}
			if observed && (record.Signal != SignalProvider || record.Scope != ScopeChannel || record.CooldownDisabled != test.wantDisabled) {
				t.Fatalf("explicit cooldown record = %+v", record)
			}
		})
	}
}

func TestRecordFromSubmissionKeepsHealthFactWhenCooldownDisabled(t *testing.T) {
	t.Parallel()
	submission := rejectedSubmission(provider.FailureProvider)
	submission.Failure.UpstreamStatus = 503
	record, observed, err := RecordFromSubmission(
		ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
		ulid.Make().String(), ulid.Make().String(), ulid.Make().String(),
		false, "", 0, submission, time.Now().UTC(),
	)
	if err != nil || !observed || !record.CooldownDisabled {
		t.Fatalf("disabled cooldown record = %+v, observed = %t, error = %v", record, observed, err)
	}
}

func TestSnapshotDistinguishesCoveredHealthyFromStale(t *testing.T) {
	t.Parallel()
	target := ChannelTarget(ulid.Make().String(), ulid.Make().String())
	snapshot, err := NewSnapshot(time.Now().UTC(), "epoch_test", []Target{target}, nil)
	if err != nil {
		t.Fatalf("NewSnapshot() error = %v", err)
	}
	state, err := snapshot.Lookup(target)
	if err != nil || state.Exists() || state.CoolingAt(time.Now()) {
		t.Fatalf("covered healthy state = %+v, error = %v", state, err)
	}
	if _, err := snapshot.Lookup(ChannelTarget(ulid.Make().String(), ulid.Make().String())); !errors.Is(err, ErrSnapshotStale) {
		t.Fatalf("uncovered Lookup() error = %v, want ErrSnapshotStale", err)
	}
}

func acceptedSubmission() provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{
		ID: "remote-test", ProviderRequestID: "request-test",
	}}
}

func completedSubmission() provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionCompleted, Completion: &provider.Completion{
		Outputs: []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://example.test/image.png"}},
	}}
}

func rejectedSubmission(class provider.FailureClass) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionRejected, Failure: &provider.Failure{
		Class: class, Code: "rejected", Retry: provider.RetryNewAttemptAny,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeResponseCompleted,
	}}
}

func notSentSubmission(class provider.FailureClass) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{
		Class: class, Code: "not_sent", Retry: provider.RetrySameAttempt,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	}}
}
