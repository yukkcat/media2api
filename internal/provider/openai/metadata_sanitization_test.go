package openai

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeCompletionSanitizesNestedMediaAndRevisedPrompt(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			item := map[string]any{
				"b64_json":       "aW1hZ2U=",
				"revised_prompt": "A cat at https://cdn.example.test/result?signature=private",
				"preview":        map[string]any{"base64": "private-preview", "inlineData": map[string]any{"mimeType": "image/png", "data": "private-inline"}, "label": "thumbnail"},
				"trace":          map[string]any{"sequence": json.Number("9007199254740993")},
			}
			var response imageResponse
			var err error
			if stream {
				item["type"] = "image_generation.completed"
				raw, _ := json.Marshal(item)
				response, err = decodeImageStream([]byte("data: " + string(raw) + "\n\n"))
			} else {
				raw, _ := json.Marshal(map[string]any{"data": []any{item}})
				response, err = decodeImageResponse(raw)
			}
			if err != nil {
				t.Fatal(err)
			}
			completion, err := newTestExecutor(t, "https://provider.example.test", Config{}).completion(response, testSnapshot(media.OperationGenerate))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := completion.Outputs[0].Inline.Close(); err != nil {
					t.Errorf("close image output: %v", err)
				}
			})
			if err := completion.Validate(); err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"aW1hZ2U=", "private-preview", "private-inline", "cdn.example"} {
				if strings.Contains(string(completion.NativeResponse.Body), forbidden) || strings.Contains(completion.RevisedPrompt, forbidden) {
					t.Fatalf("durable metadata retained %s", forbidden)
				}
			}
			if !strings.Contains(string(completion.NativeResponse.Body), `"label":"thumbnail"`) || !strings.Contains(string(completion.NativeResponse.Body), `"sequence":9007199254740993`) {
				t.Fatal("ordinary native extensions were lost")
			}
			actual, err := io.ReadAll(completion.Outputs[0].Inline)
			if err != nil || string(actual) != "image" {
				t.Fatal("metadata sanitization changed actual output bytes")
			}
		})
	}
}
