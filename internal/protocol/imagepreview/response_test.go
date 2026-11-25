package imagepreview

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func responseFixtures(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("response-preview-fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 19 {
		t.Fatalf("expected all 19 selectable protocols, got %d", len(fixtures))
	}
	return fixtures
}

func responseInput(t *testing.T) Input {
	t.Helper()
	return Input{Direction: "response", ClientProtocol: "OPENAI", ProviderProtocol: "OPENAI", PublicModel: "image-demo", UpstreamModel: "upstream-image", ProviderResponse: responseFixtures(t)["OPENAI"], ClientTemplate: example(t, "image-ir-client.json"), ProviderTemplate: example(t, "image-ir-provider.json")}
}

func TestResponseConversionProductionCodecMatrix(t *testing.T) {
	fixtures := responseFixtures(t)
	base := responseInput(t)
	for source, raw := range fixtures {
		for target := range fixtures {
			t.Run(source+"_to_"+target, func(t *testing.T) {
				input := base
				input.ProviderProtocol, input.ClientProtocol, input.ProviderResponse = source, target, raw
				out := Convert(input)
				if !out.Compatible || out.Issue != nil {
					t.Fatalf("conversion failed: %+v", out.Issue)
				}
				var result ic.Result
				if err := json.Unmarshal(out.ImageResult, &result); err != nil {
					t.Fatal(err)
				}
				if !out.SimulatedAssets || result.Outcome != "complete" || len(result.Assets) != 1 || result.Assets[0].MediaType != "image/png" || result.Assets[0].Pixels == nil || result.Assets[0].Pixels.Width != 1 {
					t.Fatalf("invalid normalized sample result: %s", out.ImageResult)
				}
				if len(out.ImageRequest) != 0 || len(out.ProviderRequest) != 0 {
					t.Fatal("response preview fabricated a request")
				}
				encoded := string(out.ClientResponse)
				if !strings.Contains(encoded, previewassets.Samples()[0].Base64) && !strings.Contains(encoded, "https://preview.invalid/artifacts/preview-image-1.png") {
					t.Fatalf("client response lost verified sample: %s", encoded)
				}
				if strings.Contains(string(out.ImageResult), previewassets.Samples()[0].Base64) || strings.Contains(string(out.ImageResult), "https://preview.invalid") {
					t.Fatalf("image IR retained unverified transport media: %s", out.ImageResult)
				}
			})
		}
	}
}

func TestResponsePreviewRejectsUnsafeOrIncompleteInput(t *testing.T) {
	base := responseInput(t)
	tests := []struct {
		name, stage string
		modify      func(*Input)
	}{
		{"missing response", "input", func(i *Input) { i.ProviderResponse = nil }},
		{"array response", "input", func(i *Input) { i.ProviderResponse = json.RawMessage(`[]`) }},
		{"trailing JSON", "input", func(i *Input) { i.ProviderResponse = json.RawMessage(`{} {}`) }},
		{"oversized response", "input", func(i *Input) {
			i.ProviderResponse = json.RawMessage(`{"data":"` + strings.Repeat("x", MaxDocumentBytes) + `"}`)
		}},
		{"unknown direction", "input", func(i *Input) { i.Direction = "other" }},
		{"request on response", "input", func(i *Input) { i.Request = json.RawMessage(`{}`) }},
		{"operation on response", "input", func(i *Input) { i.ClientOperation = "generate/core" }},
		{"external URL", "response_decode", func(i *Input) {
			i.ProviderResponse = json.RawMessage(`{"data":[{"url":"http://127.0.0.1:1/private.png"}]}`)
		}},
		{"sample URL query", "response_decode", func(i *Input) {
			i.ProviderResponse = json.RawMessage(`{"data":[{"url":"https://preview.invalid/artifacts/preview-image-1.png?url=external"}]}`)
		}},
		{"non-sample bytes", "response_decode", func(i *Input) { i.ProviderResponse = json.RawMessage(`{"data":[{"b64_json":"AQID"}]}`) }},
		{"pending response", "response_decode", func(i *Input) { i.ProviderResponse = json.RawMessage(`{"status":"pending","task_id":"task"}`) }},
		{"failed response", "response_decode", func(i *Input) { i.ProviderResponse = json.RawMessage(`{"error":{"message":"failed"}}`) }},
		{"unsupported provider", "response_decode", func(i *Input) { i.ProviderProtocol = "UNKNOWN" }},
		{"pending Jimeng with image", "response_decode", func(i *Input) {
			i.ProviderProtocol = "JIMENG_IMAGES"
			i.ProviderResponse = json.RawMessage(strings.Replace(string(responseFixtures(t)["JIMENG_IMAGES"]), `"done"`, `"generating"`, 1))
		}},
		{"failed Jimeng with image", "response_decode", func(i *Input) {
			i.ProviderProtocol = "JIMENG_IMAGES"
			i.ProviderResponse = json.RawMessage(strings.Replace(string(responseFixtures(t)["JIMENG_IMAGES"]), `10000`, `50000`, 1))
		}},
		{"invalid client template", "response_encode", func(i *Input) { i.ClientProtocol, i.ClientTemplate = "CUSTOM", json.RawMessage(`{}`) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := base
			tt.modify(&input)
			out := Convert(input)
			if out.Compatible || out.Issue == nil || out.Issue.Stage != tt.stage {
				t.Fatalf("unexpected outcome: %+v", out)
			}
			if tt.stage == "response_encode" && len(out.ImageResult) == 0 {
				t.Fatal("encoder failure discarded decoded image result")
			}
		})
	}
}

