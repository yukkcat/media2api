package media

// This bridge is shared by protocol admission, route planning and execution.
// The contract is frozen at admission. The legacy fields remain an admission /
// admission projection; provider encoders must project from the frozen contract.
import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

const imageCodecVersion = "1.0.0"
const ImageCodecRevision = "image-codecs/0.3.0"

// Historical contracts retain exact geometry semantics and their frozen codec.
func SupportsImageCodec(revision string, contract *ic.Request) bool {
	switch revision {
	case ImageCodecRevision, "image-codecs/0.2.0":
		return true
	case "image-codecs/0.1.0":
		return contract != nil && !ic.IsPlatformGeometry(contract.Output.Geometry) && (contract.Output.Geometry == nil || contract.Output.Geometry.OriginalPixels == nil)
	default:
		return false
	}
}

const openAIOptions = "media2api.openai.options"
const geminiOptions = "media2api.gemini.options"
const geminiPart = "media2api.gemini.part"
const geminiProfile = "google.gemini.image-config"
const unifiedAsyncQualityProfile = "media2api.unified_async.quality"

var errImageMediaTypeUnavailable = errors.New("input image media type is not available")

var imageValidator = ic.BuiltinValidator

func ValidateImageRequest(r ic.Request) error            { return imageValidator().ValidateRequest(r) }
func ValidateImageResult(r ic.Result) error              { return imageValidator().ValidateResult(r) }
func DecodeImageRequest(data []byte) (ic.Request, error) { return imageValidator().DecodeRequest(data) }

func DecodeImageRequestBounded(data []byte, maxBytes int) (ic.Request, error) {
	return imageValidator().DecodeRequestBounded(data, maxBytes)
}

func CloneImageRequest(r *ic.Request) *ic.Request {
	if r == nil {
		return nil
	}
	data, _ := json.Marshal(r)
	var copy ic.Request
	_ = json.Unmarshal(data, &copy)
	return &copy
}
func CloneImageResult(r *ic.Result) *ic.Result {
	if r == nil {
		return nil
	}
	data, _ := json.Marshal(r)
	var copy ic.Result
	_ = json.Unmarshal(data, &copy)
	return &copy
}

// BindImageContract upgrades new, representable built-in requests. OpenAI and
// Gemini decode their native envelopes; Unified Async already exposes the
// canonical fields directly. Streaming, opaque provider file IDs and tool
// payloads retain the existing native path; they are never flattened or
// permitted across protocols by this bridge.
func (r *Request) BindImageContract(protocol string) error {
	if r.ImageContract != nil || r.Kind != KindImage || (protocol != "OPENAI" && protocol != "GEMINI" && protocol != "UNIFIED_ASYNC") {
		return nil
	}
	if r.NativeRequest != nil && r.NativeRequest.Stream {
		return nil
	}
	var c ic.Request
	var err error
	if protocol == "UNIFIED_ASYNC" {
		c, err = decodeUnifiedAsyncImage(*r)
	} else if protocol == "GEMINI" && r.NativeRequest != nil {
		c, err = decodeGeminiImage(*r)
	} else if protocol == "OPENAI" {
		input := *r
		if r.NativeRequest != nil {
			var native struct {
				Images []struct {
					ArtifactIndex *int `json:"artifact_index"`
				} `json:"images"`
				Mask *struct {
					ArtifactMask bool `json:"artifact_mask"`
				} `json:"mask"`
			}
			decoder := json.NewDecoder(bytes.NewReader(r.NativeRequest.Body))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&native) != nil || len(native.Images) == 0 {
				return nil
			}
			input.Inputs = nil
			for _, ref := range native.Images {
				if ref.ArtifactIndex == nil || *ref.ArtifactIndex < 0 || *ref.ArtifactIndex >= len(r.Inputs) {
					return nil
				}
				input.Inputs = append(input.Inputs, r.Inputs[*ref.ArtifactIndex])
			}
			if native.Mask != nil && (!native.Mask.ArtifactMask || r.Mask == nil) {
				return nil
			}
		}
		c, err = decodeOpenAIImage(input)
	} else {
		return nil
	}
	if err != nil {
		if protocol == "UNIFIED_ASYNC" && !errors.Is(err, errImageMediaTypeUnavailable) {
			return fmt.Errorf("image intermediate request: %w", err)
		}
		return nil
	} // Unsupported native shape stays on its native path.
	if err := ValidateImageRequest(c); err != nil {
		return fmt.Errorf("image intermediate request: %w", err)
	}
	r.ImageContract = &c
	r.ImageCodecRevision = ImageCodecRevision
	return nil
}

