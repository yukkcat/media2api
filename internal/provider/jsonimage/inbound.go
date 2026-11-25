package jsonimage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func (v Vendor) Protocol() string { return strings.ToUpper(strings.ReplaceAll(string(v), "-", "_")) }
func (v Vendor) ClientPrefix() string {
	if v == Firefly {
		return "/protocols/firefly"
	}
	return "/protocols/" + strings.TrimSuffix(string(v), "-images") + "/v1"
}
func (v Vendor) Namespace() string       { return "media2api." + string(v) + ".options" }
func (v Vendor) ResultNamespace() string { return "media2api." + string(v) + ".result" }

// DecodeRequest puts all request parameters into the image contract. The
// options extension retains source spellings/default omissions; only its own
// encoder consumes it. Transport credentials and image bytes never enter it.
func (v Vendor) DecodeRequest(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	if v == Stability {
		return DecodeStabilityRequest(body, inputs, optionString(body["model"]), "")
	}
	body, extras, err := media.SplitProtocolParameters(v.Protocol(), body, v.officialRequestField)
	if err != nil {
		return media.Request{}, err
	}
	r, err := v.decodeRequest(body, inputs)
	if err == nil {
		semantics := v.ImageSemantics()
		if v.DashScope() {
			parameters, _ := object(body["parameters"], "parameters")
			_, explicit := parameters["n"]
			semantics.CountDefaulted = !explicit
		}
		r.ImageSemantics = &semantics
		r.ExtraParameters = extras
		r.RestoreInputMetadata(media.Request{Inputs: inputs})
	}
	return r, err
}

// ImageSemantics follows the fields the downstream decoder actually maps,
// including nested DashScope/Imagen and vendor-specific structured controls.
func (v Vendor) ImageSemantics() media.ImageSemantics {
	var s media.ImageSemantics
	s.Count = v.officialRequestField("n") || v.DashScope() || v == Imagen ||
		v == Hunyuan || v == Firefly
	s.Delivery = v.officialRequestField("response_format") && v != Stability
	switch v {
	case Stability, Flux:
		s.Formats = media.RasterFormats
	case Seedream, Imagen:
		s.Formats = media.FormatJPEG | media.FormatPNG
	case Recraft:
		s.Formats = media.FormatPNG | media.FormatWebP
	}
	return s
}

func (v Vendor) decodeRequest(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	if v.creative() {
		return v.decodeCreative(body, inputs)
	}
	if v.imageAPI() {
		return v.decodeImageAPI(body, inputs)
	}
	if v == Jimeng {
		return decodeJimeng(body, inputs)
	}
	if v.structured() {
		return v.decodeStructured(body, inputs)
	}
	return v.decodeFlatRequest(body, inputs)
}

