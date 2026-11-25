package jsonimage

import (
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestVendorCompletionSanitizesNestedMediaAndRevisedPrompt(t *testing.T) {
	body := []byte(`{"data":[{"url":"https://cdn.example.test/result.png","revised_prompt":"A cat https://cdn.example.test/result.png","preview":{"base64":"private-preview","data_uri":"data:image/png;base64,aW1hZ2U="},"seed":9007199254740993}],"trace":{"label":"native"}}`)
	executor := &Executor{config: Config{Vendor: Seedream, MaxOutputBytes: 1024}}
	completion, err := executor.decode(httpx.Exchange{Body: body}, projection{}, provider.ExecutionSnapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if completion.Outputs[0].URL != "https://cdn.example.test/result.png" {
		t.Fatal("sanitization changed the actual remote output")
	}
	for _, text := range []string{completion.RevisedPrompt, string(completion.ImageExtensions[0].Value)} {
		for _, forbidden := range []string{"cdn.example", "private-preview", "data:image", "aW1hZ2U="} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("durable result metadata retained %s", forbidden)
			}
		}
	}
	retained := string(completion.ImageExtensions[0].Value)
	if !strings.Contains(retained, `"label":"native"`) || !strings.Contains(retained, `"seed":9007199254740993`) {
		t.Fatal("ordinary vendor extensions were lost")
	}
}
