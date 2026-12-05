package platformimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

const (
	// Protocol is a persisted compatibility identity. The public plugin name
	// and wire semantics are Media2API Images; changing this value would
	// orphan existing Client Keys and Jobs.
	Protocol        = "MEDIA2API"
	AdapterRevision = "media2api-images-client/v1"
	maxReferences   = 16
)

// firstNonEmpty returns the first non-blank value while preserving the
// caller's explicit precedence order. It is used for snake_case/camelCase
// aliases so an empty alias does not hide a populated one.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func identity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: Protocol, AdapterRevision: AdapterRevision}
}

type requestFields struct {
	Model             string
	Prompt            string
	Negative          string
	Count             int
	CountProvided     bool
	Size              string
	AspectRatio       string
	Resolution        string
	Response          string
	OutputFormat      string
	Quality           string
	Background        string
	Style             string
	Moderation        string
	InputFidelity     string
	User              string
	OutputCompression *int
	FrameCount        *int
	FrameDurationMs   *int
	PartialImages     *int
	Stream            bool
	References        []reference
	Mask              *reference
	Extras            *media.ProtocolExtras
}

type reference struct {
	Source    string
	Inline    []byte
	MediaType string
}

func decodeBody(raw []byte) (requestFields, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var values map[string]json.RawMessage
	if err := decoder.Decode(&values); err != nil {
		return requestFields{}, fmt.Errorf("request body must be a JSON object")
	}
	if values == nil {
		return requestFields{}, fmt.Errorf("request body must be a JSON object")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return requestFields{}, fmt.Errorf("request body contains trailing JSON")
	}
	return decodeValues(values, nil)
}

