package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestCapabilityPlanningRejectsLossBeforeGeminiHTTP(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.Output.Width = 1024
	snapshot.Request.Output.Height = 1024
	snapshot.Request.Output.AspectRatio = "1:1"

	decision := executor.PlanSubmission(snapshot.Capability())
	if decision.Issue == nil || decision.Issue.Code != provider.UnsupportedProviderCapabilityCode ||
		decision.Issue.Param != "output.width" {
		t.Fatalf("capability decision = %+v", decision)
	}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil ||
		submission.Failure.Code != provider.UnsupportedProviderCapabilityCode || submission.Failure.Param != "output.width" {
		t.Fatalf("defensive submission = %+v", submission)
	}
	if calls.Load() != 0 {
		t.Fatalf("unsupported request reached Gemini %d times", calls.Load())
	}
}

func TestCapabilityPlanningRejectsUnknownGeminiRevisionBeforeHTTP(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	tests := []struct {
		name   string
		mutate func(*provider.ExecutionSnapshot)
		param  string
	}{
		{name: "adapter revision", mutate: func(snapshot *provider.ExecutionSnapshot) {
			snapshot.AdapterRevision = "gemini-native/v2"
		}, param: "provider.adapter_revision"},
		{name: "template revision", mutate: func(snapshot *provider.ExecutionSnapshot) {
			snapshot.TemplateRevision = "template/v1"
		}, param: "provider.template_revision"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			snapshot := testSnapshot(media.OperationGenerate)
			test.mutate(&snapshot)
			decision := executor.PlanSubmission(snapshot.Capability())
			if decision.Issue == nil || decision.Issue.Param != test.param {
				t.Fatalf("capability decision = %+v, want %s", decision, test.param)
			}
			submission := executor.Submit(context.Background(), snapshot)
			if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil ||
				submission.Failure.Code != provider.UnsupportedProviderCapabilityCode || submission.Failure.Param != test.param {
				t.Fatalf("defensive submission = %+v", submission)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("unknown revision reached Gemini %d times", calls.Load())
	}
}

func TestSubmitGenerateMapsNativeInlineData(t *testing.T) {
	t.Parallel()
	var received struct {
		Method string
		Path   string
		Header http.Header
		Body   map[string]any
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received.Method = request.Method
		received.Path = request.URL.Path
		received.Header = request.Header.Clone()
		if err := json.NewDecoder(request.Body).Decode(&received.Body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		writer.Header().Set("X-Goog-Request-ID", "gemini-req-1")
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"ZmFrZS1pbWFnZQ=="}},{"text":"ignored"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":7}}`))
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{})
	submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
	if err := submission.Validate(); err != nil {
		t.Fatalf("submission invalid: %v (%+v)", err, submission)
	}
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if submission.Completion.ProviderRequestID != "gemini-req-1" {
		t.Fatalf("request ID = %q", submission.Completion.ProviderRequestID)
	}
	if submission.Completion.Usage != (media.Usage{}) {
		t.Fatalf("generic usage duplicated token counts: %+v", submission.Completion.Usage)
	}
	if usage := submission.Completion.TokenUsage; usage == nil || usage.InputTokens == nil || *usage.InputTokens != 3 || usage.OutputTokens == nil || *usage.OutputTokens != 7 {
		t.Fatalf("token usage = %+v", usage)
	}
	if len(submission.Completion.Outputs) != 1 {
		t.Fatalf("outputs = %+v", submission.Completion.Outputs)
	}
	output := submission.Completion.Outputs[0]
	if output.Kind != provider.OutputSourceInline || output.MediaType != "image/png" {
		t.Fatalf("output = %+v", output)
	}
	data, err := io.ReadAll(output.Inline)
	if err != nil {
		t.Fatal(err)
	}
	_ = output.Inline.Close()
	if !bytes.Equal(data, []byte("fake-image")) {
		t.Fatalf("decoded output = %q", data)
	}
	if received.Method != http.MethodPost || received.Path != "/v1beta/models/gemini-2.0-flash-image:generateContent" {
		t.Fatalf("request = %+v", received)
	}
	if received.Header.Get("x-goog-api-key") != "test-key" || received.Header.Get("Idempotency-Key") == "" {
		t.Fatalf("auth headers = %+v", received.Header)
	}
	if received.Body["contents"] == nil || received.Body["generationConfig"] == nil {
		t.Fatalf("request body = %+v", received.Body)
	}
}

func TestSubmitMapsSnakeCaseAndImagenResponses(t *testing.T) {
	t.Parallel()
	content := base64.StdEncoding.EncodeToString([]byte("snake-image"))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"candidates":[{"content":{"parts":[{"inline_data":{"mime_type":"image/jpeg","data":"` + content + `"}}]}}],"generatedImages":[{"image":{"imageBytes":"` + base64.StdEncoding.EncodeToString([]byte("imagen-image")) + `","mimeType":"image/webp"}}],"predictions":[{"bytesBase64Encoded":"` + base64.StdEncoding.EncodeToString([]byte("prediction-image")) + `","mimeType":"image/gif"}]}`))
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.Output.Count = 3
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if len(submission.Completion.Outputs) != 3 {
		t.Fatalf("outputs = %+v", submission.Completion.Outputs)
	}
	want := []struct {
		mediaType string
		body      string
	}{
		{"image/jpeg", "snake-image"},
		{"image/webp", "imagen-image"},
		{"image/gif", "prediction-image"},
	}
	for index, expected := range want {
		output := submission.Completion.Outputs[index]
		data, err := io.ReadAll(output.Inline)
		if err != nil {
			t.Fatal(err)
		}
		_ = output.Inline.Close()
		if output.MediaType != expected.mediaType || string(data) != expected.body {
			t.Fatalf("output %d = type:%s body:%q", index, output.MediaType, data)
		}
	}
}

func TestSubmitAsyncRelayAndPoll(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v1beta/models/gemini-2.0-flash-image:generateContent" {
			writer.Header().Set("Retry-After", "2")
			_, _ = writer.Write([]byte(`{"task_id":"gemini-task-one","status":"queued"}`))
			return
		}
		if request.URL.Path == "/tasks/gemini-task-one" {
			_, _ = writer.Write([]byte(`{"status":"completed","candidates":[{"content":{"parts":[{"inlineData":{"data":"ZmFrZQ=="}}]}}]}`))
			return
		}
		http.NotFound(writer, request)
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{PollPathTemplate: "/tasks/{id}"})
	snapshot := testSnapshot(media.OperationGenerate)
	submission := executor.Submit(context.Background(), snapshot)
	if err := submission.Validate(); err != nil {
		t.Fatalf("submission invalid: %v", err)
	}
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil || submission.Remote.ID != "gemini-task-one" {
		t.Fatalf("submission = %+v", submission)
	}
	operation := provider.OperationContext{Execution: snapshot, Remote: *submission.Remote}
	poll := executor.Poll(context.Background(), operation)
	if err := poll.Validate(); err != nil {
		t.Fatalf("poll invalid: %v (%+v)", err, poll)
	}
	if poll.Disposition != provider.PollCompleted || poll.Completion == nil || len(poll.Completion.Outputs) != 1 {
		t.Fatalf("poll = %+v", poll)
	}
}

func TestSubmitHTTPFailuresAreClosedOutcomes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		want      provider.SubmissionDisposition
		wantRetry provider.RetryScope
		wantLiab  provider.ProviderLiability
		wantClass provider.FailureClass
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, want: provider.SubmissionRejected, wantRetry: provider.RetryNewAttemptAny, wantLiab: provider.LiabilityNone, wantClass: provider.FailureRateLimited},
		{name: "bad request", status: http.StatusBadRequest, want: provider.SubmissionRejected, wantRetry: provider.RetryNone, wantLiab: provider.LiabilityNone, wantClass: provider.FailureInvalidRequest},
		{name: "provider unavailable", status: http.StatusBadGateway, want: provider.SubmissionAmbiguous, wantRetry: provider.RetryReconcile, wantLiab: provider.LiabilityPossible, wantClass: provider.FailureProvider},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Retry-After", "2")
				writer.WriteHeader(test.status)
				_, _ = writer.Write([]byte(`{"error":{"message":"Invalid request api_key=do-not-persist"}}`))
			}))
			defer server.Close()
			executor := newTestExecutor(t, server.URL, Config{})
			submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
			if err := submission.Validate(); err != nil {
				t.Fatalf("submission invalid: %v (%+v)", err, submission)
			}
			if submission.Disposition != test.want || submission.Failure == nil || submission.Failure.Retry != test.wantRetry || submission.Failure.Liability != test.wantLiab || submission.Failure.Class != test.wantClass {
				t.Fatalf("submission = %+v", submission)
			}
			if strings.Contains(submission.Failure.Message+submission.Failure.PublicMessage, "do-not-persist") {
				t.Fatal("provider credentials leaked into failure message")
			}
			if !strings.Contains(submission.Failure.PublicMessage, "Invalid request") || submission.Failure.PublicStatus != test.status {
				t.Fatalf("upstream diagnostic missing: %+v", submission.Failure)
			}
		})
	}
}

func TestSubmitTimeoutAfterWriteIsAmbiguous(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer server.Close()
	httpClient, err := httpx.New(httpx.Config{Timeout: 100 * time.Millisecond, MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	executor, err := New(Config{BaseURL: server.URL, APIKey: "test-key", HTTP: httpClient})
	if err != nil {
		t.Fatal(err)
	}
	submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
	if submission.Disposition != provider.SubmissionAmbiguous || submission.Failure == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if submission.Failure.Retry != provider.RetryReconcile || submission.Failure.Liability == provider.LiabilityNone || submission.Failure.Stage == provider.ExchangeBeforeRequestWrite {
		t.Fatalf("failure = %+v", submission.Failure)
	}
	if err := submission.Validate(); err != nil {
		t.Fatalf("submission invalid: %v", err)
	}
}

func TestSubmitInputResolverBuildsInlineData(t *testing.T) {
	t.Parallel()
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = writer.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"ZmFrZQ=="}}]}}]}`))
	}))
	defer server.Close()
	resolver := inputResolverFunc(func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error) {
		return Input{Reader: io.NopCloser(strings.NewReader("source-bytes")), MediaType: "image/jpeg"}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submission = %+v", submission)
	}
	contents, ok := body["contents"].([]any)
	if !ok || len(contents) != 1 {
		t.Fatalf("contents = %+v", body["contents"])
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("source-bytes"))
	if !strings.Contains(string(mustJSON(t, contents)), encoded) {
		t.Fatalf("request did not contain encoded input: %+v", body)
	}
}

