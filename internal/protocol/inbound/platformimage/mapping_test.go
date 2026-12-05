package platformimage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestCanonicalDeliveryPreservesExplicitIntent(t *testing.T) {
	for _, test := range []struct{ format, intent string }{{"", ""}, {"url", "URL"}, {"b64_json", "BASE64"}, {"base64", "BASE64"}} {
		t.Run(test.format, func(t *testing.T) {
			request, err := buildCanonical(requestFields{Model: "gpt-image-2", Prompt: "cat", Count: 1, Response: test.format}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if request.RequestedDelivery != test.intent {
				t.Fatalf("intent = %q", request.RequestedDelivery)
			}
			if err := request.ValidatePayload(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDecodeBodyNormalizesPlatformFields(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","size":"1536x1024","aspect_ratio":"1:1","resolution":"1K","image_size":"2K","response_format":"base64","output_format":"jpeg","n":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if fields.Model != "gpt-image-1" || fields.Prompt != "cat" || fields.Size != "1536x1024" || fields.Resolution != "2K" || fields.Response != "base64" || fields.OutputFormat != "jpeg" || fields.Count != 2 {
		t.Fatalf("decoded fields = %+v", fields)
	}
}

func TestDecodeBodyAcceptsResolutionAndAspectRatioInSizeField(t *testing.T) {
	for _, tc := range []struct {
		rawSize, wantSize, wantRatio, wantRes string
	}{
		{"2K", "", "", "2K"},
		{"4k", "", "", "4K"},
		{"16:9", "", "16:9", ""},
		{"1024*1024", "1024*1024", "", ""},
	} {
		fields, err := decodeBody([]byte(`{"model":"gpt-image-2.6","prompt":"cat","size":"` + tc.rawSize + `"}`))
		if err != nil {
			t.Fatalf("size=%q decodeBody() error = %v", tc.rawSize, err)
		}
		if fields.Size != tc.wantSize || fields.AspectRatio != tc.wantRatio || fields.Resolution != tc.wantRes {
			t.Fatalf("size=%q got Size=%q AspectRatio=%q Resolution=%q", tc.rawSize, fields.Size, fields.AspectRatio, fields.Resolution)
		}
		if _, err := buildCanonical(fields, nil); err != nil {
			t.Fatalf("size=%q buildCanonical() error = %v", tc.rawSize, err)
		}
	}
}

func TestDecodeBodyAcceptsCamelCaseGeometryAliasesWithSnakeCasePrecedence(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","aspect_ratio":"3:2","aspectRatio":"16:9","image_size":"2K","resolution":"1K","imageSize":"4K"}`))
	if err != nil {
		t.Fatal(err)
	}
	if fields.AspectRatio != "3:2" || fields.Resolution != "2K" {
		t.Fatalf("geometry aliases = aspect:%q resolution:%q", fields.AspectRatio, fields.Resolution)
	}
}

func TestDecodeBodyRequiresPublicModelID(t *testing.T) {
	_, err := decodeBody([]byte(`{"prompt":"cat"}`))
	if err == nil || !strings.Contains(err.Error(), "model must not be empty") {
		t.Fatalf("missing model error = %v", err)
	}
}

func TestDecodeBodyAcceptsOpenAIFieldsAndPlatformReferenceAliases(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","background":"transparent","style":"vivid","moderation":"low","input_fidelity":"high","user":"user-1","output_compression":72,"image_url":{"url":"https://images.example.test/reference.png"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if fields.Background != "transparent" || fields.Style != "vivid" || fields.Moderation != "low" || fields.InputFidelity != "high" || fields.User != "user-1" || fields.OutputCompression == nil || *fields.OutputCompression != 72 {
		t.Fatalf("decoded OpenAI fields = %+v", fields)
	}
	if len(fields.References) != 1 || fields.References[0].Source == "" {
		t.Fatalf("decoded image_url = %+v", fields.References)
	}
}

func TestBuildCanonicalPreservesOpenAIExtensionFields(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","style":"natural","moderation":"auto","input_fidelity":"low","user":"user-1","output_compression":80,"background":"opaque"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	if request.ImageContract.Output.Background == nil || *request.ImageContract.Output.Background != "opaque" {
		t.Fatalf("background = %+v", request.ImageContract.Output.Background)
	}
	if len(request.ImageContract.Extensions) != 1 || request.ImageContract.Extensions[0].Namespace != "media2api.openai.options" {
		t.Fatalf("extensions = %+v", request.ImageContract.Extensions)
	}
	var options map[string]json.RawMessage
	if err := json.Unmarshal(request.ImageContract.Extensions[0].Value, &options); err != nil {
		t.Fatal(err)
	}
	for key := range map[string]bool{"style": true, "moderation": true, "input_fidelity": true, "user": true, "output_compression": true} {
		if _, ok := options[key]; !ok {
			t.Fatalf("missing OpenAI option %q: %+v", key, options)
		}
	}
	openai, err := request.ProjectImageProtocol("OPENAI", "gpt-image-1")
	if err != nil {
		t.Fatal(err)
	}
	for key := range options {
		if _, ok := openai.ProviderOptions[key]; !ok {
			t.Fatalf("OpenAI projection lost option %q: %+v", key, openai.ProviderOptions)
		}
	}
	gemini, err := request.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
	if err != nil {
		t.Fatal(err)
	}
	if len(gemini.ProviderOptions) != 0 {
		t.Fatalf("Gemini projection retained OpenAI-only options: %+v", gemini.ProviderOptions)
	}
}

func TestDecodeBodySupportsPlatformStreamingAndPartialImages(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","stream":true,"partial_images":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if !fields.Stream || fields.PartialImages == nil || *fields.PartialImages != 2 {
		t.Fatalf("decoded stream fields = %+v", fields)
	}
	canonical, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	if canonical.NativeRequest == nil || !canonical.NativeRequest.Stream {
		t.Fatalf("expected streaming NativeRequest, got %+v", canonical.NativeRequest)
	}
	if _, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","partial_images":1}`)); err == nil {
		t.Fatal("expected partial_images without stream=true to fail")
	}
	if _, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","stream":true,"response_format":"url"}`)); err == nil {
		t.Fatal("expected stream=true with response_format=url to fail")
	}
}

