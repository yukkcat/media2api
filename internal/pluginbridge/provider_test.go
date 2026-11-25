package pluginbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

func TestNewValidatesDelegate(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrNilProvider) {
		t.Fatalf("New(nil) error = %v, want ErrNilProvider", err)
	}
	var typedNil *scriptedProvider
	if _, err := New(typedNil); !errors.Is(err, ErrNilProvider) {
		t.Fatalf("New(typed nil) error = %v, want ErrNilProvider", err)
	}
	if _, err := New(&scriptedProvider{manifest: plugin.Manifest{
		Key: plugin.PluginKey{Kind: plugin.PluginKindClient, ID: "wrong", Version: "v1"},
	}}); err == nil {
		t.Fatal("New() accepted a client manifest")
	}
	unsafe := validManifest()
	unsafe.Name = "provider\twith-control"
	if _, err := New(&scriptedProvider{manifest: unsafe}); err == nil {
		t.Fatal("New() accepted a manifest with a control character")
	}
}

func TestNewFreezesManifestSnapshot(t *testing.T) {
	delegate := &scriptedProvider{manifest: validManifest()}
	delegate.manifest.Capabilities = []string{"images.generate"}
	bridge, err := New(delegate)
	if err != nil {
		t.Fatal(err)
	}

	// A malicious or simply stateful delegate must not be able to change the
	// identity after the bridge has been published to the trusted catalog.
	delegate.manifest.Key.Version = "v2"
	delegate.manifest.Name = "mutated"
	delegate.manifest.Capabilities[0] = "mutated"
	delegate.manifest.Capabilities = append(delegate.manifest.Capabilities, "new-capability")

	got := bridge.Manifest()
	if got.Key.Version != "v1" || got.Name != "test provider" {
		t.Fatalf("bridge manifest changed after delegate mutation: %#v", got)
	}
	if len(got.Capabilities) != 1 || got.Capabilities[0] != "images.generate" {
		t.Fatalf("bridge capabilities changed after delegate mutation: %#v", got.Capabilities)
	}
	got.Capabilities[0] = "caller-mutation"
	if again := bridge.Manifest(); again.Capabilities[0] != "images.generate" {
		t.Fatalf("bridge returned mutable capabilities: %#v", again.Capabilities)
	}
}

func TestSubmitMapsNonTerminalOutcomes(t *testing.T) {
	tests := []struct {
		name       string
		submission plugin.Submission
		want       provider.SubmissionDisposition
		check      func(*testing.T, provider.Submission)
	}{
		{
			name: "accepted",
			submission: plugin.Submission{
				Disposition: plugin.SubmissionAccepted,
				Remote:      &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "request"},
			},
			want: provider.SubmissionAccepted,
			check: func(t *testing.T, got provider.Submission) {
				if got.Remote == nil || got.Remote.ID != "remote" || got.Remote.ProviderRequestID != "request" {
					t.Fatalf("remote = %#v", got.Remote)
				}
			},
		},
		{
			name: "rejected",
			submission: plugin.Submission{
				Disposition: plugin.SubmissionRejected,
				Failure:     rejectedFailure(),
			},
			want: provider.SubmissionRejected,
		},
		{
			name: "ambiguous",
			submission: plugin.Submission{
				Disposition: plugin.SubmissionAmbiguous,
				Failure:     ambiguousPluginFailure(),
			},
			want: provider.SubmissionAmbiguous,
		},
		{
			name: "not sent",
			submission: plugin.Submission{
				Disposition: plugin.SubmissionNotSent,
				Failure:     notSentPluginFailure(),
			},
			want: provider.SubmissionNotSent,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			delegate := &scriptedProvider{submit: test.submission}
			bridge, err := New(delegate)
			if err != nil {
				t.Fatal(err)
			}
			got := bridge.Submit(context.Background(), validExecutionSnapshot())
			if got.Disposition != test.want {
				t.Fatalf("Submit() disposition = %s, want %s (failure=%#v)", got.Disposition, test.want, got.Failure)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("Submit() returned invalid internal outcome: %v", err)
			}
			if test.check != nil {
				test.check(t, got)
			}
			if delegate.submitCalls != 1 {
				t.Fatalf("Submit() calls = %d, want 1", delegate.submitCalls)
			}
		})
	}
}

