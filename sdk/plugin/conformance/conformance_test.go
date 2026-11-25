package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

type probeClient struct{}

func (probeClient) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Key:        plugin.PluginKey{Kind: plugin.PluginKindClient, ID: "probe-client", Version: "1.0.0"},
		APIVersion: plugin.APIVersionV1, SchemaVersion: plugin.SchemaVersionV1,
		Name: "probe client", Lifecycle: plugin.LifecyclePublished,
	}
}
func (probeClient) IsClientPlugin() {}
func (probeClient) Decode(_ context.Context, request plugin.InboundRequest) (plugin.DecodedRequest, error) {
	var decoded media.Request
	if err := json.NewDecoder(request.Body).Decode(&decoded); err != nil {
		return plugin.DecodedRequest{}, err
	}
	return plugin.DecodedRequest{Request: decoded, ResponseMode: "sync"}, nil
}
func (probeClient) Render(_ context.Context, input plugin.RenderInput) (plugin.OutboundResponse, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return plugin.OutboundResponse{}, err
	}
	return plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

type scriptedClient struct {
	response plugin.OutboundResponse
	err      error
}

func (scriptedClient) Manifest() plugin.Manifest { return probeClient{}.Manifest() }
func (scriptedClient) IsClientPlugin()           {}
func (scriptedClient) Decode(context.Context, plugin.InboundRequest) (plugin.DecodedRequest, error) {
	return plugin.DecodedRequest{Request: fixture().Plan.Request, ResponseMode: "sync"}, nil
}
func (client scriptedClient) Render(context.Context, plugin.RenderInput) (plugin.OutboundResponse, error) {
	return client.response, client.err
}

type probeProvider struct {
	manifest plugin.Manifest
}

func (p probeProvider) Manifest() plugin.Manifest { return p.manifest }
func (p probeProvider) IsProviderPlugin()         {}
func (p probeProvider) Plan(plugin.PlanInput) plugin.CapabilityDecision {
	return plugin.LosslessCapability()
}
func (p probeProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	return plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote-1"}}
}
func (p probeProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	return plugin.PollResult{Disposition: plugin.PollPending}
}
func (p probeProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	return plugin.Cancellation{Disposition: plugin.CancellationNotSupported}
}
func (p probeProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	return plugin.Reconciliation{Disposition: plugin.ReconciliationUnknown, Failure: &plugin.Failure{
		Class: plugin.FailureInternal, Code: "probe", Retry: plugin.RetryReconcile,
		Liability: plugin.LiabilityPossible, Stage: plugin.ExchangeRequestWriteStarted,
	}}
}

type lifecycleCalls struct {
	submit    int
	poll      int
	cancel    int
	reconcile int
}

type scriptedProvider struct {
	manifest       plugin.Manifest
	plan           plugin.CapabilityDecision
	submission     plugin.Submission
	poll           plugin.PollResult
	reconciliation plugin.Reconciliation
	calls          *lifecycleCalls
}

func (p scriptedProvider) Manifest() plugin.Manifest { return p.manifest }
func (p scriptedProvider) IsProviderPlugin()         {}
func (p scriptedProvider) Plan(plugin.PlanInput) plugin.CapabilityDecision {
	return p.plan
}
func (p scriptedProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	if p.calls != nil {
		p.calls.submit++
	}
	return p.submission
}
func (p scriptedProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	if p.calls != nil {
		p.calls.poll++
	}
	return p.poll
}
func (p scriptedProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	if p.calls != nil {
		p.calls.cancel++
	}
	return plugin.Cancellation{Disposition: plugin.CancellationNotSupported}
}
func (p scriptedProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	if p.calls != nil {
		p.calls.reconcile++
	}
	return p.reconciliation
}

func publishedProviderManifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "scripted", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "scripted provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func completedResult() *media.Result {
	return &media.Result{Artifacts: []media.Artifact{{ArtifactID: "artifact-1", MediaType: "image/png"}}}
}

