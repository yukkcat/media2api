package jsonimage

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// Endpoint/file layouts are wire syntax, not model or parameter-range limits.
var stabilityImageFields = []string{"image", "subject_image", "init_image", "background_reference", "light_reference", "style_image", "mask"}

func StabilityImageField(field string) bool { return slices.Contains(stabilityImageFields, field) }

var stabilityOperations = map[string][]string{
	"generate/core":                       nil,
	"generate/ultra":                      {"image"},
	"generate/sd3":                        {"image"},
	"edit/inpaint":                        {"image", "mask"},
	"edit/erase":                          {"image", "mask"},
	"edit/outpaint":                       {"image"},
	"edit/search-and-replace":             {"image"},
	"edit/search-and-recolor":             {"image"},
	"edit/remove-background":              {"image"},
	"edit/replace-background-and-relight": {"subject_image", "background_reference", "light_reference"},
	"upscale/fast":                        {"image"},
	"upscale/conservative":                {"image"},
	"upscale/creative":                    {"image"},
	"control/sketch":                      {"image"},
	"control/structure":                   {"image"},
	"control/style":                       {"image"},
	"control/style-transfer":              {"init_image", "style_image"},
}

func StabilityOperation(value string) (string, bool) {
	if imageModelSegment(value) {
		return "generate/" + value, true
	}
	if strings.HasPrefix(value, "generate/") && imageModelSegment(strings.TrimPrefix(value, "generate/")) {
		return value, true
	}
	_, ok := stabilityOperations[value]
	return value, ok
}

func StabilityAsync(operation string) bool {
	return operation == "upscale/creative" || operation == "edit/replace-background-and-relight"
}

// The public route model and SD3's body model are different concepts. Keep the
// engine in the protocol extension; never replace it with the public model ID.
func DecodeStabilityRequest(body map[string]json.RawMessage, inputs []media.ArtifactReference, model, operation string) (media.Request, error) {
	body, extras, err := media.SplitProtocolParameters(Stability.Protocol(), body, Stability.officialRequestField)
	if err != nil {
		return media.Request{}, err
	}
	if operation != "" {
		if _, ok := StabilityOperation(operation); !ok {
			return media.Request{}, fmt.Errorf("unknown Stability operation")
		}
	}
	flat := copyFields(body)
	flat["model"] = rawValue(model)
	if _, ok := flat["prompt"]; !ok {
		flat["prompt"] = rawValue("")
	}
	r, err := Stability.decodeImageAPI(flat, inputs)
	if err != nil {
		return r, err
	}
	options := imageAPIOptions{Fields: copyFields(body, "model", "prompt", "stream", "response_format"), Operation: operation}
	if operation == "generate/sd3" {
		if value, ok := body["model"]; ok {
			options.Fields["model"] = value
		}
	}
	// An absent prompt remains absent for erase/remove-background/fast upscale.
	if value, ok := body["prompt"]; ok {
		options.Fields["prompt"] = value
	}
	for _, field := range stabilityImageFields {
		delete(options.Fields, field)
		if value, ok := body[field]; ok && string(value) != "null" {
			options.ImageFields = append(options.ImageFields, field)
		}
	}
	if len(options.ImageFields) != len(inputs) {
		return r, fmt.Errorf("Stability files do not match materialized assets")
	}
	c := r.ImageContract
	for i, field := range options.ImageFields {
		if field != "mask" {
			continue
		}
		source := slices.Index(options.ImageFields, "image")
		if source < 0 {
			return r, fmt.Errorf("mask requires a source image")
		}
		c.Bindings[i].Role = "mask"
		c.Bindings[i].TargetBindingID = c.Bindings[source].ID
		c.Bindings[i].Mask = &ic.Mask{Channel: "luminance", Selected: "one", Purpose: "editable_region", CoordinateSpace: "target_pixels"}
		c.Messages[0].Parts = slices.DeleteFunc(c.Messages[0].Parts, func(p ic.Part) bool { return p.BindingID == c.Bindings[i].ID })
	}
	if strings.HasPrefix(operation, "upscale/") {
		c.Operation = "upscale"
	}
	c.Extensions = []ic.Extension{{Namespace: Stability.Namespace(), Version: Version, Value: rawValue(options)}}
	request, err := media.RequestFromImageContract(*c)
	if err == nil {
		semantics := Stability.ImageSemantics()
		request.ImageSemantics = &semantics
		request.ExtraParameters = extras
		request.RestoreInputMetadata(media.Request{Inputs: inputs})
	}
	return request, err
}

