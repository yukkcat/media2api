package jsonimage

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

type imageAPIOptions struct {
	Fields      map[string]json.RawMessage   `json:"fields"`
	ImageFields []string                     `json:"image_fields,omitempty"`
	References  []map[string]json.RawMessage `json:"references,omitempty"`
	Operation   string                       `json:"operation,omitempty"`
}

func (v Vendor) imageAPI() bool {
	return v == Flux || v == Stability || v == Hunyuan || v == Zhipu || v == MiniMax
}

// These are wire field names, not model capability/range allowlists.
func (v Vendor) imageFields() map[string]string {
	switch v {
	case Hunyuan:
		return map[string]string{"prompt": "Prompt", "n": "Num", "negative_prompt": "NegativePrompt", "seed": "Seed"}
	case MiniMax:
		return map[string]string{"prompt": "prompt", "n": "n", "seed": "seed"}
	case Stability:
		return map[string]string{"prompt": "prompt", "negative_prompt": "negative_prompt", "seed": "seed", "output_format": "output_format"}
	case Flux:
		return map[string]string{"prompt": "prompt", "seed": "seed", "output_format": "output_format"}
	default:
		return map[string]string{"prompt": "prompt", "size": "size"}
	}
}

func (v Vendor) decodeImageAPI(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	flat := map[string]json.RawMessage{"model": body["model"]}
	for common, wire := range v.imageFields() {
		if raw, ok := body[wire]; ok && string(raw) != "null" {
			flat[common] = raw
		}
	}
	if raw, ok := body["stream"]; ok {
		flat["stream"] = raw
	}
	if v == Flux || v == MiniMax {
		var width, height int64
		_ = json.Unmarshal(body["width"], &width)
		_ = json.Unmarshal(body["height"], &height)
		if width > 0 && height > 0 {
			flat["size"] = rawValue(fmt.Sprintf("%dx%d", width, height))
		}
	}
	if v == Hunyuan {
		flat["size"] = rawValue(strings.ReplaceAll(optionString(body["Resolution"]), ":", "x"))
	}
	r, err := v.decodeFlatRequest(flat, inputs)
	if err != nil {
		return r, err
	}
	c := r.ImageContract
	if v == Stability && string(body["seed"]) == "0" {
		c.Generation.Seed = &ic.Seed{Mode: "auto"}
	}
	if v == Stability || v == MiniMax {
		// MiniMax documents that aspect_ratio takes precedence over width/height.
		if ratio := optionString(body["aspect_ratio"]); ratio != "" {
			g := &ic.Geometry{Mode: "constrained", RatioLabel: ic.GeometryProfileValue(ratio)}
			c.Output.Geometry = nil
			if _, err := ic.PreferredGeometryPixels(g); err == nil {
				c.Output.Geometry = g
			}
		}
	}
	if v == Stability || v == Flux {
		format := optionString(body["output_format"])
		if format == "png" || format == "jpeg" || format == "webp" {
			mt := "image/" + format
			c.Output.MediaType = &mt
		}
	}
	options := copyFields(body, "model", "prompt", "Prompt", "stream", "response_format", "ContentImage", "subject_reference")
	for i := 1; i <= 8; i++ {
		delete(options, fluxImageField(i))
	}
	// Callback execution is a separate transport feature. Never forward caller
	// callback addresses or secrets into the worker's supplier request.
	delete(options, "webhook_url")
	delete(options, "webhook_secret")
	saved := imageAPIOptions{Fields: options, ImageFields: v.imageFieldLayout(body)}
	if v == MiniMax {
		refs, err := miniMaxReferences(body)
		if err != nil {
			return r, err
		}
		if len(refs) != len(inputs) {
			return r, fmt.Errorf("subject_reference inputs do not match materialized assets")
		}
		for _, ref := range refs {
			saved.References = append(saved.References, copyFields(ref, "image_file"))
		}
	}
	c.Extensions = []ic.Extension{{Namespace: v.Namespace(), Version: Version, Value: rawValue(saved)}}
	return media.RequestFromImageContract(*c)
}

