package geminiin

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
	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
)

const geminiJobID = "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"

func TestGenerateContentHTTPReturnsGeminiResponseFromDurableArtifact(t *testing.T) {
	t.Parallel()

	payload := []byte("verified image bytes")
	releaseCalls := 0
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	controller := &geminiRecordingController{
		job:       completedGeminiJob(),
		artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: payload, MediaType: "image/png"}},
		release:   func() { releaseCalls++ },
	}
	handler, client := newGeminiHTTPFixture(t, creator, controller, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())

	response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-gemini-1", `{
		"contents":[{"role":"user","parts":[{"text":"a lighthouse in fog"}]}],
		"generationConfig":{"responseModalities":["TEXT","IMAGE"],"candidateCount":1,"imageConfig":{"aspectRatio":"1:1"}}
	}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var body generated.GenerateContentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, response.Body.String())
	}
	if body.ResponseId == nil || *body.ResponseId != geminiJobID || len(body.Candidates) != 1 {
		t.Fatalf("response = %+v", body)
	}
	candidate := body.Candidates[0]
	if candidate.Content.Role == nil || *candidate.Content.Role != generated.ContentRoleModel ||
		candidate.FinishReason != generated.STOP || len(candidate.Content.Parts) != 1 ||
		candidate.Content.Parts[0].InlineData == nil ||
		candidate.Content.Parts[0].InlineData.MimeType != "image/png" ||
		!bytes.Equal(candidate.Content.Parts[0].InlineData.Data, payload) {
		t.Fatalf("candidate = %+v", candidate)
	}
	if body.UsageMetadata == nil || body.UsageMetadata.TotalTokenCount == nil || *body.UsageMetadata.TotalTokenCount != 10 {
		t.Fatalf("usage = %+v", body.UsageMetadata)
	}
	if response.Header().Get("X-Media2API-Job-ID") != geminiJobID || response.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("response headers = %v", response.Header())
	}
	if response.Header().Get("x-request-id") == "" || response.Header().Get("x-request-id") == "unknown" {
		t.Fatalf("x-request-id = %q", response.Header().Get("x-request-id"))
	}
	if releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", releaseCalls)
	}

	creator.mu.Lock()
	if creator.calls != 1 || !reflect.DeepEqual(creator.client, client) || creator.command.SubmissionID == "" ||
		creator.command.SubmissionID == "idem-gemini-1" || creator.command.CanonicalRequest.Prompt != "a lighthouse in fog" ||
		creator.command.CanonicalRequest.Output.AspectRatio != "1:1" {
		t.Fatalf("Intake call = calls %d client %+v command %+v", creator.calls, creator.client, creator.command)
	}
	creator.mu.Unlock()
	controller.mu.Lock()
	if !reflect.DeepEqual(controller.getClient, client) || !reflect.DeepEqual(controller.listClient, client) ||
		controller.getProtocol != clientProtocolIdentity() || controller.listProtocol != clientProtocolIdentity() ||
		controller.getJobID != geminiJobID ||
		controller.listJobID != geminiJobID || controller.projection != jobcontrol.ProjectionBase64 {
		t.Fatalf("Job Control scope = %+v", controller)
	}
	controller.mu.Unlock()
}

func TestGenerateContentHTTPMapsCapabilityRejectionToInvalidArgument(t *testing.T) {
	t.Parallel()
	failed := completedGeminiJob()
	failed.Snapshot.Status = job.StatusFailed
	failed.Result = nil
	failed.Error = &jobcontrol.PublicError{
		Code: provider.UnsupportedProviderCapabilityCode, Type: "invalid_request_error", Param: "output.width",
	}
	handler, _ := newGeminiHTTPFixture(
		t,
		&geminiRecordingCreator{result: geminiAcceptedJob()},
		&geminiRecordingController{job: failed},
		defaultGeminiWaitConfig(),
		defaultGeminiHandlerOptions(),
	)
	response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-capability-1", validGeminiBody("a precise square"))
	assertGeminiError(t, response, http.StatusBadRequest, "INVALID_ARGUMENT")
}

func TestGenerateContentHTTPPreservesUpstreamStatusesWithGoogleErrorSemantics(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status       int
		googleStatus string
	}{
		{status: http.StatusForbidden, googleStatus: "PERMISSION_DENIED"},
		{status: http.StatusNotFound, googleStatus: "NOT_FOUND"},
		{status: http.StatusUnsupportedMediaType, googleStatus: "INVALID_ARGUMENT"},
		{status: http.StatusUnprocessableEntity, googleStatus: "FAILED_PRECONDITION"},
		{status: http.StatusGatewayTimeout, googleStatus: "DEADLINE_EXCEEDED"},
		{status: http.StatusOK, googleStatus: "UNKNOWN"},
	}
	for _, test := range tests {
		test := test
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			t.Parallel()
			failed := completedGeminiJob()
			failed.Snapshot.Status = job.StatusFailed
			failed.Result = nil
			failed.Error = &jobcontrol.PublicError{
				Status: test.status, Code: "provider_request_failed", Message: "Provider rejected the request", Type: "provider_error",
			}
			handler, _ := newGeminiHTTPFixture(t, &geminiRecordingCreator{result: geminiAcceptedJob()}, &geminiRecordingController{job: failed}, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
			response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-upstream-status", validGeminiBody("a lighthouse"))
			wantHTTPStatus := test.status
			if wantHTTPStatus < http.StatusBadRequest || wantHTTPStatus > 599 {
				wantHTTPStatus = http.StatusBadGateway
			}
			assertGeminiError(t, response, wantHTTPStatus, test.googleStatus)
		})
	}
}