func baseImageRequest(r Request) ic.Request {
	return ic.Request{SchemaVersion: ic.RequestVersion, Kind: "image", Operation: string(r.Operation), Model: r.PublicModelID, Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
}

func imageExtension(name string, value any) ic.Extension {
	b, _ := json.Marshal(value)
	return ic.Extension{Namespace: name, Version: imageCodecVersion, Value: b}
}

func addImageAsset(c *ic.Request, ref ArtifactReference, mime string, mask bool) (string, error) {
	if ref.MediaType != "" {
		mime = ref.MediaType
	}
	if mime == "" {
		return "", errImageMediaTypeUnavailable
	}
	if !strings.HasPrefix(mime, "image/") {
		return "", fmt.Errorf("input Artifact media type is not an image")
	}
	id := fmt.Sprintf("asset-%d", len(c.Assets))
	binding := fmt.Sprintf("binding-%d", len(c.Bindings))
	c.Assets = append(c.Assets, ic.Asset{ID: id, Source: ic.AssetSource{Kind: "artifact", ArtifactID: ref.ArtifactID}, MediaType: mime})
	b := ic.Binding{ID: binding, AssetID: id, Role: "source"}
	if mask {
		b.Role = "mask"
		b.TargetBindingID = c.Bindings[0].ID
		b.Mask = &ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}
	}
	c.Bindings = append(c.Bindings, b)
	return binding, nil
}

func decodeOpenAIImage(r Request) (ic.Request, error) {
	c := baseImageRequest(r)
	if r.Output.DurationSeconds != 0 || (r.Output.Width > 0) != (r.Output.Height > 0) || (r.Output.AspectRatio != "" && r.Output.Width == 0) {
		return c, fmt.Errorf("legacy fields do not form an OpenAI image request")
	}
	if r.CountExplicit {
		count := r.Output.Count
		c.Output.Count = ic.Count{Mode: "exact", Value: &count}
	}
	c.Messages = []ic.Message{{Role: "user", Parts: []ic.Part{{Type: "text", Text: &r.Prompt}}}}
	for _, ref := range r.Inputs {
		id, err := addImageAsset(&c, ref, "", false)
		if err != nil {
			return c, err
		}
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "image", BindingID: id})
	}
	if r.Mask != nil {
		if len(c.Bindings) == 0 {
			return c, fmt.Errorf("mask requires a source")
		}
		if _, err := addImageAsset(&c, *r.Mask, "", true); err != nil {
			return c, err
		}
	}
	if r.Output.Width > 0 && r.Output.Height > 0 {
		var err error
		c.Output.Geometry, err = ic.ApproximateGeometry(ic.Pixels{Width: int64(r.Output.Width), Height: int64(r.Output.Height)})
		if err != nil {
			return c, err
		}
		source := "/size"
		c.Provenance = append(c.Provenance, ic.FieldOrigin{Path: "/output/geometry/original_pixels", Origin: "explicit", SourcePath: &source},
			ic.FieldOrigin{Path: "/output/geometry/ratio_label", Origin: "derived", Rule: "media2api.image.geometry/1.0.0:nearest-ratio"},
			ic.FieldOrigin{Path: "/output/geometry/resolution", Origin: "derived", Rule: "media2api.image.geometry/1.0.0:nearest-area"})
	}
	if r.Output.Quality != "" {
		c.Generation = &ic.Generation{Quality: &ic.ProfileValue{Profile: "openai.images.quality", Version: imageCodecVersion, Value: r.Output.Quality}}
	}
	if r.NegativePrompt != "" {
		return c, fmt.Errorf("OpenAI image negative prompt is unsupported")
	}
	opts := map[string]json.RawMessage{}
	for k, v := range r.ProviderOptions {
		switch k {
		case "background":
			var s string
			if json.Unmarshal(v, &s) != nil {
				return c, fmt.Errorf("invalid background")
			}
			c.Output.Background = &s
		case "output_format":
			var s string
			if json.Unmarshal(v, &s) != nil {
				return c, fmt.Errorf("invalid format")
			}
			s = "image/" + s
			c.Output.MediaType = &s
		default:
			opts[k] = v
		}
	}
	if len(opts) > 0 {
		c.Extensions = []ic.Extension{imageExtension(openAIOptions, opts)}
	}
	return c, nil
}

