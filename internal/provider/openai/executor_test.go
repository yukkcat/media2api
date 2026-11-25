package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestCompletionWithBothURLAndBase64UsesDeliveryPlan(t *testing.T) {
	const link = "https://cdn.example.test/image?signature=a%2Fb#image"
	for _, tt := range []struct {
		name, url, encoded, target string
		direct                     bool
		want                       provider.OutputSourceKind
	}{
		{"direct URL skips decoding", link, "invalid-base64", "", true, provider.OutputSourceRemoteURL},
		{"URL with matching output format", link, "eA==", "PNG", true, provider.OutputSourceRemoteURL},
		{"byte delivery", link, "eA==", "", false, provider.OutputSourceInline},
		{"local format conversion", link, "eA==", "WEBP", true, provider.OutputSourceInline},
		{"unusable URL uses available bytes", "/relative", "eA==", "", true, provider.OutputSourceInline},
	} {
		t.Run(tt.name, func(t *testing.T) {
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.DirectImageURL = tt.direct
			snapshot.ProcessingPolicy.Media.OutputFormat = tt.target
			result, err := (&Executor{maxOutputBytes: 16}).completion(imageResponse{
				Data: []imageData{{URL: tt.url, B64JSON: tt.encoded, MediaType: "image/png"}},
			}, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			got := result.Outputs[0]
			if got.Inline != nil {
				defer func() { _ = got.Inline.Close() }()
			}
			if got.Kind != tt.want || (tt.want == provider.OutputSourceRemoteURL && got.URL != link) {
				t.Fatalf("output kind = %s, URL = %q", got.Kind, got.URL)
			}
		})
	}
}

func TestCapabilityPlanningRejectsLossBeforeOpenAIHTTP(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NegativePrompt = "no rain"

	decision := executor.PlanSubmission(snapshot.Capability())
	if decision.Issue == nil || decision.Issue.Code != provider.UnsupportedProviderCapabilityCode ||
		decision.Issue.Param != "negative_prompt" {
		t.Fatalf("capability decision = %+v", decision)
	}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil ||
		submission.Failure.Code != provider.UnsupportedProviderCapabilityCode ||
		submission.Failure.Param != "negative_prompt" {
		t.Fatalf("defensive submission = %+v", submission)
	}
	if calls.Load() != 0 {
		t.Fatalf("unsupported request reached OpenAI %d times", calls.Load())
	}
}

func TestCapabilityPlanningRejectsUnknownOpenAIRevisionBeforeHTTP(t *testing.T) {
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
			snapshot.AdapterRevision = "openai-images-v2"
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
		t.Fatalf("unknown revision reached OpenAI %d times", calls.Load())
	}
}

