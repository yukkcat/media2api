package pluginbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

func TestNewClientValidatesAndFreezesDelegate(t *testing.T) {
	if _, err := NewClient(nil); !errors.Is(err, ErrNilClient) {
		t.Fatalf("NewClient(nil) error = %v, want ErrNilClient", err)
	}
	var typedNil *scriptedClient
	if _, err := NewClient(typedNil); !errors.Is(err, ErrNilClient) {
		t.Fatalf("NewClient(typed nil) error = %v, want ErrNilClient", err)
	}
	wrongKind := &scriptedClient{manifest: clientManifest(plugin.PluginKindProvider, plugin.LifecyclePublished)}
	if _, err := NewClient(wrongKind); err == nil {
		t.Fatal("NewClient accepted a Provider manifest")
	}
	draft := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecycleDraft)}
	if _, err := NewClient(draft); err == nil {
		t.Fatal("NewClient accepted a draft manifest")
	}

	delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished)}
	bridge, err := NewClientWithConfig(delegate, ClientConfig{
		Protocol:         "TEST",
		AdapterRevision:  "client/v1",
		DefaultDelivery:  intake.DeliveryURL,
		MaxResponseBytes: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	delegate.manifest.Key.Version = "v2"
	delegate.manifest.Name = "mutated"
	delegate.manifest.Capabilities[0] = "mutated"
	got := bridge.Manifest()
	if got.Key.Version != "v1" || got.Name != "test client" || got.Capabilities[0] != "image.generate" {
		t.Fatalf("bridge manifest changed after delegate mutation: %#v", got)
	}
	got.Capabilities[0] = "caller mutation"
	if bridge.Manifest().Capabilities[0] != "image.generate" {
		t.Fatal("bridge Manifest returned mutable capabilities")
	}
	if bridge.Identity() != (intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "client/v1"}) {
		t.Fatalf("identity = %#v", bridge.Identity())
	}
}

func TestNewClientDefaultsToCustomIdentity(t *testing.T) {
	bridge, err := NewClient(&scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished)})
	if err != nil {
		t.Fatal(err)
	}
	identity := bridge.Identity()
	if identity.Protocol != intake.ClientProtocolCustom || identity.TemplateRevision != "v1" || identity.AdapterRevision != "plugin/test-client/v1" {
		t.Fatalf("default identity = %#v", identity)
	}
	if bridge.Config().DefaultDelivery != intake.DeliveryArtifact {
		t.Fatalf("default delivery = %q", bridge.Config().DefaultDelivery)
	}
}

func TestRetiredClientCanRenderButCannotDecodeNewRequests(t *testing.T) {
	delegate := &scriptedClient{
		manifest: clientManifest(plugin.PluginKindClient, plugin.LifecycleRetired),
		decoded:  plugin.DecodedRequest{Request: validClientRequest(), ResponseMode: "sync"},
		response: plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))},
	}
	bridge, err := NewClient(delegate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.DecodeCommand(context.Background(), validInbound()); err == nil {
		t.Fatal("retired Client accepted a new Decode request")
	}
	if _, err := bridge.Render(context.Background(), plugin.RenderInput{JobID: "job-1", Status: "pending", Problem: &plugin.Problem{Code: "pending", Message: "pending"}}); err != nil {
		t.Fatalf("retired Client Render() error = %v", err)
	}
}

