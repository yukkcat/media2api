package template

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

type resolverFixture struct {
	mu         sync.Mutex
	objects    map[string][]byte
	mediaTypes map[string]string
	calls      []string
}

func (resolver *resolverFixture) Open(_ context.Context, _ provider.ExecutionSnapshot, reference media.ArtifactReference) (provider.Input, error) {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	data, ok := resolver.objects[reference.ArtifactID]
	if !ok {
		return provider.Input{}, errors.New("artifact not found")
	}
	resolver.calls = append(resolver.calls, reference.ArtifactID)
	mediaType := resolver.mediaTypes[reference.ArtifactID]
	if mediaType == "" {
		mediaType = "image/png"
	}
	return provider.Input{
		Reader:    io.NopCloser(bytes.NewReader(data)),
		MediaType: mediaType,
		Filename:  reference.ArtifactID + ".png",
		SizeBytes: int64(len(data)),
	}, nil
}

func (resolver *resolverFixture) callCount() int {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	return len(resolver.calls)
}

func testCapability() Capability {
	return Capability{
		Kinds: []media.Kind{media.KindImage},
		Operations: map[media.Operation]OperationCapability{
			media.OperationGenerate: {
				MinimumInputs:       0,
				MaximumInputs:       8,
				SupportsMask:        true,
				SupportsNegative:    true,
				SupportsDimensions:  true,
				SupportsAspectRatio: true,
				SupportsQuality:     true,
				ProviderOptions: map[string]OptionRule{
					"seed": {Kind: OptionInteger, HasMinimum: true, Minimum: 0},
				},
			},
		},
	}
}

func testRequest() media.Request {
	return media.Request{
		RequestID:     "req-1",
		Kind:          media.KindImage,
		Operation:     media.OperationGenerate,
		PublicModelID: "public-image",
		Prompt:        "draw a lake",
		Output:        media.OutputOptions{Count: 1},
	}
}

func testSnapshot(request media.Request) provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		TenantID:               "tenant-1",
		JobID:                  "job-1",
		AttemptID:              "attempt-1",
		Protocol:               "CUSTOM",
		ChannelID:              "channel-1",
		CredentialID:           "credential-1",
		UpstreamModelID:        "upstream-model",
		AdapterRevision:        AdapterRevision,
		TemplateRevision:       "custom/v1",
		ProviderIdempotencyKey: "idem-1",
		Request:                request,
	}
}

func compileTestTemplate(t *testing.T, submit Operation, poll *Operation, cancel *Operation) *Template {
	t.Helper()
	definition := Definition{
		Revision:   "custom/v1",
		Protocol:   "CUSTOM",
		Capability: testCapability(),
		Submit:     submit,
		Poll:       poll,
		Cancel:     cancel,
	}
	compiled, err := Compile(definition)
	if err != nil {
		t.Fatalf("compile template: %v", err)
	}
	return compiled
}

func jsonValue(t *testing.T, raw string) Value {
	t.Helper()
	var value Value
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("parse template value: %v", err)
	}
	return value
}

func outputMapping(encoding string) ResponseMapping {
	return ResponseMapping{Outputs: &OutputMapping{ItemsPath: "data", DataPath: "value", Encoding: encoding}}
}

