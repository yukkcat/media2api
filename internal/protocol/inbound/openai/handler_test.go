package openaiin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/intake/memory"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

const openAIJobID = "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"

func TestCreateImageHTTPCapturesExtrasWithoutChangingOfficialParameters(t *testing.T) {
	t.Parallel()
	creator := &recordingCreator{result: acceptedJob()}
	controller := &recordingController{job: completedJob(), artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: []byte("image")}}}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "extra-parameters", `{"model":"gpt-image-2","prompt":"a lighthouse","size":"1536x1024","quality":"high","background":"transparent","output_format":"png","seed":9007199254740993,"hint":{"strength":0.1234567890123456789}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	request := creator.command.CanonicalRequest
	if request.PublicModelID != "gpt-image-2" || request.Prompt != "a lighthouse" || request.Output.Width != 1536 || request.Output.Height != 1024 || request.Output.Quality != "high" || string(request.ProviderOptions["background"]) != `"transparent"` || string(request.ProviderOptions["output_format"]) != `"png"` {
		t.Fatalf("official parameters changed: %+v", request)
	}
	if request.ExtraParameters == nil || request.ExtraParameters.Protocol != clientProtocol || len(request.ExtraParameters.Fields) != 2 || string(request.ExtraParameters.Fields["seed"]) != "9007199254740993" || string(request.ExtraParameters.Fields["hint"]) != `{"strength":0.1234567890123456789}` {
		t.Fatalf("extra parameters lost precision or include official fields: %+v", request.ExtraParameters)
	}
}

func TestCreateImageHTTPPreservesDeliveryIntent(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, body, intent string
	}{
		{"omitted", `{"prompt":"a lighthouse"}`, ""},
		{"url", `{"model":"gpt-image-2","prompt":"a lighthouse","response_format":"url"}`, "URL"},
		{"base64", `{"model":"gpt-image-2","prompt":"a lighthouse","response_format":"b64_json"}`, "BASE64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			creator := &recordingCreator{result: acceptedJob()}
			controller := &recordingController{job: completedJob(), artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: []byte("image"), URL: "https://cdn.example.test/image.png"}}}
			handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
			response := performImageCreate(t, handler, "m2a_live_openai", "", test.body)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d; body=%s", response.Code, response.Body.String())
			}
			command := creator.command
			if command.CanonicalRequest.RequestedDelivery != test.intent {
				t.Fatalf("delivery intent = %q, want %q", command.CanonicalRequest.RequestedDelivery, test.intent)
			}
			if err := command.CanonicalRequest.ValidatePayload(); err != nil {
				t.Fatalf("invalid canonical request: %v", err)
			}
			if test.name == "omitted" && (command.CanonicalRequest.PublicModelID != "gpt-image-1.5" || command.CanonicalRequest.Output.Count != 1) {
				t.Fatalf("mapper defaults = %+v", command.CanonicalRequest)
			}
		})
	}
}

func TestCreateImageHTTPReturnsBase64FromDurableArtifact(t *testing.T) {
	t.Parallel()

	payload := []byte("verified image bytes")
	releaseCalls := 0
	creator := &recordingCreator{result: acceptedJob()}
	controller := &recordingController{
		job:       completedJob(),
		artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: payload, MediaType: "image/png"}},
		release:   func() { releaseCalls++ },
	}
	handler, client := newOpenAIHTTPFixture(t, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 2,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	}, HandlerOptions{MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20})

	response := performImageCreate(t, handler, "m2a_live_openai", "idem-base64-1", `{
		"model":"image-pro","prompt":"a lighthouse in fog","n":1,"size":"1536x1024","quality":"high","response_format":"b64_json"
	}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var body generated.ImagesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, response.Body.String())
	}
	if body.Created != completedJob().Snapshot.CompletedAt.Unix() || len(body.Data) != 1 || body.Data[0].B64Json == nil || !bytes.Equal(*body.Data[0].B64Json, payload) {
		t.Fatalf("response = %+v", body)
	}
	if body.Data[0].Url != nil || body.Data[0].RevisedPrompt == nil || *body.Data[0].RevisedPrompt != "a safer revised prompt" {
		t.Fatalf("image data = %+v", body.Data[0])
	}
	if response.Header().Get("X-Media2API-Job-ID") != openAIJobID || response.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("response headers = %v", response.Header())
	}
	if response.Header().Get("x-request-id") == "" || response.Header().Get("x-request-id") == "unknown" {
		t.Fatalf("x-request-id = %q", response.Header().Get("x-request-id"))
	}
	if releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", releaseCalls)
	}
	creator.mu.Lock()
	if creator.calls != 1 || !reflect.DeepEqual(creator.client, client) || creator.command.SubmissionID == "" || creator.command.SubmissionID == "idem-base64-1" {
		t.Fatalf("Intake call = calls %d client %+v command %+v", creator.calls, creator.client, creator.command)
	}
	creator.mu.Unlock()
	controller.mu.Lock()
	if !reflect.DeepEqual(controller.getClient, client) || !reflect.DeepEqual(controller.listClient, client) ||
		controller.getProtocol != clientProtocolIdentity() || controller.listProtocol != clientProtocolIdentity() ||
		controller.getJobID != openAIJobID || controller.listJobID != openAIJobID || controller.projection != jobcontrol.ProjectionBase64 {
		t.Fatalf("Job Control scope = %+v", controller)
	}
	controller.mu.Unlock()
}

