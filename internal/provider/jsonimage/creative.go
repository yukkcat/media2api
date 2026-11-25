package jsonimage

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

const FireflyGeneratePath = "/v4/images/generate-async"

func (v Vendor) creative() bool { return v == Recraft || v == Firefly }

func (v Vendor) creativeReferences(body map[string]json.RawMessage) ([]string, error) {
	var refs []string
	if v == Recraft {
		if raw, ok := body["image_url"]; ok && string(raw) != "null" {
			if optionString(raw) == "" {
				return nil, fmt.Errorf("image_url must be a reference")
			}
			refs = append(refs, optionString(raw))
		}
		var styles []string
		if raw, ok := body["style_reference_urls"]; ok && json.Unmarshal(raw, &styles) != nil {
			return nil, fmt.Errorf("style_reference_urls must be an array")
		}
		return append(refs, styles...), nil
	}
	var blobs []map[string]json.RawMessage
	if raw, ok := body["referenceBlobs"]; ok && json.Unmarshal(raw, &blobs) != nil {
		return nil, fmt.Errorf("referenceBlobs must be an array")
	}
	for _, blob := range blobs {
		source, err := object(blob["source"], "referenceBlobs.source")
		if err != nil {
			return nil, err
		}
		url, id := optionString(source["url"]), optionString(source["uploadId"])
		if (url == "") == (id == "") {
			return nil, fmt.Errorf("reference source requires either url or uploadId")
		}
		if id != "" {
			if !imageModelSegment(id) {
				return nil, fmt.Errorf("invalid uploadId")
			}
			url = "artifact:" + id
		} else if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "data:") {
			return nil, fmt.Errorf("invalid reference URL")
		}
		refs = append(refs, url)
	}
	return refs, nil
}

func (v Vendor) decodeCreative(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	flat := copyFields(body, "referenceBlobs", "image_url", "style_reference_urls")
	if v == Recraft {
		if optionString(flat["model"]) == "" {
			flat["model"] = rawValue("recraftv4_1")
			var styles []json.RawMessage
			_ = json.Unmarshal(body["style_reference_urls"], &styles)
			if len(styles) > 0 {
				flat["model"] = rawValue("recraftv4_styles")
			}
		}
		if seed, ok := body["random_seed"]; ok {
			flat["seed"] = seed
		}
	} else {
		flat = map[string]json.RawMessage{"model": body["modelId"], "prompt": body["prompt"]}
		if optionString(flat["model"]) == "" {
			flat["model"] = rawValue("firefly_image")
		}
		if len(body["model"]) > 0 {
			flat["model"] = body["model"]
		}
		if n, ok := body["numVariations"]; ok {
			flat["n"] = n
		}
		var seeds []json.Number
		if raw, ok := body["seeds"]; ok {
			if json.Unmarshal(raw, &seeds) != nil {
				return media.Request{}, fmt.Errorf("seeds must be an integer array")
			}
			if len(seeds) == 1 {
				flat["seed"] = rawValue(seeds[0])
			}
		}
	}
	r, err := v.decodeFlatRequest(flat, inputs)
	if err != nil {
		return r, err
	}
	refs, err := v.creativeReferences(body)
	if err != nil || len(refs) != len(inputs) {
		return r, fmt.Errorf("image references do not match materialized assets")
	}
	opts := imageAPIOptions{Fields: copyFields(body, "model", "modelId", "prompt", "stream", "response_format", "image_url", "style_reference_urls", "referenceBlobs")}
	if v == Recraft {
		for range inputs {
			opts.ImageFields = append(opts.ImageFields, "style_reference_urls")
		}
		if optionString(body["image_url"]) != "" {
			opts.ImageFields[0] = "image_url"
		}
		if ratio := optionString(body["size"]); strings.Contains(ratio, ":") {
			setCreativeGeometry(r.ImageContract, ratio, "")
		}
		if f := optionString(body["image_format"]); f == "png" || f == "webp" {
			mt := "image/" + f
			r.ImageContract.Output.MediaType = &mt
		}
	} else {
		var blobs []map[string]json.RawMessage
		_ = json.Unmarshal(body["referenceBlobs"], &blobs)
		for _, blob := range blobs {
			opts.References = append(opts.References, copyFields(blob, "source"))
		}
		setCreativeGeometry(r.ImageContract, optionString(body["aspectRatio"]), optionString(body["resolutionLevel"]))
	}
	r.ImageContract.Extensions = []ic.Extension{{Namespace: v.Namespace(), Version: Version, Value: rawValue(opts)}}
	return media.RequestFromImageContract(*r.ImageContract)
}

func setCreativeGeometry(c *ic.Request, ratio, resolution string) {
	g := &ic.Geometry{Mode: "constrained"}
	if ratio != "" && ratio != "auto" {
		g.RatioLabel = ic.GeometryProfileValue(ratio)
		if _, err := ic.PreferredGeometryPixels(g); err != nil {
			g.RatioLabel = nil
		}
	}
	// Megapixels describe area, not the longest edge. Record approximate pixels
	// so a 2.4MP request is never mislabeled as an exact 2K request.
	area := map[string]float64{"1MP": 1e6, "2.4MP": 2.4e6, "4MP": 4e6}[resolution]
	if area > 0 {
		pixels, err := ic.PreferredGeometryPixels(g)
		r := 1.0
		if err == nil {
			r = float64(pixels.Width) / float64(pixels.Height)
		}
		g, _ = ic.ApproximateGeometry(ic.Pixels{Width: int64(math.Round(math.Sqrt(area * r))), Height: int64(math.Round(math.Sqrt(area / r)))})
	}
	if g.RatioLabel != nil || g.OriginalPixels != nil {
		c.Output.Geometry = g
	}
}