func TestPollMapsPendingFailedAndAmbiguous(t *testing.T) {
	tests := []struct {
		name   string
		poll   plugin.PollResult
		want   provider.PollDisposition
		verify func(*testing.T, provider.PollResult)
	}{
		{
			name: "pending",
			poll: plugin.PollResult{Disposition: plugin.PollPending, RetryAfter: 3 * time.Second},
			want: provider.PollPending,
			verify: func(t *testing.T, got provider.PollResult) {
				if got.RetryAfter != 3*time.Second {
					t.Fatalf("retry after = %s", got.RetryAfter)
				}
			},
		},
		{
			name: "failed",
			poll: plugin.PollResult{Disposition: plugin.PollFailed, Failure: terminalPluginFailure()},
			want: provider.PollFailed,
		},
		{
			name: "ambiguous",
			poll: plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousPluginFailure()},
			want: provider.PollAmbiguous,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			delegate := &scriptedProvider{poll: test.poll}
			bridge, err := New(delegate)
			if err != nil {
				t.Fatal(err)
			}
			got := bridge.Poll(context.Background(), validOperationContext())
			if got.Disposition != test.want {
				t.Fatalf("Poll() disposition = %s, want %s", got.Disposition, test.want)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("Poll() returned invalid internal outcome: %v", err)
			}
			if test.verify != nil {
				test.verify(t, got)
			}
		})
	}
}

func TestCompletedOutcomesFailClosedWithoutArtifactBytes(t *testing.T) {
	completed := &media.Result{Artifacts: []media.Artifact{{ArtifactID: "opaque", MediaType: "image/png"}}}

	submitBridge, err := New(&scriptedProvider{submit: plugin.Submission{Disposition: plugin.SubmissionCompleted, Result: completed}})
	if err != nil {
		t.Fatal(err)
	}
	submission := submitBridge.Submit(context.Background(), validExecutionSnapshot())
	if submission.Disposition != provider.SubmissionAmbiguous || submission.Failure == nil {
		t.Fatalf("completed Submit() = %#v, want ambiguous failure", submission)
	}
	assertConfirmedTransferFailure(t, submission.Failure)

	pollBridge, err := New(&scriptedProvider{poll: plugin.PollResult{Disposition: plugin.PollCompleted, Result: completed}})
	if err != nil {
		t.Fatal(err)
	}
	poll := pollBridge.Poll(context.Background(), validOperationContext())
	if poll.Disposition != provider.PollAmbiguous || poll.Failure == nil {
		t.Fatalf("completed Poll() = %#v, want ambiguous failure", poll)
	}
	assertConfirmedTransferFailure(t, poll.Failure)

	reconcileBridge, err := New(&scriptedProvider{reconcile: plugin.Reconciliation{Disposition: plugin.ReconciliationCompleted, Result: completed}})
	if err != nil {
		t.Fatal(err)
	}
	reconciled := reconcileBridge.Reconcile(context.Background(), validReconciliationRequest())
	if reconciled.Disposition != provider.ReconciliationReviewRequired || reconciled.Failure == nil {
		t.Fatalf("completed Reconcile() = %#v, want review-required failure", reconciled)
	}
	assertConfirmedTransferFailure(t, reconciled.Failure)
}

func TestCompletedArtifactCompletionMapsStreamsAndUsage(t *testing.T) {
	tests := []struct {
		name string
		run  func(*Provider, plugin.Completion) (provider.Completion, error)
	}{
		{
			name: "submit",
			run: func(bridge *Provider, completion plugin.Completion) (provider.Completion, error) {
				result := bridge.Submit(context.Background(), validExecutionSnapshot())
				if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
					return provider.Completion{}, fmt.Errorf("submission = %#v", result)
				}
				return *result.Completion, nil
			},
		},
		{
			name: "poll",
			run: func(bridge *Provider, completion plugin.Completion) (provider.Completion, error) {
				result := bridge.Poll(context.Background(), validOperationContext())
				if result.Disposition != provider.PollCompleted || result.Completion == nil {
					return provider.Completion{}, fmt.Errorf("poll = %#v", result)
				}
				return *result.Completion, nil
			},
		},
		{
			name: "reconcile",
			run: func(bridge *Provider, completion plugin.Completion) (provider.Completion, error) {
				result := bridge.Reconcile(context.Background(), validReconciliationRequest())
				if result.Disposition != provider.ReconciliationCompleted || result.Completion == nil {
					return provider.Completion{}, fmt.Errorf("reconciliation = %#v", result)
				}
				return *result.Completion, nil
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			completion, source := validPluginCompletion("png")
			delegate := &scriptedProvider{}
			switch test.name {
			case "submit":
				delegate.submit = plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: &completion}
			case "poll":
				delegate.poll = plugin.PollResult{Disposition: plugin.PollCompleted, Completion: &completion}
			case "reconcile":
				delegate.reconcile = plugin.Reconciliation{Disposition: plugin.ReconciliationCompleted, Remote: &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "request"}, Completion: &completion}
			}
			bridge, err := New(delegate)
			if err != nil {
				t.Fatal(err)
			}
			mapped, err := test.run(bridge, completion)
			if err != nil {
				t.Fatal(err)
			}
			if err := mapped.Validate(); err != nil {
				t.Fatalf("mapped completion invalid: %v", err)
			}
			if mapped.RevisedPrompt != "revised prompt" || mapped.ProviderRequestID != "provider-request" {
				t.Fatalf("mapped metadata = %#v", mapped)
			}
			if mapped.Usage.InputUnits != 2 || mapped.Usage.OutputUnits != 1 {
				t.Fatalf("mapped usage = %#v", mapped.Usage)
			}
			if len(mapped.UsageMeasurements) != 1 || mapped.UsageMeasurements[0].Unit != "image" || mapped.UsageMeasurements[0].Quantity != 1 {
				t.Fatalf("mapped measurements = %#v", mapped.UsageMeasurements)
			}
			if len(mapped.Outputs) != 1 || mapped.Outputs[0].Kind != provider.OutputSourceInline || mapped.Outputs[0].MediaType != "image/png" {
				t.Fatalf("mapped output = %#v", mapped.Outputs)
			}
			payload, err := io.ReadAll(mapped.Outputs[0].Inline)
			if err != nil {
				t.Fatalf("read mapped output: %v", err)
			}
			if string(payload) != "png" {
				t.Fatalf("mapped payload = %q", payload)
			}
			if err := mapped.Outputs[0].Inline.Close(); err != nil {
				t.Fatalf("close mapped output: %v", err)
			}
			if source.closeCalls == 0 {
				t.Fatal("bridge did not close source after mapped output was closed")
			}
		})
	}
}

