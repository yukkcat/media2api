package geminiin

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestToCreateCommandMapsGeminiTextToCanonicalImage(t *testing.T) {
	t.Parallel()

	user := generated.ContentRoleUser
	first := "  a glass city  "
	second := "at dawn"
	modalities := []generated.GenerationConfigResponseModalities{generated.TEXT, generated.IMAGE}
	count := 2
	ratio := generated.ImageConfigAspectRatio(generated.N169)
	request := generated.GenerateContentRequestObject{
		Model: "image-pro",
		Body: &generated.GenerateContentJSONRequestBody{
			Contents: []generated.Content{
				{Role: &user, Parts: []generated.Part{{Text: &first}}},
				{Parts: []generated.Part{{Text: &second}}},
			},
			GenerationConfig: &generated.GenerationConfig{
				ResponseModalities: &modalities,
				CandidateCount:     &count,
				ImageConfig:        &generated.ImageConfig{AspectRatio: &ratio},
			},
		},
	}

	command, _, err := toCreateCommand(request)
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	if command.SubmissionID == "" || !strings.HasPrefix(command.SubmissionID, "gem_") {
		t.Fatalf("submission identity = %q", command.SubmissionID)
	}
	if command.ClientProtocol != (intake.ClientProtocolIdentity{Protocol: "GEMINI", AdapterRevision: "gemini-generate-content-client/v1"}) {
		t.Fatalf("Client Protocol identity = %+v", command.ClientProtocol)
	}
	if command.Delivery != intake.DeliveryBase64 {
		t.Fatalf("delivery = %q, want %q", command.Delivery, intake.DeliveryBase64)
	}
	wantOutput := media.OutputOptions{Count: 2, AspectRatio: "16:9"}
	canonical := command.CanonicalRequest
	if canonical.Kind != media.KindImage || canonical.Operation != media.OperationGenerate ||
		canonical.PublicModelID != "image-pro" || canonical.Prompt != "a glass city\n\nat dawn" ||
		canonical.Output != wantOutput {
		t.Fatalf("canonical request = %+v", canonical)
	}
}

func TestToCreateCommandDefaultsToOneCandidate(t *testing.T) {
	t.Parallel()

	text := "a paper boat"
	modalities := []generated.GenerationConfigResponseModalities{generated.IMAGE}
	command, _, err := toCreateCommand(generated.GenerateContentRequestObject{
		Model: "image-basic",
		Body: &generated.GenerateContentJSONRequestBody{
			Contents:         []generated.Content{{Parts: []generated.Part{{Text: &text}}}},
			GenerationConfig: &generated.GenerationConfig{ResponseModalities: &modalities},
		},
	})
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	if command.CanonicalRequest.Output.Count != 1 || command.CanonicalRequest.Output.AspectRatio != "" {
		t.Fatalf("canonical output = %+v", command.CanonicalRequest.Output)
	}
}