func decodeValues(values map[string]json.RawMessage, preloaded []reference, preloadedMask ...*reference) (requestFields, error) {
	if values == nil {
		return requestFields{}, fmt.Errorf("request body must be a JSON object")
	}
	// OpenAI Images requires the caller to select a model. The platform route
	// must not invent an image-pro (or any other) public model ID: model
	// routing is configured by the operator and the value is echoed unchanged
	// in the OpenAI-shaped response.
	values, extras, err := media.SplitProtocolParameters("MEDIA2API", values, platformRequestField)
	if err != nil {
		return requestFields{}, err
	}
	fields := requestFields{Count: 1, Extras: extras}
	fields.References = append(fields.References, preloaded...)
	if len(preloadedMask) > 0 && preloadedMask[0] != nil {
		maskCopy := *preloadedMask[0]
		fields.Mask = &maskCopy
	}
	readString := func(name string, target *string) error {
		if raw, ok := values[name]; ok {
			if err := json.Unmarshal(raw, target); err != nil {
				return fmt.Errorf("%s must be a string", name)
			}
		}
		return nil
	}
	for _, field := range []struct {
		name   string
		target *string
	}{
		{"model", &fields.Model}, {"prompt", &fields.Prompt}, {"negative_prompt", &fields.Negative},
		{"size", &fields.Size}, {"response_format", &fields.Response}, {"output_format", &fields.OutputFormat}, {"quality", &fields.Quality},
		{"background", &fields.Background}, {"style", &fields.Style}, {"moderation", &fields.Moderation},
		{"input_fidelity", &fields.InputFidelity}, {"user", &fields.User},
	} {
		if err := readString(field.name, field.target); err != nil {
			return requestFields{}, err
		}
	}
	// Keep the aliases used by Gemini-compatible callers and by img2api. The
	// snake_case spelling wins when it has a value; an empty spelling falls
	// back to the other alias. image_size is preferred over legacy resolution,
	// then imageSize, so one request has one deterministic geometry intent.
	var aspectRatio, aspectRatioCamel, resolution, imageSize, imageSizeCamel string
	for name, target := range map[string]*string{
		"aspect_ratio": &aspectRatio, "aspectRatio": &aspectRatioCamel,
		"resolution": &resolution, "image_size": &imageSize, "imageSize": &imageSizeCamel,
	} {
		if err := readString(name, target); err != nil {
			return requestFields{}, err
		}
	}
	fields.AspectRatio = firstNonEmpty(strings.TrimSpace(aspectRatio), strings.TrimSpace(aspectRatioCamel))
	fields.Resolution = firstNonEmpty(strings.TrimSpace(imageSize), strings.TrimSpace(resolution), strings.TrimSpace(imageSizeCamel))
	if raw, ok := values["n"]; ok {
		if err := json.Unmarshal(raw, &fields.Count); err != nil || fields.Count < 1 || fields.Count > 100 {
			return requestFields{}, fmt.Errorf("n must be an integer between 1 and 100")
		}
		fields.CountProvided = true
	}
	if raw, ok := values["output_compression"]; ok {
		var compression int
		if err := json.Unmarshal(raw, &compression); err != nil || compression < 0 || compression > 100 {
			return requestFields{}, fmt.Errorf("output_compression must be an integer between 0 and 100")
		}
		fields.OutputCompression = &compression
	}
	if raw, ok := values["frame_count"]; ok {
		var frameCount int
		if err := json.Unmarshal(raw, &frameCount); err != nil || frameCount < 2 || frameCount > 16 {
			return requestFields{}, fmt.Errorf("frame_count must be an integer between 2 and 16")
		}
		fields.FrameCount = &frameCount
	}
	if raw, ok := values["frame_duration_ms"]; ok {
		var frameDuration int
		if err := json.Unmarshal(raw, &frameDuration); err != nil || frameDuration < 20 || frameDuration > 2000 {
			return requestFields{}, fmt.Errorf("frame_duration_ms must be an integer between 20 and 2000")
		}
		fields.FrameDurationMs = &frameDuration
	}
	if raw, ok := values["stream"]; ok {
		if err := json.Unmarshal(raw, &fields.Stream); err != nil {
			return requestFields{}, fmt.Errorf("stream must be a boolean")
		}
	}
	if raw, ok := values["partial_images"]; ok {
		var partial int
		if err := json.Unmarshal(raw, &partial); err != nil || partial < 0 || partial > 3 {
			return requestFields{}, fmt.Errorf("partial_images must be an integer between 0 and 3")
		}
		if !fields.Stream {
			return requestFields{}, fmt.Errorf("partial_images requires stream=true")
		}
		fields.PartialImages = &partial
	}
	if fields.Stream && strings.EqualFold(strings.TrimSpace(fields.Response), "url") {
		return requestFields{}, fmt.Errorf("streaming image events return Base64 image data")
	}
	if raw, ok := values["mask"]; ok {
		if fields.Mask != nil {
			return requestFields{}, fmt.Errorf("duplicate mask field")
		}
		maskRef, err := decodeReference(raw)
		if err != nil {
			return requestFields{}, fmt.Errorf("mask: %w", err)
		}
		if len(maskRef.Inline) > 0 && maskRef.MediaType != "image/png" {
			return requestFields{}, fmt.Errorf("mask must be a PNG image")
		}
		if maskRef.Source != "" && maskRef.MediaType != "" && maskRef.MediaType != "image/png" {
			return requestFields{}, fmt.Errorf("mask must be a PNG image")
		}
		fields.Mask = &maskRef
	}
	for _, key := range []string{"images", "images[]", "reference_images", "reference_images[]", "input_images", "input_images[]", "input_image", "input_image[]", "image_url", "image_url[]"} {
		if raw, ok := values[key]; ok {
			refs, err := decodeReferences(raw)
			if err != nil {
				return requestFields{}, fmt.Errorf("%s: %w", key, err)
			}
			fields.References = append(fields.References, refs...)
		}
	}
	for _, key := range []string{"image", "image[]"} {
		if raw, ok := values[key]; ok {
			refs, err := decodeReferences(raw)
			if err != nil {
				return requestFields{}, fmt.Errorf("%s: %w", key, err)
			}
			fields.References = append(fields.References, refs...)
		}
	}
	if len(fields.References) > maxReferences {
		return requestFields{}, fmt.Errorf("at most %d reference images are supported", maxReferences)
	}
	if fields.Mask != nil && len(fields.References) == 0 {
		return requestFields{}, fmt.Errorf("mask requires at least one reference image")
	}
	if strings.TrimSpace(fields.Prompt) == "" && len(fields.References) == 0 {
		return requestFields{}, fmt.Errorf("prompt or reference image is required")
	}
	if fields.Model = strings.TrimSpace(fields.Model); fields.Model == "" {
		return requestFields{}, fmt.Errorf("model must not be empty")
	}
	switch trimmedSize := strings.TrimSpace(fields.Size); {
	case strings.EqualFold(trimmedSize, "auto"):
		fields.Size = ""
	case strings.EqualFold(trimmedSize, "512"), strings.EqualFold(trimmedSize, "1K"), strings.EqualFold(trimmedSize, "2K"), strings.EqualFold(trimmedSize, "4K"):
		if strings.TrimSpace(fields.Resolution) == "" {
			fields.Resolution = strings.ToUpper(trimmedSize)
		}
		fields.Size = ""
	case strings.Contains(trimmedSize, ":") && !strings.ContainsAny(strings.ToLower(trimmedSize), "x*×"):
		if strings.TrimSpace(fields.AspectRatio) == "" {
			fields.AspectRatio = trimmedSize
		}
		fields.Size = ""
	}
	if strings.EqualFold(strings.TrimSpace(fields.AspectRatio), "auto") {
		fields.AspectRatio = ""
	}
	if strings.EqualFold(strings.TrimSpace(fields.Resolution), "auto") {
		fields.Resolution = ""
	}
	if fields.OutputFormat != "" {
		fields.OutputFormat = strings.ToLower(strings.TrimSpace(fields.OutputFormat))
		if fields.OutputFormat == "jpg" {
			fields.OutputFormat = "jpeg"
		}
		switch fields.OutputFormat {
		case "png", "jpeg", "webp", "svg", "gif":
		default:
			return requestFields{}, fmt.Errorf("output_format must be png, jpeg, webp, svg, or gif")
		}
		if (fields.OutputFormat == "svg" || fields.OutputFormat == "gif") && (len(fields.References) > 0 || fields.Mask != nil) {
			return requestFields{}, fmt.Errorf("output_format %s is supported only for generation without reference images", fields.OutputFormat)
		}
		if fields.OutputFormat == "svg" {
			if fields.Count != 1 {
				return requestFields{}, fmt.Errorf("output_format svg requires n=1")
			}
			if fields.Stream {
				return requestFields{}, fmt.Errorf("output_format svg does not support stream=true")
			}
			if fields.OutputCompression != nil {
				return requestFields{}, fmt.Errorf("output_compression is not supported when output_format is svg")
			}
		}
		if fields.OutputFormat == "gif" {
			if fields.Stream {
				return requestFields{}, fmt.Errorf("output_format gif does not support stream=true")
			}
			if fields.OutputCompression != nil {
				return requestFields{}, fmt.Errorf("output_compression is not supported when output_format is gif")
			}
		}
	}
	if fields.FrameCount != nil && fields.OutputFormat != "gif" {
		return requestFields{}, fmt.Errorf("frame_count requires output_format=gif")
	}
	if fields.FrameDurationMs != nil && fields.OutputFormat != "gif" {
		return requestFields{}, fmt.Errorf("frame_duration_ms requires output_format=gif")
	}
	if fields.Background != "" {
		fields.Background = strings.ToLower(strings.TrimSpace(fields.Background))
		if fields.Background != "auto" && fields.Background != "transparent" && fields.Background != "opaque" {
			return requestFields{}, fmt.Errorf("background must be auto, transparent, or opaque")
		}
	}
	if fields.Style != "" {
		fields.Style = strings.ToLower(strings.TrimSpace(fields.Style))
		if fields.Style != "natural" && fields.Style != "vivid" {
			return requestFields{}, fmt.Errorf("style must be natural or vivid")
		}
	}
	if fields.Moderation != "" {
		fields.Moderation = strings.ToLower(strings.TrimSpace(fields.Moderation))
		if fields.Moderation != "auto" && fields.Moderation != "low" {
			return requestFields{}, fmt.Errorf("moderation must be auto or low")
		}
	}
	if fields.InputFidelity != "" {
		fields.InputFidelity = strings.ToLower(strings.TrimSpace(fields.InputFidelity))
		if fields.InputFidelity != "low" && fields.InputFidelity != "high" {
			return requestFields{}, fmt.Errorf("input_fidelity must be low or high")
		}
	}
	return fields, nil
}