func TestArtifactProviderReceivesScopedHostForEveryLifecycle(t *testing.T) {
	host := &recordingArtifactHost{}
	factoryCalls := 0
	var factorySnapshot provider.ExecutionSnapshot
	delegate := &artifactScriptedProvider{
		submitWithHost:    plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote"}},
		pollWithHost:      plugin.PollResult{Disposition: plugin.PollPending},
		reconcileWithHost: plugin.Reconciliation{Disposition: plugin.ReconciliationPending, Remote: &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "request"}},
	}
	bridge, err := NewWithConfig(delegate, ProviderConfig{ArtifactHostFactory: func(_ context.Context, snapshot provider.ExecutionSnapshot) (plugin.ArtifactHost, error) {
		factoryCalls++
		factorySnapshot = snapshot
		return host, nil
	}})
	if err != nil {
		t.Fatal(err)
	}

	submission := bridge.Submit(context.Background(), validExecutionSnapshot())
	if submission.Disposition != provider.SubmissionAccepted || delegate.submitCalls != 0 || delegate.submitWithHostCalls != 1 {
		t.Fatalf("Submit dispatch = result=%#v legacy=%d withHost=%d", submission, delegate.submitCalls, delegate.submitWithHostCalls)
	}
	poll := bridge.Poll(context.Background(), validOperationContext())
	if poll.Disposition != provider.PollPending || delegate.pollCalls != 0 || delegate.pollWithHostCalls != 1 {
		t.Fatalf("Poll dispatch = result=%#v legacy=%d withHost=%d", poll, delegate.pollCalls, delegate.pollWithHostCalls)
	}
	reconciled := bridge.Reconcile(context.Background(), validReconciliationRequest())
	if reconciled.Disposition != provider.ReconciliationPending || delegate.reconcileCalls != 0 || delegate.reconcileWithHostCalls != 1 {
		t.Fatalf("Reconcile dispatch = result=%#v legacy=%d withHost=%d", reconciled, delegate.reconcileCalls, delegate.reconcileWithHostCalls)
	}
	if factoryCalls != 3 || factorySnapshot.AttemptID != "attempt" || factorySnapshot.JobID != "job" {
		t.Fatalf("host factory calls/snapshot = %d/%#v", factoryCalls, factorySnapshot)
	}
}

func TestArtifactProviderWithoutHostIsNotExecuted(t *testing.T) {
	delegate := &artifactScriptedProvider{
		submitWithHost: plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote"}},
	}
	bridge, err := New(delegate)
	if err != nil {
		t.Fatal(err)
	}
	result := bridge.Submit(context.Background(), validExecutionSnapshot())
	if result.Disposition != provider.SubmissionNotSent || result.Failure == nil {
		t.Fatalf("Submit without host = %#v", result)
	}
	if result.Failure.Code != "plugin_artifact_host_unavailable" || result.Failure.Liability != provider.LiabilityNone {
		t.Fatalf("host failure evidence = %#v", result.Failure)
	}
	if delegate.submitWithHostCalls != 0 || delegate.submitCalls != 0 {
		t.Fatalf("ArtifactProvider executed without host: withHost=%d legacy=%d", delegate.submitWithHostCalls, delegate.submitCalls)
	}
}