func TestCreateImageHTTPReturnsSignedURLProjection(t *testing.T) {
	t.Parallel()

	creator := &recordingCreator{result: acceptedJob()}
	controller := &recordingController{
		job:       completedJob(),
		artifacts: []jobcontrol.Artifact{{ID: "art_output", URL: "https://cdn.example.test/jobs/output.png"}},
	}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "idem-url-1", `{
		"model":"image-pro","prompt":"a lighthouse in fog","response_format":"url"
	}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var body generated.ImagesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Data) != 1 || body.Data[0].Url == nil || *body.Data[0].Url != "https://cdn.example.test/jobs/output.png" || body.Data[0].B64Json != nil {
		t.Fatalf("response = %+v", body)
	}
	controller.mu.Lock()
	if controller.projection != jobcontrol.ProjectionURL {
		t.Fatalf("projection = %q", controller.projection)
	}
	controller.mu.Unlock()
}

func TestCreateImageHTTPHonorsFrozenLocalDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, requested, frozen string
		projection              jobcontrol.Projection
	}{
		{"force URL", "b64_json", "FORCE_URL", jobcontrol.ProjectionURL},
		{"force Base64", "url", "FORCE_BASE64", jobcontrol.ProjectionBase64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := completedJob()
			current.MediaPolicy.ResponseFormatMode, current.MediaPolicy.Delivery = "LOCAL", tc.frozen
			controller := &recordingController{
				job:       current,
				artifacts: []jobcontrol.Artifact{{ID: "art_output", URL: "https://cdn.example.test/jobs/output.png", Bytes: []byte("image")}},
			}
			handler, _ := newOpenAIHTTPFixture(t, &recordingCreator{result: acceptedJob()}, controller, defaultWaitConfig(), defaultHandlerOptions())
			response := performImageCreate(t, handler, "m2a_live_openai", "", `{"model":"image-pro","prompt":"a lighthouse","response_format":"`+tc.requested+`"}`)
			if response.Code != http.StatusOK || controller.projection != tc.projection {
				t.Fatalf("HTTP %d, projection %q: %s", response.Code, controller.projection, response.Body.String())
			}
			var body generated.ImagesResponse
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if len(body.Data) != 1 || (body.Data[0].Url != nil) != (tc.projection == jobcontrol.ProjectionURL) || (body.Data[0].B64Json != nil) != (tc.projection == jobcontrol.ProjectionBase64) {
				t.Fatalf("wrong response representation: %+v", body)
			}
		})
	}
}

func TestCreateImageHTTPMapsCapabilityRejectionToBadRequest(t *testing.T) {
	t.Parallel()
	failed := completedJob()
	failed.Snapshot.Status = job.StatusFailed
	failed.Result = nil
	failed.Error = &jobcontrol.PublicError{
		Code: provider.UnsupportedProviderCapabilityCode, Message: "Exact width is unsupported",
		Type: "invalid_request_error", Param: "output.width",
	}
	handler, _ := newOpenAIHTTPFixture(
		t,
		&recordingCreator{result: acceptedJob()},
		&recordingController{job: failed},
		defaultWaitConfig(),
		defaultHandlerOptions(),
	)
	response := performImageCreate(t, handler, "m2a_live_openai", "idem-capability-1", `{
		"model":"image-pro","prompt":"a precise square","size":"1024x1024"
	}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
	}
	var body generated.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode capability error: %v", err)
	}
	if body.Error.Code != provider.UnsupportedProviderCapabilityCode || body.Error.Type != "invalid_request_error" ||
		body.Error.Param == nil || *body.Error.Param != "size" {
		t.Fatalf("OpenAI capability error = %+v", body.Error)
	}
}