func decodeReferences(raw json.RawMessage) ([]reference, error) {
	var values []json.RawMessage
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, fmt.Errorf("must be an array")
		}
	} else {
		values = []json.RawMessage{raw}
	}
	refs := make([]reference, 0, len(values))
	for _, value := range values {
		ref, err := decodeReference(value)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func decodeReference(raw json.RawMessage) (reference, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return parseReferenceString(text, "")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return reference{}, fmt.Errorf("reference image must be a URL, data URL, or object")
	}
	var mediaType string
	if rawValue, ok := object["mime_type"]; ok {
		if err := json.Unmarshal(rawValue, &mediaType); err != nil {
			return reference{}, fmt.Errorf("mime_type must be a string")
		}
		mediaType = normalizeImageType(mediaType)
		if mediaType == "" {
			return reference{}, fmt.Errorf("mime_type must be a supported image MIME type")
		}
	}
	for _, key := range []string{"url", "image_url"} {
		rawValue, ok := object[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(rawValue, &value); err != nil {
			// OpenAI clients sometimes wrap image_url as {"url":"..."}.
			var nested map[string]json.RawMessage
			if json.Unmarshal(rawValue, &nested) == nil {
				if nestedValue, exists := nested["url"]; exists && json.Unmarshal(nestedValue, &value) == nil {
					return parseReferenceString(value, mediaType)
				}
			}
			return reference{}, fmt.Errorf("reference %s must be a string or object with url", key)
		}
		return parseReferenceString(value, mediaType)
	}
	for _, key := range []string{"b64_json", "base64", "data"} {
		if rawValue, ok := object[key]; ok {
			var encoded string
			if err := json.Unmarshal(rawValue, &encoded); err != nil {
				return reference{}, fmt.Errorf("reference %s must be a string", key)
			}
			return parseBase64String(encoded, mediaType)
		}
	}
	return reference{}, fmt.Errorf("reference image must contain url or base64 data")
}

func parseReferenceString(value, declaredType string) (reference, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return reference{}, fmt.Errorf("reference image must not be empty")
	}
	if strings.HasPrefix(strings.ToLower(value), "data:") {
		return decodeDataURL(value, declaredType)
	}
	parsed, err := url.ParseRequestURI(value)
	if err == nil && parsed != nil && strings.EqualFold(parsed.Scheme, "https") && parsed.Host != "" && parsed.User == nil && parsed.Fragment == "" && parsed.Opaque == "" {
		return reference{Source: value, MediaType: normalizeImageType(declaredType)}, nil
	}
	return parseBase64String(value, declaredType)
}

