// Package jsonimage implements vendor Images APIs over the shared
// image contract. Wire differences belong here, outside the OpenAI ingress.
package jsonimage

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

type Vendor string

const (
	Qwen       Vendor = "qwen-images"
	QwenNative Vendor = "qwen-native-images"
	Seedream   Vendor = "seedream-images"
	Grok       Vendor = "grok-images"
	Wan        Vendor = "wan-images"
	Imagen     Vendor = "imagen-images"
	Ideogram   Vendor = "ideogram-v4-images"
	Jimeng     Vendor = "jimeng-images"
	Flux       Vendor = "flux-images"
	Stability  Vendor = "stability-images"
	Hunyuan    Vendor = "hunyuan-images"
	Zhipu      Vendor = "zhipu-images"
	MiniMax    Vendor = "minimax-images"
	Recraft    Vendor = "recraft-images"
	Firefly    Vendor = "firefly-images"
	Version           = "1.0.0"
)

func (v Vendor) AdapterRevision() string { return "plugin/" + string(v) + "/" + Version }

func Vendors() []Vendor {
	return []Vendor{Qwen, QwenNative, Seedream, Grok, Wan, Imagen, Ideogram, Jimeng, Flux, Stability, Hunyuan, Zhipu, MiniMax, Recraft, Firefly}
}
func (v Vendor) valid() bool { return slices.Contains(Vendors(), v) }

func (v Vendor) Name() string {
	return map[Vendor]string{Qwen: "千问 · OpenAI 兼容", QwenNative: "千问 · DashScope 原生", Seedream: "火山方舟 · 豆包 Seedream", Grok: "Grok Images", Wan: "万相 · DashScope", Imagen: "Google Imagen", Ideogram: "Ideogram 4.0", Jimeng: "即梦 API", Flux: "FLUX · BFL", Stability: "Stability AI", Hunyuan: "腾讯混元", Zhipu: "智谱 Images", MiniMax: "MiniMax Images", Recraft: "Recraft", Firefly: "Adobe Firefly"}[v]
}

func (v Vendor) Capabilities() []string {
	switch v {
	case Jimeng, QwenNative, Wan, Flux, Hunyuan, Firefly:
		return []string{"image.generate", "image.edit", "job.async", "poll"}
	case Stability:
		return []string{"image.generate", "image.edit", "image.upscale", "job.async", "poll"}
	case Zhipu:
		return []string{"image.generate", "job.async", "poll"}
	case Imagen:
		return []string{"image.generate"}
	default:
		return []string{"image.generate", "image.edit"}
	}
}

func (v Vendor) PlanSubmission(s provider.CapabilitySnapshot) provider.CapabilityDecision {
	if err := s.Validate(); err != nil {
		return provider.UnsupportedCapability("request", "Invalid image request")
	}
	if _, err := v.project(s); err != nil {
		return provider.UnsupportedCapability("image_contract", err.Error())
	}
	return provider.LosslessCapability()
}

type projection struct {
	references  []map[string]json.RawMessage
	imageFields []string
	path        string
	body        map[string]any
	inputs      []media.ArtifactReference
	warnings    []string
	target      *media.ImageTargetEvidence
}

func (v Vendor) project(s provider.CapabilitySnapshot) (projection, error) {
	p, err := v.projectCore(s)
	if err != nil || len(s.Request.ImageRulePaths) == 0 {
		return p, err
	}
	return v.projectRuleFields(s, p)
}