func TestCreateImageHTTPPreservesUnlistedUpstreamStatuses(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusGatewayTimeout} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			failed := completedJob()
			failed.Snapshot.Status = job.StatusFailed
			failed.Result = nil
			failed.Error = &jobcontrol.PublicError{
				Status: status, Code: "provider_request_failed", Message: "Provider rejected the request",
				Type: "provider_error",
			}
			handler, _ := newOpenAIHTTPFixture(t, &recordingCreator{result: acceptedJob()}, &recordingController{job: failed}, defaultWaitConfig(), defaultHandlerOptions())
			response := performImageCreate(t, handler, "m2a_live_openai", "", `{"model":"image-pro","prompt":"a lighthouse"}`)
			if response.Code != status {
				t.Fatalf("HTTP status = %d, want %d; body=%s", response.Code, status, response.Body.String())
			}
			var body generated.ErrorResponse
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode OpenAI error: %v; body=%s", err, response.Body.String())
			}
			if body.Error.Code != "provider_request_failed" || body.Error.Message != "Provider rejected the request" {
				t.Fatalf("OpenAI error = %+v", body.Error)
			}
		})
	}
}

func TestOpenAIImagesUnknownRouteUsesOpenAIErrorEnvelope(t *testing.T) {
	t.Parallel()
	handler, _ := newOpenAIHTTPFixture(t, &recordingCreator{result: acceptedJob()}, editController(), defaultWaitConfig(), defaultHandlerOptions())
	request := httptest.NewRequest(http.MethodPost, "/v1/images/unknown", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	assertOpenAIError(t, response, http.StatusNotFound, "route_not_found")
}

func TestCreateImageHTTPMapsIntakeFault(t *testing.T) {
	t.Parallel()

	creator := &recordingCreator{err: &intake.Fault{
		Kind: intake.FaultRateLimited, Code: "pending_job_limit", Message: "Client Key pending job limit reached", RetryAfter: 1500 * time.Millisecond,
	}}
	controller := &recordingController{job: completedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "idem-budget-1", `{"model":"image-pro","prompt":"a cat"}`)
	assertOpenAIError(t, response, http.StatusTooManyRequests, "pending_job_limit")
	if response.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", response.Header().Get("Retry-After"))
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.getCalls != 0 {
		t.Fatalf("durable wait started after Intake rejection: %d calls", controller.getCalls)
	}
}

func TestCreateImageHTTPTimeoutLeavesAcceptedJobRunning(t *testing.T) {
	t.Parallel()

	creator := &recordingCreator{result: acceptedJob()}
	controller := &recordingController{job: jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: openAIJobID, Status: job.StatusProviderPending}}}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              8 * time.Millisecond,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	}, defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "idem-timeout-1", `{"model":"image-pro","prompt":"a cat"}`)
	assertOpenAIError(t, response, http.StatusGatewayTimeout, "sync_wait_timeout")
	if response.Header().Get("Location") != "" || response.Header().Get("X-Media2API-Job-ID") != openAIJobID {
		t.Fatalf("continuation headers = %v", response.Header())
	}
	creator.mu.Lock()
	if creator.calls != 1 {
		t.Fatalf("accepted Job calls = %d", creator.calls)
	}
	creator.mu.Unlock()
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.cancelCalls != 0 || controller.getCalls < 1 {
		t.Fatalf("Job calls after bridge timeout: get=%d cancel=%d", controller.getCalls, controller.cancelCalls)
	}
}