func TestMultipartSupportsURLReferencesAndMask(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("model", "gpt-image-2")
	_ = writer.WriteField("prompt", "edit sky")
	_ = writer.WriteField("image", "https://images.example.test/ref1.png")
	_ = writer.WriteField("image", "https://images.example.test/ref2.png")
	_ = writer.WriteField("mask", "https://images.example.test/mask.png")
	_ = writer.Close()

	fields, err := decodeMultipart(multipart.NewReader(&body, writer.Boundary()), 0, 0)
	if err != nil {
		t.Fatalf("decodeMultipart() = %v", err)
	}
	if len(fields.References) != 2 || fields.Mask == nil || fields.Mask.Source != "https://images.example.test/mask.png" {
		t.Fatalf("decoded multipart refs=%+v mask=%+v", fields.References, fields.Mask)
	}
	maskArtifact := media.ArtifactReference{ArtifactID: "mask-1", MediaType: "image/png", SourceFormat: "URL"}
	canonical, err := buildCanonical(fields, []media.ArtifactReference{
		{ArtifactID: "ref-1", MediaType: "image/png", SourceFormat: "URL"},
		{ArtifactID: "ref-2", MediaType: "image/png", SourceFormat: "URL"},
	}, &maskArtifact)
	if err != nil {
		t.Fatalf("buildCanonical() = %v", err)
	}
	if canonical.Operation != media.OperationEdit || canonical.Mask == nil || canonical.Mask.ArtifactID != "mask-1" {
		t.Fatalf("canonical edit+mask = %+v", canonical)
	}
	projected, err := canonical.ProjectImageProtocol("MEDIA2API", "gpt-image-2")
	if err != nil || projected.Mask == nil || projected.Mask.ArtifactID != "mask-1" {
		t.Fatalf("ProjectImageProtocol(MEDIA2API) = %+v, err=%v", projected, err)
	}
}

