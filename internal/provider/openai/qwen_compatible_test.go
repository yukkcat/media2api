package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// Qwen's compatible text-to-image endpoint shares the OpenAI Images wire
// shape, but its image-editing and streaming contracts are different.
func TestQwenCompatibleGenerationFromGeminiIntermediate(t *testing.T) {
	t.Parallel()
	var requestPath, authorization string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestPath = r.URL.Path
		authorization = r.Header.Get("Authorization")
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request method or content type: %s, %s", r.Method, r.Header.Get("Content-Type"))
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://example.com/qwen-output.png"}]}`))
	}))
	defer server.Close()

	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.UpstreamModelID = "qwen-image-test"
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"systemInstruction":{"parts":[{"text":"system context"}]},"contents":[{"role":"user","parts":[{"text":"an earlier request"}]},{"role":"user","parts":[{"text":"a paper boat"}]}],"generationConfig":{"candidateCount":2,"temperature":0.5,"imageConfig":{"aspectRatio":"3:2","imageSize":"1K"}}}`)}
	if err := snapshot.Request.BindImageContract("GEMINI"); err != nil || snapshot.Request.ImageContract == nil {
		t.Fatalf("bind Gemini image contract: %v", err)
	}

	executor := newTestExecutor(t, server.URL, Config{BaseURL: server.URL + "/compatible-mode/v1"})
	if decision := executor.PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		t.Fatalf("planning failed: %+v", decision)
	}
	result := executor.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Completion == nil || result.Failure != nil {
		t.Fatalf("submission: %+v", result)
	}
	if requestPath != "/compatible-mode/v1/images/generations" || authorization != "Bearer test-key" {
		t.Fatalf("path or authorization: %q, %q", requestPath, authorization)
	}
	want := map[string]any{"model": "qwen-image-test", "prompt": "a paper boat", "size": "1536x1024"}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("compatible request = %v, want %v", body, want)
	}
	if len(result.Completion.Outputs) != 1 || result.Completion.Outputs[0].URL != "https://example.com/qwen-output.png" {
		t.Fatalf("Qwen URL output: %+v", result.Completion.Outputs)
	}
}