func (v Vendor) encodeCreative(c *ic.Request, p *projection, note func(string)) error {
	model, prompt := p.body["model"], p.body["prompt"]
	p.body = map[string]any{"prompt": prompt}
	p.target = &media.ImageTargetEvidence{CodecRevision: media.ImageCodecRevision, AdapterRevision: v.AdapterRevision(), Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
	var saved *imageAPIOptions
	for _, ext := range c.Extensions {
		if ext.Namespace == v.Namespace() && ext.Version == Version {
			var o imageAPIOptions
			if err := json.Unmarshal(ext.Value, &o); err != nil {
				return err
			}
			saved = &o
			for k, value := range o.Fields {
				switch k {
				case "model", "modelId", "prompt", "stream", "response_format", "referenceBlobs", "image_url", "style_reference_urls":
					continue
				}
				p.body[k] = value
			}
		}
	}
	if v == Recraft {
		p.body["model"], p.body["response_format"] = model, "b64_json"
		p.path = "/images/generations"
		if saved != nil {
			p.imageFields = saved.ImageFields
			if len(p.imageFields) != len(p.inputs) {
				return fmt.Errorf("invalid Recraft reference layout")
			}
			for _, f := range p.imageFields {
				if f != "image_url" && f != "style_reference_urls" {
					return fmt.Errorf("invalid Recraft reference field")
				}
				if f == "image_url" {
					p.path = "/images/imageToImage"
				}
			}
		} else if len(p.inputs) > 0 {
			p.path = "/images/imageToImage"
			p.imageFields = []string{"image_url"}
			if len(p.inputs) > 1 {
				note("inputs[1:]")
				p.inputs = p.inputs[:1]
			}
			// The native endpoint requires strength. This documented conversion
			// default is only used when the source protocol has no equivalent.
			p.body["strength"] = 0.5
		}
	} else {
		p.path, p.body["modelId"] = FireflyGeneratePath, model
		if saved != nil {
			p.references = saved.References
		}
	}
	if c.Output.Count.Mode == "exact" {
		key := "n"
		if v == Firefly {
			key = "numVariations"
		}
		if saved == nil {
			p.body[key] = *c.Output.Count.Value
		}
		p.target.Output.Count = c.Output.Count
	} else if c.Output.Count.Mode != "auto" {
		note("output.count")
	}
	if saved == nil {
		if g := c.Generation; g != nil {
			if g.Seed != nil && g.Seed.Mode == "fixed" {
				if v == Recraft {
					p.body["random_seed"] = json.Number(g.Seed.Value)
				} else {
					p.body["seeds"] = []json.Number{json.Number(g.Seed.Value)}
				}
			}
			if g.NegativePrompt != nil {
				if v == Recraft {
					p.body["negative_prompt"] = *g.NegativePrompt
				} else {
					note("generation.negative_prompt")
				}
			}
			if g.Quality != nil {
				note("generation.quality")
			}
		}
		if v == Recraft {
			v.projectGeometry(c.Output.Geometry, p, note)
		} else if g := c.Output.Geometry; g != nil && g.Mode != "auto" {
			converted := projection{body: map[string]any{}}
			Grok.projectGeometry(g, &converted, note)
			if ratio, ok := converted.body["aspect_ratio"]; ok {
				p.body["aspectRatio"] = ratio
			}
			pixels := g.Pixels
			if pixels == nil {
				pixels = g.OriginalPixels
			}
			if pixels == nil {
				if value, err := ic.PreferredGeometryPixels(g); err == nil && g.Resolution != nil {
					pixels = &value
				}
			}
			if pixels != nil {
				area := float64(pixels.Width) * float64(pixels.Height)
				label, best := "1MP", math.Abs(area-1e6)
				for _, option := range []struct {
					label string
					area  float64
				}{{"2.4MP", 2.4e6}, {"4MP", 4e6}} {
					if d := math.Abs(area - option.area); d < best {
						label, best = option.label, d
					}
				}
				p.body["resolutionLevel"] = label
				p.warnings = append(p.warnings, "Approximated output.geometry as Firefly aspectRatio and megapixel resolutionLevel")
			}
		}
		if c.Output.MediaType != nil {
			if v == Recraft && (*c.Output.MediaType == "image/png" || *c.Output.MediaType == "image/webp") {
				p.body["image_format"] = strings.TrimPrefix(*c.Output.MediaType, "image/")
				p.target.Output.MediaType = c.Output.MediaType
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
	return nil
}

func (v Vendor) bindCreativeImages(p *projection, images []string) {
	if v == Recraft {
		var styles []string
		for i, image := range images {
			if p.imageFields[i] == "image_url" {
				p.body["image_url"] = image
			} else {
				styles = append(styles, image)
			}
		}
		if len(styles) > 0 {
			p.body["style_reference_urls"] = styles
		}
		return
	}
	var blobs []map[string]json.RawMessage
	for i, image := range images {
		blob := map[string]json.RawMessage{"usage": rawValue("general")}
		if len(p.references) == len(images) {
			blob = copyFields(p.references[i], "source")
		}
		blob["source"] = rawValue(map[string]string{"uploadId": image})
		blobs = append(blobs, blob)
	}
	if len(blobs) > 0 {
		p.body["referenceBlobs"] = blobs
	}
}
