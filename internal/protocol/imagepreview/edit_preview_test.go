package imagepreview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/protocol/previewassets"
)

func editPreviewInput(t *testing.T, client, target string) Input {
	t.Helper()
	samples := previewassets.Samples()
	var body any
	switch client {
	case "OPENAI":
		images := []any{}
		for _, s := range samples {
			images = append(images, map[string]any{"image_url": "data:" + s.MediaType + ";base64," + s.Base64})
		}
		body = map[string]any{"model": "image-demo", "prompt": "combine images", "images": images}
	case "GEMINI":
		parts := []any{map[string]any{"text": "combine images"}}
		for _, s := range samples {
			parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": s.MediaType, "data": s.Base64}})
		}
		body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}, "generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}}}
	case "CUSTOM":
		images := []any{}
		for _, s := range samples {
			images = append(images, map[string]any{"artifact_id": s.ArtifactID, "media_type": s.MediaType, "role": "source"})
		}
		body = map[string]any{"model": "image-demo", "description": "combine images", "amount": 1, "images": images}
	}
	raw, _ := json.Marshal(body)
	return Input{ClientProtocol: client, ProviderProtocol: target, PublicModel: "image-demo", UpstreamModel: map[string]string{"OPENAI": "gpt-image-1", "GEMINI": "gemini-2.5-flash-image", "CUSTOM": "mock-model"}[target], Request: raw, ClientTemplate: example(t, "image-ir-edit-client.json"), ProviderTemplate: example(t, "image-ir-edit-provider.json")}
}

func TestSampleEditPreviewMatrix(t *testing.T) {
	for _, client := range []string{"OPENAI", "GEMINI", "CUSTOM"} {
		for _, target := range []string{"OPENAI", "GEMINI", "CUSTOM"} {
			t.Run(client+"_to_"+target, func(t *testing.T) {
				out := Convert(editPreviewInput(t, client, target))
				if !out.Compatible || !out.SimulatedAssets {
					t.Fatalf("preview failed: %+v", out.Issue)
				}
				if !strings.Contains(string(out.ImageRequest), `"operation":"edit"`) || !strings.Contains(string(out.ProviderRequest), "combine images") {
					t.Fatalf("lost edit intent: %+v", out)
				}
				last := -1
				for _, sample := range previewassets.Samples() {
					i := strings.Index(string(out.ProviderRequest), sample.Base64)
					if i < last || i < 0 {
						t.Fatalf("missing or reordered samples: %s", out.ProviderRequest)
					}
					last = i
				}
			})
		}
	}
}

func TestPreviewRefusesRealAssetsAndMalformedSampleContent(t *testing.T) {
	for _, tc := range []struct{ client, from, to string }{
		{"CUSTOM", "preview-image-1", "art-real-private"}, {"CUSTOM", "image/png", "image/jpeg"},
		{"OPENAI", "data:image/png;base64," + previewassets.Samples()[0].Base64, "http://127.0.0.1/private"},
		{"OPENAI", previewassets.Samples()[0].Base64, "AQID"}, {"GEMINI", previewassets.Samples()[0].Base64, "AQID"},
	} {
		in := editPreviewInput(t, tc.client, "CUSTOM")
		in.Request = json.RawMessage(strings.Replace(string(in.Request), tc.from, tc.to, 1))
		out := Convert(in)
		if out.Compatible || out.Issue == nil || out.Issue.Stage != "decode" {
			t.Fatalf("accepted real/invalid input: %+v", out)
		}
	}
	in := editPreviewInput(t, "CUSTOM", "OPENAI")
	in.Request = json.RawMessage(strings.Replace(string(in.Request), `"source"`, `"reference"`, 1))
	out := Convert(in)
	if !out.Compatible || len(out.OmittedFields) == 0 || len(out.ImageRequest) == 0 {
		t.Fatal("missing reference role conversion evidence")
	}
}

func TestEnumExamplesUseProductionMappings(t *testing.T) {
	in := Input{ClientProtocol: "CUSTOM", ProviderProtocol: "CUSTOM", PublicModel: "image-demo", UpstreamModel: "mock-model", ClientTemplate: example(t, "image-ir-enum-client.json"), ProviderTemplate: example(t, "image-ir-enum-provider.json"), Request: json.RawMessage(`{"model":"image-demo","description":"a lake","amount":1,"quality":"fine","format":"jpg"}`)}
	out := Convert(in)
	if !out.Compatible || !strings.Contains(string(out.ImageRequest), `"profile":"openai.images.quality"`) || !strings.Contains(string(out.ProviderRequest), `"quality":"hd"`) || !strings.Contains(string(out.ProviderRequest), `"format":"jpeg"`) {
		t.Fatalf("enum failed: %+v, %s", out.Issue, out.ProviderRequest)
	}
	for _, v := range []string{`null`, `false`, `0`, `""`, `"unknown"`} {
		in.Request = json.RawMessage(`{"model":"image-demo","description":"a lake","amount":1,"quality":` + v + `}`)
		if out := Convert(in); out.Compatible || out.Issue.Stage != "decode" {
			t.Fatalf("unknown enum %s accepted", v)
		}
	}
	in.Request = json.RawMessage(`{"model":"image-demo","description":"a lake","amount":1}`)
	if out := Convert(in); !out.Compatible || strings.Contains(string(out.ProviderRequest), "quality") {
		t.Fatalf("absence changed: %+v", out)
	}
}