func fluxImageField(index int) string {
	if index == 1 {
		return "input_image"
	}
	return "input_image_" + strconv.Itoa(index)
}

func (v Vendor) imageAPIReferences(body map[string]json.RawMessage) ([]string, error) {
	var refs []string
	if v == MiniMax {
		items, err := miniMaxReferences(body)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			refs = append(refs, optionString(item["image_file"]))
		}
	}
	if v == Stability {
		for _, field := range stabilityImageFields {
			if raw, ok := body[field]; ok && string(raw) != "null" {
				value := optionString(raw)
				if value == "" {
					return nil, fmt.Errorf("%s must be an image reference", field)
				}
				refs = append(refs, value)
			}
		}
	}
	if v == Flux {
		for i := 1; i <= 8; i++ {
			if raw, ok := body[fluxImageField(i)]; ok && string(raw) != "null" {
				var ref string
				if json.Unmarshal(raw, &ref) != nil || ref == "" {
					return nil, fmt.Errorf("%s must be an image URL or base64", fluxImageField(i))
				}
				if !strings.HasPrefix(ref, "http://") && !strings.HasPrefix(ref, "https://") && !strings.HasPrefix(ref, "data:") {
					ref = rawImageDataURI(ref)
				}
				refs = append(refs, ref)
			}
		}
	}
	if v == Hunyuan {
		input, err := object(body["ContentImage"], "ContentImage")
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"Base64", "Url"} {
			if raw, ok := input[key]; ok && string(raw) != "null" {
				var value string
				if json.Unmarshal(raw, &value) != nil {
					return nil, fmt.Errorf("ContentImage.%s must be a string", key)
				}
			}
		}
		if raw := optionString(input["Base64"]); raw != "" {
			refs = append(refs, rawImageDataURI(raw))
		} else if url := optionString(input["Url"]); url != "" {
			refs = append(refs, url)
		}
	}
	return refs, nil
}