func newTestExecutor(t *testing.T, serverURL string, compiled *Template, resolver provider.InputResolver) *Executor {
	t.Helper()
	httpClient, err := httpx.New(httpx.Config{
		Timeout:          2 * time.Second,
		MaxRequestBytes:  1 << 20,
		MaxResponseBytes: 1 << 20,
		UserAgent:        "media2api/template-test",
	})
	if err != nil {
		t.Fatalf("new HTTP client: %v", err)
	}
	executor, err := New(Config{
		Template:       compiled,
		BaseURL:        serverURL,
		APIKey:         "test-key",
		HTTP:           httpClient,
		InputResolver:  resolver,
		MaxInputBytes:  1 << 20,
		MaxOutputBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("new template executor: %v", err)
	}
	return executor
}

func TestCompileRejectsUnsafeOrUnsupportedDefinitions(t *testing.T) {
	t.Parallel()
	baseSubmit := Operation{
		Method: "POST", Path: "/generate/{model}", Body: jsonValue(t, `{"prompt":{"$ref":"request.prompt"}}`),
		Response: outputMapping("base64"),
	}
	tests := []struct {
		name   string
		mutate func(*Definition)
	}{
		{name: "non custom protocol", mutate: func(definition *Definition) { definition.Protocol = "OPENAI" }},
		{name: "absolute endpoint", mutate: func(definition *Definition) { definition.Submit.Path = "https://evil.example/submit" }},
		{name: "reserved header", mutate: func(definition *Definition) {
			definition.Submit.Headers = map[string]string{"Authorization": "override"}
		}},
		{name: "submit remote placeholder", mutate: func(definition *Definition) { definition.Submit.Path = "/tasks/{operation_id}" }},
		{name: "unknown reference", mutate: func(definition *Definition) { definition.Submit.Body = jsonValue(t, `{"x":{"$ref":"request.secret"}}`) }},
		{name: "unknown input field", mutate: func(definition *Definition) {
			definition.Submit.Body = jsonValue(t, `{"x":{"$ref":"input[0].secret"}}`)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			definition := Definition{Revision: "custom/v1", Protocol: "CUSTOM", Capability: testCapability(), Submit: baseSubmit}
			test.mutate(&definition)
			if _, err := Compile(definition); !errors.Is(err, ErrInvalidDefinition) {
				t.Fatalf("Compile error = %v, want ErrInvalidDefinition", err)
			}
		})
	}
	for _, raw := range []string{`{"$script":"return 1"}`, `{"$unknown":1,"x":2}`} {
		var value Value
		if err := json.Unmarshal([]byte(raw), &value); err == nil {
			t.Errorf("unsafe control %s was accepted", raw)
		}
	}
}

func TestDefinitionAndValueRoundTrip(t *testing.T) {
	t.Parallel()
	definition := Definition{
		Revision: " custom/v1 ", Protocol: "custom", Capability: testCapability(),
		Submit: Operation{
			Method: "post", Path: " /generate/{model} ",
			Body:     jsonValue(t, `{"seed":{"$ref":"request.provider_options.seed"},"items":{"$for_each":{"path":"request.inputs","item":{"data":{"$base64":"input"}}}},"optional":{"$omit_if_empty":{"$ref":"request.negative_prompt"}}}`),
			Response: outputMapping("base64"),
		},
		Poll: &Operation{Method: "get", Path: "/tasks/{operation_id}", Response: ResponseMapping{StatusPath: "status", PendingStatuses: []string{"pending"}, Outputs: &OutputMapping{ItemsPath: "data", DataPath: "value", Encoding: "base64"}}},
	}
	compiled, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	encoded, err := json.Marshal(compiled.Definition())
	if err != nil {
		t.Fatalf("Marshal definition: %v", err)
	}
	decoded, err := CompileJSON(encoded)
	if err != nil {
		t.Fatalf("CompileJSON round trip: %v\n%s", err, encoded)
	}
	if decoded.Revision() != "custom/v1" || decoded.Definition().Protocol != "CUSTOM" {
		t.Fatalf("normalized identity = %q/%q", decoded.Revision(), decoded.Definition().Protocol)
	}
	if !bytes.Contains(encoded, []byte(`"$for_each"`)) || !bytes.Contains(encoded, []byte(`"$base64"`)) {
		t.Fatalf("control nodes were not persisted: %s", encoded)
	}
	if bytes.Contains(encoded, []byte(`"body":null`)) {
		t.Fatalf("unexpected null body in definition: %s", encoded)
	}
}

func TestCustomSubmitRendersReferencesAndForEach(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path != "/generate/upstream-model" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer test-key" || request.Header.Get("Idempotency-Key") != "idem-1" {
			t.Errorf("headers = %v", request.Header)
		}
		decoder := json.NewDecoder(request.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&received); err != nil {
			t.Errorf("decode body: %v", err)
		}
		writer.Header().Set("X-Request-ID", "provider-request-1")
		_, _ = writer.Write([]byte(`{"data":[{"value":"ZmFrZS1pbWFnZQ=="}],"usage":{"prompt":13,"generated":21,"total":34}}`))
	}))
	defer server.Close()

	resolver := &resolverFixture{objects: map[string][]byte{"input-a": []byte("a"), "input-b": []byte("b")}}
	response := outputMapping("base64")
	response.TokenUsage = &TokenUsageMapping{InputPath: "usage.prompt", OutputPath: "usage.generated", TotalPath: "usage.total"}
	template := compileTestTemplate(t, Operation{
		Method: "POST", Path: "/generate/{model}", Headers: map[string]string{"X-Route": "custom"},
		Body:     jsonValue(t, `{"prompt":{"$ref":"request.prompt"},"seed":{"$ref":"request.provider_options.seed"},"images":{"$for_each":{"path":"request.inputs","item":{"data":{"$base64":"input"},"id":{"$ref":"input.artifact_id"}}}},"negative":{"$omit_if_empty":{"$ref":"request.negative_prompt"}}}`),
		Response: response,
	}, nil, nil)
	executor := newTestExecutor(t, server.URL, template, resolver)
	snapshot := testSnapshot(testRequest())
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "input-a"}, {ArtifactID: "input-b"}}
	snapshot.Request.ProviderOptions = map[string]json.RawMessage{"seed": json.RawMessage(`9007199254740993`)}
	submission := executor.Submit(context.Background(), snapshot)
	if err := submission.Validate(); err != nil {
		t.Fatalf("submission invalid: %v failure=%+v", err, failureValue(submission.Failure))
	}
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion.ProviderRequestID != "provider-request-1" {
		t.Fatalf("submission disposition=%s failure=%+v", submission.Disposition, failureValue(submission.Failure))
	}
	if usage := submission.Completion.TokenUsage; usage == nil || usage.InputTokens == nil || *usage.InputTokens != 13 || usage.OutputTokens == nil || *usage.OutputTokens != 21 || usage.TotalTokens == nil || *usage.TotalTokens != 34 {
		t.Fatalf("template token usage = %+v", usage)
	}
	if calls.Load() != 1 || resolver.callCount() != 2 {
		t.Fatalf("calls = provider %d, resolver %d", calls.Load(), resolver.callCount())
	}
	if received["seed"].(json.Number).String() != "9007199254740993" {
		t.Fatalf("seed precision lost: %#v", received["seed"])
	}
	images := received["images"].([]any)
	if len(images) != 2 || images[0].(map[string]any)["id"] != "input-a" || images[1].(map[string]any)["data"] != "Yg==" {
		t.Fatalf("rendered images = %#v", images)
	}
	if _, exists := received["negative"]; exists {
		t.Fatalf("empty optional field was sent: %#v", received)
	}
}