func TestGeminiUnknownRouteAndMethodUseGoogleErrorEnvelope(t *testing.T) {
	t.Parallel()
	handler, _ := newGeminiHTTPFixture(t, &geminiRecordingCreator{result: geminiAcceptedJob()}, &geminiRecordingController{job: completedGeminiJob()}, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	tests := []struct {
		name         string
		method       string
		path         string
		status       int
		googleStatus string
	}{
		{name: "unknown route", method: http.MethodPost, path: "/v1beta/unknown", status: http.StatusNotFound, googleStatus: "NOT_FOUND"},
		{name: "unsupported method", method: http.MethodGet, path: "/v1beta/models/image-pro:generateContent", status: http.StatusMethodNotAllowed, googleStatus: "UNIMPLEMENTED"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			assertGeminiError(t, response, test.status, test.googleStatus)
		})
	}
}

func TestGenerateContentHTTPTimeoutLeavesAcceptedJobRunning(t *testing.T) {
	t.Parallel()

	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	controller := &geminiRecordingController{job: jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: geminiJobID, Status: job.StatusProviderPending},
	}}
	handler, _ := newGeminiHTTPFixture(t, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              8 * time.Millisecond,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	}, defaultGeminiHandlerOptions())
	response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-timeout-1", validGeminiBody("a cat"))
	assertGeminiError(t, response, http.StatusGatewayTimeout, "DEADLINE_EXCEEDED")
	if response.Header().Get("Location") != "" || response.Header().Get("X-Media2API-Job-ID") != geminiJobID {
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

func TestGenerateContentHTTPValidatesProtocolBoundaryAndBoundedSubset(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		token          string
		idempotencyKey string
		body           string
		bodyLimit      int64
		status         int
		googleStatus   string
	}{
		{name: "missing authentication", idempotencyKey: "idem-auth-1", body: validGeminiBody("a cat"), status: http.StatusUnauthorized, googleStatus: "UNAUTHENTICATED"},
		{name: "invalid authentication", token: "wrong", idempotencyKey: "idem-auth-2", body: validGeminiBody("a cat"), status: http.StatusUnauthorized, googleStatus: "UNAUTHENTICATED"},
		{name: "invalid image size type", token: "m2a_live_gemini", idempotencyKey: "idem-size-1", body: `{"contents":[{"parts":[{"text":"a cat"}]}],"generationConfig":{"responseModalities":["IMAGE"],"imageConfig":{"imageSize":8000}}}`, status: http.StatusBadRequest, googleStatus: "INVALID_ARGUMENT"},
		{name: "image without storage", token: "m2a_live_gemini", idempotencyKey: "idem-inline-1", body: `{"contents":[{"parts":[{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`, status: http.StatusServiceUnavailable, googleStatus: "UNAVAILABLE"},
		{name: "body too large", token: "m2a_live_gemini", idempotencyKey: "idem-large-1", body: validGeminiBody(strings.Repeat("x", 256)), bodyLimit: 64, status: http.StatusRequestEntityTooLarge, googleStatus: "RESOURCE_EXHAUSTED"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
			controller := &geminiRecordingController{
				job: completedGeminiJob(), artifacts: []jobcontrol.Artifact{{ID: "art", Bytes: []byte("image"), MediaType: "image/png"}},
			}
			options := defaultGeminiHandlerOptions()
			if test.bodyLimit != 0 {
				options.MaxRequestBodyBytes = test.bodyLimit
			}
			handler, _ := newGeminiHTTPFixture(t, creator, controller, defaultGeminiWaitConfig(), options)
			response := performGenerateContent(t, handler, test.token, test.idempotencyKey, test.body)
			assertGeminiError(t, response, test.status, test.googleStatus)
			creator.mu.Lock()
			defer creator.mu.Unlock()
			if creator.calls != 0 {
				t.Fatalf("invalid request reached Intake %d times", creator.calls)
			}
		})
	}
}