func (v Vendor) encodeImageAPI(c *ic.Request, p *projection, note func(string)) error {
	if v == Stability {
		return encodeStability(c, p, note)
	}
	model, prompt := optionString(p.body["model"]), optionString(p.body["prompt"])
	p.body = map[string]any{v.imageFields()["prompt"]: prompt}
	p.target = &media.ImageTargetEvidence{CodecRevision: media.ImageCodecRevision, AdapterRevision: v.AdapterRevision(), Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
	switch v {
	case Flux:
		if !imageModelSegment(model) {
			return fmt.Errorf("FLUX model must be one URL path segment")
		}
		p.path = "/" + model
	case Hunyuan:
		p.path = "/"
	case MiniMax:
		p.path, p.body["model"], p.body["response_format"] = "/image_generation", model, "base64"
	case Zhipu:
		p.body["model"] = model
	}
	maxInputs := 0
	if v == Flux {
		maxInputs = 8
	}
	if v == Hunyuan {
		maxInputs = 1
	}
	if v == MiniMax {
		maxInputs = len(p.inputs)
	}
	if len(p.inputs) > maxInputs {
		note("inputs")
		p.inputs = p.inputs[:maxInputs]
	}
	for _, ext := range c.Extensions {
		if ext.Namespace != v.Namespace() || ext.Version != Version {
			continue
		}
		var options imageAPIOptions
		if err := json.Unmarshal(ext.Value, &options); err != nil {
			return err
		}
		if v == MiniMax {
			p.references = options.References
		}
		if len(options.ImageFields) > 0 {
			seen := map[string]bool{}
			for _, field := range options.ImageFields {
				valid := false
				for i := 1; i <= 8; i++ {
					valid = valid || field == fluxImageField(i)
				}
				if !valid || seen[field] {
					return fmt.Errorf("invalid saved image field layout")
				}
				seen[field] = true
			}
			p.imageFields = options.ImageFields
		}
		if v.imageFields()["n"] != "" && c.Output.Count.Mode == "exact" {
			p.target.Output.Count = c.Output.Count
		}
		for k, value := range options.Fields {
			if k == "model" || k == "prompt" || k == "Prompt" || k == "ContentImage" || k == "subject_reference" || strings.HasPrefix(k, "input_image") || k == "response_format" || k == "webhook_url" || k == "webhook_secret" || k == "stream" {
				continue
			}
			p.body[k] = value
		}
		return nil // Preserve source values and omissions exactly for this protocol.
	}
	fields := v.imageFields()
	if c.Output.Count.Mode != "auto" {
		if field := fields["n"]; field != "" && c.Output.Count.Mode == "exact" {
			p.body[field] = *c.Output.Count.Value
			p.target.Output.Count = c.Output.Count
		} else {
			note("output.count")
		}
	}
	if g := c.Generation; g != nil {
		if g.NegativePrompt != nil {
			if field := fields["negative_prompt"]; field != "" {
				p.body[field] = *g.NegativePrompt
			} else {
				note("generation.negative_prompt")
			}
		}
		if g.Seed != nil && g.Seed.Mode == "fixed" {
			if field := fields["seed"]; field != "" {
				p.body[field] = json.Number(g.Seed.Value)
			} else {
				note("generation.seed")
			}
		}
		if g.Quality != nil {
			note("generation.quality")
		}
	}
	if c.Output.MediaType != nil {
		mt := *c.Output.MediaType
		if field := fields["output_format"]; field != "" && (mt == "image/png" || mt == "image/jpeg" || mt == "image/webp") {
			p.body[field] = strings.TrimPrefix(mt, "image/")
			p.target.Output.MediaType = &mt
		} else {
			note("output.media_type")
		}
	}
	if c.Output.Background != nil {
		note("output.background")
	}
	if c.Output.TextMode != nil {
		note("output.text_mode")
	}
	if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
		converted := projection{body: map[string]any{}}
		if v == Stability {
			Grok.projectGeometry(g, &converted, note)
			if ratio, ok := converted.body["aspect_ratio"]; ok {
				p.body["aspect_ratio"] = ratio
			}
			if _, ok := converted.body["resolution"]; ok {
				note("output.geometry.resolution")
			}
		} else {
			Qwen.projectGeometry(g, &converted, note)
			if size := optionString(converted.body["size"]); size != "" {
				switch v {
				case Flux, MiniMax:
					var width, height int64
					if _, err := fmt.Sscanf(size, "%dx%d", &width, &height); err == nil {
						p.body["width"], p.body["height"] = width, height
					}
				case Hunyuan:
					p.body["Resolution"] = strings.ReplaceAll(size, "x", ":")
				case Zhipu:
					p.body["size"] = size
				}
			}
		}
	}
	return nil
}

func miniMaxReferences(body map[string]json.RawMessage) ([]map[string]json.RawMessage, error) {
	var refs []map[string]json.RawMessage
	if raw, ok := body["subject_reference"]; ok && string(raw) != "null" {
		if json.Unmarshal(raw, &refs) != nil {
			return nil, fmt.Errorf("subject_reference must be an array of objects")
		}
	}
	for _, ref := range refs {
		if optionString(ref["image_file"]) == "" || optionString(ref["type"]) == "" {
			return nil, fmt.Errorf("subject_reference requires type and image_file strings")
		}
	}
	return refs, nil
}

func imageModelSegment(model string) bool {
	if model == "" || model == "." || model == ".." {
		return false
	}
	for _, c := range model {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("-_.", c) {
			return false
		}
	}
	return true
}

func (v Vendor) imageFieldLayout(body map[string]json.RawMessage) []string {
	var fields []string
	if v == Flux {
		for i := 1; i <= 8; i++ {
			field := fluxImageField(i)
			if value, ok := body[field]; ok && string(value) != "null" {
				fields = append(fields, field)
			}
		}
	}
	return fields
}
func rawImageDataURI(raw string) string {
	prefix, _ := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(raw)), 512))
	mime := http.DetectContentType(prefix)
	return "data:" + mime + ";base64," + raw
}
