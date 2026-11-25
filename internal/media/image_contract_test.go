package media

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func imageRequestForTest() Request {
	return Request{Kind: KindImage, Operation: OperationGenerate, PublicModelID: "public-image", Prompt: "  a paper boat\n", Output: OutputOptions{Count: 1}}
}
func bindImageForTest(t *testing.T, r *Request, protocol string) {
	t.Helper()
	if err := r.BindImageContract(protocol); err != nil {
		t.Fatal(err)
	}
	if r.ImageContract == nil {
		t.Fatal("request did not enter the intermediate contract")
	}
}

func TestImageContractIsAuthoritativeAndSurvivesJSON(t *testing.T) {
	r := imageRequestForTest()
	r.Output.Width = 1024
	r.Output.Height = 1024
	bindImageForTest(t, &r, "OPENAI")
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var restored Request
	if err = json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	restored.Prompt = "stale legacy summary"
	restored.Output.Width = 32
	restored.Output.Count = 9
	projected, err := restored.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err = json.Unmarshal(projected.NativeRequest.Body, &body); err != nil {
		t.Fatal(err)
	}
	cfg := body["generationConfig"].(map[string]any)
	if _, exists := cfg["candidateCount"]; exists {
		t.Fatal("image count was encoded as candidateCount")
	}
	if cfg["imageConfig"].(map[string]any)["aspectRatio"] != "1:1" {
		t.Fatal(cfg)
	}
	text := body["contents"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"]
	if text != r.Prompt {
		t.Fatalf("authoritative prompt = %q", text)
	}
	if projected.ImageContract.Output.Geometry.OriginalPixels.Width != 1024 {
		t.Fatal("projection mutated frozen contract")
	}
	if _, err = restored.ProjectImageProtocol("GEMINI", "unverified-relay-model"); err != nil {
		t.Fatal(err)
	}
}

func TestUnifiedAsyncImageContractMapsCanonicalFields(t *testing.T) {
	r := Request{
		Kind:           KindImage,
		Operation:      OperationEdit,
		PublicModelID:  "unified-image",
		Prompt:         "replace the sky",
		NegativePrompt: "blurry",
		Inputs:         []ArtifactReference{{ArtifactID: "source", MediaType: "image/png"}},
		Mask:           &ArtifactReference{ArtifactID: "mask", MediaType: "image/png"},
		CountExplicit:  true,
		Output:         OutputOptions{Count: 2, Width: 1536, Height: 1024, AspectRatio: "3:2", Quality: "standard"},
	}
	bindImageForTest(t, &r, "UNIFIED_ASYNC")
	c := r.ImageContract
	if c.Operation != "edit" || c.Model != "unified-image" || c.Output.Count.Mode != "exact" || *c.Output.Count.Value != 2 {
		t.Fatalf("unexpected contract identity/output: %+v", c)
	}
	if c.Output.Geometry == nil || c.Output.Geometry.Pixels == nil || c.Output.Geometry.AspectRatio == nil || c.Output.Geometry.Pixels.Width != 1536 || c.Output.Geometry.AspectRatio.Width != 3 {
		t.Fatalf("geometry was not preserved: %+v", c.Output.Geometry)
	}
	if c.Generation == nil || c.Generation.NegativePrompt == nil || c.Generation.Quality == nil || *c.Generation.NegativePrompt != "blurry" || c.Generation.Quality.Profile != unifiedAsyncQualityProfile {
		t.Fatalf("generation was not preserved: %+v", c.Generation)
	}
	if len(c.Assets) != 2 || len(c.Bindings) != 2 || c.Bindings[1].Role != "mask" {
		t.Fatalf("asset bindings were not preserved: assets=%+v bindings=%+v", c.Assets, c.Bindings)
	}
}

func TestUnifiedAsyncImageContractDoesNotInventInputMime(t *testing.T) {
	r := Request{Kind: KindImage, Operation: OperationEdit, PublicModelID: "unified-image", Prompt: "edit", Inputs: []ArtifactReference{{ArtifactID: "source"}}}
	if err := r.BindImageContract("UNIFIED_ASYNC"); err != nil {
		t.Fatal(err)
	}
	if r.ImageContract != nil {
		t.Fatal("contract used a fabricated MIME type for an untyped Artifact")
	}
}

func TestGeminiImageContractPreservesOrderHistoryAndSignature(t *testing.T) {
	r := imageRequestForTest()
	r.Operation = OperationEdit
	r.Inputs = []ArtifactReference{{ArtifactID: "source", MediaType: "image/webp"}}
	r.NativeRequest = &ProtocolPayload{Protocol: "GEMINI", APIVersion: "v1", Body: json.RawMessage(`{"systemInstruction":{"parts":[{"text":"retain composition"}]},"contents":[{"role":"model","parts":[{"text":"previous"}]},{"role":"user","parts":[{"inlineData":{"mimeType":"image/webp","data":""},"thoughtSignature":"signature"},{"text":"change the sky"}]}],"generationConfig":{"imageConfig":{"aspectRatio":"16:9","imageSize":"2K"},"temperature":0}}`), Images: []ProtocolImageBinding{{Pointer: "/contents/1/parts/0/inlineData/data", Index: 0}}}
	bindImageForTest(t, &r, "GEMINI")
	if r.ImageContract.Output.Count.Mode != "auto" || len(r.ImageContract.Messages) != 3 {
		t.Fatal(r.ImageContract)
	}
	projected, err := r.ProjectImageProtocol("GEMINI", "model")
	if err != nil {
		t.Fatal(err)
	}
	if projected.NativeRequest.APIVersion != "v1" || len(projected.Inputs) != 1 || projected.Inputs[0].ArtifactID != "source" {
		t.Fatal(projected)
	}
	for _, field := range []string{`"thoughtSignature":"signature"`, `"temperature":0`, `"imageSize":"2K"`, `"aspectRatio":"16:9"`} {
		if !strings.Contains(string(projected.NativeRequest.Body), field) {
			t.Fatalf("lost %s", field)
		}
	}
	if projected.NativeRequest.Images[0].Pointer != "/contents/1/parts/0/inlineData/data" {
		t.Fatal(projected.NativeRequest.Images)
	}
	openai, err := r.ProjectImageProtocol("OPENAI", "gpt-image-1")
	if err != nil || openai.Prompt != "change the sky" || len(openai.Inputs) != 1 || len(openai.ProviderOptions) != 0 {
		t.Fatalf("latest user conversion: %+v, %v", openai, err)
	}
	clone := CloneImageRequest(r.ImageContract)
	clone.Assets[0].Source.ArtifactID = "changed"
	if r.ImageContract.Assets[0].Source.ArtifactID != "source" {
		t.Fatal("clone shares assets")
	}
	r.RemapImageArtifact("source", "prepared")
	if r.ImageContract.Assets[0].Source.ArtifactID != "prepared" {
		t.Fatal("preparation did not remap contract asset")
	}
}

func TestGeminiImageContractRoundTripPreservesLargeNativeSignature(t *testing.T) {
	signature := strings.Repeat("s", 2<<20)
	body, err := json.Marshal(map[string]any{"contents": []any{map[string]any{
		"role": "user", "parts": []any{map[string]any{"text": "draw", "thoughtSignature": signature}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	r := imageRequestForTest()
	r.NativeRequest = &ProtocolPayload{Protocol: "GEMINI", Body: body}
	if err := r.NativeRequest.Validate(0); err != nil {
		t.Fatal(err)
	}
	bindImageForTest(t, &r, "GEMINI")
	projected, err := r.ProjectImageProtocol("GEMINI", "model")
	if err != nil {
		t.Fatal(err)
	}
	if err := projected.NativeRequest.Validate(0); err != nil {
		t.Fatal(err)
	}
	var restored struct {
		Contents []struct {
			Parts []struct {
				Signature string `json:"thoughtSignature"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(projected.NativeRequest.Body, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.Contents) != 1 || len(restored.Contents[0].Parts) != 1 || restored.Contents[0].Parts[0].Signature != signature {
		t.Fatal("large native signature did not survive the shared image contract")
	}
}

func TestImageContractOmitsUnrepresentableControls(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Request)
	}{
		{"count", func(r *Request) { r.CountExplicit = true; r.Output.Count = 2 }},
		{"quality", func(r *Request) { r.Output.Quality = "high" }},
		{"format", func(r *Request) {
			r.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"png"`)}
		}},
		{"transparent", func(r *Request) {
			r.ProviderOptions = map[string]json.RawMessage{"background": json.RawMessage(`"transparent"`)}
		}},
		{"style", func(r *Request) { r.ProviderOptions = map[string]json.RawMessage{"style": json.RawMessage(`"vivid"`)} }},
		{"mask", func(r *Request) {
			r.Operation = OperationEdit
			r.Inputs = []ArtifactReference{{ArtifactID: "source", MediaType: "image/png"}}
			r.Mask = &ArtifactReference{ArtifactID: "mask", MediaType: "image/png"}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := imageRequestForTest()
			test.mutate(&r)
			bindImageForTest(t, &r, "OPENAI")
			before, _ := json.Marshal(r.ImageContract)
			out, err := r.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
			if err != nil || out.ImageContract.Output.Count.Mode != "auto" || out.ImageContract.Generation != nil || out.ImageContract.Output.MediaType != nil || out.ImageContract.Output.Background != nil || out.Mask != nil || len(out.ImageContract.Extensions) != 0 {
				t.Fatalf("unsupported controls survived: %+v, %v", out, err)
			}
			_, omissions := r.ImageTargetIntent("GEMINI")
			if len(omissions) == 0 {
				t.Fatal("missing omission evidence")
			}
			after, _ := json.Marshal(r.ImageContract)
			if string(before) != string(after) {
				t.Fatal("changed frozen source intent")
			}
			r.ImageCodecRevision = "image-codecs/0.2.0"
			if _, err = r.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image"); err == nil {
				t.Fatal("historical codec behavior changed")
			}
		})
	}
}

func TestGeminiCandidatesAreNotImageCount(t *testing.T) {
	for _, n := range []int{1, 2} {
		r := imageRequestForTest()
		r.NativeRequest = &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"role":"user","parts":[{"text":"boat"}]}],"generationConfig":{"candidateCount":` + string(rune('0'+n)) + `,"responseModalities":["IMAGE"]}}`)}
		bindImageForTest(t, &r, "GEMINI")
		if r.ImageContract.Output.Count.Mode != "auto" {
			t.Fatal("candidate count became image count")
		}
		out, err := r.ProjectImageProtocol("OPENAI", "gpt-image-1")
		if err != nil || out.Output.Count != 1 || len(out.ProviderOptions) != 0 {
			t.Fatalf("single candidate: %v %+v", err, out)
		}
	}
}

func TestOpenAIEditRoundTripThroughImageContract(t *testing.T) {
	r := imageRequestForTest()
	r.Operation = OperationEdit
	r.Inputs = []ArtifactReference{{ArtifactID: "one", MediaType: "image/jpeg"}, {ArtifactID: "two", MediaType: "image/webp"}}
	r.Mask = &ArtifactReference{ArtifactID: "mask", MediaType: "image/png"}
	r.Output.Quality = "high"
	bindImageForTest(t, &r, "OPENAI")
	projected, err := r.ProjectImageProtocol("OPENAI", "gpt-image-1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Inputs, projected.Inputs) || !reflect.DeepEqual(r.Mask, projected.Mask) || projected.Prompt != r.Prompt || projected.Output.Quality != "high" {
		t.Fatalf("edit changed: %+v", projected)
	}
}

func TestImageResultSeparatesThoughtsAndChecksIntent(t *testing.T) {
	r := imageRequestForTest()
	r.CountExplicit = true
	r.Output.Width = 1024
	r.Output.Height = 1024
	bindImageForTest(t, &r, "OPENAI")
	zeroTokens := int64(0)
	result := Result{Artifacts: []ArtifactResult{{ArtifactID: "thought", MediaType: "image/png", Width: 64, Height: 64, SizeBytes: 1}, {ArtifactID: "final", MediaType: "image/png", Width: 1024, Height: 1024, SizeBytes: 1}}, TokenUsage: &TokenUsage{InputTokens: &zeroTokens}, NativeResponse: &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":""},"thought":true},{"text":"done"},{"inlineData":{"mimeType":"image/png","data":""}}]}}],"usageMetadata":{"promptTokenCount":0}}`), Images: []ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}, {Pointer: "/candidates/0/content/parts/2/inlineData/data", Index: 1}}}}
	var err error
	result.ImageContract, err = result.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	if err = r.ValidateImageCompletion(result); err != nil {
		t.Fatal(err)
	}
	if result.ImageContract.Groups[0].Parts[0].Role != "auxiliary" || len(result.ImageContract.Usage) != 1 || result.ImageContract.Usage[0].Quantity != "0" {
		t.Fatal(result.ImageContract)
	}
	result.ImageContract.Assets[1].Pixels.Width = 32
	if err = r.ValidateImageCompletion(result); err != nil {
		t.Fatalf("approximate intent must accept actual upstream pixels: %v", err)
	}
	r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1024, Height: 1024}}
	r.ImageContract.Provenance = nil
	r.ImageCodecRevision = "image-codecs/0.1.0"
	if err = r.ValidateImageCompletion(result); err != nil {
		t.Fatalf("provider pixel dimensions should not reject completion: %v", err)
	}
	result = Result{NativeResponse: &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"promptFeedback":{"blockReason":"SAFETY"}}`)}}
	result.ImageContract, err = result.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	if result.ImageContract.Outcome != "refused" {
		t.Fatal(result.ImageContract)
	}
	if err = r.ValidateImageCompletion(result); err == nil {
		t.Fatal("refusal satisfied an exact image request")
	}
	inputTokens, outputTokens := int64(3), int64(7)
	result = Result{Artifacts: []ArtifactResult{{ArtifactID: "final", MediaType: "image/png", SizeBytes: 1}}, TokenUsage: &TokenUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens}}
	contract, err := result.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	if len(contract.Usage) != 2 {
		t.Fatal("provider token usage was not normalized")
	}
}

func TestOpenAIStreamNormalizesCompletedImages(t *testing.T) {
	result := Result{
		Artifacts: []ArtifactResult{
			{ArtifactID: "first", MediaType: "image/png", SizeBytes: 1},
			{ArtifactID: "second", MediaType: "image/png", SizeBytes: 1},
		},
		TokenUsage: &TokenUsage{TotalTokens: int64Pointer(21)},
		NativeResponse: &ProtocolPayload{Protocol: "OPENAI", Stream: true, Body: json.RawMessage(`[
			{"type":"image_generation.completed","revised_prompt":"one","usage":{"total_tokens":10}},
			{"type":"image_generation.completed","revised_prompt":"two","usage":{"total_tokens":21}}
		]`)},
	}
	contract, err := result.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	if contract.Outcome != "complete" || len(contract.Groups) != 2 || len(contract.Usage) != 1 || contract.Usage[0].Quantity != "21" {
		t.Fatalf("unexpected completion: %+v", contract)
	}
	for i, want := range []string{"one", "two"} {
		parts := contract.Groups[i].Parts
		if len(parts) != 2 || parts[0].AssetID != result.Artifacts[i].ArtifactID || parts[1].Text == nil || *parts[1].Text != want {
			t.Fatalf("unexpected parts for event %d: %+v", i, parts)
		}
	}
}

func int64Pointer(value int64) *int64 { return &value }

func TestImageContractRejectsUnregisteredExtensions(t *testing.T) {
	r := imageRequestForTest()
	bindImageForTest(t, &r, "OPENAI")
	r.ImageContract.Extensions = []ic.Extension{{Namespace: "unregistered.example", Version: "1.0.0", Value: json.RawMessage(`{}`)}}
	if _, err := r.ProjectImageProtocol("OPENAI", "model"); err == nil {
		t.Fatal("unknown extension executed")
	}
}