func TestGenerateContentHTTPMapsIntakeFault(t *testing.T) {
	t.Parallel()

	creator := &geminiRecordingCreator{err: &intake.Fault{
		Kind: intake.FaultRateLimited, Code: "pending_job_limit", Message: "Client Key pending job limit reached", RetryAfter: 1500 * time.Millisecond,
	}}
	controller := &geminiRecordingController{job: completedGeminiJob()}
	handler, _ := newGeminiHTTPFixture(t, creator, controller, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-budget-1", validGeminiBody("a cat"))
	assertGeminiError(t, response, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED")
	if response.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", response.Header().Get("Retry-After"))
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.getCalls != 0 {
		t.Fatalf("durable wait started after Intake rejection: %d calls", controller.getCalls)
	}
}

func TestGenerateContentHTTPReleasesProjectionWhenRenderingFails(t *testing.T) {
	t.Parallel()

	releaseCalls := 0
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	controller := &geminiRecordingController{
		job:       completedGeminiJob(),
		artifacts: []jobcontrol.Artifact{{ID: "art_without_bytes", MediaType: "image/png"}},
		release:   func() { releaseCalls++ },
	}
	handler, _ := newGeminiHTTPFixture(t, creator, controller, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	response := performGenerateContent(t, handler, "m2a_live_gemini", "idem-render-1", validGeminiBody("a cat"))
	assertGeminiError(t, response, http.StatusServiceUnavailable, "UNAVAILABLE")
	if releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", releaseCalls)
	}
}

func newGeminiHTTPFixture(
	t *testing.T,
	creator intake.Creator,
	controller *geminiRecordingController,
	waitConfig nativebridge.Config,
	handlerOptions HandlerOptions,
) (http.Handler, intake.AuthenticatedClient) {
	t.Helper()
	client := validGeminiClient()
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_gemini" {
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
		t.Fatalf("new Gemini Images handler: %v", err)
	}
	return httpserver.NewHandler("test-version", api), client
}

func performGenerateContent(t *testing.T, handler http.Handler, token, idempotencyKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1beta/models/image-pro:generateContent", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("x-goog-api-key", token)
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func validGeminiBody(prompt string) string {
	encoded, _ := json.Marshal(map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}}},
		"generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}},
	})
	return string(encoded)
}

func assertGeminiError(t *testing.T, response *httptest.ResponseRecorder, status int, googleStatus string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, status, response.Body.String())
	}
	var body generated.GoogleErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error: %v; body=%s", err, response.Body.String())
	}
	if body.Error.Code != status || body.Error.Status != googleStatus {
		t.Fatalf("Google error = %+v, want code %d status %q", body.Error, status, googleStatus)
	}
}

func defaultGeminiWaitConfig() nativebridge.Config {
	return nativebridge.Config{MaxConcurrentWaiters: 2, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond}
}

func defaultGeminiHandlerOptions() HandlerOptions {
	return HandlerOptions{MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20}
}

func validGeminiClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_gemini", ClientKeyID: "ck_gemini",
	}
}

func geminiAcceptedJob() intake.CreateResult {
	return intake.CreateResult{Job: intake.JobSnapshot{ID: geminiJobID, Status: job.StatusQueued}}
}

func completedGeminiJob() jobcontrol.Job {
	completedAt := time.Date(2026, 9, 1, 10, 30, 0, 0, time.UTC)
	inputTokens, outputTokens, totalTokens := int64(3), int64(7), int64(10)
	return jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: geminiJobID, Status: job.StatusSucceeded, CompletedAt: completedAt, UpdatedAt: completedAt},
		Result:   &media.Result{TokenUsage: &media.TokenUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens, TotalTokens: &totalTokens}},
	}
}

type geminiRecordingCreator struct {
	mu      sync.Mutex
	result  intake.CreateResult
	err     error
	calls   int
	client  intake.AuthenticatedClient
	command intake.CreateCommand
}

func (creator *geminiRecordingCreator) CreateJob(
	_ context.Context,
	client intake.AuthenticatedClient,
	command intake.CreateCommand,
) (intake.CreateResult, error) {
	creator.mu.Lock()
	defer creator.mu.Unlock()
	creator.calls++
	creator.client = client
	creator.command = command
	return creator.result, creator.err
}

type geminiRecordingController struct {
	mu sync.Mutex

	job       jobcontrol.Job
	getErr    error
	artifacts []jobcontrol.Artifact
	listErr   error
	release   func()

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

func (controller *geminiRecordingController) GetJob(
	_ context.Context,
	client intake.AuthenticatedClient,
	clientProtocol intake.ClientProtocolIdentity,
	jobID string,
) (jobcontrol.Job, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.getCalls++
	controller.getClient = client
	controller.getProtocol = clientProtocol
	controller.getJobID = jobID
	return controller.job, controller.getErr
}

func (controller *geminiRecordingController) ListArtifacts(
	_ context.Context,
	client intake.AuthenticatedClient,
	clientProtocol intake.ClientProtocolIdentity,
	jobID string,
	projection jobcontrol.Projection,
) (jobcontrol.ArtifactProjectionResult, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.listCalls++
	controller.listClient = client
	controller.listProtocol = clientProtocol
	controller.listJobID = jobID
	controller.projection = projection
	return jobcontrol.NewArtifactProjectionResult(controller.artifacts, controller.release), controller.listErr
}

func (controller *geminiRecordingController) CancelJob(
	context.Context,
	intake.AuthenticatedClient,
	intake.ClientProtocolIdentity,
	string,
) (jobcontrol.Job, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.cancelCalls++
	return jobcontrol.Job{}, errors.New("unexpected cancellation")
}
