package custom

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestMapRequestMapsCanonicalFieldsAndPreservesNumbers(t *testing.T) {
	t.Parallel()

	definition := baseDefinition(ModeAsync, ProjectionMetadata)
	definition.Request = RequestMapping{
		Kind:                media.KindImage,
		Operation:           media.OperationEdit,
		ModelPath:           "/model",
		PromptPath:          "/input/prompt",
		NegativePromptPath:  "/input/negative",
		InputsPath:          "/input/images",
		MaskPath:            "/input/mask",
		CountPath:           "/output/count",
		WidthPath:           "/output/width",
		HeightPath:          "/output/height",
		AspectRatioPath:     "/output/aspect",
		QualityPath:         "/output/quality",
		DeliveryPath:        "/output/delivery",
		MetadataPath:        "/metadata",
		ProviderOptionsPath: "/provider_options",
	}
	template, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	var body map[string]any
	decoder := json.NewDecoder(strings.NewReader(`{
		"model":"image-edit",
		"input":{"prompt":"replace sky","negative":"text","images":[{"artifact_id":"art_input"}],"mask":{"artifact_id":"art_mask"}},
		"output":{"count":2,"width":1024,"height":768,"aspect":"4:3","quality":"high","delivery":"url"},
		"metadata":{"trace":"abc"},
		"provider_options":{"seed":9007199254740993}
	}`))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	command, err := template.MapRequest(body, "idem-custom-1")
	if err != nil {
		t.Fatalf("MapRequest() error = %v", err)
	}
	request := command.CanonicalRequest
	if command.SubmissionID != "idem-custom-1" {
		t.Fatalf("submission identity = %q", command.SubmissionID)
	}
	if command.ClientProtocol != (intake.ClientProtocolIdentity{
		Protocol: intake.ClientProtocolCustom, AdapterRevision: "custom-client-json/v1", TemplateRevision: "test-client-v1",
	}) {
		t.Fatalf("Client Protocol identity = %+v", command.ClientProtocol)
	}
	if request.Kind != media.KindImage || request.Operation != media.OperationEdit || request.PublicModelID != "image-edit" || request.Prompt != "replace sky" || request.NegativePrompt != "text" {
		t.Fatalf("request basics = %+v", request)
	}
	if len(request.Inputs) != 1 || request.Inputs[0].ArtifactID != "art_input" || request.Mask == nil || request.Mask.ArtifactID != "art_mask" {
		t.Fatalf("request inputs = %+v", request)
	}
	if request.Output.Count != 2 || request.Output.Width != 1024 || request.Output.Height != 768 || request.Output.AspectRatio != "4:3" || request.Output.Quality != "high" {
		t.Fatalf("request output = %+v", request.Output)
	}
	if command.Delivery != "url" || command.Metadata["trace"] != "abc" {
		t.Fatalf("command delivery/metadata = %q/%v", command.Delivery, command.Metadata)
	}
	if string(request.ProviderOptions["seed"]) != "9007199254740993" {
		t.Fatalf("provider option seed = %s", request.ProviderOptions["seed"])
	}
}

func TestMapRequestRejectsInlineOrURLInputs(t *testing.T) {
	t.Parallel()

	definition := baseDefinition(ModeAsync, ProjectionMetadata)
	definition.Request.InputsPath = "images"
	template, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	for _, body := range []map[string]any{
		{"model": "image-pro", "prompt": "edit", "images": []any{map[string]any{"url": "https://example.test/a.png"}}},
		{"model": "image-pro", "prompt": "edit", "images": []any{map[string]any{"base64": "aW1hZ2U="}}},
	} {
		if _, err := template.MapRequest(body, "idem-custom-input"); err == nil || !strings.Contains(err.Error(), "input_ingress_required") {
			t.Fatalf("MapRequest() error = %v, want input_ingress_required", err)
		}
	}
}

func TestMapRequestRejectsInvalidMappedTypes(t *testing.T) {
	t.Parallel()

	definition := baseDefinition(ModeAsync, ProjectionMetadata)
	definition.Request.CountPath = "count"
	template, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	if _, err := template.MapRequest(map[string]any{"model": "image-pro", "prompt": "test", "count": "two"}, "idem-custom-type"); err == nil || !strings.Contains(err.Error(), "invalid_field_type") {
		t.Fatalf("MapRequest() error = %v, want invalid_field_type", err)
	}
}
