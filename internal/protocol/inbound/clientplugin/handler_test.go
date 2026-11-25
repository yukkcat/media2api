package clientplugin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	clientplugin "github.com/yukkcat/media2api/internal/protocol/inbound/clientplugin"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	publicmedia "github.com/yukkcat/media2api/sdk/media"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestValidatePrefix(t *testing.T) {
	for _, prefix := range []string{"", "v1/", "/", "/v1/client", "/v1/client/?"} {
		if err := clientplugin.ValidatePrefix(prefix); err == nil {
			t.Errorf("ValidatePrefix(%q) accepted invalid prefix", prefix)
		}
	}
	if err := clientplugin.ValidatePrefix("/v1/client/"); err != nil {
		t.Fatalf("ValidatePrefix() error = %v", err)
	}
}

func TestHandlerDoesNotTreatJobsCollectionAsCreationRoute(t *testing.T) {
	identity := intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, AdapterRevision: "plugin/test-client/v1", TemplateRevision: "v1"}
	client, err := pluginbridge.NewClientWithConfig(testClient{}, pluginbridge.ClientConfig{
		Protocol: identity.Protocol, AdapterRevision: identity.AdapterRevision, TemplateRevision: identity.TemplateRevision,
		DefaultDelivery: intake.DeliveryArtifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := intake.AuthenticatedClient{TenantID: "ten_test", ClientKeyID: "ck_test"}
	creator := &testCreator{principal: principal, accepted: intake.CreateResult{Job: intake.JobSnapshot{ID: "job_test", ClientProtocol: identity, Status: job.StatusQueued}}}
	controller := &testController{job: jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job_test", ClientProtocol: identity, Status: job.StatusQueued}}}
	waiter, err := nativebridge.New(controller, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "client-token" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return principal, nil
	})
	handler, err := clientplugin.NewHandler(client, "/v1/client/", creator, controller, waiter, authenticator, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/client/jobs", strings.NewReader(`{"model":"image-pro","prompt":"draw"}`))
	request.Header.Set("Authorization", "Bearer client-token")
	request.Header.Set("Idempotency-Key", "idempotency-1")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("POST jobs status = %d, body = %s", response.Code, response.Body.String())
	}
	if creator.command.SubmissionID != "" {
		t.Fatal("POST jobs unexpectedly created a Job")
	}
}

func TestHandlerMapsUnprocessableIntakeFaultTo422(t *testing.T) {
	identity := intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, AdapterRevision: "plugin/test-client/v1", TemplateRevision: "v1"}
	client, err := pluginbridge.NewClientWithConfig(testClient{}, pluginbridge.ClientConfig{
		Protocol: identity.Protocol, AdapterRevision: identity.AdapterRevision, TemplateRevision: identity.TemplateRevision,
		DefaultDelivery: intake.DeliveryArtifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := intake.AuthenticatedClient{TenantID: "ten_test", ClientKeyID: "ck_test"}
	creator := &testCreator{err: intake.NewFault(intake.FaultUnprocessable, "policy_rejected", "The request cannot be processed", "prompt")}
	controller := &testController{}
	waiter, err := nativebridge.New(controller, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "client-token" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return principal, nil
	})
	handler, err := clientplugin.NewHandler(client, "/v1/client/", creator, controller, waiter, authenticator, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/client/generate", strings.NewReader(`{"model":"image-pro","prompt":"draw"}`))
	request.Header.Set("Authorization", "Bearer client-token")
	request.Header.Set("Idempotency-Key", "idempotency-422")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "policy_rejected") {
		t.Fatalf("response = %d %s; want 422 policy_rejected", response.Code, response.Body.String())
	}
}

func TestHandlerBridgesTrustedClientToDurableJob(t *testing.T) {
	for _, protocol := range []string{intake.ClientProtocolCustom, "OPENAI", "GEMINI", "MEDIA2API"} {
		t.Run(protocol, func(t *testing.T) { testTrustedClientDurableJob(t, protocol) })
	}
}

func testTrustedClientDurableJob(t *testing.T, protocol string) {
	t.Helper()
	identity := intake.ClientProtocolIdentity{Protocol: protocol, AdapterRevision: "plugin/test-client/v1"}
	if protocol == intake.ClientProtocolCustom {
		identity.TemplateRevision = "v1"
	}
	client, err := pluginbridge.NewClientWithConfig(testClient{}, pluginbridge.ClientConfig{
		Protocol: identity.Protocol, AdapterRevision: identity.AdapterRevision, TemplateRevision: identity.TemplateRevision,
		DefaultDelivery: intake.DeliveryArtifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := intake.AuthenticatedClient{
		TenantID: "ten_test", ClientKeyID: "ck_test",
	}
	creator := &testCreator{principal: principal, accepted: intake.CreateResult{Job: intake.JobSnapshot{ID: "job_test", ClientProtocol: identity, Status: job.StatusQueued}}}
	controller := &testController{job: jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job_test", ClientProtocol: identity, Status: job.StatusSucceeded}, Result: &coremedia.Result{
		Artifacts: []coremedia.ArtifactResult{{ArtifactID: "art_test", MediaType: "image/png", SizeBytes: 4}},
	}}}
	waiter, err := nativebridge.New(controller, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "client-token" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return principal, nil
	})
	handler, err := clientplugin.NewHandler(client, "/v1/client/", creator, controller, waiter, authenticator, slog.Default(), clientplugin.HandlerOptions{MaxConcurrentRequests: 2, MaxRequestBodyBytes: 1 << 20, MaxRequestBodyInFlightBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/client/generate", strings.NewReader(`{"model":"image-pro","prompt":"draw"}`))
	request.Header.Set("Authorization", "Bearer client-token")
	request.Header.Set("Idempotency-Key", "idempotency-1")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if creator.command.ClientProtocol != identity || creator.command.SubmissionID != "" {
		t.Fatalf("command = %+v", creator.command)
	}
	semantics := creator.command.CanonicalRequest.ImageSemantics
	if semantics == nil || semantics.Delivery || semantics.URLResult || semantics.Base64Result {
		t.Fatalf("metadata-only SDK renderer inherited native delivery capability: %+v", semantics)
	}
	if response.Header().Get("X-Media2API-Job-ID") != "job_test" {
		t.Fatalf("job header = %q", response.Header().Get("X-Media2API-Job-ID"))
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body["job_id"] != "job_test" || body["status"] != "completed" {
		t.Fatalf("response = %s, err = %v", response.Body.String(), err)
	}
}

type testClient struct{}

func (testClient) Manifest() publicplugin.Manifest {
	return publicplugin.Manifest{Key: publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: "test-client", Version: "v1"}, APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1, Name: "Test Client", Lifecycle: publicplugin.LifecyclePublished}
}
func (testClient) IsClientPlugin() {}
func (testClient) Decode(_ context.Context, request publicplugin.InboundRequest) (publicplugin.DecodedRequest, error) {
	var payload struct{ Model, Prompt string }
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		return publicplugin.DecodedRequest{}, err
	}
	return publicplugin.DecodedRequest{Request: publicmedia.Request{Kind: publicmedia.KindImage, Operation: publicmedia.OperationGenerate, PublicModelID: payload.Model, Prompt: payload.Prompt, Output: publicmedia.OutputOptions{Count: 1}}, ResponseMode: "sync"}, nil
}
func (testClient) Render(_ context.Context, input publicplugin.RenderInput) (publicplugin.OutboundResponse, error) {
	if err := input.Validate(); err != nil {
		return publicplugin.OutboundResponse{}, err
	}
	status := input.Status
	var artifacts []publicmedia.Artifact
	if input.Result != nil {
		artifacts = input.Result.Artifacts
	}
	body, err := json.Marshal(map[string]any{"job_id": input.JobID, "status": status, "artifacts": artifacts})
	if err != nil {
		return publicplugin.OutboundResponse{}, err
	}
	return publicplugin.OutboundResponse{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

type testCreator struct {
	principal intake.AuthenticatedClient
	accepted  intake.CreateResult
	command   intake.CreateCommand
	err       error
}

func (creator *testCreator) CreateJob(_ context.Context, principal intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	creator.principal = principal
	creator.command = command
	return creator.accepted, creator.err
}

type testController struct{ job jobcontrol.Job }

func (controller *testController) GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return controller.job, nil
}
func (controller *testController) ListArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	return jobcontrol.NewArtifactProjectionResult(nil, nil), nil
}
func (controller *testController) CancelJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return controller.job, nil
}

var _ jobcontrol.Controller = (*testController)(nil)
var _ intake.Creator = (*testCreator)(nil)