// decodeUnifiedAsyncImage maps the already canonical Unified Async image
// fields into the shared contract. Provider options intentionally remain on
// Request: they are model-scoped extensions, not cross-provider semantics.
func decodeUnifiedAsyncImage(r Request) (ic.Request, error) {
	c := baseImageRequest(r)
	if r.CountExplicit {
		count := r.Output.Count
		if count == 0 {
			count = 1
		}
		c.Output.Count = ic.Count{Mode: "exact", Value: &count}
	}
	c.Messages = []ic.Message{{Role: "user"}}
	if r.Prompt != "" {
		text := r.Prompt
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "text", Text: &text})
	}
	for _, ref := range r.Inputs {
		id, err := addImageAsset(&c, ref, "", false)
		if err != nil {
			return c, err
		}
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "image", BindingID: id})
	}
	if r.Mask != nil {
		if len(c.Bindings) == 0 {
			return c, fmt.Errorf("mask requires a source")
		}
		if _, err := addImageAsset(&c, *r.Mask, "", true); err != nil {
			return c, err
		}
	}
	if r.Output.DurationSeconds != 0 {
		return c, fmt.Errorf("Unified Async image requests cannot include a video duration")
	}
	if r.Output.Width > 0 || r.Output.Height > 0 {
		if r.Output.Width <= 0 || r.Output.Height <= 0 {
			return c, fmt.Errorf("output dimensions require width and height")
		}
		if r.Output.Width > 2147483647 || r.Output.Height > 2147483647 {
			return c, fmt.Errorf("output dimensions exceed the image contract limit")
		}
		c.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: int64(r.Output.Width), Height: int64(r.Output.Height)}}
	}
	if r.Output.AspectRatio != "" {
		ratio, err := parseImageRatio(r.Output.AspectRatio)
		if err != nil {
			return c, err
		}
		if c.Output.Geometry == nil {
			c.Output.Geometry = &ic.Geometry{Mode: "constrained"}
		}
		if pixels := c.Output.Geometry.Pixels; pixels != nil && pixels.Width*ratio.Height != pixels.Height*ratio.Width {
			return c, fmt.Errorf("output aspect ratio conflicts with dimensions")
		}
		c.Output.Geometry.AspectRatio = &ratio
	}
	if r.NegativePrompt != "" || r.Output.Quality != "" {
		generation := &ic.Generation{}
		if r.NegativePrompt != "" {
			negative := r.NegativePrompt
			generation.NegativePrompt = &negative
		}
		if r.Output.Quality != "" {
			generation.Quality = &ic.ProfileValue{Profile: unifiedAsyncQualityProfile, Version: imageCodecVersion, Value: r.Output.Quality}
		}
		c.Generation = generation
	}
	return c, nil
}

func parseImageRatio(value string) (ic.Ratio, error) {
	leftText, rightText, found := strings.Cut(strings.TrimSpace(value), ":")
	if !found || strings.Contains(rightText, ":") {
		return ic.Ratio{}, fmt.Errorf("output aspect ratio must use width:height")
	}
	left, leftErr := strconv.ParseInt(strings.TrimSpace(leftText), 10, 64)
	right, rightErr := strconv.ParseInt(strings.TrimSpace(rightText), 10, 64)
	if leftErr != nil || rightErr != nil || left <= 0 || right <= 0 || left > 2147483647 || right > 2147483647 {
		return ic.Ratio{}, fmt.Errorf("output aspect ratio must contain positive dimensions")
	}
	return ic.Ratio{Width: left, Height: right}, nil
}