func TestCreateImageHTTPEachSubmissionCreatesNewJob(t *testing.T) {
	t.Parallel()

	client := validOpenAIClient()
	revision := intake.ModelRevision{
		ID:                 "mr_openai_http_v1",
		TenantID:           client.TenantID,
		PublicModelID:      "image-pro",
		SchedulingDomainID: "m2a:{img:000}",
		Capabilities: intake.Capabilities{
			MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate},
			MaxOutputs: 4, MaxInputs: 0, MaxWidth: 2048, MaxHeight: 2048,
		}, PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{

		ModelRevisions: []intake.ModelRevision{revision},
		Grants:         []memory.Grant{{TenantID: client.TenantID, ClientKeyID: client.ClientKeyID, PublicModelID: revision.PublicModelID}},
	})
	if err != nil {
		t.Fatalf("new memory Intake repository: %v", err)
	}
	manualClock := testkit.NewManualClock(time.Date(2026, 9, 1, 11, 0, 0, 0, time.UTC))
	module, err := intake.NewModule(repository, idgen.NewULIDGenerator(manualClock), manualClock)
	if err != nil {
		t.Fatalf("new Intake Module: %v", err)
	}
	controller := &recordingController{job: jobcontrol.Job{Snapshot: intake.JobSnapshot{Status: job.StatusQueued}}}
	waiter, err := nativebridge.New(controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: 8 * time.Millisecond, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("new Native Bridge: %v", err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) { return client, nil })
	api, err := NewHandler(module, controller, waiter, authenticator, slog.New(slog.NewTextHandler(io.Discard, nil)), defaultHandlerOptions())
	if err != nil {
		t.Fatalf("new OpenAI Images handler: %v", err)
	}
	handler := httpserver.NewHandler("test-version", api)
	body := `{"model":"image-pro","prompt":"one paid image"}`
	first := performImageCreate(t, handler, "any-valid-token", "", body)
	second := performImageCreate(t, handler, "any-valid-token", "same-client-key", body)
	third := performImageCreate(t, handler, "any-valid-token", "same-client-key", `{"model":"image-pro","prompt":"a different paid image"}`)
	assertOpenAIError(t, first, http.StatusGatewayTimeout, "sync_wait_timeout")
	assertOpenAIError(t, second, http.StatusGatewayTimeout, "sync_wait_timeout")
	assertOpenAIError(t, third, http.StatusGatewayTimeout, "sync_wait_timeout")
	firstID, secondID, thirdID := first.Header().Get("X-Media2API-Job-ID"), second.Header().Get("X-Media2API-Job-ID"), third.Header().Get("X-Media2API-Job-ID")
	if firstID == "" || secondID == "" || thirdID == "" || firstID == secondID || secondID == thirdID || firstID == thirdID {
		t.Fatalf("submissions did not create independent Jobs: %q, %q, %q", firstID, secondID, thirdID)
	}
	stats := repository.Stats()

	if stats.Jobs != 3 || stats.Outbox != 3 {
		t.Fatalf("submission facts = stats %+v", stats)
	}
}