func decodeFlexibleBase64(encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, fmt.Errorf("empty base64")
	}
	if data, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(data) > 0 {
		return data, nil
	}
	if data, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(data) > 0 {
		return data, nil
	}
	return nil, fmt.Errorf("invalid base64")
}

func parseBase64String(value, declaredType string) (reference, error) {
	data, err := decodeFlexibleBase64(value)
	if err != nil {
		return reference{}, fmt.Errorf("reference image must be an HTTPS URL, data URL, or Base64 image")
	}
	mediaType := normalizeImageType(http.DetectContentType(data))
	if mediaType == "" {
		mediaType = normalizeImageType(declaredType)
	}
	if mediaType == "" {
		return reference{}, fmt.Errorf("reference Base64 data is not a supported image")
	}
	return reference{Inline: data, MediaType: mediaType}, nil
}

func decodeDataURL(value, declaredType string) (reference, error) {
	// parseReferenceString accepts the scheme case-insensitively. Remove the
	// five-byte scheme by position so DATA:, Data:, and data: behave alike.
	if len(value) < len("data:") || !strings.EqualFold(value[:len("data:")], "data:") {
		return reference{}, fmt.Errorf("reference data URL must use the data scheme")
	}
	header, encoded, ok := strings.Cut(value[len("data:"):], ",")
	if !ok || !strings.HasSuffix(strings.ToLower(header), ";base64") {
		return reference{}, fmt.Errorf("reference data URL must use Base64")
	}
	mediaType := strings.TrimSpace(header[:len(header)-len(";base64")])
	if mediaType == "" {
		mediaType = declaredType
	}
	mediaType = normalizeImageType(mediaType)
	if mediaType == "" {
		return reference{}, fmt.Errorf("reference Base64 requires an image MIME type")
	}
	data, err := decodeFlexibleBase64(encoded)
	if err != nil {
		return reference{}, fmt.Errorf("reference Base64 data is invalid")
	}
	if detected := normalizeImageType(http.DetectContentType(data)); detected != "" {
		mediaType = detected
	}
	return reference{Inline: data, MediaType: mediaType}, nil
}