func TestArtifactHostScopesInputReferencesToFrozenRequest(t *testing.T) {
	host := &recordingArtifactHost{}
	delegate := &scopeProbeProvider{
		artifactScriptedProvider: artifactScriptedProvider{
			submitWithHost: plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote"}},
		},
	}
	bridge, err := NewWithConfig(delegate, ProviderConfig{ArtifactHostFactory: func(context.Context, provider.ExecutionSnapshot) (plugin.ArtifactHost, error) {
		return host, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := validExecutionSnapshot()
	snapshot.Request.Inputs = []coremedia.ArtifactReference{{ArtifactID: "input"}}
	result := bridge.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionAccepted {
		t.Fatalf("scoped host submission = %#v", result)
	}
	if delegate.allowedErr != nil || delegate.deniedErr == nil {
		t.Fatalf("host scope errors = allowed=%v denied=%v", delegate.allowedErr, delegate.deniedErr)
	}
	if host.openCalls != 1 {
		t.Fatalf("underlying host open calls = %d, want only authorized input", host.openCalls)
	}
}

func TestArtifactCompletionRejectsUnsafeMIMEAndBounds(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*plugin.Completion)
		max    int64
	}{
		{name: "non image", mutate: func(c *plugin.Completion) { c.Outputs[0].MediaType = "text/plain" }},
		{name: "wildcard", mutate: func(c *plugin.Completion) { c.Outputs[0].MediaType = "image/*" }},
		{name: "surrounding whitespace", mutate: func(c *plugin.Completion) { c.Outputs[0].MediaType = " image/png" }},
		{name: "invalid media type", mutate: func(c *plugin.Completion) { c.Outputs[0].MediaType = "image/png; bad" }},
		{name: "claimed size", max: 2, mutate: func(c *plugin.Completion) { c.Outputs[0].SizeBytes = 3 }},
		{name: "too many outputs", mutate: func(c *plugin.Completion) {
			second, _ := trackedOutput("second")
			c.Outputs = append(c.Outputs, second)
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			completion, source := validPluginCompletion("png")
			test.mutate(&completion)
			delegate := &scriptedProvider{submit: plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: &completion}}
			config := ProviderConfig{MaxOutputBytes: test.max}
			bridge, err := NewWithConfig(delegate, config)
			if err != nil {
				t.Fatal(err)
			}
			result := bridge.Submit(context.Background(), validExecutionSnapshot())
			if result.Disposition != provider.SubmissionAmbiguous || result.Failure == nil {
				t.Fatalf("unsafe completion accepted: %#v", result)
			}
			if result.Failure.Liability != provider.LiabilityConfirmed || result.Failure.Stage != provider.ExchangeResponseCompleted {
				t.Fatalf("unsafe completion lost liability evidence: %#v", result.Failure)
			}
			if source.closeCalls == 0 {
				t.Fatal("invalid completion did not close its output reader")
			}
		})
	}
}

func TestBoundedPluginReaderRejectsActualOversizeAndEmptyOutput(t *testing.T) {
	oversized, oversizedSource := validPluginCompletion("abcd")
	oversized.Outputs[0].SizeBytes = 3
	bridge, err := NewWithConfig(&scriptedProvider{submit: plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: &oversized}}, ProviderConfig{MaxOutputBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	result := bridge.Submit(context.Background(), validExecutionSnapshot())
	if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
		t.Fatalf("oversized stream was rejected before transfer: %#v", result)
	}
	payload, readErr := io.ReadAll(result.Completion.Outputs[0].Inline)
	if !errors.Is(readErr, ErrArtifactOutputTooLarge) || string(payload) != "abc" {
		t.Fatalf("oversized stream read = %q/%v", payload, readErr)
	}
	if oversizedSource.closeCalls == 0 {
		t.Fatal("oversized stream was not closed")
	}

	empty, emptySource := validPluginCompletion("")
	empty.Outputs[0].SizeBytes = 0
	emptyBridge, err := New(&scriptedProvider{submit: plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: &empty}})
	if err != nil {
		t.Fatal(err)
	}
	emptyResult := emptyBridge.Submit(context.Background(), validExecutionSnapshot())
	if emptyResult.Disposition != provider.SubmissionCompleted || emptyResult.Completion == nil {
		t.Fatalf("empty stream was rejected before transfer: %#v", emptyResult)
	}
	_, readErr = io.ReadAll(emptyResult.Completion.Outputs[0].Inline)
	if !errors.Is(readErr, ErrArtifactOutputEmpty) {
		t.Fatalf("empty stream read error = %v", readErr)
	}
	if emptySource.closeCalls == 0 {
		t.Fatal("empty stream was not closed")
	}
}