func TestCreateImageHTTPRejectsExcessNativeWaiterBeforeNewJob(t *testing.T) {
	creator := &recordingCreator{result: acceptedJob()}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	controller := &recordingController{
		job:        completedJob(),
		artifacts:  []jobcontrol.Artifact{{ID: "art_output", Bytes: []byte("image")}},
		getEntered: entered,
		getRelease: release,
	}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	}, HandlerOptions{MaxConcurrentRequests: 2, MaxRequestBodyBytes: 1 << 20})

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- performImageCreate(t, handler, "m2a_live_openai", "idem-waiter-1", `{"model":"image-pro","prompt":"first"}`)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first native waiter did not enter Job reader")
	}
	second := performImageCreate(t, handler, "m2a_live_openai", "idem-waiter-2", `{"model":"image-pro","prompt":"second"}`)
	assertOpenAIError(t, second, http.StatusServiceUnavailable, "sync_wait_capacity_exhausted")
	if second.Header().Get("Location") != "" || second.Header().Get("X-Media2API-Job-ID") != "" {
		t.Fatalf("second continuation headers = %v", second.Header())
	}
	close(release)
	select {
	case first := <-firstDone:
		if first.Code != http.StatusOK {
			t.Fatalf("first status = %d; body=%s", first.Code, first.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not finish")
	}
	creator.mu.Lock()
	if creator.calls != 1 {
		t.Fatalf("durable acceptance calls = %d; want one acceptance", creator.calls)
	}
	creator.mu.Unlock()
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.cancelCalls != 0 {
		t.Fatalf("capacity rejection canceled %d Jobs", controller.cancelCalls)
	}
}

func TestCreateImageHTTPValidatesProtocolBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		token          string
		idempotencyKey string
		body           string
		bodyLimit      int64
		status         int
		code           string
	}{
		{name: "missing authentication", idempotencyKey: "idem-auth-1", body: `{"model":"image-pro","prompt":"a cat"}`, status: http.StatusUnauthorized, code: "invalid_client_key"},
		{name: "invalid authentication", token: "wrong", idempotencyKey: "idem-auth-2", body: `{"model":"image-pro","prompt":"a cat"}`, status: http.StatusUnauthorized, code: "invalid_client_key"},
		{name: "edit property on generation", token: "m2a_live_openai", idempotencyKey: "idem-field-1", body: `{"model":"image-pro","prompt":"a cat","image":"https://example.com/input.png"}`, status: http.StatusBadRequest, code: "invalid_request"},
		{name: "invalid enum", token: "m2a_live_openai", idempotencyKey: "idem-enum-1", body: `{"model":"image-pro","prompt":"a cat","response_format":"inline"}`, status: http.StatusBadRequest, code: "invalid_request"},
		{name: "body too large", token: "m2a_live_openai", idempotencyKey: "idem-large-1", body: `{"model":"image-pro","prompt":"` + strings.Repeat("x", 256) + `"}`, bodyLimit: 64, status: http.StatusRequestEntityTooLarge, code: "request_too_large"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			creator := &recordingCreator{result: acceptedJob()}
			controller := &recordingController{job: completedJob(), artifacts: []jobcontrol.Artifact{{ID: "art", Bytes: []byte("image")}}}
			options := defaultHandlerOptions()
			if test.bodyLimit != 0 {
				options.MaxRequestBodyBytes = test.bodyLimit
			}
			handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), options)
			response := performImageCreate(t, handler, test.token, test.idempotencyKey, test.body)
			assertOpenAIError(t, response, test.status, test.code)
			creator.mu.Lock()
			defer creator.mu.Unlock()
			if creator.calls != 0 {
				t.Fatalf("invalid request reached Intake %d times", creator.calls)
			}
		})
	}
}

func TestCreateImageHTTPReleasesProjectionWhenRenderingFails(t *testing.T) {
	t.Parallel()

	releaseCalls := 0
	creator := &recordingCreator{result: acceptedJob()}
	controller := &recordingController{
		job:       completedJob(),
		artifacts: []jobcontrol.Artifact{{ID: "art_without_bytes"}},
		release:   func() { releaseCalls++ },
	}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "idem-render-1", `{"model":"image-pro","prompt":"a cat"}`)
	assertOpenAIError(t, response, http.StatusServiceUnavailable, "artifact_projection_unavailable")
	if releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", releaseCalls)
	}
}