func TestSubmitInputIntegrityReadFailureDoesNotReachProvider(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	resolver := inputResolverFunc(func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error) {
		return Input{
			Reader:    io.NopCloser(&integrityFailureReader{data: []byte("partial-input")}),
			MediaType: "image/jpeg",
		}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}}

	submission := executor.Submit(context.Background(), snapshot)

	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil ||
		submission.Failure.Code != "request_build_failed" || submission.Failure.Stage != provider.ExchangeBeforeRequestWrite {
		t.Fatalf("submission = %+v", submission)
	}
	if calls.Load() != 0 {
		t.Fatalf("integrity failure reached Gemini %d times", calls.Load())
	}
}

func TestSubmitWithoutInputResolverIsNotSent(t *testing.T) {
	t.Parallel()
	var serverCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		serverCalled.Store(true)
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil || submission.Failure.Stage != provider.ExchangeBeforeRequestWrite {
		t.Fatalf("submission = %+v", submission)
	}
	if serverCalled.Load() {
		t.Fatal("edit without input resolver reached provider")
	}
}

func TestSubmitInputBudgetStopsBeforeLaterInputs(t *testing.T) {
	t.Parallel()
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer server.Close()
	var opened atomic.Int32
	resolver := inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, _ media.ArtifactReference) (Input, error) {
		opened.Add(1)
		return Input{
			Reader:    io.NopCloser(strings.NewReader(strings.Repeat("x", 6))),
			MediaType: "image/png",
			Filename:  "input.png",
		}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver, MaxInputBytes: 10})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"},
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69FAW"},
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69FAX"},
	}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil || submission.Failure.Code != "request_build_failed" {
		t.Fatalf("submission = %+v", submission)
	}
	if opened.Load() >= 3 {
		t.Fatalf("opened later input after budget exhaustion: %d", opened.Load())
	}
	if providerCalls.Load() != 0 {
		t.Fatal("oversized Gemini request reached provider")
	}
}