func TestInvalidPublicOutcomesFailClosed(t *testing.T) {
	bridge, err := New(&scriptedProvider{})
	if err != nil {
		t.Fatal(err)
	}
	submission := bridge.Submit(context.Background(), validExecutionSnapshot())
	if submission.Disposition != provider.SubmissionAmbiguous || submission.Failure == nil || submission.Failure.Liability != provider.LiabilityPossible {
		t.Fatalf("invalid Submit() = %#v", submission)
	}
	poll := bridge.Poll(context.Background(), validOperationContext())
	if poll.Disposition != provider.PollAmbiguous || poll.Failure == nil || poll.Failure.Liability != provider.LiabilityPossible {
		t.Fatalf("invalid Poll() = %#v", poll)
	}
	cancel := bridge.Cancel(context.Background(), validOperationContext())
	if cancel.Disposition != provider.CancellationAmbiguous || cancel.Failure == nil {
		t.Fatalf("invalid Cancel() = %#v", cancel)
	}
	reconciled := bridge.Reconcile(context.Background(), validReconciliationRequest())
	if reconciled.Disposition != provider.ReconciliationReviewRequired || reconciled.Failure == nil {
		t.Fatalf("invalid Reconcile() = %#v", reconciled)
	}
}

func TestContextCancellationDoesNotCallPlugin(t *testing.T) {
	delegate := &scriptedProvider{
		submit:    plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote"}},
		poll:      plugin.PollResult{Disposition: plugin.PollPending},
		cancel:    plugin.Cancellation{Disposition: plugin.CancellationConfirmed},
		reconcile: plugin.Reconciliation{Disposition: plugin.ReconciliationPending, Remote: &plugin.RemoteOperation{ID: "remote"}},
	}
	bridge, err := New(delegate)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	submission := bridge.Submit(ctx, validExecutionSnapshot())
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil {
		t.Fatalf("canceled Submit() = %#v", submission)
	}
	poll := bridge.Poll(ctx, validOperationContext())
	if poll.Disposition != provider.PollAmbiguous || poll.Failure == nil {
		t.Fatalf("canceled Poll() = %#v", poll)
	}
	cancellation := bridge.Cancel(ctx, validOperationContext())
	if cancellation.Disposition != provider.CancellationNotSent || cancellation.Failure == nil {
		t.Fatalf("canceled Cancel() = %#v", cancellation)
	}
	reconciled := bridge.Reconcile(ctx, validReconciliationRequest())
	if reconciled.Disposition != provider.ReconciliationReviewRequired || reconciled.Failure == nil {
		t.Fatalf("canceled Reconcile() = %#v", reconciled)
	}
	if delegate.submitCalls != 0 || delegate.pollCalls != 0 || delegate.cancelCalls != 0 || delegate.reconcileCalls != 0 {
		t.Fatalf("plugin calls after canceled context: submit=%d poll=%d cancel=%d reconcile=%d", delegate.submitCalls, delegate.pollCalls, delegate.cancelCalls, delegate.reconcileCalls)
	}
}

func TestPlanConvertsCanonicalRequestAndDecision(t *testing.T) {
	delegate := &scriptedProvider{plan: plugin.LosslessCapability()}
	bridge, err := New(delegate)
	if err != nil {
		t.Fatal(err)
	}
	decision := bridge.PlanSubmission(validExecutionSnapshot().Capability())
	if !decision.IsLossless() {
		t.Fatalf("PlanSubmission() = %#v, want lossless", decision)
	}
	if delegate.lastPlan.Request.Kind != media.KindImage || delegate.lastPlan.Request.Output.Count != 1 || delegate.lastPlan.Request.PublicModelID != "model" {
		t.Fatalf("converted plan request = %#v", delegate.lastPlan.Request)
	}
}

func TestPlanRejectsInvalidInternalSnapshotBeforePluginCall(t *testing.T) {
	delegate := &scriptedProvider{plan: plugin.LosslessCapability()}
	bridge, err := New(delegate)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := validExecutionSnapshot().Capability()
	snapshot.ChannelID = ""
	decision := bridge.PlanSubmission(snapshot)
	if decision.IsLossless() || delegate.planCalls != 0 {
		t.Fatalf("invalid snapshot was planned: decision=%#v calls=%d", decision, delegate.planCalls)
	}
}

func TestReconcileInvalidEvidenceReturnsValidReviewOutcome(t *testing.T) {
	bridge, err := New(&scriptedProvider{})
	if err != nil {
		t.Fatal(err)
	}
	request := validReconciliationRequest()
	request.Remote = &provider.RemoteOperation{}
	result := bridge.Reconcile(context.Background(), request)
	if result.Remote != nil {
		t.Fatalf("invalid remote leaked into review result: %#v", result.Remote)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("review result is invalid: %v", err)
	}
}