func TestSubmitGenerationMapsURLOutput(t *testing.T) {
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
		_ = json.NewDecoder(request.Body).Decode(&received.Body)
		writer.Header().Set("X-Request-ID", "openai-req-1")
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"created":1,"data":[{"url":"https://cdn.example/image.png","revised_prompt":"revised"}]}`))
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.ProviderOptions = map[string]json.RawMessage{
		"output_format":      json.RawMessage(`"webp"`),
		"output_compression": json.RawMessage(`73`),
	}
	submission := executor.Submit(context.Background(), snapshot)
	if err := submission.Validate(); err != nil {
		t.Fatalf("submission invalid: %v (%+v)", err, submission)
	}
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if submission.Completion.ProviderRequestID != "openai-req-1" || submission.Completion.RevisedPrompt != "revised" {
		t.Fatalf("completion = %+v", submission.Completion)
	}
	if len(submission.Completion.Outputs) != 1 || submission.Completion.Outputs[0].URL != "https://cdn.example/image.png" {
		t.Fatalf("outputs = %+v", submission.Completion.Outputs)
	}
	if received.Method != http.MethodPost || received.Path != "/images/generations" {
		t.Fatalf("request = %+v", received)
	}
	if received.Header.Get("Authorization") != "Bearer test-key" || received.Header.Get("Idempotency-Key") == "" || received.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("auth headers = %+v", received.Header)
	}
	if received.Body["model"] != "relay-image-model" || received.Body["prompt"] != "draw a lake" || received.Body["n"] != float64(1) {
		t.Fatalf("request body = %+v", received.Body)
	}
	if received.Body["output_format"] != "webp" || received.Body["output_compression"] != float64(73) {
		t.Fatalf("OpenAI output options = %+v", received.Body)
	}
}

func TestNewAppliesConfiguredByteLimitsToDefaultHTTPClient(t *testing.T) {
	t.Parallel()
	var called atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		called.Store(true)
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{MaxInputBytes: 1, MaxOutputBytes: 1 << 20})
	submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil {
		t.Fatalf("submission = %+v", submission)
	}
	if submission.Failure.Code != "request_too_large" || submission.Failure.Stage != provider.ExchangeBeforeRequestWrite {
		t.Fatalf("failure = %+v", submission.Failure)
	}
	if called.Load() {
		t.Fatal("oversized request reached the provider")
	}
}

func TestSubmitGenerationMapsBase64Output(t *testing.T) {
	t.Parallel()
	content := []byte("fake-png-bytes")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(content) + `","mime_type":"image/jpeg"}]}`))
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.ProviderOptions = map[string]json.RawMessage{"response_format": json.RawMessage(`"b64_json"`)}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion == nil {
		t.Fatalf("submission = %+v", submission)
	}
	output := submission.Completion.Outputs[0]
	if output.Kind != provider.OutputSourceInline || output.MediaType != "image/jpeg" {
		t.Fatalf("output = %+v", output)
	}
	got, err := io.ReadAll(output.Inline)
	if err != nil {
		t.Fatal(err)
	}
	_ = output.Inline.Close()
	if !bytes.Equal(got, content) {
		t.Fatalf("decoded output = %q", got)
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
		{name: "unauthorized", status: http.StatusUnauthorized, want: provider.SubmissionRejected, wantRetry: provider.RetryNone, wantLiab: provider.LiabilityNone, wantClass: provider.FailureAuthentication},
		{name: "forbidden", status: http.StatusForbidden, want: provider.SubmissionRejected, wantRetry: provider.RetryNone, wantLiab: provider.LiabilityNone, wantClass: provider.FailureAuthentication},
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
	// Inject a deadline failure after the transport's write evidence. A tiny
	// wall-clock deadline can fire before dialing on a busy test machine and
	// exercise a different outcome entirely. Real HTTP evidence is tested in httpx.
	transport := timeoutTransport{afterWrite: true}
	httpClient, err := httpx.New(httpx.Config{Client: &http.Client{Transport: transport}, MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	executor, err := New(Config{BaseURL: "https://provider.example/v1", APIKey: "test-key", HTTP: httpClient})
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

func TestSubmitTimeoutBeforeWriteIsNotSent(t *testing.T) {
	t.Parallel()
	httpClient, err := httpx.New(httpx.Config{Client: &http.Client{Transport: timeoutTransport{}}})
	if err != nil {
		t.Fatal(err)
	}
	executor := newTestExecutor(t, "https://provider.example/v1", Config{HTTP: httpClient})
	submission := executor.Submit(context.Background(), testSnapshot(media.OperationGenerate))
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil ||
		submission.Failure.Liability != provider.LiabilityNone || submission.Failure.Stage != provider.ExchangeBeforeRequestWrite {
		t.Fatalf("submission = %+v, failure = %+v", submission, submission.Failure)
	}
}

type timeoutTransport struct{ afterWrite bool }

func (transport timeoutTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		_ = request.Body.Close()
	}
	if transport.afterWrite {
		trace := httptrace.ContextClientTrace(request.Context())
		if trace != nil && trace.WroteRequest != nil {
			trace.WroteRequest(httptrace.WroteRequestInfo{})
		}
	}
	return nil, context.DeadlineExceeded
}

func TestSubmitAsyncRelayAndPoll(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/images/generations" {
			_, _ = writer.Write([]byte(`{"task_id":"task-one","status":"queued"}`))
			return
		}
		if request.URL.Path == "/images/tasks/task-one" {
			_, _ = writer.Write([]byte(`{"status":"completed","data":[{"b64_json":"ZmFrZQ=="}]}`))
			return
		}
		http.NotFound(writer, request)
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil {
		t.Fatalf("submission = %+v", submission)
	}
	operation := provider.OperationContext{Execution: snapshot, Remote: *submission.Remote}
	poll := executor.Poll(context.Background(), operation)
	if err := poll.Validate(); err != nil {
		t.Fatalf("poll invalid: %v (%+v)", err, poll)
	}
	if poll.Disposition != provider.PollCompleted || poll.Completion == nil || len(poll.Completion.Outputs) != 1 {
		if poll.Failure != nil {
			t.Fatalf("poll = %+v failure=%+v", poll, *poll.Failure)
		}
		t.Fatalf("poll = %+v", poll)
	}
}

func TestSubmitEditUsesBoundedInputResolver(t *testing.T) {
	t.Parallel()
	var body []byte
	var once sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/images/edits" || request.Header.Get("Content-Type") == "" || !strings.HasPrefix(request.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("request headers/path = %s %+v", request.URL.Path, request.Header)
		}
		read, _ := io.ReadAll(request.Body)
		once.Lock()
		body = read
		once.Unlock()
		_, _ = writer.Write([]byte(`{"data":[{"url":"https://cdn.example/edit.png"}]}`))
	}))
	defer server.Close()
	resolver := inputResolverFunc(func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error) {
		return Input{Reader: io.NopCloser(strings.NewReader("input-bytes")), MediaType: "image/png", Filename: "source.png"}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submission = %+v", submission)
	}
	once.Lock()
	requestBody := string(body)
	once.Unlock()
	if !strings.Contains(requestBody, "source.png") || !strings.Contains(requestBody, "input-bytes") {
		t.Fatalf("multipart body did not contain input: %q", requestBody)
	}
}

