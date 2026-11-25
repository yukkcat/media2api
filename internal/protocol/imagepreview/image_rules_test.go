package imagepreview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestChannelImageRulesUseProductionCodecs(t *testing.T) {
	geometry := json.RawMessage(`{"mode":"constrained","ratio_label":{"profile":"media2api.image.geometry","version":"1.0.0","value":"3:2"},"resolution":{"profile":"media2api.image.geometry","version":"1.0.0","value":"2K"}}`)
	for _, tc := range []struct{ source, target, body, want, absent string }{
		{"OPENAI", "GEMINI", `{"model":"image-demo","prompt":"cat","size":"1024x1024","quality":"high"}`, `"imageSize":"2K"`, `"quality"`},
		{"OPENAI", "OPENAI", `{"model":"image-demo","prompt":"cat","size":"1024x1024","background":"transparent","output_compression":80}`, `"size":"3072x2048"`, `"background"`},
		{"GEMINI", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"temperature":0.6,"imageConfig":{"aspectRatio":"1:1","imageSize":"1K"}}}`, `"aspectRatio":"3:2"`, `"imageSize":"1K"`},
		{"SEEDREAM_IMAGES", "SEEDREAM_IMAGES", `{"model":"image-demo","prompt":"cat","size":"1024x1024","watermark":false}`, `"size":"3072x2048"`, `"size":"1024x1024"`},
	} {
		t.Run(tc.source+"_"+tc.target, func(t *testing.T) {
			out := Convert(Input{ClientProtocol: tc.source, ProviderProtocol: tc.target, PublicModel: "image-demo", UpstreamModel: "supplier-model", Request: json.RawMessage(tc.body), ImageRules: []media.ImageRule{{Action: "set", Path: "output.geometry", Value: geometry}, {Action: "remove", Path: "output.background"}}})
			if !out.Compatible || !strings.Contains(string(out.ProviderRequest), tc.want) || strings.Contains(string(out.ProviderRequest), tc.absent) {
				t.Fatalf("preview: issue=%+v output=%s", out.Issue, out.ProviderRequest)
			}
			if len(out.OriginalImageRequest) == 0 || len(out.RuleChanges) == 0 {
				t.Fatal("missing rule evidence")
			}
			if tc.source == "SEEDREAM_IMAGES" && !strings.Contains(string(out.ProviderRequest), `"watermark":false`) {
				t.Fatal("lost native extension")
			}
		})
	}
}