func decodeGeminiImage(r Request) (ic.Request, error) {
	c := baseImageRequest(r)
	var body map[string]any
	d := json.NewDecoder(bytes.NewReader(r.NativeRequest.Body))
	d.UseNumber()
	if err := d.Decode(&body); err != nil {
		return c, err
	}
	positions := map[string]int{}
	for _, b := range r.NativeRequest.Images {
		positions[b.Pointer] = b.Index
	}
	decodeContent := func(content map[string]any, path string, system bool) (ic.Message, error) {
		role, _ := content["role"].(string)
		if role == "" {
			role = "user"
		}
		if role == "model" {
			role = "assistant"
		}
		if system {
			role = "system"
		}
		m := ic.Message{Role: role}
		for k := range content {
			if k != "role" && k != "parts" {
				return m, fmt.Errorf("unknown content metadata")
			}
		}
		parts, ok := content["parts"].([]any)
		if !ok {
			return m, fmt.Errorf("missing parts")
		}
		for i, p := range parts {
			part, ok := p.(map[string]any)
			if !ok {
				return m, fmt.Errorf("invalid part")
			}
			out := ic.Part{}
			if text, ok := part["text"].(string); ok {
				out.Type = "text"
				out.Text = &text
				delete(part, "text")
			} else if inline, ok := part["inlineData"].(map[string]any); ok {
				idx, bound := positions[fmt.Sprintf("%s/parts/%d/inlineData/data", path, i)]
				if !bound || idx < 0 || idx >= len(r.Inputs) {
					return m, fmt.Errorf("unbound image")
				}
				mime, _ := inline["mimeType"].(string)
				id, err := addImageAsset(&c, r.Inputs[idx], mime, false)
				if err != nil {
					return m, err
				}
				if len(inline) != 2 {
					return m, fmt.Errorf("unknown inline image metadata")
				}
				out.Type = "image"
				out.BindingID = id
				delete(part, "inlineData")
			} else {
				return m, fmt.Errorf("opaque Gemini part requires native execution")
			}
			if len(part) > 0 {
				out.Extensions = []ic.Extension{imageExtension(geminiPart, part)}
			}
			m.Parts = append(m.Parts, out)
		}
		return m, nil
	}
	if system, ok := body["systemInstruction"].(map[string]any); ok {
		m, err := decodeContent(system, "/systemInstruction", true)
		if err != nil {
			return c, err
		}
		c.Messages = append(c.Messages, m)
		delete(body, "systemInstruction")
	}
	contents, ok := body["contents"].([]any)
	if !ok {
		return c, fmt.Errorf("missing contents")
	}
	for i, value := range contents {
		content, ok := value.(map[string]any)
		if !ok {
			return c, fmt.Errorf("invalid content")
		}
		m, err := decodeContent(content, fmt.Sprintf("/contents/%d", i), false)
		if err != nil {
			return c, err
		}
		c.Messages = append(c.Messages, m)
	}
	delete(body, "contents")
	if config, ok := body["generationConfig"].(map[string]any); ok {
		if modalities, ok := config["responseModalities"].([]any); ok {
			image, text := false, false
			for _, v := range modalities {
				switch v {
				case "IMAGE":
					image = true
				case "TEXT":
					text = true
				default:
					return c, fmt.Errorf("unsupported output modality")
				}
			}
			if !image {
				return c, fmt.Errorf("not an image request")
			}
			mode := "forbid"
			if text {
				mode = "allow"
			}
			c.Output.TextMode = &mode
			delete(config, "responseModalities")
		}
		if cfg, ok := config["imageConfig"].(map[string]any); ok {
			geometry := &ic.Geometry{Mode: "constrained"}
			if ratio, ok := cfg["aspectRatio"].(string); ok {
				geometry.RatioLabel = ic.GeometryProfileValue(ratio)
				delete(cfg, "aspectRatio")
			}
			if size, ok := cfg["imageSize"].(string); ok {
				geometry.Resolution = ic.GeometryProfileValue(size)
				delete(cfg, "imageSize")
			}
			if geometry.RatioLabel != nil || geometry.Resolution != nil {
				c.Output.Geometry = geometry
			}
			if len(cfg) == 0 {
				delete(config, "imageConfig")
			}
		}
		if len(config) == 0 {
			delete(body, "generationConfig")
		}
	}
	if len(body) > 0 {
		c.Extensions = []ic.Extension{imageExtension(geminiOptions, body)}
	}
	return c, nil
}

type ImageConversionError struct{ Path, Message string }

func (e *ImageConversionError) Error() string { return e.Path + ": " + e.Message }
func conversionError(path, message string) error {
	return &ImageConversionError{Path: path, Message: message}
}