func failureValue(failure *provider.Failure) any {
	if failure == nil {
		return nil
	}
	return *failure
}

func TestCustomSubmitAndPollLifecycle(t *testing.T) {
	t.Parallel()
	var submitCalls atomic.Int32
	var pollCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/submit/upstream-model":
			submitCalls.Add(1)
			_, _ = writer.Write([]byte(`{"task":{"id":"remote-1"},"status":"queued"}`))
		case "/tasks/remote-1":
			pollCalls.Add(1)
			if pollCalls.Load() == 1 {
				_, _ = writer.Write([]byte(`{"status":"processing"}`))
				return
			}
			writer.Header().Set("X-Request-ID", "poll-request-1")
			_, _ = writer.Write([]byte(`{"status":"completed","data":[{"value":"aW1hZ2U="}]}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	poll := &Operation{Method: "POST", Path: "/tasks/{operation_id}", Body: jsonValue(t, `{"task_id":{"$ref":"remote.id"}}`), Response: ResponseMapping{
		StatusPath: "status", PendingStatuses: []string{"queued", "processing"}, CompletedStatuses: []string{"completed"},
		Outputs: &OutputMapping{ItemsPath: "data", DataPath: "value", Encoding: "base64"},
	}}
	template := compileTestTemplate(t, Operation{Method: "POST", Path: "/submit/{model}", Body: jsonValue(t, `{"prompt":{"$ref":"request.prompt"}}`), Response: ResponseMapping{RemoteIDPath: "task.id", StatusPath: "status", PendingStatuses: []string{"queued"}}}, poll, nil)
	executor := newTestExecutor(t, server.URL, template, nil)
	snapshot := testSnapshot(testRequest())
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil || submission.Remote.ID != "remote-1" {
		t.Fatalf("submission = %+v", submission)
	}
	operation := provider.OperationContext{Execution: snapshot, Remote: *submission.Remote}
	pending := executor.Poll(context.Background(), operation)
	if pending.Disposition != provider.PollPending {
		t.Fatalf("pending poll = %+v", pending)
	}
	completed := executor.Poll(context.Background(), operation)
	if err := completed.Validate(); err != nil {
		t.Fatalf("completed poll invalid: %v (%+v)", err, completed)
	}
	if completed.Disposition != provider.PollCompleted || completed.Completion.ProviderRequestID != "poll-request-1" {
		t.Fatalf("completed poll = %+v", completed)
	}
	data, err := io.ReadAll(completed.Completion.Outputs[0].Inline)
	if err != nil || string(data) != "image" {
		t.Fatalf("completed output = %q, %v", data, err)
	}
	if submitCalls.Load() != 1 || pollCalls.Load() != 2 {
		t.Fatalf("provider calls = submit %d poll %d", submitCalls.Load(), pollCalls.Load())
	}
}

func TestCustomPollFailureAndCancelUseRemoteContext(t *testing.T) {
	t.Parallel()
	var cancelPath atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/tasks/remote-2/cancel" {
			cancelPath.Store(request.URL.Path)
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = writer.Write([]byte(`{"status":"failed","error":{"code":"bad_task","message":"provider rejected"}}`))
	}))
	defer server.Close()
	cancel := &Operation{Method: "POST", Path: "/tasks/{operation_id}/cancel", Body: jsonValue(t, `{"task":{"$ref":"remote.id"},"provider_request":{"$ref":"remote.provider_request_id"}}`), Response: ResponseMapping{}}
	poll := &Operation{Method: "GET", Path: "/tasks/{operation_id}", Response: ResponseMapping{StatusPath: "status", FailedStatuses: []string{"failed"}, Error: &ErrorMapping{CodePath: "error.code", MessagePath: "error.message"}}}
	template := compileTestTemplate(t, Operation{Method: "POST", Path: "/submit", Body: jsonValue(t, `{"prompt":"x"}`), Response: ResponseMapping{RemoteIDPath: "id"}}, poll, cancel)
	executor := newTestExecutor(t, server.URL, template, nil)
	snapshot := testSnapshot(testRequest())
	operation := provider.OperationContext{Execution: snapshot, Remote: provider.RemoteOperation{ID: "remote-2", ProviderRequestID: "provider-2"}}
	failed := executor.Poll(context.Background(), operation)
	if failed.Disposition != provider.PollFailed || failed.Failure == nil || failed.Failure.Code != "bad_task" {
		t.Fatalf("failed poll = %+v", failed)
	}
	canceled := executor.Cancel(context.Background(), operation)
	if canceled.Disposition != provider.CancellationConfirmed || cancelPath.Load() != "/tasks/remote-2/cancel" {
		t.Fatalf("cancel = %+v, path=%v", canceled, cancelPath.Load())
	}
}

func TestCapabilityRejectionMakesZeroProviderCalls(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	capability := testCapability()
	capability.Operations[media.OperationGenerate] = OperationCapability{MaximumInputs: 0}
	template := compileTestTemplate(t, Operation{Method: "POST", Path: "/submit", Body: jsonValue(t, `{"prompt":"x"}`), Response: outputMapping("base64")}, nil, nil)
	// Replace the compiled capability through a fresh definition so the
	// executor's defensive planner sees the deliberately incompatible profile.
	definition := template.Definition()
	definition.Capability = capability
	template, err := Compile(definition)
	if err != nil {
		t.Fatal(err)
	}
	executor := newTestExecutor(t, server.URL, template, nil)
	snapshot := testSnapshot(testRequest())
	snapshot.Request.NegativePrompt = "avoid text"
	decision := executor.PlanSubmission(snapshot.Capability())
	if decision.IsLossless() || decision.Issue == nil {
		t.Fatalf("decision = %+v", decision)
	}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || calls.Load() != 0 {
		t.Fatalf("submission = %+v, calls = %d", submission, calls.Load())
	}
}

func TestCustomTransportAndOutputBoundsAreConservative(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/too-many" {
			_, _ = writer.Write([]byte(`{"data":[{"value":"YQ=="},{"value":"Yg=="}]}`))
			return
		}
		_, _ = writer.Write([]byte(`{"data":[{"value":"not-base64"}]}`))
	}))
	defer server.Close()
	for _, test := range []struct {
		name string
		path string
		want provider.SubmissionDisposition
	}{
		{name: "invalid output", path: "/invalid", want: provider.SubmissionAmbiguous},
		{name: "too many outputs", path: "/too-many", want: provider.SubmissionAmbiguous},
	} {
		t.Run(test.name, func(t *testing.T) {
			template := compileTestTemplate(t, Operation{Method: "POST", Path: test.path, Body: jsonValue(t, `{"prompt":"x"}`), Response: outputMapping("base64")}, nil, nil)
			executor := newTestExecutor(t, server.URL, template, nil)
			snapshot := testSnapshot(testRequest())
			submission := executor.Submit(context.Background(), snapshot)
			if submission.Disposition != test.want || submission.Failure == nil || submission.Failure.Retry != provider.RetryReconcile {
				t.Fatalf("submission = %+v", submission)
			}
		})
	}
	// A connection failure can be observed before request write (NotSent) or
	// after the write boundary (Ambiguous); both outcomes must carry evidence
	// that prevents an unsafe automatic Submit retry.
	transportTemplate := compileTestTemplate(t, Operation{Method: "POST", Path: "/transport", Body: jsonValue(t, `{"prompt":"x"}`), Response: outputMapping("base64")}, nil, nil)
	transportExecutor := newTestExecutor(t, "http://127.0.0.1:1", transportTemplate, nil)
	transport := transportExecutor.Submit(context.Background(), testSnapshot(testRequest()))
	if transport.Failure == nil {
		t.Fatalf("transport submission = %+v", transport)
	}
	switch transport.Disposition {
	case provider.SubmissionNotSent:
		if err := transport.Validate(); err != nil {
			t.Fatalf("not-sent transport outcome invalid: %v (%+v)", err, transport)
		}
	case provider.SubmissionAmbiguous:
		if err := transport.Validate(); err != nil {
			t.Fatalf("ambiguous transport outcome invalid: %v (%+v)", err, transport)
		}
	default:
		t.Fatalf("transport submission disposition = %s", transport.Disposition)
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected provider call count = %d", calls.Load())
	}
}

func TestInputResolverAndOutputURL(t *testing.T) {
	t.Parallel()
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_ = json.NewDecoder(request.Body).Decode(&received)
		_, _ = writer.Write([]byte(`{"data":[{"value":"https://cdn.example.test/result.png"}]}`))
	}))
	defer server.Close()
	resolver := &resolverFixture{objects: map[string][]byte{"input-1": []byte("input-bytes")}}
	template := compileTestTemplate(t, Operation{Method: "POST", Path: "/submit", Body: jsonValue(t, `{"image":{"$base64":"input[0]"}}`), Response: outputMapping("url")}, nil, nil)
	executor := newTestExecutor(t, server.URL, template, resolver)
	snapshot := testSnapshot(testRequest())
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "input-1"}}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted || resolver.callCount() != 1 {
		t.Fatalf("submission = %+v, resolver calls = %d", submission, resolver.callCount())
	}
	output := submission.Completion.Outputs[0]
	if output.Kind != provider.OutputSourceRemoteURL || output.URL != "https://cdn.example.test/result.png" {
		t.Fatalf("output = %+v", output)
	}
}

func TestCompileLimitsAndBase64InputLimit(t *testing.T) {
	t.Parallel()
	deep := "1"
	for index := 0; index <= maxValueDepth; index++ {
		deep = `{"x":` + deep + `}`
	}
	if _, err := parseValue([]byte(deep), 0, new(int)); err == nil {
		t.Fatal("deep template was accepted")
	}
	resolver := &resolverFixture{objects: map[string][]byte{"large": bytes.Repeat([]byte("x"), 32)}}
	template := compileTestTemplate(t, Operation{Method: "POST", Path: "/submit", Body: jsonValue(t, `{"image":{"$base64":"input[0]"}}`), Response: outputMapping("base64")}, nil, nil)
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("oversized input reached provider") }))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, template, resolver)
	executor.maxInputBytes = 8
	snapshot := testSnapshot(testRequest())
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "large"}}
	submission := executor.Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionNotSent || submission.Failure == nil || submission.Failure.Code != "http_request_invalid" {
		t.Fatalf("oversized input submission = %+v", submission)
	}
}

func TestValidateOutputURLRejectsUnsafeSchemes(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"file:///tmp/a", "//host/path", "https://user:pass@example/a"} {
		if err := validateOutputURL(value); err == nil {
			t.Errorf("validateOutputURL(%q) accepted unsafe URL", value)
		}
	}
	if err := validateOutputURL("https://cdn.example/a.png?sig=x#fragment"); err != nil {
		t.Fatalf("valid URL rejected: %v", err)
	}
}

func TestReadBoundedInputRejectsNilReader(t *testing.T) {
	t.Parallel()
	if _, err := readBoundedInput(provider.Input{SizeBytes: 1}, 10); err == nil {
		t.Fatal("nil input reader accepted")
	}
}

func TestSubmitMethodNormalizationAndNoBodyForGet(t *testing.T) {
	t.Parallel()
	var method atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method.Store(request.Method)
		_, _ = writer.Write([]byte(`{"data":[{"value":"YQ=="}]}`))
	}))
	defer server.Close()
	template := compileTestTemplate(t, Operation{Method: "post", Path: "/submit", Body: jsonValue(t, `{"prompt":"x"}`), Response: outputMapping("base64")}, nil, nil)
	executor := newTestExecutor(t, server.URL, template, nil)
	submission := executor.Submit(context.Background(), testSnapshot(testRequest()))
	if submission.Disposition != provider.SubmissionCompleted || method.Load() != http.MethodPost {
		t.Fatalf("submission = %+v, method = %v", submission, method.Load())
	}
	if _, err := Compile(Definition{Revision: "v1", Protocol: "CUSTOM", Capability: testCapability(), Submit: Operation{Method: "GET", Path: "/submit", Body: jsonValue(t, `{"x":1}`), Response: outputMapping("base64")}}); err == nil || !strings.Contains(err.Error(), "cannot carry") {
		t.Fatalf("GET body validation error = %v", err)
	}
}