func (v Vendor) projectCore(s provider.CapabilitySnapshot) (projection, error) {
	p := projection{path: "/images/generations", body: map[string]any{"model": s.UpstreamModelID}}
	r := s.Request
	if !v.valid() || s.Protocol != "CUSTOM" || s.AdapterRevision != v.AdapterRevision() || s.TemplateRevision != "" {
		return p, fmt.Errorf("image plugin revision does not match the route")
	}
	if r.ImageContract == nil || r.ImageCodecRevision != media.ImageCodecRevision {
		return p, fmt.Errorf("image plugin requires the current image intermediate contract")
	}
	if r.NativeRequest != nil && r.NativeRequest.Stream {
		return p, fmt.Errorf("this image plugin supports synchronous requests only")
	}
	c := r.ImageContract
	if c.Operation != "generate" && c.Operation != "edit" && (v != Stability || c.Operation != "upscale") {
		return p, fmt.Errorf("this image plugin supports generation and reference-image editing")
	}
	note := func(path string) {
		p.warnings = append(p.warnings, "Omitted "+path+": no equivalent in "+string(v)+" basic image conversion")
	}
	last := -1
	for i, m := range c.Messages {
		if m.Role == "user" {
			last = i
		}
	}
	if last < 0 {
		return p, fmt.Errorf("image request requires a user message")
	}
	for i := range c.Messages {
		if i != last {
			note(fmt.Sprintf("messages[%d]", i))
		}
	}
	assets := make(map[string]ic.Asset, len(c.Assets))
	bindings := make(map[string]ic.Binding, len(c.Bindings))
	for _, a := range c.Assets {
		assets[a.ID] = a
	}
	for _, b := range c.Bindings {
		bindings[b.ID] = b
	}
	var texts []string
	for i, part := range c.Messages[last].Parts {
		path := fmt.Sprintf("messages[%d].parts[%d]", last, i)
		if len(part.Extensions) > 0 {
			note(path + ".extensions")
		}
		switch part.Type {
		case "text":
			if part.Text != nil {
				texts = append(texts, *part.Text)
			}
		case "image":
			b, ok := bindings[part.BindingID]
			if !ok {
				return p, fmt.Errorf("image binding is missing")
			}
			if b.Role == "mask" {
				if v != Stability {
					note(path + ".mask")
				}
				continue
			}
			a, ok := assets[b.AssetID]
			if !ok {
				return p, fmt.Errorf("image asset is missing")
			}
			if a.Source.Kind != "artifact" {
				note(path + ".provider_reference")
				continue
			}
			if len(b.Extensions) > 0 {
				note(path + ".binding.extensions")
			}
			p.inputs = append(p.inputs, media.ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
		default:
			note(path)
		}
	}
	for _, b := range c.Bindings {
		if b.Role == "mask" && v != Stability {
			note("bindings." + b.ID)
		}
	}
	for _, ext := range c.Extensions {
		if ext.Namespace != v.Namespace() || ext.Version != Version {
			note("extensions." + ext.Namespace)
		}
	}
	p.body["prompt"] = strings.Join(texts, "\n")
	if v.creative() {
		err := v.encodeCreative(c, &p, note)
		return p, err
	}
	if v.imageAPI() {
		err := v.encodeImageAPI(c, &p, note)
		return p, err
	}
	p.body["response_format"] = "b64_json"
	if v == Qwen {
		p.body["response_format"] = "url"
	}
	if v == Grok && len(p.inputs) > 0 {
		p.path = "/images/edits"
	}
	p.target = &media.ImageTargetEvidence{CodecRevision: media.ImageCodecRevision, AdapterRevision: v.AdapterRevision(), Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
	if c.Output.Count.Mode == "exact" && v != Seedream && v != Ideogram && v != Jimeng {
		count := *c.Output.Count.Value
		p.body["n"] = count
		p.target.Output.Count = ic.Count{Mode: "exact", Value: &count}
	} else if c.Output.Count.Mode != "auto" {
		note("output.count")
	}
	// Seedream's default is a single image. Omit the optional group switch:
	// newer Pro/Flash models do not accept sequential_image_generation at all.
	if g := c.Generation; g != nil {
		if g.NegativePrompt != nil {
			if v == Qwen || v.DashScope() || v == Imagen {
				p.body["negative_prompt"] = *g.NegativePrompt
			} else {
				note("generation.negative_prompt")
			}
		}
		if g.Seed != nil && g.Seed.Mode == "fixed" {
			if v == Qwen || v == Seedream || v.DashScope() || v == Imagen || v == Jimeng {
				p.body["seed"] = json.Number(g.Seed.Value)
			} else {
				note("generation.seed")
			}
		}
		if g.Quality != nil {
			note("generation.quality")
		}
	}
	if c.Output.Background != nil {
		note("output.background")
	}
	if c.Output.TextMode != nil {
		note("output.text_mode")
	}
	if c.Output.MediaType != nil {
		mime := *c.Output.MediaType
		if (v == Seedream || v == Imagen) && (mime == "image/png" || mime == "image/jpeg") {
			p.body["output_format"] = strings.TrimPrefix(mime, "image/")
			p.target.Output.MediaType = &mime
		} else {
			note("output.media_type")
		}
	}
	v.projectGeometry(c.Output.Geometry, &p, note)
	if v == Jimeng {
		err := encodeJimeng(c, &p, note)
		return p, err
	}
	if v.structured() {
		if err := v.encodeStructured(c, &p, note); err != nil {
			return p, err
		}
		return p, nil
	}
	if err := v.restoreOptions(c, &p); err != nil {
		return p, err
	}
	if v == Seedream && r.LocalImageIndex == 0 && optionString(p.body["sequential_image_generation"]) == "auto" {
		if c.Output.Count.Mode != "at_most" || c.Output.Count.Value == nil {
			return p, fmt.Errorf("group generation requires a frozen maximum image count")
		}
		count := *c.Output.Count.Value
		p.target.Output.Count = ic.Count{Mode: "at_most", Value: &count}
		p.warnings = slices.DeleteFunc(p.warnings, func(w string) bool { return strings.HasPrefix(w, "Omitted output.count:") })
	}
	return p, nil
}

func (v Vendor) projectGeometry(source *ic.Geometry, p *projection, note func(string)) {
	if source == nil || source.Mode == "auto" {
		return
	}
	// Geometry here is a request hint. Vendor/model pixel rounding is not an
	// exact completion constraint; the original contract remains immutable.
	g := *source
	if v != Grok && v != Imagen {
		pixels := g.Pixels
		if pixels == nil {
			pixels = g.OriginalPixels
		}
		if pixels != nil {
			p.body["size"] = fmt.Sprintf("%dx%d", pixels.Width, pixels.Height)
			return
		}
	} else if g.Pixels != nil {
		approx, err := ic.ApproximateGeometry(*g.Pixels)
		if err == nil {
			g = *approx
			p.warnings = append(p.warnings, "Approximated output.geometry.pixels as aspect_ratio and resolution")
		}
	}
	if g.AspectRatio != nil {
		note("output.geometry.aspect_ratio")
		g.AspectRatio = nil
	}
	for _, field := range []struct {
		name  string
		value **ic.ProfileValue
	}{{"ratio_label", &g.RatioLabel}, {"resolution", &g.Resolution}} {
		value := *field.value
		if value == nil {
			continue
		}
		switch {
		case value.Profile == "media2api.image.geometry" && value.Version == "1.0.0":
		case value.Profile == "google.gemini.image-config" && value.Version == "1.0.0":
			candidate := &ic.Geometry{Mode: "constrained"}
			if field.name == "ratio_label" {
				candidate.RatioLabel = ic.GeometryProfileValue(value.Value)
			} else {
				candidate.Resolution = ic.GeometryProfileValue(value.Value)
			}
			if _, err := ic.PreferredGeometryPixels(candidate); err == nil {
				*field.value = ic.GeometryProfileValue(value.Value)
			} else {
				note("output.geometry." + field.name)
				*field.value = nil
			}
		default:
			note("output.geometry." + field.name)
			*field.value = nil
		}
	}
	if v == Grok || v == Imagen {
		if g.RatioLabel != nil {
			if v == Grok && len(p.inputs) == 1 {
				note("output.geometry.ratio_label")
			} else {
				p.body["aspect_ratio"] = g.RatioLabel.Value
			}
		}
		if g.Resolution != nil {
			p.body["resolution"] = strings.ToLower(g.Resolution.Value)
		}
		return
	}
	if g.RatioLabel == nil && g.Resolution == nil {
		return
	}
	if pixels, err := ic.PreferredGeometryPixels(&g); err == nil {
		p.body["size"] = fmt.Sprintf("%dx%d", pixels.Width, pixels.Height)
	} else {
		note("output.geometry")
	}
}

func (v Vendor) bindImages(p *projection, images []string) {
	if v.creative() {
		v.bindCreativeImages(p, images)
		return
	}
	if v == Stability {
		for i, image := range images {
			p.body[p.imageFields[i]] = image
		}
		return
	}
	if v == MiniMax {
		if len(images) > 0 {
			refs := make([]map[string]json.RawMessage, len(images))
			for i, image := range images {
				refs[i] = map[string]json.RawMessage{"type": rawValue("character")}
				if len(p.references) == len(images) {
					refs[i] = copyFields(p.references[i], "image_file")
				}
				refs[i]["image_file"] = rawValue(image)
			}
			p.body["subject_reference"] = refs
		}
		return
	}
	if v == Flux {
		for i, image := range images {
			field := fluxImageField(i + 1)
			if len(p.imageFields) == len(images) {
				field = p.imageFields[i]
			}
			p.body[field] = image
		}
		return
	}
	if v == Hunyuan {
		if len(images) > 0 {
			if strings.HasPrefix(images[0], "data:") {
				_, encoded, _ := strings.Cut(images[0], ",")
				p.body["ContentImage"] = map[string]any{"Base64": encoded}
			} else {
				p.body["ContentImage"] = map[string]any{"Url": images[0]}
			}
		}
		return
	}
	if v == Jimeng {
		if len(images) > 0 {
			p.body["image_urls"] = images
		}
		return
	}
	if v.structured() {
		v.bindStructuredImages(p, images)
		return
	}
	if len(images) == 0 {
		return
	}
	if v == Grok {
		refs := make([]map[string]string, len(images))
		for i, image := range images {
			refs[i] = map[string]string{"url": image}
		}
		if len(refs) == 1 {
			p.body["image"] = refs[0]
		} else {
			p.body["images"] = refs
		}
	} else if len(images) == 1 {
		p.body["image"] = images[0]
	} else {
		p.body["image"] = images
	}
}