func noExchangeFailure() *plugin.Failure {
	return &plugin.Failure{
		Class: plugin.FailureTransport, Code: "before_write", Message: "not sent",
		Retry: plugin.RetrySameAttempt, Liability: plugin.LiabilityNone,
		Stage: plugin.ExchangeBeforeRequestWrite,
	}
}

func rejectedFailure() *plugin.Failure {
	return &plugin.Failure{
		Class: plugin.FailureInvalidRequest, Code: "rejected", Message: "bad request",
		Retry: plugin.RetryNewAttemptAny, Liability: plugin.LiabilityNone,
		Stage: plugin.ExchangeResponseCompleted,
	}
}

func ambiguousFailure() *plugin.Failure {
	return &plugin.Failure{
		Class: plugin.FailureTransport, Code: "unknown", Message: "exchange outcome is unknown",
		Retry: plugin.RetryReconcile, Liability: plugin.LiabilityPossible,
		Stage: plugin.ExchangeRequestWriteStarted,
	}
}

func pendingReconciliation() plugin.Reconciliation {
	return plugin.Reconciliation{
		Disposition: plugin.ReconciliationPending,
		Remote:      &plugin.RemoteOperation{ID: "remote-1"},
	}
}

func fixture() ProviderFixture {
	request := media.Request{
		Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "echo",
		Prompt: "hello", Output: media.OutputOptions{Count: 1},
	}
	return ProviderFixture{
		Plan:    plugin.PlanInput{Request: request, UpstreamModelID: "echo-v1", AdapterRevision: "echo/v1"},
		Attempt: plugin.Attempt{JobID: "job-1", AttemptID: "attempt-1", Request: request, UpstreamModelID: "echo-v1", ProviderIdempotencyKey: "idem-1"},
	}
}

func TestRunProviderExercisesAcceptedLifecycle(t *testing.T) {
	provider := probeProvider{manifest: plugin.Manifest{
		Key:        plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "probe", Version: "1.0.0"},
		APIVersion: plugin.APIVersionV1, SchemaVersion: plugin.SchemaVersionV1,
		Name: "probe", Lifecycle: plugin.LifecyclePublished,
	}}
	report, err := RunProvider(context.Background(), provider, fixture())
	if err != nil {
		t.Fatal(err)
	}
	if report.Submission == nil || report.Poll == nil || report.Cancellation != nil || report.Reconciliation != nil {
		t.Fatalf("incomplete lifecycle report: %+v", report)
	}
	remote := *report.Submission.Remote
	if _, err := RunProviderCancellation(context.Background(), provider, remote); err != nil {
		t.Fatal(err)
	}
	if _, err := RunProviderReconciliation(context.Background(), provider, plugin.ReconcileRequest{Remote: &remote}); err != nil {
		t.Fatal(err)
	}
}

func TestRunProviderDoesNotInventLifecycleCallsForTerminalSubmissions(t *testing.T) {
	tests := []struct {
		name       string
		submission plugin.Submission
	}{
		{
			name:       "not sent",
			submission: plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: noExchangeFailure()},
		},
		{
			name:       "completed",
			submission: plugin.Submission{Disposition: plugin.SubmissionCompleted, Result: completedResult()},
		},
		{
			name:       "rejected",
			submission: plugin.Submission{Disposition: plugin.SubmissionRejected, Failure: rejectedFailure()},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := &lifecycleCalls{}
			provider := scriptedProvider{
				manifest:   publishedProviderManifest(),
				plan:       plugin.LosslessCapability(),
				submission: test.submission,
				calls:      calls,
			}
			if _, err := RunProvider(context.Background(), provider, fixture()); err != nil {
				t.Fatal(err)
			}
			if calls.submit != 1 || calls.poll != 0 || calls.reconcile != 0 || calls.cancel != 0 {
				t.Fatalf("unexpected lifecycle calls: %+v", *calls)
			}
		})
	}
}