func (v Vendor) decodeFlatRequest(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	r := media.Request{Kind: media.KindImage, Operation: media.OperationGenerate, Output: media.OutputOptions{Count: 1}, Inputs: inputs}
	if len(inputs) > 0 {
		r.Operation = media.OperationEdit
	}
	if !v.valid() {
		return r, fmt.Errorf("unknown image protocol")
	}
	if json.Unmarshal(body["model"], &r.PublicModelID) != nil || strings.TrimSpace(r.PublicModelID) == "" {
		return r, fmt.Errorf("model must be a nonempty string")
	}
	if json.Unmarshal(body["prompt"], &r.Prompt) != nil {
		return r, fmt.Errorf("prompt must be a string")
	}
	if raw, ok := body["stream"]; ok {
		var stream bool
		if json.Unmarshal(raw, &stream) != nil || stream {
			return r, fmt.Errorf("only synchronous image requests are supported")
		}
	}
	c := ic.Request{SchemaVersion: ic.RequestVersion, Kind: "image", Operation: string(r.Operation), Model: r.PublicModelID, Messages: []ic.Message{{Role: "user", Parts: []ic.Part{{Type: "text", Text: &r.Prompt}}}}, Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
	for i, input := range inputs {
		id := fmt.Sprintf("image-%d", i)
		c.Assets = append(c.Assets, ic.Asset{ID: id, Source: ic.AssetSource{Kind: "artifact", ArtifactID: input.ArtifactID}, MediaType: input.MediaType})
		c.Bindings = append(c.Bindings, ic.Binding{ID: id, AssetID: id, Role: "source"})
		c.Messages[0].Parts = append(c.Messages[0].Parts, ic.Part{Type: "image", BindingID: id})
	}
	opts := map[string]json.RawMessage{}
	for key, value := range body {
		switch key {
		case "model", "prompt", "image", "images", "response_format", "stream":
		default:
			opts[key] = value
		}
	}
	if raw, ok := body["n"]; ok && v != Seedream {
		var n int
		if json.Unmarshal(raw, &n) != nil || n < 1 {
			return r, fmt.Errorf("n must be a positive integer")
		}
		r.Output.Count = n
		c.Output.Count = ic.Count{Mode: "exact", Value: &n}
	}
	if v == Seedream {
		var mode string
		_ = json.Unmarshal(body["sequential_image_generation"], &mode)
		if mode == "auto" {
			var options struct {
				MaxImages *int `json:"max_images"`
			}
			if raw, ok := body["sequential_image_generation_options"]; ok {
				if json.Unmarshal(raw, &options) != nil {
					return r, fmt.Errorf("invalid group options")
				}
			}
			if options.MaxImages == nil {
				defaultMaximum := 15
				options.MaxImages = &defaultMaximum
			}
			if *options.MaxImages < 1 {
				return r, fmt.Errorf("max_images must be positive")
			}
			r.Output.Count = *options.MaxImages
			c.Output.Count = ic.Count{Mode: "at_most", Value: options.MaxImages}
		}
	}
	if raw, ok := body["size"]; ok && v != Grok && v != Imagen {
		var size string
		if json.Unmarshal(raw, &size) != nil {
			return r, fmt.Errorf("size must be a string")
		}
		if parts := strings.Split(size, "x"); len(parts) == 2 {
			w, e1 := strconv.ParseInt(parts[0], 10, 64)
			h, e2 := strconv.ParseInt(parts[1], 10, 64)
			if e1 == nil && e2 == nil && w > 0 && h > 0 {
				c.Output.Geometry, _ = ic.ApproximateGeometry(ic.Pixels{Width: w, Height: h})
			}
		} else if size != "auto" && size != "" {
			g := &ic.Geometry{Mode: "constrained", Resolution: ic.GeometryProfileValue(size)}
			if _, err := ic.PreferredGeometryPixels(g); err == nil {
				c.Output.Geometry = g
			}
		}
	}
	if v == Grok || v == Imagen {
		g := &ic.Geometry{Mode: "constrained"}
		for _, field := range []string{"aspect_ratio", "resolution"} {
			if raw, ok := body[field]; ok {
				var value string
				if json.Unmarshal(raw, &value) != nil {
					return r, fmt.Errorf("%s must be a string", field)
				}
				if value != "auto" {
					if field == "aspect_ratio" {
						g.RatioLabel = ic.GeometryProfileValue(value)
					} else {
						g.Resolution = ic.GeometryProfileValue(strings.ToUpper(value))
					}
				}
			}
		}
		// A future vendor value must not suppress an independently convertible field.
		if g.RatioLabel != nil {
			if _, err := ic.PreferredGeometryPixels(&ic.Geometry{Mode: "constrained", RatioLabel: g.RatioLabel}); err != nil {
				g.RatioLabel = nil
			}
		}
		if g.Resolution != nil {
			if _, err := ic.PreferredGeometryPixels(&ic.Geometry{Mode: "constrained", Resolution: g.Resolution}); err != nil {
				g.Resolution = nil
			}
		}
		if g.RatioLabel != nil || g.Resolution != nil {
			c.Output.Geometry = g
		}
	}
	generation := &ic.Generation{}
	if raw, ok := body["negative_prompt"]; ok && (v == Qwen || v.DashScope() || v == Imagen || v == Stability || v == Hunyuan || v == Recraft) {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return r, fmt.Errorf("negative_prompt must be a string")
		}
		generation.NegativePrompt = &value
	}
	if raw, ok := body["seed"]; ok && v != Grok {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var value any
		if d.Decode(&value) != nil {
			return r, fmt.Errorf("invalid seed")
		}
		n, ok := value.(json.Number)
		if !ok {
			return r, fmt.Errorf("seed must be an integer")
		}
		if n.String() == "-1" {
			generation.Seed = &ic.Seed{Mode: "auto"}
		} else {
			generation.Seed = &ic.Seed{Mode: "fixed", Value: n.String()}
		}
	}
	if generation.Seed != nil || generation.NegativePrompt != nil {
		c.Generation = generation
	}
	if raw, ok := body["output_format"]; ok && (v == Seedream || v == Imagen) {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return r, fmt.Errorf("output_format must be a string")
		}
		if value == "png" || value == "jpeg" {
			mime := "image/" + value
			c.Output.MediaType = &mime
		}
	}
	encoded, _ := json.Marshal(opts)
	c.Extensions = []ic.Extension{{Namespace: v.Namespace(), Version: Version, Value: encoded}}
	if err := media.ValidateImageRequest(c); err != nil {
		return r, err
	}
	return media.RequestFromImageContract(c)
}

