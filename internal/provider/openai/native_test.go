package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestJSONEditPreservesReferencesFidelityAndMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/images/edits" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s", r.URL.Path, r.Header.Get("Content-Type"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		images := body["images"].([]any)
		if len(images) != 3 || images[0].(map[string]any)["image_url"] != "https://example.com/a.png" || images[1].(map[string]any)["file_id"] != "file-native" || images[2].(map[string]any)["image_url"] != "data:image/png;base64,YWJj" {
			t.Errorf("images=%v", images)
		}
		if body["input_fidelity"] != "high" || body["moderation"] != "low" {
			t.Error("edit parameters lost")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":99,"data":[{"b64_json":"YWJj","revised_prompt":"first"}],"background":"opaque","output_format":"png","quality":"high","size":"1024x1024","usage":{"input_tokens":12,"output_tokens":23,"total_tokens":35,"input_tokens_details":{"image_tokens":10,"text_tokens":2}}}`)
	}))
	defer server.Close()
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.UpstreamModelID = "gpt-image-2.5-sunburst"
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "reference"}}
	snapshot.Request.ProviderOptions = options(map[string]any{"input_fidelity": "high", "moderation": "low"})
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"images":[{"image_url":"https://example.com/a.png"},{"file_id":"file-native"},{"artifact_index":0}]}`)}
	executor := newTestExecutor(t, server.URL, Config{InputResolver: inputResolverFunc(func(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (Input, error) {
		return Input{MediaType: "image/png", Reader: io.NopCloser(bytes.NewReader([]byte("abc")))}, nil
	})})
	result := executor.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submission=%+v", result)
	}
	defer func() {
		if err := result.Completion.Outputs[0].Inline.Close(); err != nil {
			t.Errorf("close test resource: %v", err)
		}
	}()
	metadata := result.Completion.NativeResponse
	if metadata == nil || bytes.Contains(metadata.Body, []byte("YWJj")) || !bytes.Contains(metadata.Body, []byte("input_tokens_details")) || len(metadata.Images) != 1 || metadata.Images[0].Pointer != "/data/0" {
		t.Fatalf("native metadata=%+v", metadata)
	}
}

func TestImageStreamingUsesUpstreamEventsAndVerifiedFinalOutput(t *testing.T) {
	published := make(chan provider.StreamEvent, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] != true || body["partial_images"] != float64(1) {
			t.Errorf("stream parameters=%v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: image_generation.partial_image\ndata: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"cGFydGlhbA==\",\"partial_image_index\":0,\"extra\":{\"url\":\"https://private.example/preview\"}}\n\n")
		w.(http.Flusher).Flush()
		select {
		case event := <-published:
			if bytes.Contains(event.Data, []byte("private.example")) || !bytes.Contains(event.Data, []byte("cGFydGlhbA==")) {
				t.Errorf("partial event URL redaction or image bytes: %s", event.Data)
			}
		case <-time.After(2 * time.Second):
			t.Error("partial event was buffered until completion")
		}
		_, _ = io.WriteString(w, "event: image_generation.completed\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"ZmluYWw=\",\"created_at\":123,\"output_format\":\"png\",\"size\":\"1024x1024\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2}}\n\n")
	}))
	defer server.Close()
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"stream":true,"partial_images":1}`), Stream: true}
	result := newTestExecutor(t, server.URL, Config{ProgressSink: progressSinkFunc(func(_ context.Context, _ provider.ExecutionSnapshot, event provider.StreamEvent) error {
		published <- event
		return nil
	})}).Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submission=%+v", result)
	}
	defer func() {
		if err := result.Completion.Outputs[0].Inline.Close(); err != nil {
			t.Errorf("close test resource: %v", err)
		}
	}()
	data, _ := io.ReadAll(result.Completion.Outputs[0].Inline)
	if string(data) != "final" || len(result.Completion.Outputs) != 1 {
		t.Fatalf("output=%s", data)
	}
}

type progressSinkFunc func(context.Context, provider.ExecutionSnapshot, provider.StreamEvent) error