// ProjectImageProtocol is the sole semantic encoder used both when planning a
// route and when submitting. Asset I/O, authentication and HTTP stay outside it.
func (r Request) ProjectImageProtocol(protocol, model string) (Request, error) {
	if r.ImageContract == nil {
		return r, nil
	}
	if !SupportsImageCodec(r.ImageCodecRevision, r.ImageContract) {
		return r, conversionError("image_codec_revision", "frozen image codec revision is not deployed")
	}
	c := r.ImageContract
	if err := ValidateImageRequest(*c); err != nil {
		return r, err
	}
	if protocol != "OPENAI" && protocol != "GEMINI" && protocol != "MEDIA2API" {
		return r, conversionError("image_contract", "provider does not implement the image intermediate contract")
	}
	c, _ = r.ImageTargetIntent(protocol)
	if err := ValidateImageRequest(*c); err != nil {
		return r, err
	}
	out := r
	out.ImageContract = c
	out.Operation = Operation(c.Operation)
	out.Prompt = ""
	out.NegativePrompt = ""
	out.Inputs = nil
	out.Mask = nil
	out.Output = OutputOptions{Count: 1}
	out.ProviderOptions = nil
	out.NativeRequest = nil
	if c.Output.Count.Value != nil {
		out.Output.Count = *c.Output.Count.Value
	}
	if c.Operation != "generate" && c.Operation != "edit" && (protocol != "OPENAI" || c.Operation != "variation") {
		return out, conversionError("operation", "operation is not representable")
	}
	if c.Generation != nil && ((c.Generation.NegativePrompt != nil && protocol != "MEDIA2API") || c.Generation.Seed != nil) {
		return out, conversionError("generation", "generation controls are not representable")
	}
	if protocol == "OPENAI" {
		projected, err := encodeOpenAIImage(out, *c, model)
		projected.RestoreInputMetadata(r)
		return projected, err
	}
	if protocol == "MEDIA2API" {
		projected, err := encodeMedia2APIImage(out, *c, model)
		projected.RestoreInputMetadata(r)
		return projected, err
	}
	projected, err := encodeGeminiImage(out, *c, model)
	projected.RestoreInputMetadata(r)
	if projected.NativeRequest != nil && r.NativeRequest != nil && r.NativeRequest.Protocol == "GEMINI" {
		projected.NativeRequest.APIVersion = r.NativeRequest.APIVersion
	}
	return projected, err
}

// Media2API uses the Images envelope with explicit ratio/resolution presets.
// A supplied pixel size wins; presets are sent only when no size was supplied.
func encodeMedia2APIImage(out Request, c ic.Request, model string) (Request, error) {
	base := c.Clone()
	base.Output.Geometry = nil
	if base.Generation != nil {
		base.Generation.NegativePrompt = nil
	}
	if out.Mask != nil {
		return out, conversionError("mask", "Media2API Images does not support masks")
	}
	projected, err := encodeOpenAIImage(out, base, model)
	if err != nil {
		return projected, err
	}
	if projected.Mask != nil {
		return projected, conversionError("mask", "Media2API Images does not support masks")
	}
	if c.Generation != nil && c.Generation.NegativePrompt != nil {
		projected.NegativePrompt = *c.Generation.NegativePrompt
	}
	if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
		pixels := g.Pixels
		if g.OriginalPixels != nil {
			pixels = g.OriginalPixels
		}
		if pixels != nil {
			projected.Output.Width, projected.Output.Height = int(pixels.Width), int(pixels.Height)
		} else {
			if !ic.IsPlatformGeometry(g) {
				return projected, conversionError("output.geometry", "unknown Media2API geometry profile")
			}
			if _, err := ic.PreferredGeometryPixels(g); err != nil {
				return projected, conversionError("output.geometry", err.Error())
			}
			if g.RatioLabel != nil {
				projected.Output.AspectRatio = g.RatioLabel.Value
			}
			if g.Resolution != nil {
				projected.ProviderOptions["image_size"], _ = json.Marshal(g.Resolution.Value)
			}
		}
	}
	return projected, nil
}

func boundAsset(c ic.Request, id string) (ic.Binding, ic.Asset, error) {
	for _, b := range c.Bindings {
		if b.ID == id {
			for _, a := range c.Assets {
				if a.ID == b.AssetID {
					if a.Source.Kind != "artifact" {
						return b, a, conversionError("assets", "scoped provider references require a resolver")
					}
					return b, a, nil
				}
			}
		}
	}
	return ic.Binding{}, ic.Asset{}, conversionError("bindings", "missing image binding")
}