func newOpenAIHTTPFixture(
	t *testing.T,
	creator intake.Creator,
	controller *recordingController,
	waitConfig nativebridge.Config,
	handlerOptions HandlerOptions,
) (http.Handler, intake.AuthenticatedClient) {
	t.Helper()
	client := validOpenAIClient()
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_openai" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return client, nil
	})
	waiter, err := nativebridge.New(controller, waitConfig)
	if err != nil {
		t.Fatalf("new Native Bridge: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api, err := NewHandler(creator, controller, waiter, authenticator, logger, handlerOptions)
	if err != nil {
		t.Fatalf("new OpenAI Images handler: %v", err)
	}
	return httpserver.NewHandler("test-version", api), client
}

func performImageCreate(t *testing.T, handler http.Handler, token, idempotencyKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertOpenAIError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, status, response.Body.String())
	}
	var body generated.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error: %v; body=%s", err, response.Body.String())
	}
	if body.Error.Code != code {
		t.Fatalf("error code = %q, want %q; body=%s", body.Error.Code, code, response.Body.String())
	}
}

func defaultWaitConfig() nativebridge.Config {
	return nativebridge.Config{MaxConcurrentWaiters: 2, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond}
}

func defaultHandlerOptions() HandlerOptions {
	return HandlerOptions{MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20}
}

func validOpenAIClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_openai", ClientKeyID: "ck_openai",
	}
}

func acceptedJob() intake.CreateResult {
	return intake.CreateResult{Job: intake.JobSnapshot{ID: openAIJobID, Status: job.StatusQueued}}
}

func completedJob() jobcontrol.Job {
	completedAt := time.Date(2026, 9, 1, 10, 30, 0, 0, time.UTC)
	return jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: openAIJobID, Status: job.StatusSucceeded, CompletedAt: completedAt, UpdatedAt: completedAt},
		Result:   &media.Result{RevisedPrompt: "a safer revised prompt"},
	}
}

type recordingCreator struct {
	mu      sync.Mutex
	result  intake.CreateResult
	err     error
	calls   int
	client  intake.AuthenticatedClient
	command intake.CreateCommand
}

func (creator *recordingCreator) CreateJob(_ context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	creator.mu.Lock()
	defer creator.mu.Unlock()
	creator.calls++
	creator.client = client
	creator.command = command
	return creator.result, creator.err
}

type recordingController struct {
	mu sync.Mutex

	job       jobcontrol.Job
	getErr    error
	artifacts []jobcontrol.Artifact
	listErr   error
	release   func()

	getEntered chan struct{}
	getRelease chan struct{}

	getCalls     int
	listCalls    int
	cancelCalls  int
	getClient    intake.AuthenticatedClient
	listClient   intake.AuthenticatedClient
	getProtocol  intake.ClientProtocolIdentity
	listProtocol intake.ClientProtocolIdentity
	getJobID     string
	listJobID    string
	projection   jobcontrol.Projection
}

func (controller *recordingController) GetJob(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	controller.mu.Lock()
	controller.getCalls++
	controller.getClient = client
	controller.getProtocol = clientProtocol
	controller.getJobID = jobID
	entered := controller.getEntered
	release := controller.getRelease
	result := controller.job
	err := controller.getErr
	controller.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return jobcontrol.Job{}, ctx.Err()
		}
	}
	return result, err
}

func (controller *recordingController) ListArtifacts(_ context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.listCalls++
	controller.listClient = client
	controller.listProtocol = clientProtocol
	controller.listJobID = jobID
	controller.projection = projection
	return jobcontrol.NewArtifactProjectionResult(controller.artifacts, controller.release), controller.listErr
}

func (controller *recordingController) CancelJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.cancelCalls++
	return jobcontrol.Job{}, errors.New("unexpected cancellation")
}