func (f progressSinkFunc) Publish(ctx context.Context, snapshot provider.ExecutionSnapshot, event provider.StreamEvent) error {
	return f(ctx, snapshot, event)
}

func TestIncompleteOrErrorImageStreamsStayAmbiguous(t *testing.T) {
	for _, body := range []string{"data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"YWJj\"}\n\n", "data: {\"type\":\"error\",\"error\":{\"message\":\"failed\"}}\n\n", "data: {\"type\":\"image_generation.completed\"}\n\n", "data: {\"type\":\"image_generation.failed\",\"message\":\"failed\"}\n\n", "data: {\"type\":17}\n\n", "data: null\n\n"} {
		if _, err := decodeImageStream([]byte(body)); err == nil {
			t.Errorf("invalid stream accepted: %s", body)
		}
	}
}

func TestImageResponseUsesActualFormatForStreamingRequests(t *testing.T) {
	for _, test := range []struct {
		name, contentType, body string
		requestedStream         bool
		wantStream              bool
	}{
		{"json fallback", "application/json; charset=utf-8", `{"created":99,"data":[{"b64_json":"YWJj"}],"trace":{"sequence":9007199254740993}}`, true, false},
		{"json without content type", "", `{"data":[{"b64_json":"YWJj"}]}`, true, false},
		{"sse response", "text/event-stream; charset=utf-8", "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"YWJj\"}\n\n", true, true},
		{"sse to nonstream caller", "text/event-stream", "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"YWJj\"}\n\n", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.contentType != "" {
					w.Header().Set("Content-Type", test.contentType)
				}
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			snapshot := testSnapshot(media.OperationGenerate)
			if test.requestedStream {
				snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"stream":true}`), Stream: true}
			}
			published := 0
			executor := newTestExecutor(t, server.URL, Config{ProgressSink: progressSinkFunc(func(context.Context, provider.ExecutionSnapshot, provider.StreamEvent) error {
				published++
				return nil
			})})
			result := executor.Submit(context.Background(), snapshot)
			if result.Disposition != provider.SubmissionCompleted {
				t.Fatalf("submission = %+v, failure = %+v", result, result.Failure)
			}
			defer func() { _ = result.Completion.Outputs[0].Inline.Close() }()
			if published != 0 || result.Completion.NativeResponse.Stream != test.wantStream {
				t.Fatalf("fabricated progress or incorrect response format: events=%d metadata=%+v", published, result.Completion.NativeResponse)
			}
			if data, _ := io.ReadAll(result.Completion.Outputs[0].Inline); string(data) != "abc" {
				t.Fatalf("image = %q", data)
			}
		})
	}
}

func TestImageStreamAcceptsAdditionalProgressWithoutInventingCompletion(t *testing.T) {
	progress := "event: image_generation.processing\ndata: {\"type\":\"image_generation.processing\",\"percent\":75,\"error\":null}\n\n"
	if _, err := decodeImageStream([]byte(progress)); err == nil {
		t.Fatal("progress alone certified completion")
	}
	completion := "event: image_generation.completed\ndata: {\"b64_json\":\"YWJj\",\"trace\":{\"sequence\":9007199254740993},\"error\":null}\n\n"
	response, err := decodeImageStream([]byte(progress + completion))
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Data) != 1 || len(response.streamEvents) != 1 || string(response.streamEvents[0]["trace"]) != `{"sequence":9007199254740993}` || string(response.streamEvents[0]["type"]) != `"image_generation.completed"` {
		t.Fatalf("completion metadata = %+v", response.streamEvents)
	}
	if _, err := decodeImageStream([]byte(completion + "data: {\"type\":\"image_generation.failed\"}\n\n")); err == nil {
		t.Fatal("terminal error after output was ignored")
	}
}

func TestImageNativeEnvelopePreservesExtensionsAndReplacesOnlyOutputs(t *testing.T) {
	response, err := decodeImageResponse([]byte(`{"created":123,"trace":{"sequence":9007199254740993,"nested":["https://private.example/extra"]},"data":[{"url":"https://images.example/output.png","b64_json":"YWJj","revised_prompt":"first","seed":9007199254740993,"extension":{"label":"native"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	native := response.nativeResponse("OPENAI")
	if err := native.Validate(1); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"sequence":9007199254740993`, `"nested":["[redacted]"]`, `"seed":9007199254740993`, `"extension":{"label":"native"}`, `"revised_prompt":"first"`} {
		if !strings.Contains(string(native.Body), expected) {
			t.Fatalf("lost native extension %s: %s", expected, native.Body)
		}
	}
	if bytes.Contains(native.Body, []byte("https://images.example")) || bytes.Contains(native.Body, []byte("YWJj")) || bytes.Contains(native.Body, []byte("b64_json")) {
		t.Fatalf("output location or bytes persisted in envelope: %s", native.Body)
	}
	if !bytes.Contains(response.raw["data"], []byte("YWJj")) {
		t.Fatal("native projection mutated original response")
	}
}

func TestImageStreamRetainsPerImageCompletionMetadata(t *testing.T) {
	response, err := decodeImageStream([]byte("data: {\"type\":\"image_generation.completed\",\"b64_json\":\"Zmlyc3Q=\",\"created_at\":100,\"output_format\":\"png\",\"size\":\"1024x1024\",\"usage\":{\"total_tokens\":7}}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"c2Vjb25k\",\"created_at\":101,\"output_format\":\"png\",\"size\":\"1536x1024\",\"usage\":{\"total_tokens\":9}}\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(response.streamEvents) != 2 || string(response.streamEvents[0]["size"]) != `"1024x1024"` || string(response.streamEvents[1]["size"]) != `"1536x1024"` || string(response.streamEvents[0]["created_at"]) != "100" || string(response.streamEvents[1]["created_at"]) != "101" {
		t.Fatalf("per-image completion metadata = %+v", response.streamEvents)
	}
	for _, event := range response.streamEvents {
		if event["b64_json"] != nil || event["url"] != nil {
			t.Fatal("output bytes leaked into durable stream metadata")
		}
	}
}

func TestVariationEncodingDoesNotGuessModelSupport(t *testing.T) {
	snapshot := testSnapshot(media.OperationVariation)
	snapshot.UpstreamModelID = "dall-e-2"
	snapshot.Request.Prompt = ""
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "reference"}}
	if decision := PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		t.Fatalf("DALL-E2 variation=%+v", decision)
	}
	snapshot.UpstreamModelID = "dall-e-3"
	if decision := PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		t.Fatal("model name blocked variation encoding")
	}
}

func TestVariationMaskCannotBeEncoded(t *testing.T) {
	snapshot := documentedModelSnapshot("dall-e-2", media.OperationVariation)
	snapshot.Request.Mask = &media.ArtifactReference{ArtifactID: "mask"}
	if decision := PlanSubmission(snapshot.Capability()); decision.IsLossless() || decision.Issue.Param != "mask" {
		t.Fatalf("variation mask accepted: %+v", decision)
	}
}

func TestOnDemandSynchronousStreamDoesNotPersistImagePreviews(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"cGFydGlhbA==\"}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"ZmluYWw=\",\"output_format\":\"png\"}\n\n")
	}))
	defer server.Close()
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.SynchronousOutput = true
	snapshot.ProcessingPolicy.Media.OutputSaveMode = "ON_DEMAND"
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"stream":true,"partial_images":1}`), Stream: true}
	published := 0
	executor := newTestExecutor(t, server.URL, Config{ProgressSink: progressSinkFunc(func(context.Context, provider.ExecutionSnapshot, provider.StreamEvent) error {
		published++
		return nil
	})})
	result := executor.Submit(t.Context(), snapshot)
	if result.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submission=%+v", result)
	}
	t.Cleanup(func() {
		if err := result.Completion.Outputs[0].Inline.Close(); err != nil {
			t.Errorf("close image output: %v", err)
		}
	})
	if published != 0 {
		t.Fatal("on-demand image preview entered durable progress cache")
	}
	payload, err := io.ReadAll(result.Completion.Outputs[0].Inline)
	if err != nil || string(payload) != "final" {
		t.Fatal("final image was lost")
	}
}