func TestSubmitEditIntegrityReadFailureDoesNotReachProvider(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	resolver := inputResolverFunc(func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error) {
		return Input{
			Reader:    io.NopCloser(&integrityFailureReader{data: []byte("partial-input")}),
			MediaType: "image/png",
			Filename:  "source.png",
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
		t.Fatalf("integrity failure reached OpenAI %d times", calls.Load())
	}
}

func TestSubmitEditWithoutResolverIsNotSent(t *testing.T) {
	t.Parallel()
	var serverCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) { serverCalled.Store(true) }))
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

func TestSubmitEditMultipartBudgetStopsBeforeLaterInputs(t *testing.T) {
	t.Parallel()
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer server.Close()
	var opened atomic.Int32
	resolver := inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, _ media.ArtifactReference) (Input, error) {
		index := opened.Add(1)
		return Input{
			Reader:    io.NopCloser(strings.NewReader(strings.Repeat("x", 600))),
			MediaType: "image/png",
			Filename:  fmt.Sprintf("input-%d.png", index),
		}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver, MaxInputBytes: 1024})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"},
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAW"},
		{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69FAX"},
	}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil || submission.Failure.Code != "request_build_failed" {
		t.Fatalf("submission = %+v", submission)
	}
	if opened.Load() >= 3 {
		t.Fatalf("opened later inputs after budget exhaustion: %d", opened.Load())
	}
	if providerCalls.Load() != 0 {
		t.Fatal("oversized multipart request reached provider")
	}
}

func TestSubmitEditMultipartBudgetIncludesMaskAndClosesReaders(t *testing.T) {
	t.Parallel()
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer server.Close()

	imageReference := media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}
	maskReference := media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAW"}
	var opened atomic.Int32
	var imageReader, maskReader *trackingInputReader
	resolver := inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, reference media.ArtifactReference) (Input, error) {
		opened.Add(1)
		reader := &trackingInputReader{Reader: strings.NewReader(strings.Repeat("x", 400))}
		switch reference.ArtifactID {
		case imageReference.ArtifactID:
			imageReader = reader
		case maskReference.ArtifactID:
			maskReader = reader
		default:
			return Input{}, fmt.Errorf("unexpected artifact %q", reference.ArtifactID)
		}
		return Input{Reader: reader, MediaType: "image/png", Filename: "input.png"}, nil
	})
	executor := newTestExecutor(t, server.URL, Config{InputResolver: resolver, MaxInputBytes: 1024})
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{imageReference}
	snapshot.Request.Mask = &maskReference

	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil || submission.Failure.Code != "request_build_failed" {
		t.Fatalf("submission = %+v", submission)
	}
	if opened.Load() != 2 {
		t.Fatalf("opened readers = %d, want image and mask only", opened.Load())
	}
	if imageReader == nil || !imageReader.closed.Load() {
		t.Fatal("image reader was not closed")
	}
	if maskReader == nil || !maskReader.closed.Load() {
		t.Fatal("mask reader was not closed after cumulative budget failure")
	}
	if providerCalls.Load() != 0 {
		t.Fatal("oversized multipart request reached provider")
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

type trackingInputReader struct {
	*strings.Reader
	closed atomic.Bool
}

func (reader *trackingInputReader) Close() error {
	reader.closed.Store(true)
	return nil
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
		Protocol:               "OPENAI",
		ChannelID:              "01ARZ3NDEKTSV4RRFFQ69FAX",
		CredentialID:           "01ARZ3NDEKTSV4RRFFQ69FAY",
		UpstreamModelID:        "relay-image-model",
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

var _ = time.Second
