package openaiin

import (
	"encoding/json"
	"testing"

	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	provideropenai "github.com/yukkcat/media2api/internal/provider/openai"
)

func TestGPTImage15ClientDeliveryIsNotAnUpstreamOption(t *testing.T) {
	t.Parallel()
	for _, delivery := range []generated.ImageGenerationRequestResponseFormat{
		generated.ImageGenerationRequestResponseFormatUrl, generated.ImageGenerationRequestResponseFormatB64Json,
	} {
		t.Run(string(delivery), func(t *testing.T) {
			command, _, err := toCreateCommand(generated.CreateImageRequestObject{
				Body: &generated.CreateImageJSONRequestBody{Model: "image-pro", Prompt: "a cat", ResponseFormat: &delivery},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, exists := command.CanonicalRequest.ProviderOptions["response_format"]; exists {
				t.Fatal("platform delivery leaked into upstream options")
			}
			snapshot := provider.CapabilitySnapshot{Protocol: "OPENAI", UpstreamModelID: "gpt-image-1.5", AdapterRevision: provideropenai.AdapterRevision, Request: command.CanonicalRequest}
			if decision := provideropenai.PlanSubmission(snapshot); !decision.IsLossless() {
				t.Fatalf("delivery rejected: %+v", decision)
			}
			// Vendor-specific combinations are forwarded for upstream validation.
			snapshot.Request.ProviderOptions = map[string]json.RawMessage{"background": json.RawMessage(`"transparent"`), "output_format": json.RawMessage(`"jpeg"`)}
			decision := provideropenai.PlanSubmission(snapshot)
			if !decision.IsLossless() {
				t.Fatalf("upstream combination blocked = %+v", decision)
			}
		})
	}
}

func TestToCreateCommandMapsOpenAIRequestToCanonicalImage(t *testing.T) {
	t.Parallel()

	count := 2
	size := "1536x1024"
	quality := generated.ImageGenerationRequestQuality("high")
	responseFormat := generated.ImageGenerationRequestResponseFormatUrl
	style := generated.ImageGenerationRequestStyle("natural")
	background := generated.ImageGenerationRequestBackground("transparent")
	outputFormat := generated.ImageGenerationRequestOutputFormat("webp")
	compression := 73
	moderation := generated.ImageGenerationRequestModeration("low")
	user := "caller-42"
	request := generated.CreateImageRequestObject{
		Body: &generated.CreateImageJSONRequestBody{
			Model:             "image-pro",
			Prompt:            "a glass city at dawn",
			N:                 &count,
			Size:              &size,
			Quality:           &quality,
			ResponseFormat:    &responseFormat,
			Style:             &style,
			Background:        &background,
			OutputFormat:      &outputFormat,
			OutputCompression: &compression,
			Moderation:        &moderation,
			User:              &user,
		},
	}

	command, projection, err := toCreateCommand(request)
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	if command.SubmissionID == "" || command.SubmissionID == "idem-openai-1" {
		t.Fatalf("submission identity = %q", command.SubmissionID)
	}
	if command.ClientProtocol != (intake.ClientProtocolIdentity{Protocol: "OPENAI", AdapterRevision: "openai-images-client/v1"}) {
		t.Fatalf("Client Protocol identity = %+v", command.ClientProtocol)
	}
	if command.Delivery != intake.DeliveryURL || projection != jobcontrol.ProjectionURL {
		t.Fatalf("delivery = %q projection = %q", command.Delivery, projection)
	}
	wantOutput := media.OutputOptions{Count: 2, Width: 1536, Height: 1024, AspectRatio: "3:2", Quality: "high"}
	canonical := command.CanonicalRequest
	if canonical.Kind != media.KindImage || canonical.Operation != media.OperationGenerate || canonical.PublicModelID != "image-pro" || canonical.Prompt != "a glass city at dawn" {
		t.Fatalf("canonical request = %+v", canonical)
	}
	if canonical.Output != wantOutput {
		t.Fatalf("canonical output = %+v, want %+v", canonical.Output, wantOutput)
	}
	wantOptions := map[string]any{
		"style": "natural", "background": "transparent", "output_format": "webp",
		"output_compression": float64(73), "moderation": "low", "user": "caller-42",
	}
	if len(canonical.ProviderOptions) != len(wantOptions) {
		t.Fatalf("provider options = %v", canonical.ProviderOptions)
	}
	for name, want := range wantOptions {
		var got any
		if err := json.Unmarshal(canonical.ProviderOptions[name], &got); err != nil {
			t.Fatalf("decode option %q: %v", name, err)
		}
		if got != want {
			t.Fatalf("option %q = %#v, want %#v", name, got, want)
		}
	}
}

func TestToCreateCommandDefaultsToOneBase64Image(t *testing.T) {
	t.Parallel()

	command, projection, err := toCreateCommand(generated.CreateImageRequestObject{
		Body: &generated.CreateImageJSONRequestBody{Model: "image-basic", Prompt: "a cat"},
	})
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	if command.Delivery != intake.DeliveryBase64 || projection != jobcontrol.ProjectionBase64 || command.CanonicalRequest.Output.Count != 1 {
		t.Fatalf("command = %+v projection = %q", command, projection)
	}
	if command.CanonicalRequest.Output.Width != 0 || command.CanonicalRequest.Output.Height != 0 || command.CanonicalRequest.Output.AspectRatio != "" {
		t.Fatalf("auto dimensions were materialized: %+v", command.CanonicalRequest.Output)
	}
	if command.CanonicalRequest.RequestedDelivery != "" {
		t.Fatalf("omitted response_format became caller intent: %q", command.CanonicalRequest.RequestedDelivery)
	}
}

func TestExplicitDeliveryProducesValidCanonicalRequest(t *testing.T) {
	for _, test := range []struct{ format, intent string }{{"url", "URL"}, {"b64_json", "BASE64"}} {
		t.Run(test.format, func(t *testing.T) {
			format := generated.ImageGenerationRequestResponseFormat(test.format)
			command, _, err := toCreateCommand(generated.CreateImageRequestObject{
				Body: &generated.CreateImageJSONRequestBody{Model: "gpt-image-2", Prompt: "cat", ResponseFormat: &format},
			})
			if err != nil {
				t.Fatal(err)
			}
			if command.CanonicalRequest.RequestedDelivery != test.intent {
				t.Fatalf("intent = %q", command.CanonicalRequest.RequestedDelivery)
			}
			if err := command.CanonicalRequest.ValidatePayload(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestParseSizeAndAspectRatio(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value     string
		width     int
		height    int
		ratio     string
		wantError bool
	}{
		{value: "1024x1024", width: 1024, height: 1024, ratio: "1:1"},
		{value: "1536x1024", width: 1536, height: 1024, ratio: "3:2"},
		{value: "1024x1536", width: 1024, height: 1536, ratio: "2:3"},
		{value: "0x1024", wantError: true},
		{value: "1024", wantError: true},
		{value: "1024x1024x2", wantError: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.value, func(t *testing.T) {
			t.Parallel()
			width, height, err := parseSize(test.value)
			if test.wantError {
				if err == nil {
					t.Fatalf("parseSize(%q) succeeded", test.value)
				}
				return
			}
			if err != nil || width != test.width || height != test.height || aspectRatio(width, height) != test.ratio {
				t.Fatalf("parseSize(%q) = %dx%d ratio %q error %v", test.value, width, height, aspectRatio(width, height), err)
			}
		})
	}
}

func TestGPTImage26SVGAndGIFGenerationMappingAndConstraints(t *testing.T) {
	t.Parallel()

	svgFmt := generated.ImageGenerationRequestOutputFormat("svg")
	gifFmt := generated.ImageGenerationRequestOutputFormat("gif")
	pngFmt := generated.ImageGenerationRequestOutputFormat("png")
	frames := 12
	duration := 180
	two := 2
	streamTrue := true

	svgCmd, _, err := toCreateCommand(generated.CreateImageRequestObject{
		Body: &generated.CreateImageJSONRequestBody{
			Model: "gpt-image-2.6-sunburst", Prompt: "vector geometric logo", OutputFormat: &svgFmt,
		},
	})
	if err != nil {
		t.Fatalf("svg generation mapping error = %v", err)
	}
	if err := svgCmd.CanonicalRequest.BindImageContract("OPENAI"); err != nil {
		t.Fatalf("BindImageContract(svg) error = %v", err)
	}
	if svgCmd.CanonicalRequest.ImageContract == nil || svgCmd.CanonicalRequest.ImageContract.Output.MediaType == nil || *svgCmd.CanonicalRequest.ImageContract.Output.MediaType != "image/svg+xml" {
		t.Fatalf("svg contract media_type = %+v, want image/svg+xml", svgCmd.CanonicalRequest.ImageContract)
	}
	projectedSVG, err := svgCmd.CanonicalRequest.ProjectImageProtocol("OPENAI", "gpt-image-2.6-sunburst")
	if err != nil || string(projectedSVG.ProviderOptions["output_format"]) != `"svg"` {
		t.Fatalf("ProjectImageProtocol(svg) = %+v, err=%v", projectedSVG.ProviderOptions, err)
	}

	gifCmd, _, err := toCreateCommand(generated.CreateImageRequestObject{
		Body: &generated.CreateImageJSONRequestBody{
			Model: "gpt-image-2.6-flare", Prompt: "looping neon wave", OutputFormat: &gifFmt,
			FrameCount: &frames, FrameDurationMs: &duration,
		},
	})
	if err != nil {
		t.Fatalf("gif generation mapping error = %v", err)
	}
	if err := gifCmd.CanonicalRequest.BindImageContract("OPENAI"); err != nil {
		t.Fatalf("BindImageContract(gif) error = %v", err)
	}
	projectedGIF, err := gifCmd.CanonicalRequest.ProjectImageProtocol("OPENAI", "gpt-image-2.6-flare")
	if err != nil || string(projectedGIF.ProviderOptions["output_format"]) != `"gif"` || string(projectedGIF.ProviderOptions["frame_count"]) != "12" || string(projectedGIF.ProviderOptions["frame_duration_ms"]) != "180" {
		t.Fatalf("ProjectImageProtocol(gif) = %+v, err=%v", projectedGIF.ProviderOptions, err)
	}
	decision := provideropenai.PlanSubmission(provider.CapabilitySnapshot{
		Protocol: "OPENAI", UpstreamModelID: "gpt-image-2.6-flare", AdapterRevision: provideropenai.AdapterRevision, Request: gifCmd.CanonicalRequest,
	})
	if !decision.IsLossless() {
		t.Fatalf("PlanSubmission(gif) = %+v", decision)
	}

	invalidCases := []struct {
		name string
		body generated.CreateImageJSONRequestBody
	}{
		{name: "svg n>1", body: generated.CreateImageJSONRequestBody{Model: "gpt-image-2.6-sunburst", Prompt: "logo", OutputFormat: &svgFmt, N: &two}},
		{name: "svg stream", body: generated.CreateImageJSONRequestBody{Model: "gpt-image-2.6-sunburst", Prompt: "logo", OutputFormat: &svgFmt, Stream: &streamTrue}},
		{name: "gif stream", body: generated.CreateImageJSONRequestBody{Model: "gpt-image-2.6-flare", Prompt: "wave", OutputFormat: &gifFmt, Stream: &streamTrue}},
		{name: "frame_count with png", body: generated.CreateImageJSONRequestBody{Model: "gpt-image-2.6-flare", Prompt: "wave", OutputFormat: &pngFmt, FrameCount: &frames}},
		{name: "frame_duration_ms without gif", body: generated.CreateImageJSONRequestBody{Model: "gpt-image-2.6-flare", Prompt: "wave", FrameDurationMs: &duration}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := toCreateCommand(generated.CreateImageRequestObject{Body: &tc.body}); err == nil {
				t.Fatalf("toCreateCommand(%s) succeeded, want rejection", tc.name)
			}
		})
	}
}
