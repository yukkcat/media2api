package intake

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeInputReferencesCannotBypassModelInputLimit(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol string
		body     string
		inputs   int
		bindings []media.ProtocolImageBinding
		count    int
	}{
		{"OpenAI external URL and file", "OPENAI", `{"images":[{"image_url":"https://example.test/a.png"},{"file_id":"file-a"}]}`, 0, nil, 2},
		{"OpenAI mixed Artifact and external", "OPENAI", `{"images":[{"artifact_index":0},{"image_url":"https://example.test/a.png"},{"file_id":"file-a"}]}`, 1, nil, 3},
		{"OpenAI Artifact is not duplicated", "OPENAI", `{"images":[{"artifact_index":0}]}`, 1, nil, 1},
		{"OpenAI repeated placement counts twice", "OPENAI", `{"images":[{"artifact_index":0},{"artifact_index":0}]}`, 1, nil, 2},
		{"OpenAI unreferenced canonical input remains counted", "OPENAI", `{"images":[{"artifact_index":0}]}`, 2, nil, 2},
		{"Gemini Google file", "GEMINI", `{"contents":[{"parts":[{"fileData":{"fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example","mimeType":"image/png"}}]}]}`, 0, nil, 1},
		{"Gemini mixed inline and file", "GEMINI", `{"contents":[{"parts":[{"inlineData":{"data":"","mimeType":"image/png"}},{"fileData":{"fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example"}}]}]}`, 1, []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/inlineData/data", Index: 0}}, 2},
		{"Gemini Artifact is not duplicated", "GEMINI", `{"contents":[{"parts":[{"inlineData":{"data":"","mimeType":"image/png"}}]}]}`, 1, []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/inlineData/data", Index: 0}}, 1},
		{"Gemini system and nested function images", "GEMINI", `{"systemInstruction":{"parts":[{"fileData":{"fileUri":"https://example.test/a"}}]},"contents":[{"parts":[{"functionResponse":{"parts":[{"inlineData":{"data":"","mimeType":"image/png"}}]}}]}]}`, 1, []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/functionResponse/parts/0/inlineData/data", Index: 0}}, 2},
		{"Gemini repeated placement counts twice", "GEMINI", `{"contents":[{"parts":[{"inlineData":{"data":""}},{"inlineData":{"data":""}}]}]}`, 1, []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/inlineData/data", Index: 0}, {Pointer: "/contents/0/parts/1/inlineData/data", Index: 0}}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := nativePolicyRequest(test.protocol, test.body)
			request.Inputs = make([]media.ArtifactReference, test.inputs)
			request.NativeRequest.Images = test.bindings
			revision := nativePolicyModel()
			revision.Capabilities.MaxInputs = test.count
			if err := revision.validateRequest(request); err != nil {
				t.Fatalf("request at exact logical input limit: %v", err)
			}
			revision.Capabilities.MaxInputs--
			assertNativePolicyViolation(t, revision.validateRequest(request), "input.artifacts")
		})
	}
}

func TestNativeOpenAIMaskCannotBypassModelMaskPolicy(t *testing.T) {
	for _, body := range []string{
		`{"images":[{"image_url":"https://example.test/a.png"}],"mask":{"image_url":"https://example.test/mask.png"}}`,
		`{"images":[{"file_id":"file-a"}],"mask":{"file_id":"file-mask"}}`,
	} {
		request := nativePolicyRequest("OPENAI", body)
		revision := nativePolicyModel()
		assertNativePolicyViolation(t, revision.validateRequest(request), "input.mask")
		revision.Capabilities.SupportsMask = true
		if err := revision.validateRequest(request); err != nil {
			t.Fatalf("allowed native mask rejected: %v", err)
		}
	}
}

func TestCanonicalInputPolicyRemainsUnchanged(t *testing.T) {
	request := nativePolicyRequest("", "")
	request.NativeRequest = nil
	request.Inputs = []media.ArtifactReference{{ArtifactID: "input"}}
	revision := nativePolicyModel()
	revision.Capabilities.MaxInputs = 1
	if err := revision.validateRequest(request); err != nil {
		t.Fatal(err)
	}
	revision.Capabilities.MaxInputs = 0
	assertNativePolicyViolation(t, revision.validateRequest(request), "input.artifacts")
	revision.Capabilities.MaxInputs = 1
	request.Mask = &media.ArtifactReference{ArtifactID: "mask"}
	assertNativePolicyViolation(t, revision.validateRequest(request), "input.mask")
}

func TestNativeGeminiDimensionsRespectModelBounds(t *testing.T) {
	for _, test := range []struct {
		name   string
		config string
		width  int
		height int
		param  string
	}{
		{"square 4K rejected", `{"imageConfig":{"imageSize":"4K","aspectRatio":"1:1"}}`, 2048, 2048, "output.width"},
		{"square 2K fits exactly", `{"imageConfig":{"imageSize":"2K","aspectRatio":"1:1"}}`, 2048, 2048, ""},
		{"wide 4K exceeds a 4096 edge", `{"imageConfig":{"imageSize":"4K","aspectRatio":"16:9"}}`, 4096, 4096, "output.width"},
		{"wide 4K fits actual pixels", `{"imageConfig":{"imageSize":"4K","aspectRatio":"16:9"}}`, 5504, 3072, ""},
		{"portrait 4K exceeds height", `{"imageConfig":{"imageSize":"4K","aspectRatio":"9:16"}}`, 4096, 4096, "output.height"},
		{"response format enums", `{"responseFormat":{"image":{"imageSize":"IMAGE_SIZE_FOUR_K","aspectRatio":"ASPECT_RATIO_ONE_BY_ONE"}}}`, 2048, 2048, "output.width"},
		{"response format short strings", `{"responseFormat":{"image":{"imageSize":"2K","aspectRatio":"16:9"}}}`, 2048, 2048, "output.width"},
		{"response format extreme ratio", `{"responseFormat":{"image":{"imageSize":"IMAGE_SIZE_FOUR_K","aspectRatio":"ASPECT_RATIO_EIGHT_BY_ONE"}}}`, 8192, 8192, "output.width"},
		{"both native dialects checked", `{"imageConfig":{"imageSize":"1K","aspectRatio":"1:1"},"responseFormat":{"image":{"imageSize":"4K","aspectRatio":"1:1"}}}`, 2048, 2048, "output.width"},
		{"generation default ratio", `{"imageConfig":{"imageSize":"4K"}}`, 2048, 2048, "output.width"},
		{"512 uses actual pixels", `{"imageConfig":{"imageSize":"512","aspectRatio":"16:9"}}`, 688, 384, ""},
		{"512 exceeds actual width", `{"imageConfig":{"imageSize":"512","aspectRatio":"16:9"}}`, 687, 384, "output.width"},
		{"dimension limits disabled", `{"imageConfig":{"imageSize":"4K","aspectRatio":"8:1"}}`, 0, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"generationConfig":` + test.config + `}`
			request := nativePolicyRequest("GEMINI", body)
			revision := nativePolicyModel()
			revision.Capabilities.MaxWidth, revision.Capabilities.MaxHeight = test.width, test.height
			err := revision.validateRequest(request)
			if test.param == "" {
				if err != nil {
					t.Fatalf("valid native resolution rejected: %v", err)
				}
			} else {
				assertNativePolicyViolation(t, err, test.param)
			}
			if string(request.NativeRequest.Body) != body || request.Output.Width != 0 || request.Output.Height != 0 {
				t.Fatal("policy validation rewrote the native request or invented exact canonical dimensions")
			}
		})
	}
}

func TestNativeGeminiAutomaticRatioDoesNotAssumeSquare(t *testing.T) {
	request := nativePolicyRequest("GEMINI", `{"contents":[{"parts":[{"fileData":{"fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example"}}]}],"generationConfig":{"imageConfig":{"imageSize":"4K"}}}`)
	revision := nativePolicyModel()
	revision.Capabilities.MaxWidth, revision.Capabilities.MaxHeight = 2048, 2048
	assertNativePolicyViolation(t, revision.validateRequest(request), "output.width")
	// At least one documented portrait ratio fits these bounds. The actual
	// reference dimensions are provider-owned, so admission cannot pick one.
	revision.Capabilities.MaxWidth, revision.Capabilities.MaxHeight = 2048, 8192
	if err := revision.validateRequest(request); err != nil {
		t.Fatalf("auto aspect ratio was treated as square: %v", err)
	}
}

func TestNativeResponseFormatCannotBypassAllowedAspectRatios(t *testing.T) {
	request := nativePolicyRequest("GEMINI", `{"generationConfig":{"responseFormat":{"image":{"imageSize":"IMAGE_SIZE_ONE_K","aspectRatio":"ASPECT_RATIO_SIXTEEN_BY_NINE"}}}}`)
	revision := nativePolicyModel()
	revision.Capabilities.AllowedAspectRatios = []string{"1:1"}
	assertNativePolicyViolation(t, revision.validateRequest(request), "output.aspect_ratio")
	revision.Capabilities.AllowedAspectRatios = []string{"16:9"}
	if err := revision.validateRequest(request); err != nil {
		t.Fatal(err)
	}
}

func nativePolicyRequest(protocol, body string) media.Request {
	return media.Request{
		Kind: media.KindImage, Operation: media.OperationEdit, PublicModelID: "image", Prompt: "edit",
		Output:        media.OutputOptions{Count: 1},
		NativeRequest: &media.ProtocolPayload{Protocol: protocol, Body: json.RawMessage(body)},
	}
}

func nativePolicyModel() ModelRevision {
	return ModelRevision{PublicModelID: "image", Capabilities: Capabilities{
		MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate, media.OperationEdit},
		MaxInputs: 16, MaxOutputs: 10,
	}}
}

func assertNativePolicyViolation(t *testing.T, err error, param string) {
	t.Helper()
	var violation *fieldViolation
	if !errors.As(err, &violation) || violation.param != param {
		t.Fatalf("policy error = %v; expected field violation for %s", err, param)
	}
}