func TestReconcileBindsReturnedRemoteToAttemptEvidence(t *testing.T) {
	tests := []struct {
		name            string
		request         func() provider.ReconciliationRequest
		returnedRemote  *plugin.RemoteOperation
		wantDisposition provider.ReconciliationDisposition
		wantRemoteID    string
	}{
		{
			name: "exact durable remote",
			request: func() provider.ReconciliationRequest {
				return validReconciliationRequest()
			},
			returnedRemote:  &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "request"},
			wantDisposition: provider.ReconciliationPending,
			wantRemoteID:    "remote",
		},
		{
			name: "cross attempt remote id",
			request: func() provider.ReconciliationRequest {
				return validReconciliationRequest()
			},
			returnedRemote: &plugin.RemoteOperation{ID: "other", ProviderRequestID: "request"},
		},
		{
			name: "cross attempt provider request",
			request: func() provider.ReconciliationRequest {
				return validReconciliationRequest()
			},
			returnedRemote: &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "other"},
		},
		{
			name: "provider request id binds new remote id",
			request: func() provider.ReconciliationRequest {
				request := validReconciliationRequest()
				request.Remote = nil
				request.ProviderRequestID = "request"
				return request
			},
			returnedRemote:  &plugin.RemoteOperation{ID: "resolved", ProviderRequestID: "request"},
			wantDisposition: provider.ReconciliationPending,
			wantRemoteID:    "resolved",
		},
		{
			name: "idempotency only cannot bind remote",
			request: func() provider.ReconciliationRequest {
				request := validReconciliationRequest()
				request.Remote = nil
				request.ProviderRequestID = ""
				return request
			},
			returnedRemote: &plugin.RemoteOperation{ID: "invented", ProviderRequestID: ""},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			delegate := &scriptedProvider{reconcile: plugin.Reconciliation{
				Disposition: plugin.ReconciliationPending,
				Remote:      test.returnedRemote,
			}}
			bridge, err := New(delegate)
			if err != nil {
				t.Fatal(err)
			}
			result := bridge.Reconcile(context.Background(), test.request())
			if err := result.Validate(); err != nil {
				t.Fatalf("bridge returned invalid reconciliation: %v (%#v)", err, result)
			}
			if test.wantDisposition == "" {
				if result.Disposition != provider.ReconciliationReviewRequired || result.Failure == nil {
					t.Fatalf("unbound remote was accepted: %#v", result)
				}
				if result.Remote != nil && result.Remote.ID != "remote" {
					t.Fatalf("unbound remote leaked into result: %#v", result.Remote)
				}
				return
			}
			if result.Disposition != test.wantDisposition || result.Remote == nil || result.Remote.ID != test.wantRemoteID {
				t.Fatalf("bound remote result = %#v", result)
			}
		})
	}
}

func TestReconcileRejectsUnsafePluginOutputFields(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*scriptedProvider)
		call      func(*Provider) (string, *provider.Failure)
	}{
		{
			name: "remote provider request control",
			configure: func(delegate *scriptedProvider) {
				delegate.submit = plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote", ProviderRequestID: "bad\nrequest"}}
			},
			call: func(bridge *Provider) (string, *provider.Failure) {
				result := bridge.Submit(context.Background(), validExecutionSnapshot())
				return string(result.Disposition), result.Failure
			},
		},
		{
			name: "failure message control",
			configure: func(delegate *scriptedProvider) {
				failure := ambiguousPluginFailure()
				failure.Message = "unsafe\nmessage"
				delegate.poll = plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: failure}
			},
			call: func(bridge *Provider) (string, *provider.Failure) {
				result := bridge.Poll(context.Background(), validOperationContext())
				return string(result.Disposition), result.Failure
			},
		},
		{
			name: "retry after over limit",
			configure: func(delegate *scriptedProvider) {
				delegate.poll = plugin.PollResult{Disposition: plugin.PollPending, RetryAfter: 24*time.Hour + time.Second}
			},
			call: func(bridge *Provider) (string, *provider.Failure) {
				result := bridge.Poll(context.Background(), validOperationContext())
				return string(result.Disposition), result.Failure
			},
		},
		{
			name: "reconciliation exchange id control",
			configure: func(delegate *scriptedProvider) {
				failure := ambiguousPluginFailure()
				failure.ExchangeID = "bad\texchange"
				delegate.reconcile = plugin.Reconciliation{Disposition: plugin.ReconciliationUnknown, Failure: failure}
			},
			call: func(bridge *Provider) (string, *provider.Failure) {
				result := bridge.Reconcile(context.Background(), validReconciliationRequest())
				return string(result.Disposition), result.Failure
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			delegate := &scriptedProvider{}
			test.configure(delegate)
			bridge, err := New(delegate)
			if err != nil {
				t.Fatal(err)
			}
			disposition, failure := test.call(bridge)
			if failure == nil || disposition == "" {
				t.Fatalf("unsafe output was accepted: disposition=%q failure=%#v", disposition, failure)
			}
			if err := failure.Validate(); err != nil {
				t.Fatalf("fallback failure invalid: %v", err)
			}
			if strings.ContainsAny(failure.Message, "\r\n\t") {
				t.Fatalf("unsafe control character leaked in fallback message: %q", failure.Message)
			}
		})
	}
}