func encodeOpenAIImage(out Request, c ic.Request, model string) (Request, error) {
	if len(c.Messages) != 1 || c.Messages[0].Role != "user" {
		return out, conversionError("messages", "OpenAI Images cannot represent conversation history or system instructions")
	}
	seenText := false
	seenImage := false
	for _, p := range c.Messages[0].Parts {
		if len(p.Extensions) > 0 {
			return out, conversionError("messages.parts.extensions", "OpenAI Images cannot consume Gemini part metadata")
		}
		switch p.Type {
		case "text":
			if seenText || seenImage {
				return out, conversionError("messages.parts", "ordered/interleaved text cannot be flattened into an OpenAI prompt")
			}
			out.Prompt = *p.Text
			seenText = true
		case "image":
			b, a, err := boundAsset(c, p.BindingID)
			if err != nil {
				return out, err
			}
			if b.Role != "source" || len(b.Extensions) > 0 {
				return out, conversionError("bindings", "image role cannot be represented")
			}
			out.Inputs = append(out.Inputs, ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
			seenImage = true
		default:
			return out, conversionError("messages.parts", "unsupported part")
		}
	}
	for _, b := range c.Bindings {
		if b.Role == "mask" {
			_, a, err := boundAsset(c, b.ID)
			if err != nil {
				return out, err
			}
			if b.Mask == nil || *b.Mask != (ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}) || (len(out.Inputs) == 0 || a.Source.ArtifactID == "" || !maskTargetsFirstSource(c, b, out.Inputs[0].ArtifactID)) {
				return out, conversionError("mask", "OpenAI mask must select transparent pixels of the first source image")
			}
			out.Mask = &ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType}
		}
	}
	if c.Output.Count.Mode == "at_most" {
		return out, conversionError("output.count", "OpenAI n requires an exact count")
	}
	if c.Generation != nil && c.Generation.Quality != nil {
		q := c.Generation.Quality
		if q.Profile != "openai.images.quality" || q.Version != imageCodecVersion {
			return out, conversionError("output.quality", "unknown quality profile")
		}
		out.Output.Quality = q.Value
	}
	if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
		if g.Pixels != nil && (g.RatioLabel != nil || g.Resolution != nil) {
			return out, conversionError("output.geometry", "combined exact pixels and model presets require an explicit mapping")
		}
		if ic.IsPlatformGeometry(g) {
			pixels, err := ic.PreferredGeometryPixels(g)
			if err != nil {
				return out, conversionError("output.geometry", err.Error())
			}
			if g.OriginalPixels != nil {
				pixels = *g.OriginalPixels
			}
			out.Output.Width, out.Output.Height = int(pixels.Width), int(pixels.Height)
		} else if g.Pixels == nil && g.AspectRatio != nil {
			return out, conversionError("output.aspect_ratio", "OpenAI Images requires concrete pixels for an exact aspect ratio")
		} else if g.Pixels != nil {
			out.Output.Width = int(g.Pixels.Width)
			out.Output.Height = int(g.Pixels.Height)
		} else if g.RatioLabel != nil || g.Resolution != nil {
			// Legacy provider profiles are intentionally strict. Platform
			// geometry has already been handled above and uses the shared
			// approximation table for every ratio/tier combination.
			if g.RatioLabel == nil || g.RatioLabel.Profile != geminiProfile || g.RatioLabel.Version != imageCodecVersion || g.RatioLabel.Value != "1:1" {
				return out, conversionError("output.aspect_ratio", "this Gemini ratio preset has no verified OpenAI size mapping")
			}
			size := 1024
			if g.Resolution != nil {
				if g.Resolution.Profile != geminiProfile || g.Resolution.Version != imageCodecVersion {
					return out, conversionError("output.geometry.resolution", "unknown resolution profile")
				}
				switch g.Resolution.Value {
				case "1K":
				case "2K":
					size = 2048
				case "4K":
					size = 4096
				default:
					return out, conversionError("output.geometry.resolution", "resolution has no verified mapping")
				}
			}
			out.Output.Width = size
			out.Output.Height = size
		} else {
			return out, conversionError("output.aspect_ratio", "OpenAI Images requires a concrete size")
		}
	}
	opts := map[string]json.RawMessage{}
	if c.Output.MediaType != nil {
		if !strings.HasPrefix(*c.Output.MediaType, "image/") {
			return out, conversionError("output.media_type", "invalid output type")
		}
		opts["output_format"], _ = json.Marshal(strings.TrimPrefix(*c.Output.MediaType, "image/"))
	}
	if c.Output.Background != nil {
		opts["background"], _ = json.Marshal(*c.Output.Background)
	}
	for _, ext := range c.Extensions {
		switch ext.Namespace {
		case openAIOptions:
			var values map[string]json.RawMessage
			_ = json.Unmarshal(ext.Value, &values)
			for k, v := range values {
				if k == "output_format" || k == "background" {
					return out, conversionError("extensions", "extension shadows a core field")
				}
				opts[k] = v
			}
		case geminiOptions:
			var body map[string]any
			decoder := json.NewDecoder(bytes.NewReader(ext.Value))
			decoder.UseNumber()
			_ = decoder.Decode(&body)
			if cfg, ok := body["generationConfig"].(map[string]any); ok {
				if n, ok := cfg["candidateCount"].(json.Number); ok && n.String() == "1" {
					delete(cfg, "candidateCount")
				}
				if len(cfg) == 0 {
					delete(body, "generationConfig")
				}
			}
			if len(body) > 0 {
				return out, conversionError("extensions.gemini", "Gemini controls, including candidateCount > 1, have no OpenAI Images equivalent")
			}
		default:
			return out, conversionError("extensions", "unconsumed extension")
		}
	}
	out.ProviderOptions = opts
	return out, nil
}