func TestSimpleMappingPreservesPromptWhitespaceForCrossProtocolRoutes(t *testing.T) {
	t.Parallel()
	text := "  draw a paper boat\n"
	command, _, err := toCreateCommand(generated.GenerateContentRequestObject{
		Model: "image-pro",
		Body:  &generated.GenerateContentJSONRequestBody{Contents: []generated.Content{{Parts: []generated.Part{{Text: &text}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if command.CanonicalRequest.Prompt != text || !command.CanonicalRequest.NativeRequestCompatibleWith("OPENAI") {
		t.Fatalf("simple native prompt cannot project losslessly: %+v", command.CanonicalRequest)
	}
}

func TestToCreateCommandRetainsGeminiNativeSemantics(t *testing.T) {
	t.Parallel()

	text := "a paper boat"
	model := generated.ContentRoleModel
	image := generated.Blob{MimeType: "image/png", Data: []byte("image")}
	modalities := []generated.GenerationConfigResponseModalities{generated.IMAGE}
	size := generated.ImageConfigImageSize(generated.N2K)
	tests := []struct {
		name string
		body generated.GenerateContentJSONRequestBody
		code string
	}{
		{
			name: "model history",
			body: generated.GenerateContentJSONRequestBody{
				Contents:         []generated.Content{{Role: &model, Parts: []generated.Part{{Text: &text}}}},
				GenerationConfig: &generated.GenerationConfig{ResponseModalities: &modalities},
			},
			code: "conversation_history_not_supported",
		},
		{
			name: "inline image with model history",
			body: generated.GenerateContentJSONRequestBody{
				Contents:         []generated.Content{{Role: &model, Parts: []generated.Part{{InlineData: &image}}}},
				GenerationConfig: &generated.GenerationConfig{ResponseModalities: &modalities},
			},
			code: "conversation_history_not_supported",
		},
		{
			name: "missing image modality",
			body: generated.GenerateContentJSONRequestBody{
				Contents: []generated.Content{{Parts: []generated.Part{{Text: &text}}}},
			},
			code: "image_modality_required",
		},
		{
			name: "explicit image size",
			body: generated.GenerateContentJSONRequestBody{
				Contents: []generated.Content{{Parts: []generated.Part{{Text: &text}}}},
				GenerationConfig: &generated.GenerationConfig{
					ResponseModalities: &modalities,
					ImageConfig:        &generated.ImageConfig{ImageSize: &size},
				},
			},
			code: "image_size_not_supported",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			command, _, err := toCreateCommand(generated.GenerateContentRequestObject{
				Model: "image-pro",
				Body:  &test.body,
			})
			if err != nil || command.CanonicalRequest.NativeRequest == nil {
				t.Fatalf("native mapping failed: command=%+v error=%v", command, err)
			}
		})
	}
}

func TestNativeMappingPreservesOrderedConversationAndAllConfiguration(t *testing.T) {
	t.Parallel()
	for _, size := range []string{"512", "1K", "2K", "4K"} {
		raw := `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}},{"text":"  preserve whitespace  "}]},{"role":"model","parts":[{"text":"thought","thought":true,"thoughtSignature":"opaque-signature"}]},{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"result":"ok"},"parts":[{"inlineData":{"mimeType":"image/jpeg","data":"bmVzdGVk"}}]}},{"text":"finish"}]}],"systemInstruction":{"parts":[{"text":"system"}]},"tools":[{"googleSearch":{}}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}},"safetySettings":[{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_ONLY_HIGH"}],"cachedContent":"cachedContents/example","generationConfig":{"responseModalities":["TEXT","IMAGE"],"temperature":0.6,"topP":0.9,"seed":7,"stopSequences":["END"],"responseJsonSchema":{"type":"object"},"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"HIGH"},"imageConfig":{"imageSize":"` + size + `","aspectRatio":"1:8"}}}`
		var body generated.GenerateContentJSONRequestBody
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		command, images, err := toCreateCommand(generated.GenerateContentRequestObject{Model: "image-pro", Body: &body})
		if err != nil {
			t.Fatal(err)
		}
		native := command.CanonicalRequest.NativeRequest
		if len(images) != 2 || string(images[0].Data) != "image" || string(images[1].Data) != "nested" {
			t.Fatalf("images = %+v", images)
		}
		if len(native.Images) != 2 || native.Images[1].Pointer != "/contents/2/parts/0/functionResponse/parts/0/inlineData/data" {
			t.Fatalf("bindings = %+v", native.Images)
		}
		var expected any
		if err := json.Unmarshal([]byte(raw), &expected); err != nil {
			t.Fatal(err)
		}
		for _, binding := range native.Images {
			if err := setNativeValue(expected, binding.Pointer, ""); err != nil {
				t.Fatal(err)
			}
		}
		encoded, _ := json.Marshal(expected)
		if !bytes.Equal(encoded, native.Body) {
			t.Fatalf("native request changed semantics\nwant %s\ngot  %s", encoded, native.Body)
		}
	}
}

func TestNativeFileDataUsesPreparationOrProviderScopedReference(t *testing.T) {
	t.Parallel()
	var body generated.GenerateContentJSONRequestBody
	if err := json.Unmarshal([]byte(`{"contents":[{"parts":[{"text":"edit"},{"fileData":{"mimeType":"image/webp","fileUri":"https://images.example.test/photo.webp"}},{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}},{"fileData":{"mimeType":"image/png","fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example"}}]}]}`), &body); err != nil {
		t.Fatal(err)
	}
	command, images, err := toCreateCommand(generated.GenerateContentRequestObject{Model: "image-pro", Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || len(command.InputPreparations) != 1 || command.InputPreparations[0].Position != 0 || command.InputPreparations[0].SourceURL != "https://images.example.test/photo.webp" {
		t.Fatalf("images/preparations = %+v %+v", images, command.InputPreparations)
	}
	if !bytes.Contains(command.CanonicalRequest.NativeRequest.Body, []byte(`"fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example"`)) {
		t.Fatal("provider file reference was lost")
	}
}

func TestNativeHTTPPreservesLargeIntegerGenerationAndFunctionArguments(t *testing.T) {
	t.Parallel()
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	response := performGenerateContent(t, handler, "m2a_live_gemini", "large-integer-1", `{"contents":[{"parts":[{"text":"draw"},{"functionCall":{"name":"lookup","args":{"id":9007199254740993}}}]}],"generationConfig":{"seed":9007199254740993,"temperature":0.1234567890123456789},"channel_hint":{"seed":9007199254740993,"strength":0.1234567890123456789}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	native := creator.command.CanonicalRequest.NativeRequest
	if !bytes.Contains(native.Body, []byte(`"seed":9007199254740993`)) || !bytes.Contains(native.Body, []byte(`"id":9007199254740993`)) || !bytes.Contains(native.Body, []byte(`"temperature":0.1234567890123456789`)) {
		t.Fatalf("native numeric parameters changed: %s", native.Body)
	}
	extras := creator.command.CanonicalRequest.ExtraParameters
	if extras == nil || extras.Protocol != clientProtocol || len(extras.Fields) != 1 || string(extras.Fields["channel_hint"]) != `{"seed":9007199254740993,"strength":0.1234567890123456789}` || bytes.Contains(native.Body, []byte(`"channel_hint"`)) {
		t.Fatalf("unknown roots were not separated from official parameters: native=%s extras=%+v", native.Body, extras)
	}
}