func assertConfirmedTransferFailure(t *testing.T, failure *provider.Failure) {
	t.Helper()
	if failure.Code != "plugin_completed_requires_artifact_transfer" {
		t.Fatalf("failure code = %q", failure.Code)
	}
	if failure.Liability != provider.LiabilityConfirmed || failure.Retry != provider.RetryReconcile || failure.Stage != provider.ExchangeResponseCompleted {
		t.Fatalf("failure evidence = %#v", failure)
	}
	if err := failure.Validate(); err != nil {
		t.Fatalf("failure invalid: %v", err)
	}
}

type scriptedProvider struct {
	manifest       plugin.Manifest
	plan           plugin.CapabilityDecision
	submit         plugin.Submission
	poll           plugin.PollResult
	cancel         plugin.Cancellation
	reconcile      plugin.Reconciliation
	lastPlan       plugin.PlanInput
	planCalls      int
	submitCalls    int
	pollCalls      int
	cancelCalls    int
	reconcileCalls int
}

func (p *scriptedProvider) Manifest() plugin.Manifest {
	if p.manifest.Key.ID != "" {
		return p.manifest
	}
	return validManifest()
}
func (*scriptedProvider) IsProviderPlugin() {}
func (p *scriptedProvider) Plan(input plugin.PlanInput) plugin.CapabilityDecision {
	p.planCalls++
	p.lastPlan = input
	if p.plan == (plugin.CapabilityDecision{}) {
		return plugin.LosslessCapability()
	}
	return p.plan
}
func (p *scriptedProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	p.submitCalls++
	return p.submit
}
func (p *scriptedProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	p.pollCalls++
	return p.poll
}
func (p *scriptedProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	p.cancelCalls++
	return p.cancel
}
func (p *scriptedProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	p.reconcileCalls++
	return p.reconcile
}

func validManifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "test-provider", Version: "v1"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "test provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func validExecutionSnapshot() provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		TenantID:               "tenant",
		JobID:                  "job",
		AttemptID:              "attempt",
		Protocol:               "OPENAI",
		ChannelID:              "channel",
		CredentialID:           "credential",
		UpstreamModelID:        "upstream-model",
		AdapterRevision:        "adapter/v1",
		TemplateRevision:       "template/v1",
		ProviderIdempotencyKey: "idempotency",
		Request: coremedia.Request{
			RequestID:     "request",
			Kind:          coremedia.KindImage,
			Operation:     coremedia.OperationGenerate,
			PublicModelID: "model",
			Prompt:        "draw a line",
			Output:        coremedia.OutputOptions{Count: 1},
		},
	}
}

func validOperationContext() provider.OperationContext {
	return provider.OperationContext{Execution: validExecutionSnapshot(), Remote: provider.RemoteOperation{ID: "remote", ProviderRequestID: "request"}}
}

func validReconciliationRequest() provider.ReconciliationRequest {
	return provider.ReconciliationRequest{Execution: validExecutionSnapshot(), Remote: &provider.RemoteOperation{ID: "remote", ProviderRequestID: "request"}}
}

func notSentPluginFailure() *plugin.Failure {
	return &plugin.Failure{Class: plugin.FailureTransport, Code: "connect_failed", Retry: plugin.RetrySameAttempt, Liability: plugin.LiabilityNone, Stage: plugin.ExchangeBeforeRequestWrite}
}

func rejectedFailure() *plugin.Failure {
	return &plugin.Failure{Class: plugin.FailureRateLimited, Code: "rate_limited", Retry: plugin.RetryNewAttemptRoute, RetryAfter: time.Second, Liability: plugin.LiabilityNone, Stage: plugin.ExchangeResponseCompleted}
}

func ambiguousPluginFailure() *plugin.Failure {
	return &plugin.Failure{Class: plugin.FailureTransport, Code: "timeout_after_write", Retry: plugin.RetryReconcile, Liability: plugin.LiabilityPossible, Stage: plugin.ExchangeRequestWriteStarted}
}