func TestSubmitOutputLimitIsAmbiguous(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"` + base64.StdEncoding.EncodeToString([]byte("123456789")) + `"}}]}}]}`))
	}))
	defer server.Close()
	httpClient, err := httpx.New(httpx.Config{MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	executor := newTestExecutor(t, server.URL, Config{MaxOutputBytes: 4, HTTP: httpClient})
	submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
	if submission.Disposition != provider.SubmissionAmbiguous || submission.Failure == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if submission.Failure.Code != "invalid_success_output" || submission.Failure.Retry != provider.RetryReconcile {
		t.Fatalf("failure = %+v", submission.Failure)
	}
}

type inputResolverFunc func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error)

func (resolver inputResolverFunc) Open(ctx context.Context, snapshot provider.ExecutionSnapshot, reference media.ArtifactReference) (Input, error) {
	return resolver(ctx, snapshot, reference)
}

var errTestInputIntegrity = errors.New("test Artifact integrity failure")

type integrityFailureReader struct {
	data []byte
}

func (reader *integrityFailureReader) Read(buffer []byte) (int, error) {
	if len(reader.data) > 0 {
		count := copy(buffer, reader.data)
		reader.data = reader.data[count:]
		return count, nil
	}
	return 0, errTestInputIntegrity
}

func newTestExecutor(t *testing.T, baseURL string, config Config) *Executor {
	t.Helper()
	if config.BaseURL == "" {
		config.BaseURL = baseURL
	}
	if config.APIKey == "" {
		config.APIKey = "test-key"
	}
	executor, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func testSnapshot(operation media.Operation) provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		TenantID:               "01ARZ3NDEKTSV4RRFFQ69G5FAU",
		JobID:                  "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		AttemptID:              "01ARZ3NDEKTSV4RRFFQ69G5FAW",
		Protocol:               "GEMINI",
		ChannelID:              "01ARZ3NDEKTSV4RRFFQ69FAX",
		CredentialID:           "01ARZ3NDEKTSV4RRFFQ69FAY",
		UpstreamModelID:        "gemini-2.0-flash-image",
		AdapterRevision:        AdapterRevision,
		ProviderIdempotencyKey: "m2a-attempt-01ARZ3NDEKTSV4RRFFQ69FAW",
		Request: media.Request{
			RequestID:     "01ARZ3NDEKTSV4RRFFQ69FAZ",
			Kind:          media.KindImage,
			Operation:     operation,
			PublicModelID: "image-model",
			Prompt:        "draw a lake",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