func TestResponsePreviewPreservesNativeMetadataAndDistinctOutputs(t *testing.T) {
	input := responseInput(t)
	out := Convert(input)
	if !out.Compatible || !strings.Contains(string(out.ClientResponse), `"input_tokens":24`) || !strings.Contains(string(out.ImageResult), `"role":"revised_prompt"`) {
		t.Fatalf("lost OpenAI metadata: %+v", out)
	}
	input.ProviderProtocol, input.ClientProtocol = "GEMINI", "GEMINI"
	input.ProviderResponse = responseFixtures(t)["GEMINI"]
	out = Convert(input)
	if !out.Compatible || !strings.Contains(string(out.ClientResponse), "Here is your image.") || !strings.Contains(string(out.ImageResult), `"quantity":"24"`) {
		t.Fatalf("lost Gemini metadata: %+v", out)
	}
	input.ProviderResponse = json.RawMessage(`{"promptFeedback":{"blockReason":"SAFETY"}}`)
	out = Convert(input)
	if !out.Compatible || !strings.Contains(string(out.ImageResult), `"outcome":"refused"`) {
		t.Fatalf("refusal not normalized: %+v", out)
	}
	input.ClientProtocol = "OPENAI"
	out = Convert(input)
	if out.Compatible || out.Issue == nil || out.Issue.Stage != "response_encode" || !strings.Contains(string(out.ImageResult), `"outcome":"refused"`) {
		t.Fatalf("unrenderable refusal was not exposed: %+v", out)
	}
	input = responseInput(t)
	var body map[string]any
	_ = json.Unmarshal(input.ProviderResponse, &body)
	item := body["data"].([]any)[0]
	body["data"] = []any{item, item}
	input.ProviderResponse, _ = json.Marshal(body)
	out = Convert(input)
	var result ic.Result
	_ = json.Unmarshal(out.ImageResult, &result)
	if !out.Compatible || len(result.Assets) != 2 || result.Assets[0].ID == result.Assets[1].ID {
		t.Fatalf("duplicate image identity: %+v", out)
	}
	items := make([]any, maxPreviewOutputs+1)
	for i := range items {
		items[i] = item
	}
	body["data"] = items
	input.ProviderResponse, _ = json.Marshal(body)
	out = Convert(input)
	if out.Compatible || out.Issue == nil || out.Issue.Stage != "response_decode" {
		t.Fatalf("too many outputs accepted: %+v", out)
	}
}

func TestResponsePreviewCustomPollStatusCannotFallBackToSubmit(t *testing.T) {
	input := responseInput(t)
	input.ProviderProtocol = "CUSTOM"
	var definition map[string]any
	_ = json.Unmarshal(input.ProviderTemplate, &definition)
	definition["poll"] = map[string]any{"method": "GET", "path": "/jobs/{operation_id}", "response": map[string]any{"status_path": "state", "pending_statuses": []string{"pending"}, "completed_statuses": []string{"done"}, "failed_statuses": []string{"failed"}, "outputs": map[string]any{"items_path": "data", "data_path": "value", "encoding": "base64"}}}
	input.ProviderTemplate, _ = json.Marshal(definition)
	var response map[string]any
	_ = json.Unmarshal(responseFixtures(t)["CUSTOM"], &response)
	for _, status := range []string{"pending", "failed", "unknown", "done"} {
		t.Run(status, func(t *testing.T) {
			response["state"] = status
			input.ProviderResponse, _ = json.Marshal(response)
			out := Convert(input)
			if status == "done" {
				if !out.Compatible {
					t.Fatalf("completed poll rejected: %+v", out.Issue)
				}
			} else if out.Compatible || out.Issue == nil || out.Issue.Stage != "response_decode" {
				t.Fatalf("nonterminal poll with outputs accepted: %+v", out)
			}
		})
	}
}

func TestResponsePreviewRejectsNonObjectAndOversizedRenderedDocuments(t *testing.T) {
	input := responseInput(t)
	input.ClientProtocol = "CUSTOM"
	for _, value := range []any{"text", []any{"array"}, nil} {
		var definition map[string]any
		_ = json.Unmarshal(example(t, "image-ir-client.json"), &definition)
		definition["response"].(map[string]any)["succeeded"] = value
		input.ClientTemplate, _ = json.Marshal(definition)
		out := Convert(input)
		if out.Compatible || out.Issue == nil || out.Issue.Stage != "response_encode" || len(out.ClientResponse) != 0 || len(out.ImageResult) == 0 {
			t.Fatalf("non-object client response escaped contract: %+v", out)
		}
	}
	raw, err := marshalPreviewDocument(map[string]any{"value": strings.Repeat("x", MaxDocumentBytes)})
	if err == nil || raw != nil {
		t.Fatal("oversized converted document was retained")
	}
	input = responseInput(t)
	input.ProviderProtocol, input.ClientProtocol = "GEMINI", "GEMINI"
	prefix, suffix := `{"candidates":[{"content":{"parts":[{"text":"`, `"}]},"finishReason":"STOP"}]}`
	input.ProviderResponse = json.RawMessage(prefix + strings.Repeat("x", MaxDocumentBytes-len(prefix)-len(suffix)) + suffix)
	out := Convert(input)
	if out.Compatible || out.Issue == nil || out.Issue.Stage != "response_decode" || len(out.ImageResult) != 0 {
		t.Fatalf("oversized image IR was retained: %+v", out)
	}
}