func normalizeImageType(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	parsed, _, err := mime.ParseMediaType(value)
	if err == nil {
		value = parsed
	}
	canonical, err := artifact.CanonicalImageMediaType(value)
	if err != nil {
		return ""
	}
	return canonical
}

func buildCanonical(fields requestFields, refs []media.ArtifactReference, maskRefs ...*media.ArtifactReference) (media.Request, error) {
	var mask *media.ArtifactReference
	if len(maskRefs) > 0 && maskRefs[0] != nil {
		maskCopy := *maskRefs[0]
		mask = &maskCopy
	}
	operation := media.OperationGenerate
	if len(refs) > 0 {
		operation = media.OperationEdit
	}
	if mask != nil && len(refs) == 0 {
		return media.Request{}, fmt.Errorf("mask requires at least one reference image")
	}
	count := fields.Count
	countIntent := ic.Count{Mode: "auto"}
	if fields.CountProvided {
		countIntent = ic.Count{Mode: "exact", Value: &count}
	}
	c := ic.Request{SchemaVersion: ic.RequestVersion, Kind: "image", Operation: string(operation), Model: fields.Model,
		Messages: []ic.Message{{Role: "user", Parts: []ic.Part{}}}, Output: ic.Output{Count: countIntent}}
	if fields.Prompt != "" {
		prompt := fields.Prompt
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "text", Text: &prompt})
	}
	for index, ref := range refs {
		assetID := "asset-" + strconv.Itoa(index)
		bindingID := "binding-" + strconv.Itoa(index)
		mediaType := ref.MediaType
		if mediaType == "" {
			mediaType = "image/unknown"
		}
		c.Assets = append(c.Assets, ic.Asset{ID: assetID, Source: ic.AssetSource{Kind: "artifact", ArtifactID: ref.ArtifactID}, MediaType: mediaType})
		c.Bindings = append(c.Bindings, ic.Binding{ID: bindingID, AssetID: assetID, Role: "source"})
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "image", BindingID: bindingID})
	}
	if mask != nil {
		maskMediaType := mask.MediaType
		if maskMediaType == "" {
			maskMediaType = "image/png"
		}
		c.Assets = append(c.Assets, ic.Asset{ID: "asset-mask", Source: ic.AssetSource{Kind: "artifact", ArtifactID: mask.ArtifactID}, MediaType: maskMediaType})
		c.Bindings = append(c.Bindings, ic.Binding{
			ID:              "binding-mask",
			AssetID:         "asset-mask",
			Role:            "mask",
			TargetBindingID: "binding-0",
			Mask:            &ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"},
		})
	}
	if fields.Negative != "" || fields.Quality != "" {
		generation := &ic.Generation{}
		if fields.Negative != "" {
			generation.NegativePrompt = &fields.Negative
		}
		if fields.Quality != "" {
			generation.Quality = &ic.ProfileValue{Profile: "openai.images.quality", Version: "1.0.0", Value: fields.Quality}
		}
		c.Generation = generation
	}
	if fields.OutputFormat != "" {
		mediaType := "image/" + fields.OutputFormat
		if fields.OutputFormat == "svg" {
			mediaType = artifact.SVGMediaType
		}
		c.Output.MediaType = &mediaType
	}
	if fields.Background != "" {
		background := fields.Background
		c.Output.Background = &background
	}
	options := map[string]json.RawMessage{}
	addOption := func(name, value string) {
		if value == "" {
			return
		}
		encoded, _ := json.Marshal(value)
		options[name] = encoded
	}
	// These are official OpenAI Images controls that do not have a portable
	// core field in the image IR. Keep them in the registered OpenAI extension
	// so an OpenAI upstream can receive the exact value; target projection may
	// omit them when the selected provider has no equivalent.
	addOption("style", fields.Style)
	addOption("moderation", fields.Moderation)
	addOption("input_fidelity", fields.InputFidelity)
	addOption("user", fields.User)
	if fields.OutputCompression != nil {
		encoded, _ := json.Marshal(*fields.OutputCompression)
		options["output_compression"] = encoded
	}
	if fields.FrameCount != nil {
		encoded, _ := json.Marshal(*fields.FrameCount)
		options["frame_count"] = encoded
	}
	if fields.FrameDurationMs != nil {
		encoded, _ := json.Marshal(*fields.FrameDurationMs)
		options["frame_duration_ms"] = encoded
	}
	if len(options) > 0 {
		c.Extensions = append(c.Extensions, ic.Extension{Namespace: "media2api.openai.options", Version: "1.0.0", Value: mustJSON(options)})
	}
	geometry, err := normalizeGeometry(fields.Size, fields.AspectRatio, fields.Resolution)
	if err != nil {
		return media.Request{}, err
	}
	c.Output.Geometry = geometry
	if strings.TrimSpace(fields.Size) != "" {
		source := "/size"
		c.Provenance = append(c.Provenance,
			ic.FieldOrigin{Path: "/output/geometry/original_pixels", Origin: "explicit", SourcePath: &source},
			ic.FieldOrigin{Path: "/output/geometry/ratio_label", Origin: "derived", Rule: "media2api.image.geometry/1.0.0:nearest-ratio"},
			ic.FieldOrigin{Path: "/output/geometry/resolution", Origin: "derived", Rule: "media2api.image.geometry/1.0.0:nearest-area"},
		)
	} else {
		if strings.TrimSpace(fields.AspectRatio) != "" {
			source := "/aspect_ratio"
			c.Provenance = append(c.Provenance, ic.FieldOrigin{Path: "/output/geometry/ratio_label", Origin: "explicit", SourcePath: &source})
		}
		if strings.TrimSpace(fields.Resolution) != "" {
			source := "/resolution"
			c.Provenance = append(c.Provenance, ic.FieldOrigin{Path: "/output/geometry/resolution", Origin: "explicit", SourcePath: &source})
		}
	}
	canonical, err := media.RequestFromImageContract(c)
	if err != nil {
		return media.Request{}, err
	}
	canonical.RestoreInputMetadata(media.Request{Inputs: refs, Mask: mask})
	canonical.ExtraParameters = fields.Extras.Clone()
	if fields.Stream {
		projected, err := canonical.ProjectImageProtocol("MEDIA2API", fields.Model)
		if err != nil {
			return media.Request{}, err
		}
		projected.PublicModelID = fields.Model
		projected.ImageContract = nil
		projected.ImageCodecRevision = ""
		projected.CountExplicit = fields.CountProvided
		projected.ExtraParameters = fields.Extras.Clone()
		native := map[string]any{"stream": true}
		if fields.PartialImages != nil {
			native["partial_images"] = *fields.PartialImages
		}
		if len(refs) > 0 {
			images := make([]map[string]any, len(refs))
			for i := range refs {
				images[i] = map[string]any{"artifact_index": i}
			}
			native["images"] = images
		}
		if mask != nil {
			native["mask"] = map[string]any{"artifact_mask": true}
		}
		encoded, _ := json.Marshal(native)
		projected.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: encoded, Stream: true}
		canonical = projected
	}
	semantics := canonical.DownstreamImageSemantics("MEDIA2API")
	canonical.ImageSemantics = &semantics
	if fields.Response != "" {
		delivery, err := ResolveDelivery(DeliveryPolicyRequest, fields.Response)
		if err != nil {
			return media.Request{}, err
		}
		canonical.RequestedDelivery = strings.ToUpper(string(delivery))
	}
	return canonical, nil
}

