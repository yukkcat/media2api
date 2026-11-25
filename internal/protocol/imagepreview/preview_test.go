package imagepreview

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
)

func example(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("../../../docs/examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestProductionRequestCodecMatrix(t *testing.T) {
	requests := map[string]string{
		"OPENAI": `{"model":"image-demo","prompt":"draw a lake","n":1}`,
		"GEMINI": `{"contents":[{"role":"user","parts":[{"text":"draw a lake"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`,
		"CUSTOM": `{"model":"image-demo","description":"draw a lake","amount":1}`,
	}
	for source, request := range requests {
		for target, model := range map[string]string{"OPENAI": "gpt-image-1", "GEMINI": "gemini-2.5-flash-image", "CUSTOM": "custom-model"} {
			t.Run(source+"_to_"+target, func(t *testing.T) {
				out := Convert(Input{ClientProtocol: source, ProviderProtocol: target, PublicModel: "image-demo", UpstreamModel: model, Request: json.RawMessage(request), ClientTemplate: example(t, "image-ir-client.json"), ProviderTemplate: example(t, "image-ir-provider.json")})
				if !out.Compatible {
					t.Fatalf("conversion: %+v", out.Issue)
				}
				if source == "GEMINI" && target == "CUSTOM" && (len(out.OmittedFields) == 0 || out.OmittedFields[0].Path != "output.text_mode") {
					t.Fatalf("missing custom template omission: %+v", out.OmittedFields)
				}
				if !strings.Contains(string(out.ImageRequest), `"model":"image-demo"`) || !strings.Contains(string(out.ProviderRequest), "draw a lake") {
					t.Fatalf("lost request: %+v", out)
				}
				if target != "GEMINI" && !strings.Contains(string(out.ProviderRequest), model) {
					t.Fatalf("lost supplier model: %s", out.ProviderRequest)
				}
			})
		}
	}
}

func TestCustomClientGeometryShorthandToGeminiProvider(t *testing.T) {
	clientTemplate := json.RawMessage(`{
  "revision":"custom-geometry-client-v1",
  "mode":"sync",
  "request":{
    "kind":"image",
    "operation":"generate",
    "image_contract":{
      "schema_version":"image.request/0.1.0-draft.1",
      "kind":"image",
      "operation":"generate",
      "model":{"$ref":"input.model"},
      "messages":[{"role":"user","parts":[{"type":"text","text":{"$ref":"input.prompt"}}]}],
      "output":{
        "count":{"mode":"exact","value":{"$ref":"input.n"}},
        "geometry":{"aspect_ratio":{"$ref":"input.aspect_ratio"},"image_size":{"$ref":"input.image_size"}}
      }
    }
  },
  "response":{"projection":"base64","accepted":{"id":{"$ref":"job.id"}},"pending":{"id":{"$ref":"job.id"}},"succeeded":{"result":{"$ref":"job.result.image_contract"}},"failed":{"status":"failed"},"canceled":{"status":"canceled"}}
}`)
	out := Convert(Input{
		ClientProtocol:   "CUSTOM",
		ProviderProtocol: "GEMINI",
		PublicModel:      "image-demo",
		UpstreamModel:    "gemini-2.5-flash-image",
		Request:          json.RawMessage(`{"model":"image-demo","prompt":"draw a lake","n":1,"aspect_ratio":"16:9","image_size":"2K"}`),
		ClientTemplate:   clientTemplate,
	})
	if !out.Compatible {
		t.Fatalf("conversion failed: %+v", out.Issue)
	}
	var intermediate map[string]any
	if err := json.Unmarshal(out.ImageRequest, &intermediate); err != nil {
		t.Fatal(err)
	}
	geometry := intermediate["output"].(map[string]any)["geometry"].(map[string]any)
	if geometry["ratio_label"].(map[string]any)["value"] != "16:9" || geometry["resolution"].(map[string]any)["value"] != "2K" {
		t.Fatalf("wrong normalized geometry: %s", out.ImageRequest)
	}
	var provider map[string]any
	if err := json.Unmarshal(out.ProviderRequest, &provider); err != nil {
		t.Fatal(err)
	}
	config := provider["generationConfig"].(map[string]any)
	imageConfig := config["imageConfig"].(map[string]any)
	if imageConfig["aspectRatio"] != "16:9" || imageConfig["imageSize"] != "2K" {
		t.Fatalf("wrong Gemini request: %s", out.ProviderRequest)
	}
}

func TestOpenAISizeToCustomProviderOriginalPixels(t *testing.T) {
	providerTemplate := json.RawMessage(`{
  "revision":"custom-size-provider-v1",
  "protocol":"CUSTOM",
  "image_contract":"image.request/0.1.0-draft.1",
  "capability":{"kinds":["image"],"operations":{"generate":{"minimum_inputs":0,"maximum_inputs":0}}},
  "submit":{"method":"POST","path":"/images","body":{"model":{"$ref":"route.model"},"prompt":{"$ref":"image.messages[0].parts[0].text"},"n":{"$ref":"image.output.count.value"},"width":{"$ref":"image.output.geometry.original_pixels.width"},"height":{"$ref":"image.output.geometry.original_pixels.height"}},"response":{"outputs":{"items_path":"data","data_path":"value","encoding":"base64"}}}
}`)
	out := Convert(Input{
		ClientProtocol:   "OPENAI",
		ProviderProtocol: "CUSTOM",
		PublicModel:      "image-demo",
		UpstreamModel:    "custom-image",
		Request:          json.RawMessage(`{"model":"image-demo","prompt":"draw a lake","n":1,"size":"1536x1024"}`),
		ProviderTemplate: providerTemplate,
	})
	if !out.Compatible {
		t.Fatalf("conversion failed: %+v", out.Issue)
	}
	var provider map[string]any
	if err := json.Unmarshal(out.ProviderRequest, &provider); err != nil {
		t.Fatal(err)
	}
	if provider["width"] != float64(1536) || provider["height"] != float64(1024) {
		t.Fatalf("custom provider did not receive original size: %s", out.ProviderRequest)
	}
}

func TestPreviewRejectsInvalidInputAndOmitsUnmappedFields(t *testing.T) {
	base := Input{ClientProtocol: "CUSTOM", ProviderProtocol: "OPENAI", PublicModel: "image-demo", UpstreamModel: "gpt-image-1", ClientTemplate: example(t, "image-ir-client.json")}
	for _, raw := range []string{`{"model":"image-demo","amount":1}`, `{"model":"image-demo","description":"cat","amount":0}`, `{"model":"image-demo","description":"cat","amount":null}`, `{"model":"image-demo","description":"cat","amount":1.5}`} {
		base.Request = json.RawMessage(raw)
		out := Convert(base)
		if out.Compatible || out.Issue == nil || out.Issue.Stage != "decode" {
			t.Fatalf("accepted %s: %+v", raw, out)
		}
	}
	base.ClientProtocol, base.ProviderProtocol, base.UpstreamModel = "OPENAI", "GEMINI", "gemini-2.5-flash-image"
	for _, raw := range []string{`{"model":"image-demo","prompt":"cat","n":2}`, `{"model":"image-demo","prompt":"cat","background":"transparent"}`} {
		base.Request = json.RawMessage(raw)
		out := Convert(base)
		if !out.Compatible || out.Issue != nil || len(out.ImageRequest) == 0 || len(out.OmittedFields) == 0 || len(out.ProviderRequest) == 0 {
			t.Fatalf("lost omission evidence: %+v", out)
		}
	}
	base.Request = json.RawMessage(`{"model":"another","prompt":"cat"}`)
	if out := Convert(base); out.Compatible || out.Issue.Stage != "decode" {
		t.Fatal("model mismatch accepted")
	}
	base.Request = json.RawMessage(`{"prompt":"cat","unknown_parameter":true}`)
	if out := Convert(base); out.Compatible || out.Issue.Stage != "decode" {
		t.Fatal("unknown field accepted")
	}
	base.Request = json.RawMessage(`{"prompt":"` + strings.Repeat("x", MaxDocumentBytes) + `"}`)
	if out := Convert(base); out.Compatible || out.Issue.Stage != "input" {
		t.Fatal("oversized request accepted")
	}
}

func TestProductionResultCodecMatrix(t *testing.T) {
	for _, supplier := range []string{"OPENAI", "GEMINI"} {
		for _, client := range []string{"OPENAI", "GEMINI", "CUSTOM"} {
			t.Run(supplier+"_to_"+client, func(t *testing.T) {
				result := media.Result{Artifacts: []media.ArtifactResult{{ArtifactID: "art-preview", MediaType: "image/png", Width: 1, Height: 1, SizeBytes: 3}}}
				if supplier == "GEMINI" {
					result.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":""}}]}}]}`), Images: []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}}}
				} else {
					result.NativeResponse = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"data":[{}]}`)}
				}
				contract, err := result.NormalizeImageResult()
				if err != nil {
					t.Fatal(err)
				}
				result.ImageContract = contract
				job := jobcontrol.Job{Result: &result}
				artifacts := []jobcontrol.Artifact{{ID: "art-preview", MediaType: "image/png", Bytes: []byte{1, 2, 3}}}
				var rendered any
				switch client {
				case "OPENAI":
					rendered, err = openaiin.RenderImageResult(job, artifacts, jobcontrol.ProjectionBase64)
				case "GEMINI":
					rendered, err = geminiin.RenderImageResult(job, artifacts)
				case "CUSTOM":
					compiled, compileErr := customin.CompileJSON(example(t, "image-ir-client.json"))
					if compileErr != nil {
						t.Fatal(compileErr)
					}
					raw, renderErr := compiled.Render(customin.PhaseSucceeded, job, artifacts, "preview")
					rendered, err = json.RawMessage(raw), renderErr
				}
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(rendered)
				if !strings.Contains(string(raw), "AQID") {
					t.Fatalf("missing original image bytes: %s", raw)
				}
			})
		}
	}
}