func TestNormalizeGeometrySizeWinsAndRecordsOriginalPixels(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","size":"1536x1024","aspect_ratio":"1:1","resolution":"2K"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	geometry := request.ImageContract.Output.Geometry
	if geometry == nil || geometry.RatioLabel == nil || geometry.RatioLabel.Value != "3:2" || geometry.Resolution == nil || geometry.Resolution.Value != "1K" {
		t.Fatalf("normalized geometry = %+v", geometry)
	}
	if geometry.OriginalPixels == nil || geometry.OriginalPixels.Width != 1536 || geometry.OriginalPixels.Height != 1024 {
		t.Fatalf("original pixels = %+v", geometry.OriginalPixels)
	}
	if len(request.ImageContract.Provenance) != 3 {
		t.Fatalf("provenance = %+v", request.ImageContract.Provenance)
	}
	if err := media.ValidateImageRequest(*request.ImageContract); err != nil {
		t.Fatalf("canonical image contract should validate: %v", err)
	}
}

func TestNormalizeGeometryRatioAndResolution(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","aspect_ratio":"16:9","image_size":"2K"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	geometry := request.ImageContract.Output.Geometry
	if geometry.RatioLabel.Value != "16:9" || geometry.Resolution.Value != "2K" || geometry.OriginalPixels != nil {
		t.Fatalf("geometry = %+v", geometry)
	}
	if len(request.ImageContract.Provenance) != 2 {
		t.Fatalf("provenance = %+v", request.ImageContract.Provenance)
	}
}

func TestNormalizeGeometryLeavesUnspecifiedDimensionsEmpty(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	if request.ImageContract.Output.Geometry != nil {
		t.Fatalf("geometry was invented for an unspecified request: %+v", request.ImageContract.Output.Geometry)
	}
}

func TestPlatformGeometryConvertsToEachTargetWithoutRejectingOptionalShape(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","aspect_ratio":"16:9"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	openai, err := request.ProjectImageProtocol("OPENAI", "gpt-image-1")
	if err != nil {
		t.Fatalf("OpenAI projection: %v", err)
	}
	if openai.Output.Width != 1536 || openai.Output.Height != 864 {
		t.Fatalf("OpenAI geometry = %dx%d, want 1536x864", openai.Output.Width, openai.Output.Height)
	}
	gemini, err := request.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
	if err != nil {
		t.Fatalf("Gemini projection: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(gemini.NativeRequest.Body, &body); err != nil {
		t.Fatal(err)
	}
	config := body["generationConfig"].(map[string]any)
	imageConfig := config["imageConfig"].(map[string]any)
	if imageConfig["aspectRatio"] != "16:9" {
		t.Fatalf("Gemini geometry = %+v", imageConfig)
	}
	if _, exists := imageConfig["imageSize"]; exists {
		t.Fatalf("Gemini invented imageSize for ratio-only request: %+v", imageConfig)
	}
}

func TestPlatformResolutionOnlyConvertsToSquareOpenAISizeAndGeminiTier(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","image_size":"2K"}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	openai, err := request.ProjectImageProtocol("OPENAI", "gpt-image-1")
	if err != nil {
		t.Fatalf("OpenAI projection: %v", err)
	}
	if openai.Output.Width != 2048 || openai.Output.Height != 2048 {
		t.Fatalf("OpenAI geometry = %dx%d, want 2048x2048", openai.Output.Width, openai.Output.Height)
	}
	gemini, err := request.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
	if err != nil {
		t.Fatalf("Gemini projection: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(gemini.NativeRequest.Body, &body); err != nil {
		t.Fatal(err)
	}
	imageConfig := body["generationConfig"].(map[string]any)["imageConfig"].(map[string]any)
	if imageConfig["imageSize"] != "2K" {
		t.Fatalf("Gemini geometry = %+v", imageConfig)
	}
	if _, exists := imageConfig["aspectRatio"]; exists {
		t.Fatalf("Gemini invented aspectRatio for resolution-only request: %+v", imageConfig)
	}
}

func TestReferenceFormsAndDataURLCaseAreAccepted(t *testing.T) {
	raw := testPNGBytes(t)
	encoded := base64.StdEncoding.EncodeToString(raw)
	values := []string{
		`"https://images.example.test/reference.png"`,
		`"` + encoded + `"`,
		`"DATA:IMAGE/PNG;BASE64,` + encoded + `"`,
		`{"url":"https://images.example.test/reference.png"}`,
		`{"b64_json":"` + encoded + `","mime_type":"image/png"}`,
	}
	for _, value := range values {
		fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"edit","images":[` + value + `]}`))
		if err != nil {
			t.Fatalf("value %s: %v", value[:minInt(len(value), 32)], err)
		}
		if len(fields.References) != 1 {
			t.Fatalf("value %s: references = %+v", value[:minInt(len(value), 32)], fields.References)
		}
	}
}

func TestReferenceObjectRejectsNonHTTPSURL(t *testing.T) {
	_, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"edit","image":{"url":"http://images.example.test/reference.png"}}`))
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("error = %v, want HTTPS validation", err)
	}
}

func TestResolveDeliveryPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		policy  DeliveryPolicy
		request string
		want    intake.Delivery
		wantErr bool
	}{
		{"request url", DeliveryPolicyRequest, "url", intake.DeliveryURL, false},
		{"request base64", DeliveryPolicyRequest, "b64_json", intake.DeliveryBase64, false},
		{"default url", DeliveryPolicyDefaultURL, "", intake.DeliveryURL, false},
		{"default base64", DeliveryPolicyDefaultB64, "", intake.DeliveryBase64, false},
		{"forced url", DeliveryPolicyForceURL, "", intake.DeliveryURL, false},
		{"forced base64", DeliveryPolicyForceB64, "", intake.DeliveryBase64, false},
		{"forced overrides request", DeliveryPolicyForceURL, "b64_json", intake.DeliveryURL, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ResolveDelivery(test.policy, test.request)
			if (err != nil) != test.wantErr || got != test.want {
				t.Fatalf("ResolveDelivery(%q, %q) = %q, %v; want %q, error=%t", test.policy, test.request, got, err, test.want, test.wantErr)
			}
		})
	}
}

func TestParseOutputFormat(t *testing.T) {
	for value, want := range map[string]string{"": "", "NONE": "", "PNG": "png", "jpeg": "jpeg", "WEBP": "webp"} {
		got, err := ParseOutputFormat(value)
		if err != nil || got != want {
			t.Fatalf("ParseOutputFormat(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	if _, err := ParseOutputFormat("gif"); err == nil {
		t.Fatal("ParseOutputFormat accepted unsupported format")
	}
}

func TestDecodeBodyNormalizesJPGOutputAlias(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat","output_format":"JPG"}`))
	if err != nil {
		t.Fatal(err)
	}
	if fields.OutputFormat != "jpeg" {
		t.Fatalf("output format = %q, want jpeg", fields.OutputFormat)
	}
}

func TestBuildCanonicalGenerationAndEditUseTheSameContract(t *testing.T) {
	generationFields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"cat"}`))
	if err != nil {
		t.Fatal(err)
	}
	generation, err := buildCanonical(generationFields, nil)
	if err != nil || generation.ImageContract == nil || generation.Operation != media.OperationGenerate {
		t.Fatalf("generation = %+v, err=%v", generation, err)
	}

	editFields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"make it blue","image":{"url":"https://images.example.test/a.png"}}`))
	if err != nil {
		t.Fatal(err)
	}
	edit, err := buildCanonical(editFields, []media.ArtifactReference{{ArtifactID: "artifact-1", MediaType: "image/png"}})
	if err != nil || edit.ImageContract == nil || edit.Operation != media.OperationEdit || len(edit.ImageContract.Assets) != 1 {
		t.Fatalf("edit = %+v, err=%v", edit, err)
	}
}

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(testPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestReferenceObjectJSONShapeRemainsStable(t *testing.T) {
	fields, err := decodeBody([]byte(`{"model":"gpt-image-1","prompt":"edit","image":{"b64_json":"` + testPNGBase64 + `","mime_type":"image/png"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(fields.References); err != nil {
		t.Fatal(err)
	}
}

func TestParseJobPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path   string
		id     string
		cancel bool
		ok     bool
	}{
		{path: ClientPrefix + "/jobs/job_123", id: "job_123", ok: true},
		{path: ClientPrefix + "/jobs/job_123/cancel", id: "job_123", cancel: true, ok: true},
		{path: ClientPrefix + "/jobs", ok: false},
		{path: ClientPrefix + "/jobs/", ok: false},
		{path: ClientPrefix + "/jobs/job_123/other", ok: false},
		{path: ClientPrefix + "/jobs//cancel", ok: false},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			id, cancel, ok := parseJobPath(test.path)
			if id != test.id || cancel != test.cancel || ok != test.ok {
				t.Fatalf("parseJobPath() = %q, %t, %t; want %q, %t, %t", id, cancel, ok, test.id, test.cancel, test.ok)
			}
		})
	}
}

func TestRequestedDeliveryMapsStoredModes(t *testing.T) {
	t.Parallel()
	if got := requestedDelivery(intake.DeliveryURL); got != "url" {
		t.Fatalf("URL request = %q", got)
	}
	if got := requestedDelivery(intake.DeliveryBase64); got != "b64_json" {
		t.Fatalf("Base64 request = %q", got)
	}
	if got := requestedDelivery(intake.DeliveryAuto); got != "" {
		t.Fatalf("auto request = %q", got)
	}
}

func TestValidateEndpointOperationKeepsExplicitAliasesDirectional(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		path       string
		references int
		wantErr    bool
	}{
		{name: "generic generation", path: ClientPrefix, references: 0},
		{name: "generic edit", path: ClientPrefix, references: 1},
		{name: "generation alias", path: ClientPrefix + "/generations", references: 0},
		{name: "edit alias", path: ClientPrefix + "/edits", references: 1},
		{name: "variation alias", path: ClientPrefix + "/variations", references: 1},
		{name: "generation alias promotes references to edit", path: ClientPrefix + "/generations", references: 1, wantErr: false},
		{name: "edit alias requires references", path: ClientPrefix + "/edits", references: 0, wantErr: true},
		{name: "variation alias requires references", path: ClientPrefix + "/variations", references: 0, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateEndpointOperation(test.path, test.references); (err != nil) != test.wantErr {
				t.Fatalf("validateEndpointOperation(%q, %d) = %v; want error=%t", test.path, test.references, err, test.wantErr)
			}
		})
	}
}

func TestPlatformStreamRequestUsesNativeSemantics(t *testing.T) {
	t.Parallel()
	fields, err := decodeBody([]byte(`{"model":"gpt-image-2","prompt":"stream cat","stream":true,"output_format":"webp"}`))
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := buildCanonical(fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	if canonical.ImageSemantics == nil || *canonical.ImageSemantics != (media.ImageSemantics{}) {
		t.Fatalf("stream ImageSemantics = %+v, want empty native semantics", canonical.ImageSemantics)
	}
}

func TestMislabeledImageMIMEAutoCorrectsFromMagicBytes(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	jpegBytes := jpegBuf.Bytes()

	// 1. Multipart upload declaring image/png for JPEG bytes
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	_ = writer.WriteField("model", "gpt-image-2")
	_ = writer.WriteField("prompt", "edit photo")
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="image"; filename="image.png"`)
	header.Set("Content-Type", "image/png")
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(jpegBytes)
	_ = writer.Close()

	mpFields, err := decodeMultipart(multipart.NewReader(&form, writer.Boundary()), 8<<20, 16<<20)
	if err != nil {
		t.Fatalf("decodeMultipart() error = %v", err)
	}
	if len(mpFields.References) != 1 || mpFields.References[0].MediaType != "image/jpeg" {
		t.Fatalf("multipart reference MediaType = %+v, want image/jpeg", mpFields.References)
	}

	// 2. Data URL declaring data:image/png;base64,... for JPEG bytes (without padding)
	rawB64 := base64.RawStdEncoding.EncodeToString(jpegBytes)
	jsonFields, err := decodeBody([]byte(`{"model":"gpt-image-2","prompt":"edit","image":"data:image/png;base64,` + rawB64 + `"}`))
	if err != nil {
		t.Fatalf("decodeBody() error = %v", err)
	}
	if len(jsonFields.References) != 1 || jsonFields.References[0].MediaType != "image/jpeg" {
		t.Fatalf("data URL reference MediaType = %+v, want image/jpeg", jsonFields.References)
	}
}

func TestPlatformSVGAndGIFGenerationAndConstraints(t *testing.T) {
	t.Parallel()

	svgFields, err := decodeBody([]byte(`{"model":"gpt-image-2.6-sunburst","prompt":"minimal emblem","output_format":"SVG"}`))
	if err != nil {
		t.Fatalf("decodeBody(svg) error = %v", err)
	}
	svgReq, err := buildCanonical(svgFields, nil)
	if err != nil || svgReq.ImageContract == nil || svgReq.ImageContract.Output.MediaType == nil || *svgReq.ImageContract.Output.MediaType != "image/svg+xml" {
		t.Fatalf("buildCanonical(svg) = %+v, err=%v", svgReq, err)
	}
	projectedSVG, err := svgReq.ProjectImageProtocol("MEDIA2API", "gpt-image-2.6-sunburst")
	if err != nil || string(projectedSVG.ProviderOptions["output_format"]) != `"svg"` {
		t.Fatalf("ProjectImageProtocol(svg) = %+v, err=%v", projectedSVG.ProviderOptions, err)
	}

	gifFields, err := decodeBody([]byte(`{"model":"gpt-image-2.6-flare","prompt":"orbiting planet","output_format":"gif","frame_count":10,"frame_duration_ms":150}`))
	if err != nil {
		t.Fatalf("decodeBody(gif) error = %v", err)
	}
	gifReq, err := buildCanonical(gifFields, nil)
	if err != nil {
		t.Fatalf("buildCanonical(gif) error = %v", err)
	}
	projectedGIF, err := gifReq.ProjectImageProtocol("MEDIA2API", "gpt-image-2.6-flare")
	if err != nil || string(projectedGIF.ProviderOptions["output_format"]) != `"gif"` || string(projectedGIF.ProviderOptions["frame_count"]) != "10" || string(projectedGIF.ProviderOptions["frame_duration_ms"]) != "150" {
		t.Fatalf("ProjectImageProtocol(gif) = %+v, err=%v", projectedGIF.ProviderOptions, err)
	}

	for _, raw := range []string{
		`{"model":"gpt-image-2.6-sunburst","prompt":"x","output_format":"svg","n":2}`,
		`{"model":"gpt-image-2.6-sunburst","prompt":"x","output_format":"svg","image":"https://images.example.test/a.png"}`,
		`{"model":"gpt-image-2.6-flare","prompt":"x","output_format":"gif","image":"https://images.example.test/a.png"}`,
		`{"model":"gpt-image-2.6-flare","prompt":"x","output_format":"png","frame_count":8}`,
		`{"model":"gpt-image-2.6-flare","prompt":"x","output_format":"gif","frame_count":20}`,
		`{"model":"gpt-image-2.6-flare","prompt":"x","output_format":"gif","frame_duration_ms":10}`,
	} {
		if _, err := decodeBody([]byte(raw)); err == nil {
			t.Fatalf("decodeBody(%s) succeeded, want rejection", raw)
		}
	}
}
