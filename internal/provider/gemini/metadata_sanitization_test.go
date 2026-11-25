package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestNativeStreamingSanitizesPrefixMetadataBeforeProgressPersistence(t *testing.T) {
	prefix := `{"candidates":[{"content":{"parts":[{"text":"working https://cdn.example.test/image?signature=private"}]}}],"preview":{"b64_json":"private-preview","uri":"data:image/png;base64,aW1hZ2U="},"trace":{"sequence":9007199254740993}}`
	final := `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="},"thoughtSignature":"opaque-signature"}]},"finishReason":"STOP"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+prefix+"\n\ndata: "+final+"\n\n")
	}))
	defer server.Close()
	var published []provider.StreamEvent
	executor := newTestExecutor(t, server.URL, Config{ProgressSink: nativeProgressFunc(func(_ context.Context, _ provider.ExecutionSnapshot, event provider.StreamEvent) error {
		published = append(published, event)
		return nil
	})})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Stream: true, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	outcome := executor.Submit(t.Context(), snapshot)
	if outcome.Disposition != provider.SubmissionCompleted || len(published) != 1 {
		t.Fatalf("completed=%s progress=%d", outcome.Disposition, len(published))
	}
	t.Cleanup(func() {
		if err := outcome.Completion.Outputs[0].Inline.Close(); err != nil {
			t.Errorf("close image output: %v", err)
		}
	})
	if err := outcome.Completion.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{published[0].Data, outcome.Completion.NativeResponse.Body} {
		for _, forbidden := range []string{"cdn.example", "private-preview", "data:image", "aW1hZ2U="} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("progress/completion metadata retained %s", forbidden)
			}
		}
		if !strings.Contains(string(raw), "working") || !strings.Contains(string(raw), `"sequence":9007199254740993`) {
			t.Fatal("ordinary text/extension lost during sanitization")
		}
	}
	if !strings.Contains(string(outcome.Completion.NativeResponse.Body), `"thoughtSignature":"opaque-signature"`) {
		t.Fatal("native opaque signature was lost")
	}
	actual, err := io.ReadAll(outcome.Completion.Outputs[0].Inline)
	if err != nil || string(actual) != "image" {
		t.Fatal("sanitization changed the actual image output")
	}
}