func platformRequestField(name string) bool {
	switch name {
	case "model", "prompt", "n", "negative_prompt", "size", "aspect_ratio", "aspectRatio", "resolution", "image_size", "imageSize", "response_format", "output_format", "quality", "background", "style", "moderation", "input_fidelity", "user", "output_compression", "frame_count", "frame_duration_ms", "stream", "partial_images", "mask",
		"images", "images[]", "reference_images", "reference_images[]", "input_images", "input_images[]", "input_image", "input_image[]", "image_url", "image_url[]", "image", "image[]":
		return true
	default:
		return false
	}
}

func mustJSON(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func normalizeGeometry(size, ratio, resolution string) (*ic.Geometry, error) {
	if strings.TrimSpace(size) != "" {
		width, height, err := parseSize(size)
		if err != nil {
			return nil, fmt.Errorf("size: %w", err)
		}
		geometry, err := ic.ApproximateGeometry(ic.Pixels{Width: int64(width), Height: int64(height)})
		if err != nil {
			return nil, err
		}
		source := "/size"
		geometry.OriginalPixels = &ic.Pixels{Width: int64(width), Height: int64(height)}
		return geometryWithProvenance(geometry, source), nil
	}
	// Keep the official OpenAI Images omission semantics. If the caller does
	// not provide size, aspect_ratio, or a resolution tier, the selected
	// upstream decides its own default. The platform protocol only translates
	// an explicitly supplied geometry constraint.
	if strings.TrimSpace(ratio) == "" && strings.TrimSpace(resolution) == "" {
		return nil, nil
	}
	ratio = strings.TrimSpace(ratio)
	resolution = strings.ToUpper(strings.TrimSpace(resolution))
	geometry := &ic.Geometry{Mode: "constrained"}
	if ratio != "" {
		geometry.RatioLabel = ic.GeometryProfileValue(ratio)
	}
	if resolution != "" {
		geometry.Resolution = ic.GeometryProfileValue(resolution)
	}
	if _, err := ic.PreferredGeometryPixels(geometry); err != nil {
		return nil, fmt.Errorf("aspect_ratio/resolution: %w", err)
	}
	return geometry, nil
}

func geometryWithProvenance(geometry *ic.Geometry, source string) *ic.Geometry {
	// The contract keeps the normalized profile as its authority while recording
	// how an approximate value was obtained. Callers append these entries after
	// the geometry is placed on the request so JSON round trips retain the
	// original input path and the two deterministic platform rules.
	_ = source
	return geometry
}

func parseSize(value string) (int, int, error) {
	normalized := strings.NewReplacer("*", "x", "×", "x").Replace(strings.ToLower(strings.TrimSpace(value)))
	widthText, heightText, ok := strings.Cut(normalized, "x")
	if !ok || strings.Contains(heightText, "x") {
		return 0, 0, fmt.Errorf("must be WIDTHxHEIGHT")
	}
	width, errW := strconv.Atoi(strings.TrimSpace(widthText))
	height, errH := strconv.Atoi(strings.TrimSpace(heightText))
	if errW != nil || errH != nil || width < 1 || height < 1 || width > 2147483647 || height > 2147483647 {
		return 0, 0, fmt.Errorf("must contain positive 32-bit dimensions")
	}
	return width, height, nil
}

func materializeReferences(ctx context.Context, ingress artifactingress.Manager, principal intake.AuthenticatedClient, refs []reference, mask *reference, scope, key string, maxArtifact, maxTotal int64) ([]media.ArtifactReference, *media.ArtifactReference, []intake.InputPreparationRequest, error) {
	if len(refs) == 0 && mask == nil {
		return nil, nil, nil, nil
	}
	if maxArtifact < 1 {
		maxArtifact = 50 << 20
	}
	if maxTotal < maxArtifact {
		maxTotal = 128 << 20
	}
	inputs := make([]media.ArtifactReference, len(refs))
	var preparations []intake.InputPreparationRequest
	remaining := maxTotal
	for index, ref := range refs {
		placeholder := fmt.Sprintf("platform-image-%d", index)
		if len(ref.Inline) > 0 {
			if ingress == nil {
				return nil, nil, nil, fmt.Errorf("reference image storage is unavailable")
			}
			if int64(len(ref.Inline)) > maxArtifact || int64(len(ref.Inline)) > remaining {
				return nil, nil, nil, &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Message: "Reference image exceeds the byte limit"}
			}
			payload, _ := json.Marshal([]any{scope, key, "input", index, ref.MediaType})
			digest := sha256.Sum256(payload)
			idempotency := "platform-inline-" + fmt.Sprintf("%x", digest)
			materialized, err := artifactingress.MaterializeInline(ctx, ingress, principal, artifactingress.CreateCommand{IdempotencyScope: scope + "#inline-v1", IdempotencyKey: idempotency, Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: ref.MediaType}, ref.Inline)
			if err != nil {
				return nil, nil, nil, err
			}
			materialized.SourceFormat = "BASE64"
			inputs[index] = materialized
			remaining -= int64(len(ref.Inline))
			continue
		}
		preparation := intake.InputPreparationRequest{PlaceholderArtifactID: placeholder, SourceURL: ref.Source, DeclaredMediaType: ref.MediaType, Role: intake.InputPreparationRoleInput, Position: index}
		if err := preparation.Validate(); err != nil {
			return nil, nil, nil, err
		}
		inputs[index] = media.ArtifactReference{ArtifactID: placeholder, MediaType: ref.MediaType, SourceFormat: "URL"}
		preparations = append(preparations, preparation)
	}
	var materializedMask *media.ArtifactReference
	if mask != nil {
		placeholder := "platform-mask-0"
		if len(mask.Inline) > 0 {
			if ingress == nil {
				return nil, nil, nil, fmt.Errorf("reference image storage is unavailable")
			}
			maskLimit := min(maxArtifact, int64(4<<20))
			if int64(len(mask.Inline)) > maskLimit || int64(len(mask.Inline)) > remaining {
				return nil, nil, nil, &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Message: "Mask image exceeds the byte limit"}
			}
			payload, _ := json.Marshal([]any{scope, key, "mask", 0, mask.MediaType})
			digest := sha256.Sum256(payload)
			idempotency := "platform-inline-" + fmt.Sprintf("%x", digest)
			materialized, err := artifactingress.MaterializeInline(ctx, ingress, principal, artifactingress.CreateCommand{IdempotencyScope: scope + "#inline-v1", IdempotencyKey: idempotency, Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: mask.MediaType}, mask.Inline)
			if err != nil {
				return nil, nil, nil, err
			}
			materialized.SourceFormat = "BASE64"
			materializedMask = &materialized
		} else {
			declared := mask.MediaType
			if declared == "" {
				declared = "image/png"
			}
			preparation := intake.InputPreparationRequest{PlaceholderArtifactID: placeholder, SourceURL: mask.Source, DeclaredMediaType: declared, Role: intake.InputPreparationRoleMask, Position: 0}
			if err := preparation.Validate(); err != nil {
				return nil, nil, nil, err
			}
			ref := media.ArtifactReference{ArtifactID: placeholder, MediaType: declared, SourceFormat: "URL"}
			materializedMask = &ref
			preparations = append(preparations, preparation)
		}
	}
	return inputs, materializedMask, preparations, nil
}