func TestRunProviderReconcilesAmbiguousSubmissionExactlyOnce(t *testing.T) {
	calls := &lifecycleCalls{}
	provider := scriptedProvider{
		manifest:       publishedProviderManifest(),
		plan:           plugin.LosslessCapability(),
		submission:     plugin.Submission{Disposition: plugin.SubmissionAmbiguous, Failure: ambiguousFailure()},
		reconciliation: pendingReconciliation(),
		calls:          calls,
	}
	report, err := RunProvider(context.Background(), provider, fixture())
	if err != nil {
		t.Fatal(err)
	}
	if report.Reconciliation == nil || report.Reconciliation.Disposition != plugin.ReconciliationPending {
		t.Fatalf("reconciliation = %+v", report.Reconciliation)
	}
	if calls.submit != 1 || calls.reconcile != 1 || calls.poll != 0 || calls.cancel != 0 {
		t.Fatalf("unexpected lifecycle calls: %+v", *calls)
	}
}

func TestRunProviderTreatsNilAndEmptyOptionalCollectionsAsEquivalent(t *testing.T) {
	input := fixture()
	input.Plan.Request.Inputs = nil
	input.Plan.Request.ProviderOptions = nil
	input.Attempt.Request.Inputs = []media.ArtifactRef{}
	input.Attempt.Request.ProviderOptions = map[string]json.RawMessage{}
	provider := scriptedProvider{
		manifest:   publishedProviderManifest(),
		plan:       plugin.LosslessCapability(),
		submission: plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: noExchangeFailure()},
	}
	if _, err := RunProvider(context.Background(), provider, input); err != nil {
		t.Fatalf("semantically equivalent requests were rejected: %v", err)
	}
}

func TestRunProviderRejectsUnboundProviderRequestIDForAmbiguousSubmission(t *testing.T) {
	calls := &lifecycleCalls{}
	provider := scriptedProvider{
		manifest:       publishedProviderManifest(),
		plan:           plugin.LosslessCapability(),
		submission:     plugin.Submission{Disposition: plugin.SubmissionAmbiguous, Failure: ambiguousFailure()},
		reconciliation: pendingReconciliation(),
		calls:          calls,
	}
	input := fixture()
	input.Reconcile = plugin.ReconcileRequest{ProviderRequestID: "unbound-request"}
	if _, err := RunProvider(context.Background(), provider, input); err == nil {
		t.Fatal("unbound provider request ID was accepted")
	}
	if calls.submit != 1 || calls.reconcile != 0 {
		t.Fatalf("unexpected lifecycle calls: %+v", *calls)
	}
}

func TestRunProviderReconcilesAmbiguousPollWithoutResubmitting(t *testing.T) {
	calls := &lifecycleCalls{}
	provider := scriptedProvider{
		manifest:       publishedProviderManifest(),
		plan:           plugin.LosslessCapability(),
		submission:     plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote-1"}},
		poll:           plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousFailure()},
		reconciliation: pendingReconciliation(),
		calls:          calls,
	}
	report, err := RunProvider(context.Background(), provider, fixture())
	if err != nil {
		t.Fatal(err)
	}
	if report.Poll == nil || report.Poll.Disposition != plugin.PollAmbiguous || report.Reconciliation == nil {
		t.Fatalf("incomplete ambiguous poll report: %+v", report)
	}
	if calls.submit != 1 || calls.poll != 1 || calls.reconcile != 1 || calls.cancel != 0 {
		t.Fatalf("unexpected lifecycle calls: %+v", *calls)
	}
}

func TestRunProviderRejectsUnpublishedManifestBeforeProviderCalls(t *testing.T) {
	calls := &lifecycleCalls{}
	manifest := publishedProviderManifest()
	manifest.Lifecycle = plugin.LifecycleDraft
	provider := scriptedProvider{manifest: manifest, plan: plugin.LosslessCapability(), calls: calls}
	if _, err := RunProvider(context.Background(), provider, fixture()); err == nil {
		t.Fatal("draft provider manifest was accepted")
	}
	if *calls != (lifecycleCalls{}) {
		t.Fatalf("provider was called before manifest validation: %+v", *calls)
	}
}

