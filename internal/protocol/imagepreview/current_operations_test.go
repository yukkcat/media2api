package imagepreview

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestStabilityPreviewKeepsOperationEngineAndMaterializedFiles(t *testing.T) {
	samples := previewassets.Samples()
	image := "data:" + samples[0].MediaType + ";base64," + samples[0].Base64
	mask := "data:" + samples[1].MediaType + ";base64," + samples[1].Base64
	for _, tc := range []struct {
		op    string
		body  map[string]any
		files int
	}{
		{"generate/sd3", map[string]any{"model": "sd3.5-large", "prompt": "watercolor", "image": image, "mode": "image-to-image", "strength": 0.7}, 1},
		{"edit/inpaint", map[string]any{"prompt": "watercolor", "image": image, "mask": mask}, 2},
		{"edit/erase", map[string]any{"image": image, "mask": mask}, 2},
		{"edit/remove-background", map[string]any{"image": image}, 1},
		{"edit/replace-background-and-relight", map[string]any{"subject_image": image, "background_reference": mask, "background_prompt": "garden"}, 2},
		{"upscale/fast", map[string]any{"image": image}, 1},
		{"control/style-transfer", map[string]any{"init_image": image, "style_image": mask, "prompt": "watercolor"}, 2},
	} {
		t.Run(tc.op, func(t *testing.T) {
			raw, _ := json.Marshal(tc.body)
			out := Convert(Input{ClientProtocol: "STABILITY_IMAGES", ProviderProtocol: "STABILITY_IMAGES", ClientOperation: tc.op, PublicModel: "image-demo", UpstreamModel: tc.op, Request: raw})
			if !out.Compatible || !out.SimulatedAssets {
				t.Fatalf("%+v", out)
			}
			var contract ic.Request
			if err := json.Unmarshal(out.ImageRequest, &contract); err != nil {
				t.Fatal(err)
			}
			if contract.Model != "image-demo" || len(contract.Assets) != tc.files {
				t.Fatalf("unexpected IR: %s", out.ImageRequest)
			}
			var wire struct {
				Path  string
				Parts []struct{ Name, Value, Base64 string }
			}
			if err := json.Unmarshal(out.ProviderRequest, &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Path != "/stable-image/"+tc.op {
				t.Fatal(wire.Path)
			}
			fields := map[string]string{}
			files := 0
			for _, part := range wire.Parts {
				fields[part.Name] = part.Value
				if part.Base64 != "" {
					files++
				}
			}
			if files != tc.files {
				t.Fatalf("missing multipart files: %s", out.ProviderRequest)
			}
			if tc.op == "generate/sd3" && fields["model"] != "sd3.5-large" {
				t.Fatal("public model replaced SD3 engine")
			}
			if _, present := tc.body["prompt"]; !present {
				if _, invented := fields["prompt"]; invented {
					t.Fatal("invented prompt")
				}
			}
			if _, present := tc.body["mask"]; present {
				binding := contract.Bindings[len(contract.Bindings)-1]
				if binding.Role != "mask" || binding.Mask == nil || binding.Mask.Channel != "luminance" || binding.Mask.Selected != "one" {
					t.Fatal("mask semantics lost")
				}
			}
		})
	}
}

func TestPreviewRejectsOperationOnOtherFormats(t *testing.T) {
	for _, protocol := range []string{"OPENAI", "GEMINI", "CUSTOM", "MINIMAX_IMAGES"} {
		out := Convert(Input{ClientProtocol: protocol, ProviderProtocol: "STABILITY_IMAGES", ClientOperation: "edit/erase", PublicModel: "image-demo", UpstreamModel: "core", Request: json.RawMessage(`{"model":"image-demo","prompt":"cat"}`)})
		if out.Compatible || out.Issue == nil || out.Issue.Stage != "input" {
			t.Fatalf("unexpected result: %+v", out)
		}
	}
}