func encodeGeminiImage(out Request, c ic.Request, model string) (Request, error) {
	if c.Output.Count.Mode != "auto" && (c.Output.Count.Mode != "exact" || *c.Output.Count.Value != 1) {
		return out, conversionError("output.count", "Gemini candidateCount is not an image count; this adapter supports a single requested image without fan-out")
	}
	if c.Generation != nil && c.Generation.Quality != nil {
		q := c.Generation.Quality
		if q.Profile != "openai.images.quality" || q.Version != imageCodecVersion || q.Value != "auto" {
			return out, conversionError("output.quality", "OpenAI quality levels have no verified Gemini equivalent")
		}
	}
	if c.Output.Background != nil && *c.Output.Background != "auto" {
		return out, conversionError("provider_options.background", "Gemini does not guarantee this background mode")
	}
	if c.Output.MediaType != nil {
		return out, conversionError("provider_options.output_format", "Gemini generateContent does not select an output encoding")
	}
	for _, b := range c.Bindings {
		if b.Role != "source" || len(b.Extensions) > 0 {
			return out, conversionError("mask", "Gemini generateContent cannot represent this binding or editable mask")
		}
	}
	body := map[string]any{}
	for _, ext := range c.Extensions {
		if ext.Namespace != geminiOptions {
			return out, conversionError("provider_options", "Gemini cannot consume these OpenAI-specific options")
		}
		decoder := json.NewDecoder(bytes.NewReader(ext.Value))
		decoder.UseNumber()
		_ = decoder.Decode(&body)
	}
	for _, key := range []string{"contents", "systemInstruction"} {
		if _, exists := body[key]; exists {
			return out, conversionError("extensions", "Gemini extension shadows core messages")
		}
	}
	config, ok := body["generationConfig"].(map[string]any)
	if !ok {
		if _, exists := body["generationConfig"]; exists {
			return out, conversionError("extensions.gemini.generationConfig", "Gemini generationConfig must be an object")
		}
		config = map[string]any{}
	}
	cfg, ok := config["imageConfig"].(map[string]any)
	if !ok {
		if _, exists := config["imageConfig"]; exists {
			return out, conversionError("extensions.gemini.generationConfig.imageConfig", "Gemini imageConfig must be an object")
		}
		cfg = map[string]any{}
	}
	if _, exists := config["responseModalities"]; exists {
		return out, conversionError("extensions", "Gemini extension shadows core output modalities")
	}
	modalities := []string{"TEXT", "IMAGE"}
	if c.Output.TextMode != nil && *c.Output.TextMode == "forbid" {
		modalities = []string{"IMAGE"}
	}
	config["responseModalities"] = modalities
	if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
		if g.Pixels != nil && (g.RatioLabel != nil || g.Resolution != nil) {
			return out, conversionError("output.geometry", "combined exact pixels and model presets require an explicit mapping")
		}
		for _, key := range []string{"aspectRatio", "imageSize"} {
			if _, exists := cfg[key]; exists {
				return out, conversionError("extensions", "Gemini extension shadows core geometry")
			}
		}
		if g.Pixels != nil {
			if g.Pixels.Width != 1024 || g.Pixels.Height != 1024 || (model != "gemini-2.5-flash-image" && model != "gemini-3-pro-image-preview") {
				return out, conversionError("output.width", "exact dimensions require a verified Gemini model size mapping")
			}
			cfg["aspectRatio"] = "1:1"
			if model == "gemini-3-pro-image-preview" {
				cfg["imageSize"] = "1K"
			}
		} else if g.AspectRatio != nil {
			return out, conversionError("output.aspect_ratio", "an exact ratio cannot be replaced by a rounded model preset")
		}
		for _, v := range []struct {
			key   string
			value *ic.ProfileValue
		}{{"aspectRatio", g.RatioLabel}, {"imageSize", g.Resolution}} {
			if v.value != nil {
				if !ic.IsPlatformGeometry(g) && (v.value.Profile != geminiProfile || v.value.Version != imageCodecVersion) {
					return out, conversionError("output.geometry", "unknown Gemini geometry profile")
				}
				cfg[v.key] = v.value.Value
			}
		}
		config["imageConfig"] = cfg
	}
	body["generationConfig"] = config
	var contents []any
	var images []ProtocolImageBinding
	for _, m := range c.Messages {
		path := fmt.Sprintf("/contents/%d", len(contents))
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		if role == "system" {
			path = "/systemInstruction"
			role = "user"
		}
		var parts []any
		for _, p := range m.Parts {
			part := map[string]any{}
			for _, ext := range p.Extensions {
				if ext.Namespace != geminiPart {
					return out, conversionError("messages.parts.extensions", "unconsumed part extension")
				}
				decoder := json.NewDecoder(bytes.NewReader(ext.Value))
				decoder.UseNumber()
				_ = decoder.Decode(&part)
			}
			for _, key := range []string{"text", "inlineData", "fileData", "functionCall", "functionResponse", "executableCode", "codeExecutionResult"} {
				if _, exists := part[key]; exists {
					return out, conversionError("messages.parts.extensions", "part metadata shadows a core payload")
				}
			}
			switch p.Type {
			case "text":
				part["text"] = *p.Text
			case "image":
				_, a, err := boundAsset(c, p.BindingID)
				if err != nil {
					return out, err
				}
				images = append(images, ProtocolImageBinding{Pointer: fmt.Sprintf("%s/parts/%d/inlineData/data", path, len(parts)), Index: len(out.Inputs)})
				out.Inputs = append(out.Inputs, ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
				part["inlineData"] = map[string]any{"mimeType": a.MediaType, "data": ""}
			default:
				return out, conversionError("messages.parts", "unsupported part")
			}
			parts = append(parts, part)
		}
		content := map[string]any{"role": role, "parts": parts}
		if m.Role == "system" {
			if _, exists := body["systemInstruction"]; exists {
				return out, conversionError("messages", "multiple system messages cannot be represented")
			}
			body["systemInstruction"] = content
		} else {
			contents = append(contents, content)
		}
	}
	body["contents"] = contents
	encoded, err := json.Marshal(body)
	if err != nil {
		return out, err
	}
	native := &ProtocolPayload{Protocol: "GEMINI", Body: encoded, Images: images}
	out.NativeRequest = native
	// Keep only a summary for old model admission helpers. It is never encoded.
	for _, m := range c.Messages {
		for _, p := range m.Parts {
			if p.Text != nil {
				out.Prompt += *p.Text
			}
		}
	}
	return out, nil
}

// RemapImageArtifact updates only identity when Input Preparation assigns a
// durable ID. It does not reinterpret a frozen mapping or change its version.
func (r *Request) RemapImageArtifact(oldID, newID string) {
	if r.ImageContract == nil {
		return
	}
	r.ImageContract = CloneImageRequest(r.ImageContract)
	for i := range r.ImageContract.Assets {
		a := &r.ImageContract.Assets[i]
		if a.Source.Kind == "artifact" && a.Source.ArtifactID == oldID {
			a.Source.ArtifactID = newID
		}
	}
}
