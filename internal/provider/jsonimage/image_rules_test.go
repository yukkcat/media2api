package jsonimage

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestNativeGeometryRulesAcrossImagePlugins(t *testing.T) {
	for _, tc := range []struct {
		vendor Vendor
		body   string
		want   map[string]any
	}{
		{Qwen, `{"size":"1024x1024"}`, map[string]any{"size": "3072x2048"}},
		{Seedream, `{"size":"1024x1024","watermark":false}`, map[string]any{"size": "3072x2048"}},
		{Grok, `{"aspect_ratio":"1:1","resolution":"1k"}`, map[string]any{"aspect_ratio": "3:2", "resolution": "2k"}},
		{Wan, `{"input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"size":"1024*1024","watermark":false}}`, map[string]any{"parameters.size": "3072*2048"}},
		{QwenNative, `{"input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"size":"1024*1024","watermark":false}}`, map[string]any{"parameters.size": "3072*2048"}},
		{Imagen, `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":1,"aspectRatio":"1:1","sampleImageSize":"1K","outputOptions":{"mimeType":"image/png","compressionQuality":75}}}`, map[string]any{"parameters.aspectRatio": "3:2", "parameters.sampleImageSize": "2K"}},
		{Ideogram, `{"text_prompt":"cat","resolution":"1024x1024"}`, map[string]any{"resolution": "3072x2048"}},
		{Jimeng, `{"req_key":"image-demo","width":1024,"height":1024,"force_single":true}`, map[string]any{"width": float64(3072), "height": float64(2048)}},
		{Flux, `{"width":1024,"height":1024}`, map[string]any{"width": float64(3072), "height": float64(2048)}},
		{Stability, `{"aspect_ratio":"1:1"}`, map[string]any{"aspect_ratio": "3:2"}},
		{Hunyuan, `{"Prompt":"cat","Resolution":"1024:1024"}`, map[string]any{"Resolution": "3072:2048"}},
		{Zhipu, `{"size":"1024x1024"}`, map[string]any{"size": "3072x2048"}},
		{MiniMax, `{"width":1024,"height":1024}`, map[string]any{"width": float64(3072), "height": float64(2048)}},
		{Recraft, `{"size":"1024x1024"}`, map[string]any{"size": "3072x2048"}},
		{Firefly, `{"modelId":"image-demo","aspectRatio":"1:1","resolutionLevel":"1MP"}`, map[string]any{"aspectRatio": "3:2", "resolutionLevel": "4MP"}},
	} {
		t.Run(string(tc.vendor), func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			body["model"], body["prompt"] = rawValue("image-demo"), rawValue("cat")
			request, err := tc.vendor.DecodeRequest(body, nil)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: tc.vendor.AdapterRevision(), UpstreamModelID: "ultra", Request: request}
			original, err := tc.vendor.project(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			geometry := json.RawMessage(`{"mode":"constrained","ratio_label":{"profile":"media2api.image.geometry","version":"1.0.0","value":"3:2"},"resolution":{"profile":"media2api.image.geometry","version":"1.0.0","value":"2K"}}`)
			for _, action := range []string{"default", "set", "remove"} {
				rule := media.ImageRule{Action: action, Path: "output.geometry"}
				if action != "remove" {
					rule.Value = geometry
				}
				snapshot.Request, _, err = media.ApplyImageRules(request, []media.ImageRule{rule})
				if err != nil {
					t.Fatal(err)
				}
				projected, err := tc.vendor.project(snapshot)
				if err != nil {
					t.Fatalf("%s: %v", action, err)
				}
				if action == "default" {
					if !reflect.DeepEqual(projected.body, original.body) {
						t.Fatal("default replaced supplied native geometry")
					}
					continue
				}
				for path, expected := range tc.want {
					value := ruleTestValue(projected.body, path)
					if action == "remove" {
						expected = nil
					}
					if !reflect.DeepEqual(value, expected) {
						t.Errorf("%s %s = %v, want %v", action, path, value, expected)
					}
				}
				// Unrelated native fields and nested siblings survive rule application.
				for _, path := range []string{"watermark", "parameters.watermark", "parameters.sampleCount", "parameters.outputOptions.compressionQuality", "force_single"} {
					if !reflect.DeepEqual(ruleTestValue(projected.body, path), ruleTestValue(original.body, path)) {
						t.Errorf("lost native field %s", path)
					}
				}
			}
		})
	}
}