func encodeStability(c *ic.Request, p *projection, note func(string)) error {
	operation, ok := StabilityOperation(optionString(p.body["model"]))
	if !ok {
		return fmt.Errorf("invalid Stability endpoint")
	}
	var saved *imageAPIOptions
	for _, ext := range c.Extensions {
		if ext.Namespace == Stability.Namespace() && ext.Version == Version {
			var options imageAPIOptions
			if err := json.Unmarshal(ext.Value, &options); err != nil {
				return err
			}
			saved = &options
			// Editing intent is an endpoint, not a generation model name.
			if options.Operation != "" && !strings.HasPrefix(options.Operation, "generate/") {
				if _, ok := stabilityOperations[options.Operation]; !ok {
					return fmt.Errorf("invalid saved Stability operation")
				}
				operation = options.Operation
			}
		}
	}
	prompt := p.body["prompt"]
	p.body = map[string]any{}
	p.path = "/stable-image/" + operation
	p.target = &media.ImageTargetEvidence{CodecRevision: media.ImageCodecRevision, AdapterRevision: Stability.AdapterRevision(), Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
	allowed := stabilityOperations[operation]
	if saved != nil {
		for k, value := range saved.Fields {
			if StabilityImageField(k) || k == "stream" || k == "response_format" || k == "model" && operation != "generate/sd3" {
				continue
			}
			p.body[k] = value
		}
		// Old text-only contracts stored prompt outside Fields.
		if saved.Operation == "" {
			p.body["prompt"] = prompt
		}
		assets := map[string]ic.Asset{}
		for _, asset := range c.Assets {
			assets[asset.ID] = asset
		}
		if len(saved.ImageFields) > 0 {
			if len(saved.ImageFields) != len(c.Bindings) {
				return fmt.Errorf("invalid saved Stability file layout")
			}
			p.inputs = nil
			seen := map[string]bool{}
			for i, field := range saved.ImageFields {
				if !StabilityImageField(field) || seen[field] {
					return fmt.Errorf("invalid saved Stability file field")
				}
				seen[field] = true
				if !slices.Contains(allowed, field) {
					note("inputs." + field)
					continue
				}
				binding := c.Bindings[i]
				asset := assets[binding.AssetID]
				if asset.Source.Kind != "artifact" {
					return fmt.Errorf("Stability file requires an artifact")
				}
				if field == "mask" && !stabilityMask(binding) {
					note("bindings." + binding.ID)
					continue
				}
				p.inputs = append(p.inputs, media.ArtifactReference{ArtifactID: asset.Source.ArtifactID, MediaType: asset.MediaType})
				p.imageFields = append(p.imageFields, field)
			}
			return nil
		}
	} else {
		if stabilityPrompt(operation) {
			p.body["prompt"] = prompt
		} else if prompt != "" {
			note("messages.text")
		}
		if c.Output.Count.Mode != "auto" {
			note("output.count")
		}
		if c.Generation != nil {
			if c.Generation.NegativePrompt != nil {
				if stabilityNegative(operation) {
					p.body["negative_prompt"] = *c.Generation.NegativePrompt
				} else {
					note("generation.negative_prompt")
				}
			}
			if c.Generation.Seed != nil {
				if operation == "edit/remove-background" || operation == "upscale/fast" {
					note("generation.seed")
				} else if c.Generation.Seed.Mode == "fixed" {
					p.body["seed"] = json.Number(c.Generation.Seed.Value)
				} else {
					p.body["seed"] = 0
				}
			}
			if c.Generation.Quality != nil {
				note("generation.quality")
			}
		}
		if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
			if strings.HasPrefix(operation, "generate/") || operation == "control/style" {
				converted := projection{body: map[string]any{}}
				Grok.projectGeometry(g, &converted, note)
				if ratio, ok := converted.body["aspect_ratio"]; ok {
					p.body["aspect_ratio"] = ratio
				}
				if _, ok := converted.body["resolution"]; ok {
					note("output.geometry.resolution")
				}
				p.warnings = append(p.warnings, converted.warnings...)
			} else {
				note("output.geometry")
			}
		}
		if c.Output.MediaType != nil {
			mt := *c.Output.MediaType
			if mt == "image/png" || mt == "image/jpeg" || mt == "image/webp" {
				p.body["output_format"] = strings.TrimPrefix(mt, "image/")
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
	}
	// Across formats only ordinary source images have an equivalent. Style,
	// lighting and background references require their own native semantics.
	if len(p.inputs) > 0 && len(allowed) > 0 {
		p.imageFields = []string{allowed[0]}
		if len(p.inputs) > 1 {
			note("inputs[1:]")
		}
		p.inputs = p.inputs[:1]
	} else if len(p.inputs) > 0 {
		note("inputs")
		p.inputs = nil
	}
	for _, binding := range c.Bindings {
		if binding.Role != "mask" {
			continue
		}
		if len(p.inputs) > 0 && !slices.Contains(p.imageFields, "mask") && slices.Contains(allowed, "mask") && stabilityMask(binding) && stabilityMaskTargets(binding, c, p.inputs[0]) {
			for _, asset := range c.Assets {
				if asset.ID == binding.AssetID && asset.Source.Kind == "artifact" {
					p.inputs = append(p.inputs, media.ArtifactReference{ArtifactID: asset.Source.ArtifactID, MediaType: asset.MediaType})
					p.imageFields = append(p.imageFields, "mask")
				}
			}
		} else {
			note("bindings." + binding.ID)
		}
	}
	if operation == "generate/sd3" && len(p.inputs) > 0 {
		p.body["mode"] = "image-to-image"
	}
	return nil
}

func stabilityMask(b ic.Binding) bool {
	return b.Role == "mask" && b.Mask != nil && b.Mask.Channel == "luminance" && b.Mask.Selected == "one" && b.Mask.Purpose == "editable_region" && b.Mask.CoordinateSpace == "target_pixels"
}
func stabilityMaskTargets(mask ic.Binding, c *ic.Request, source media.ArtifactReference) bool {
	for _, binding := range c.Bindings {
		if binding.ID != mask.TargetBindingID || binding.Role == "mask" {
			continue
		}
		for _, asset := range c.Assets {
			if asset.ID == binding.AssetID && asset.Source.Kind == "artifact" && asset.Source.ArtifactID == source.ArtifactID {
				return true
			}
		}
	}
	return false
}
func stabilityPrompt(op string) bool {
	return op != "edit/erase" && op != "edit/remove-background" && op != "upscale/fast" && op != "edit/replace-background-and-relight"
}
func stabilityNegative(op string) bool {
	return op != "edit/erase" && op != "edit/remove-background" && op != "edit/outpaint" && op != "upscale/fast"
}