func terminalPluginFailure() *plugin.Failure {
	return &plugin.Failure{Class: plugin.FailureProvider, Code: "remote_failed", Retry: plugin.RetryNone, Liability: plugin.LiabilityConfirmed, Stage: plugin.ExchangeResponseCompleted}
}

var _ plugin.Provider = (*scriptedProvider)(nil)

type trackedReadCloser struct {
	*bytes.Reader
	closeCalls int
}

func (reader *trackedReadCloser) Close() error {
	if reader != nil {
		reader.closeCalls++
	}
	return nil
}

func trackedOutput(payload string) (plugin.ArtifactOutput, *trackedReadCloser) {
	source := &trackedReadCloser{Reader: bytes.NewReader([]byte(payload))}
	return plugin.ArtifactOutput{MediaType: "image/png", Reader: source, SizeBytes: int64(len(payload))}, source
}

func validPluginCompletion(payload string) (plugin.Completion, *trackedReadCloser) {
	output, source := trackedOutput(payload)
	return plugin.Completion{
		Outputs:           []plugin.ArtifactOutput{output},
		RevisedPrompt:     "revised prompt",
		ProviderRequestID: "provider-request",
		Usage:             media.Usage{InputUnits: 2, OutputUnits: 1},
		UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: 1}},
		Warnings:          []string{"provider warning"},
	}, source
}

type artifactScriptedProvider struct {
	scriptedProvider
	submitWithHost         plugin.Submission
	pollWithHost           plugin.PollResult
	reconcileWithHost      plugin.Reconciliation
	submitWithHostCalls    int
	pollWithHostCalls      int
	reconcileWithHostCalls int
	lastSubmitHost         plugin.ArtifactHost
	lastPollHost           plugin.ArtifactHost
	lastReconcileHost      plugin.ArtifactHost
}

type scopeProbeProvider struct {
	artifactScriptedProvider
	allowedErr error
	deniedErr  error
}

func (p *scopeProbeProvider) SubmitWithHost(ctx context.Context, _ plugin.Attempt, host plugin.ArtifactHost) plugin.Submission {
	p.submitWithHostCalls++
	input, err := host.OpenInput(ctx, media.ArtifactRef{ArtifactID: "input"})
	p.allowedErr = err
	if err == nil && input.Reader != nil {
		_ = input.Reader.Close()
	}
	_, p.deniedErr = host.OpenInput(ctx, media.ArtifactRef{ArtifactID: "not-in-request"})
	return p.submitWithHost
}

func (p *artifactScriptedProvider) SubmitWithHost(_ context.Context, _ plugin.Attempt, host plugin.ArtifactHost) plugin.Submission {
	p.submitWithHostCalls++
	p.lastSubmitHost = host
	return p.submitWithHost
}

func (p *artifactScriptedProvider) PollWithHost(_ context.Context, _ plugin.RemoteOperation, host plugin.ArtifactHost) plugin.PollResult {
	p.pollWithHostCalls++
	p.lastPollHost = host
	return p.pollWithHost
}

func (p *artifactScriptedProvider) ReconcileWithHost(_ context.Context, _ plugin.ReconcileRequest, host plugin.ArtifactHost) plugin.Reconciliation {
	p.reconcileWithHostCalls++
	p.lastReconcileHost = host
	return p.reconcileWithHost
}

type recordingArtifactHost struct {
	openCalls  int
	writeCalls int
	openErr    error
	writeErr   error
}

func (host *recordingArtifactHost) OpenInput(_ context.Context, reference media.ArtifactRef) (plugin.ArtifactInput, error) {
	host.openCalls++
	if host.openErr != nil {
		return plugin.ArtifactInput{}, host.openErr
	}
	payload := []byte("input")
	return plugin.ArtifactInput{
		Ref:       reference,
		Reader:    io.NopCloser(bytes.NewReader(payload)),
		MediaType: "image/png",
		Filename:  "input.png",
		SizeBytes: int64(len(payload)),
	}, nil
}

func (host *recordingArtifactHost) WriteOutput(_ context.Context, spec plugin.ArtifactOutputSpec, _ io.Reader) (plugin.ArtifactOutput, error) {
	host.writeCalls++
	if host.writeErr != nil {
		return plugin.ArtifactOutput{}, host.writeErr
	}
	payload := []byte("output")
	return plugin.ArtifactOutput{MediaType: spec.MediaType, Reader: io.NopCloser(bytes.NewReader(payload)), SizeBytes: int64(len(payload))}, nil
}

var _ plugin.ArtifactProvider = (*artifactScriptedProvider)(nil)
var _ plugin.ArtifactHost = (*recordingArtifactHost)(nil)