func TestRunClientExercisesDecodeAndRender(t *testing.T) {
	request := media.Request{Kind: media.KindImage, Operation: media.OperationGenerate,
		PublicModelID: "echo", Prompt: "hello", Output: media.OutputOptions{Count: 1}}
	fixture := ClientFixture{
		Inbound: plugin.InboundRequest{Method: "POST", Path: "/images", ContentType: "application/json", Body: strings.NewReader(`{"kind":"image","operation":"generate","public_model_id":"echo","prompt":"hello","output":{"count":1}}`)},
		Render:  plugin.RenderInput{JobID: "job-1", Status: "completed", Result: &media.Result{Artifacts: []media.Artifact{{ArtifactID: "art-1", MediaType: "image/png"}}}},
	}
	report, err := RunClient(context.Background(), probeClient{}, fixture)
	if err != nil {
		t.Fatal(err)
	}
	if report.Decoded.Request.PublicModelID != request.PublicModelID || report.Response.Body == nil {
		t.Fatalf("unexpected client report: %+v", report)
	}
	if _, err := ReadBoundedResponse(report.Response, 4096); err != nil {
		t.Fatal(err)
	}
}

func TestReadBoundedResponse(t *testing.T) {
	body, err := ReadBoundedResponse(plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, 2)
	if err != nil || string(body) != "ok" {
		t.Fatalf("body=%q err=%v", body, err)
	}
	if _, err := ReadBoundedResponse(plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("toolong"))}, 3); err == nil {
		t.Fatal("oversized response was accepted")
	}
	if body, err := ReadBoundedResponse(plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, int64(^uint64(0)>>1)); err != nil || string(body) != "ok" {
		t.Fatalf("max int64 response failed: body=%q err=%v", body, err)
	}
}

func TestReadBoundedResponseClosesBodyOnOverflow(t *testing.T) {
	body := &trackingReadCloser{Reader: strings.NewReader("too long")}
	if _, err := ReadBoundedResponse(plugin.OutboundResponse{StatusCode: 200, Body: body}, 3); err == nil {
		t.Fatal("oversized response was accepted")
	}
	if !body.closed {
		t.Fatal("response body was not closed after overflow")
	}
}

func TestReadBoundedResponseClosesBodyWhenResponseIsInvalid(t *testing.T) {
	body := &trackingReadCloser{Reader: strings.NewReader("ignored")}
	if _, err := ReadBoundedResponse(plugin.OutboundResponse{StatusCode: 0, Body: body}, 16); err == nil {
		t.Fatal("invalid response was accepted")
	}
	if !body.closed {
		t.Fatal("invalid response body was not closed")
	}
}

func TestRunClientClosesBodyWhenRenderFailsOrReturnsInvalidResponse(t *testing.T) {
	fixture := ClientFixture{
		Inbound: plugin.InboundRequest{Method: "POST", Path: "/images", ContentType: "application/json", Body: strings.NewReader("{}")},
		Render: plugin.RenderInput{JobID: "job-1", Status: "completed", Result: &media.Result{
			Artifacts: []media.Artifact{{ArtifactID: "art-1", MediaType: "image/png"}},
		}},
	}
	tests := []struct {
		name       string
		statusCode int
		err        error
	}{
		{name: "render error", statusCode: 200, err: errors.New("render failed")},
		{name: "invalid response", statusCode: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := &trackingReadCloser{Reader: strings.NewReader("ignored")}
			client := scriptedClient{response: plugin.OutboundResponse{StatusCode: test.statusCode, Body: body}, err: test.err}
			if _, err := RunClient(context.Background(), client, fixture); err == nil {
				t.Fatal("RunClient unexpectedly succeeded")
			}
			if !body.closed {
				t.Fatal("render response body was not closed")
			}
		})
	}
}

type trackingReadCloser struct {
	*strings.Reader
	closed bool
}

func (body *trackingReadCloser) Close() error {
	body.closed = true
	return nil
}