func TestDecodeCommandConvertsAndFreezesCanonicalRequest(t *testing.T) {
	options := map[string]json.RawMessage{"quality": json.RawMessage(`"high"`)}
	delegate := &scriptedClient{
		manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished),
		decoded: plugin.DecodedRequest{
			Request: media.Request{
				Kind:            media.KindImage,
				Operation:       media.OperationEdit,
				PublicModelID:   "public-model",
				Prompt:          "edit this",
				NegativePrompt:  "no blur",
				Inputs:          []media.ArtifactRef{{ArtifactID: "input-1"}},
				Mask:            &media.ArtifactRef{ArtifactID: "mask-1"},
				Output:          media.OutputOptions{Count: 2, Width: 1024, Height: 768, AspectRatio: "4:3", Quality: "high"},
				ProviderOptions: options,
			},
			ResponseMode: "async",
		},
	}
	bridge, err := NewClientWithConfig(delegate, ClientConfig{
		Protocol:        "TEST",
		AdapterRevision: "client/v1",
		DefaultDelivery: intake.DeliveryBase64,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := bridge.DecodeCommand(context.Background(), plugin.InboundRequest{
		Method:      "POST",
		Path:        "/v1/test",
		ContentType: "application/json",
		Body:        strings.NewReader(`{"prompt":"ignored"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	command := result.Command
	if result.ResponseMode != "async" || command.SubmissionID != "" {
		t.Fatalf("decode result = %#v", result)
	}
	if command.ClientProtocol != bridge.Identity() || command.Delivery != intake.DeliveryBase64 {
		t.Fatalf("command host fields = %#v", command)
	}
	if command.CanonicalRequest.RequestID != "" || command.CanonicalRequest.Kind != coremedia.KindImage || command.CanonicalRequest.Operation != coremedia.OperationEdit {
		t.Fatalf("canonical request identity = %#v", command.CanonicalRequest)
	}
	if len(command.CanonicalRequest.Inputs) != 1 || command.CanonicalRequest.Inputs[0].ArtifactID != "input-1" || command.CanonicalRequest.Mask == nil || command.CanonicalRequest.Mask.ArtifactID != "mask-1" {
		t.Fatalf("canonical inputs = %#v", command.CanonicalRequest)
	}
	if command.CanonicalRequest.ProviderOptions["quality"][0] != '"' {
		t.Fatalf("provider options were not copied: %#v", command.CanonicalRequest.ProviderOptions)
	}

	// The delegate still owns its decoded value. Mutating it after the bridge
	// returned must not alter the Intake command.
	delegate.decoded.Request.Inputs[0].ArtifactID = "changed"
	delegate.decoded.Request.ProviderOptions["quality"][0] = 'x'
	if command.CanonicalRequest.Inputs[0].ArtifactID != "input-1" || command.CanonicalRequest.ProviderOptions["quality"][0] != '"' {
		t.Fatalf("command aliases delegate memory: %#v", command.CanonicalRequest)
	}
}

func TestDecodeCommandRejectsInvalidBoundaryAndContext(t *testing.T) {
	delegate := &scriptedClient{
		manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished),
		decoded:  plugin.DecodedRequest{Request: validClientRequest(), ResponseMode: "sync"},
	}
	bridge, err := NewClient(delegate)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bridge.DecodeCommand(canceled, validInbound()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled DecodeCommand error = %v", err)
	}
	if delegate.decodeCalls != 0 {
		t.Fatalf("delegate Decode calls = %d, want 0", delegate.decodeCalls)
	}
	delegate.decoded.ResponseMode = "bad\nmode"
	if _, err := bridge.DecodeCommand(context.Background(), validInbound()); err == nil {
		t.Fatal("DecodeCommand accepted a control-bearing response mode")
	}
	delegate.decoded = plugin.DecodedRequest{Request: media.Request{Kind: media.Kind("video"), Operation: media.OperationGenerate, PublicModelID: "m", Prompt: "p", Output: media.OutputOptions{Count: 1}}, ResponseMode: "sync"}
	if _, err := bridge.DecodeCommand(context.Background(), validInbound()); err == nil {
		t.Fatal("DecodeCommand accepted a video SDK request")
	}
}

func TestRenderJobMapsSucceededMetadataOnly(t *testing.T) {
	delegate := &scriptedClient{
		manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished),
		response: plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))},
	}
	bridge, err := NewClientWithConfig(delegate, ClientConfig{Protocol: "TEST", AdapterRevision: "client/v1", MaxResponseBytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	source := succeededClientJob()
	source.Artifacts[0].URL = "https://objects.example/signed"
	source.Artifacts[0].Bytes = []byte("secret image bytes")
	response, err := bridge.RenderJob(context.Background(), source, source.Artifacts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("status code = %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "ok" {
		t.Fatalf("response body = %q, err=%v", body, err)
	}
	if delegate.renderInput.Status != "completed" || delegate.renderInput.Result == nil || delegate.renderInput.Problem != nil {
		t.Fatalf("render input = %#v", delegate.renderInput)
	}
	artifact := delegate.renderInput.Result.Artifacts[0]
	if artifact.ArtifactID != "artifact-1" || artifact.MediaType != "image/png" || artifact.SizeBytes != 12 {
		t.Fatalf("render artifact = %#v", artifact)
	}
}

func TestRenderJobMapsPendingFailedAndCanceled(t *testing.T) {
	statuses := []struct {
		name       string
		status     job.Status
		failure    *jobcontrol.FailureEvidence
		errorValue *jobcontrol.PublicError
		wantStatus string
		wantCode   string
	}{
		{name: "pending", status: job.StatusRunning, wantStatus: "pending", wantCode: "job_pending"},
		{name: "failed", status: job.StatusFailed, errorValue: &jobcontrol.PublicError{Code: "upstream_failed", Message: "failed", Retryable: true}, wantStatus: "failed", wantCode: "upstream_failed"},
		{name: "canceled", status: job.StatusCanceled, wantStatus: "canceled", wantCode: "job_canceled"},
	}
	for _, test := range statuses {
		t.Run(test.name, func(t *testing.T) {
			delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished), response: plugin.OutboundResponse{StatusCode: 202, Body: io.NopCloser(strings.NewReader("pending"))}}
			bridge, err := NewClientWithConfig(delegate, ClientConfig{Protocol: "TEST", AdapterRevision: "client/v1"})
			if err != nil {
				t.Fatal(err)
			}
			source := jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job-1", Status: test.status, ClientProtocol: intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "client/v1"}}, Error: test.errorValue, Failure: test.failure}
			if _, err := bridge.RenderJob(context.Background(), source, nil, nil); err != nil {
				t.Fatal(err)
			}
			if delegate.renderInput.Status != test.wantStatus || delegate.renderInput.Problem == nil || delegate.renderInput.Problem.Code != test.wantCode {
				t.Fatalf("render input = %#v", delegate.renderInput)
			}
		})
	}
}

func TestRenderResponseIsBoundedAndClosed(t *testing.T) {
	body := &trackedClientBody{Reader: *bytes.NewReader([]byte("too long"))}
	delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished), response: plugin.OutboundResponse{StatusCode: 200, Body: body}}
	bridge, err := NewClientWithConfig(delegate, ClientConfig{Protocol: "TEST", AdapterRevision: "client/v1", MaxResponseBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	input := plugin.RenderInput{JobID: "job-1", Status: "pending", Problem: &plugin.Problem{Code: "job_pending", Message: "pending", Retryable: true}}
	if _, err := bridge.Render(context.Background(), input); !errors.Is(err, ErrClientResponseTooLarge) {
		t.Fatalf("Render() error = %v, want ErrClientResponseTooLarge", err)
	}
	if body.closeCalls != 1 {
		t.Fatalf("plugin response close calls = %d, want 1", body.closeCalls)
	}
}

func TestRenderRejectsInvalidPluginResponseAndCanceledContext(t *testing.T) {
	invalidBody := &trackedClientBody{Reader: *bytes.NewReader([]byte("invalid"))}
	delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished), response: plugin.OutboundResponse{StatusCode: 0, Body: invalidBody}}
	bridge, err := NewClient(delegate)
	if err != nil {
		t.Fatal(err)
	}
	input := plugin.RenderInput{JobID: "job-1", Status: "pending", Problem: &plugin.Problem{Code: "job_pending", Message: "pending", Retryable: true}}
	if _, err := bridge.Render(context.Background(), input); err == nil {
		t.Fatal("Render accepted an invalid plugin response")
	}
	if invalidBody.closeCalls != 1 {
		t.Fatalf("invalid response close calls = %d, want 1", invalidBody.closeCalls)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	delegate.response = plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}
	calledBeforeCancel := delegate.renderCalls
	if _, err := bridge.Render(canceled, input); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Render error = %v", err)
	}
	if delegate.renderCalls != calledBeforeCancel {
		t.Fatalf("delegate Render calls = %d, want %d after cancellation", delegate.renderCalls, calledBeforeCancel)
	}
}

func validInbound() plugin.InboundRequest {
	return plugin.InboundRequest{Method: "POST", Path: "/v1/test", ContentType: "application/json", Body: strings.NewReader(`{}`)}
}

func validClientRequest() media.Request {
	return media.Request{Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "model", Prompt: "draw", Output: media.OutputOptions{Count: 1}}
}

func clientManifest(kind plugin.PluginKind, lifecycle plugin.Lifecycle) plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: kind, ID: "test-client", Version: "v1"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "test client",
		Capabilities:  []string{"image.generate"},
		Lifecycle:     lifecycle,
	}
}

func succeededClientJob() jobcontrol.Job {
	return jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: "job-1", Status: job.StatusSucceeded, ClientProtocol: intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "client/v1"}},
		Result: &coremedia.Result{
			Artifacts: []coremedia.ArtifactResult{{ArtifactID: "artifact-1", MediaType: "image/png", SizeBytes: 12, Width: 1024, Height: 768}},
			Usage:     coremedia.Usage{InputUnits: 1, OutputUnits: 1},
		},
		Artifacts: []jobcontrol.Artifact{{ID: "artifact-1", MediaType: "image/png", SizeBytes: 12, Width: 1024, Height: 768, ContentStatus: "AVAILABLE", RetentionStatus: "RETAINED"}},
	}
}

func TestRenderJobRejectsMismatchedClientProtocolIdentity(t *testing.T) {
	delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished), response: plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}}
	bridge, err := NewClientWithConfig(delegate, ClientConfig{Protocol: "TEST", AdapterRevision: "client/v1"})
	if err != nil {
		t.Fatal(err)
	}
	source := succeededClientJob()
	source.Snapshot.ClientProtocol.AdapterRevision = "client/v2"
	if _, err := bridge.RenderJob(context.Background(), source, nil, nil); err == nil {
		t.Fatal("RenderJob accepted a Job from a different Client Protocol revision")
	}
	if delegate.renderCalls != 0 {
		t.Fatalf("delegate Render calls = %d, want 0", delegate.renderCalls)
	}
}

type scriptedClient struct {
	manifest    plugin.Manifest
	decoded     plugin.DecodedRequest
	decodeErr   error
	response    plugin.OutboundResponse
	renderErr   error
	renderInput plugin.RenderInput
	decodeCalls int
	renderCalls int
}

func (c *scriptedClient) Manifest() plugin.Manifest { return c.manifest }
func (*scriptedClient) IsClientPlugin()             {}

func (c *scriptedClient) Decode(context.Context, plugin.InboundRequest) (plugin.DecodedRequest, error) {
	c.decodeCalls++
	return c.decoded, c.decodeErr
}

func (c *scriptedClient) Render(_ context.Context, input plugin.RenderInput) (plugin.OutboundResponse, error) {
	c.renderCalls++
	c.renderInput = input
	return c.response, c.renderErr
}

type trackedClientBody struct {
	bytes.Reader
	closeCalls int
}

func (body *trackedClientBody) Close() error {
	body.closeCalls++
	return nil
}

var _ plugin.Client = (*scriptedClient)(nil)