// ImageReferences only extracts the vendor's documented image shape. The host
// materializes these references before DecodeRequest binds them to the IR.
func (v Vendor) ImageReferences(body map[string]json.RawMessage) ([]string, error) {
	if v.creative() {
		return v.creativeReferences(body)
	}
	if v.imageAPI() {
		return v.imageAPIReferences(body)
	}
	if v == Jimeng {
		var refs []string
		if raw, ok := body["image_urls"]; ok && json.Unmarshal(raw, &refs) != nil {
			return nil, fmt.Errorf("image_urls must be an array of strings")
		}
		return refs, nil
	}
	if v.structured() {
		return v.structuredReferences(body)
	}
	var refs []string
	if v == Grok {
		if _, a := body["image"]; a {
			if _, b := body["images"]; b {
				return nil, fmt.Errorf("use image or images, not both")
			}
		}
		var list []struct {
			URL string `json:"url"`
		}
		if raw, ok := body["images"]; ok {
			if json.Unmarshal(raw, &list) != nil {
				return nil, fmt.Errorf("images must be URL objects")
			}
		}
		if raw, ok := body["image"]; ok {
			var one struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(raw, &one) != nil {
				return nil, fmt.Errorf("image must be a URL object")
			}
			list = append(list, one)
		}
		for _, item := range list {
			if item.URL == "" {
				return nil, fmt.Errorf("image URL is required")
			}
			refs = append(refs, item.URL)
		}
	} else if raw, ok := body["image"]; ok {
		var one string
		if json.Unmarshal(raw, &one) == nil {
			refs = []string{one}
		} else if json.Unmarshal(raw, &refs) != nil {
			return nil, fmt.Errorf("image must be a string or string array")
		}
	}
	return refs, nil
}

// restoreOptions is used only by the matching protocol encoder. Explicit
// zero/false/null and unmapped vendor fields survive the round trip.
func (v Vendor) restoreOptions(c *ic.Request, p *projection) error {
	for _, ext := range c.Extensions {
		if ext.Namespace != v.Namespace() || ext.Version != Version {
			continue
		}
		var options map[string]json.RawMessage
		if err := json.Unmarshal(ext.Value, &options); err != nil {
			return err
		}
		// Remove inferred defaults for fields represented by this source protocol.
		for _, key := range []string{"n", "size", "aspect_ratio", "resolution", "seed", "negative_prompt", "output_format"} {
			delete(p.body, key)
		}
		for key, raw := range options {
			switch key {
			case "model", "prompt", "image", "images", "response_format", "stream":
				return fmt.Errorf("reserved transport or core field in protocol options: %s", key)
			}
			p.body[key] = raw
		}
	}
	return nil
}