func ruleTestValue(body map[string]any, path string) any {
	raw, _ := json.Marshal(body)
	var value any
	_ = json.Unmarshal(raw, &value)
	for _, key := range strings.Split(path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}

func TestLocalImageUnitSupersedesNativeFields(t *testing.T) {
	for _, tc := range []struct {
		vendor Vendor
		body   string
		want   map[string]any
	}{
		{Qwen, `{"n":4,"watermark":false}`, map[string]any{"n": float64(1), "watermark": false}},
		{QwenNative, `{"input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"n":4,"watermark":true}}`, map[string]any{"parameters.n": float64(1), "parameters.watermark": true}},
		{Imagen, `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":4,"outputOptions":{"mimeType":"image/jpeg","compressionQuality":85}}}`, map[string]any{"parameters.sampleCount": float64(1), "parameters.outputOptions.mimeType": nil, "parameters.outputOptions.compressionQuality": float64(85)}},
		{Seedream, `{"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":4},"output_format":"jpeg","watermark":false}`, map[string]any{"sequential_image_generation": nil, "sequential_image_generation_options": nil, "output_format": nil, "watermark": false}},
		{Recraft, `{"n":4,"image_format":"webp","style":"realistic_image"}`, map[string]any{"n": float64(1), "image_format": nil, "style": "realistic_image"}},
		{Firefly, `{"modelId":"public","numVariations":4,"seeds":[11,22,33,44]}`, map[string]any{"numVariations": float64(1), "seeds": []any{float64(22)}}},
		{Hunyuan, `{"Prompt":"cat","Num":4,"Revise":0}`, map[string]any{"Num": float64(1), "Revise": float64(0)}},
		{Jimeng, `{"req_key":"public","force_single":false}`, map[string]any{"force_single": true}},
	} {
		t.Run(string(tc.vendor), func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			body["model"], body["prompt"] = rawValue("public"), rawValue("cat")
			r, err := tc.vendor.DecodeRequest(body, nil)
			if err != nil {
				t.Fatal(err)
			}
			s := provider.CapabilitySnapshot{Protocol: "CUSTOM", ChannelID: "channel", AdapterRevision: tc.vendor.AdapterRevision(), UpstreamModelID: "public", Request: r}
			original, err := tc.vendor.project(s)
			if err != nil {
				t.Fatal(err)
			}
			one := 1
			s.Request.ImageContract = media.CloneImageRequest(r.ImageContract)
			s.Request.ImageContract.Output.Count.Mode, s.Request.ImageContract.Output.Count.Value = "exact", &one
			s.Request.ImageContract.Output.MediaType = nil
			s.Request.Output.Count = 1
			s.Request.ImageRulePaths = []string{"output.count", "output.media_type"}
			s.Request.LocalImageIndex = 2
			p, err := tc.vendor.project(s)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.vendor.PlanSubmission(s).IsLossless() {
				t.Fatal("planner rejected the single-image request")
			}
			for path, want := range tc.want {
				if got := ruleTestValue(p.body, path); !reflect.DeepEqual(got, want) {
					t.Errorf("field %s: got %v, want %v", path, got, want)
				}
			}
			if p.target.Output.Count.Value != nil && *p.target.Output.Count.Value != 1 || p.target.Output.MediaType != nil {
				t.Fatalf("stale target output constraints: %+v", p.target.Output)
			}
			if reflect.DeepEqual(original.body, p.body) {
				t.Fatal("native projection unexpectedly identical to a local unit")
			}
		})
	}
}

func TestImagenRulesPreserveNestedNativeSiblings(t *testing.T) {
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"model":"image-demo","instances":[{"prompt":"cat"}],"parameters":{"sampleCount":1,"seed":7,"negativePrompt":"blur","outputOptions":{"mimeType":"image/png","compressionQuality":75,"futureInteger":9007199254740993}}}`), &body)
	r, err := Imagen.DecodeRequest(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _, err = media.ApplyImageRules(r, []media.ImageRule{
		{Action: "set", Path: "output.media_type", Value: json.RawMessage(`"image/jpeg"`)},
		{Action: "set", Path: "generation.seed", Value: json.RawMessage(`{"mode":"fixed","value":"9007199254740993"}`)},
		{Action: "remove", Path: "generation.negative_prompt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Imagen.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Imagen.AdapterRevision(), UpstreamModelID: "image-demo", Request: r})
	if err != nil {
		t.Fatal(err)
	}
	if ruleTestValue(p.body, "parameters.outputOptions.mimeType") != "image/jpeg" || ruleTestValue(p.body, "parameters.outputOptions.compressionQuality") != float64(75) || ruleTestValue(p.body, "parameters.negativePrompt") != nil {
		t.Fatalf("nested native values: %+v", p.body)
	}
	raw, _ := json.Marshal(p.body)
	if !strings.Contains(string(raw), `"seed":9007199254740993`) {
		t.Fatalf("seed lost precision: %s", raw)
	}
	if !strings.Contains(string(raw), `"futureInteger":9007199254740993`) {
		t.Fatalf("native sibling lost precision: %s", raw)
	}
}

func TestStabilityImageRulesPreserveEditOperationAndFiles(t *testing.T) {
	body := map[string]json.RawMessage{"prompt": rawValue("cat"), "image": rawValue("image"), "mask": rawValue("mask"), "seed": rawValue(7), "output_format": rawValue("png"), "grow_mask": rawValue(5)}
	inputs := []media.ArtifactReference{{ArtifactID: "source", MediaType: "image/png"}, {ArtifactID: "mask", MediaType: "image/png"}}
	r, err := DecodeStabilityRequest(body, inputs, "image-demo", "edit/inpaint")
	if err != nil {
		t.Fatal(err)
	}
	r, _, err = media.ApplyImageRules(r, []media.ImageRule{
		{Action: "remove", Path: "generation.seed"},
		{Action: "set", Path: "output.media_type", Value: json.RawMessage(`"image/jpeg"`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Stability.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Stability.AdapterRevision(), UpstreamModelID: "ultra", Request: r})
	if err != nil {
		t.Fatal(err)
	}
	if p.path != "/stable-image/edit/inpaint" || len(p.inputs) != 2 || !reflect.DeepEqual(p.imageFields, []string{"image", "mask"}) || ruleTestValue(p.body, "seed") != nil || ruleTestValue(p.body, "output_format") != "jpeg" || ruleTestValue(p.body, "grow_mask") != float64(5) {
		t.Fatalf("editing intent lost: %+v", p)
	}
}
