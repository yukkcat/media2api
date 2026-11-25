package media

import (
	"fmt"
	"strings"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// RequestFromImageContract derives the host admission projection from
// the same authoritative IR used by encoders. Callers must never supply a
// second, conflicting count, model, dimensions or asset allow-list.
func RequestFromImageContract(contract ic.Request) (Request, error) {
	if err := ValidateImageRequest(contract); err != nil {
		return Request{}, err
	}
	c := contract.Clone()
	r := Request{Kind: KindImage, Operation: Operation(c.Operation), PublicModelID: c.Model,
		Output: OutputOptions{Count: 1}, ImageContract: &c, ImageCodecRevision: ImageCodecRevision}
	if err := projectImageIntent(&r, &c); err != nil {
		return Request{}, err
	}
	assets := make(map[string]ic.Asset, len(c.Assets))
	bindings := make(map[string]ic.Binding, len(c.Bindings))
	for _, a := range c.Assets {
		if a.Source.Kind != "artifact" {
			return Request{}, conversionError("assets", "provider references require a scoped resolver")
		}
		assets[a.ID] = a
	}
	for _, b := range c.Bindings {
		bindings[b.ID] = b
		if b.Role == "mask" {
			if r.Mask != nil {
				return Request{}, conversionError("bindings", "host admission currently supports one mask")
			}
			a := assets[b.AssetID]
			ref := ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType}
			r.Mask = &ref
		}
	}
	// Admission's artifact allow-list follows message order, independently of
	// the asset catalog order. An asset may be both a source and a mask.
	seen := map[string]bool{}
	for _, m := range c.Messages {
		for _, p := range m.Parts {
			if p.Type != "image" {
				continue
			}
			a := assets[bindings[p.BindingID].AssetID]
			if !seen[a.ID] {
				r.Inputs = append(r.Inputs, ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
				seen[a.ID] = true
			}
		}
	}
	if err := r.ValidatePayload(); err != nil {
		return Request{}, err
	}
	return r, nil
}

// projectImageIntent updates scalar admission fields without resolving assets.
func projectImageIntent(r *Request, c *ic.Request) error {
	var texts []string
	for _, m := range c.Messages {
		for _, p := range m.Parts {
			if p.Type == "text" {
				texts = append(texts, *p.Text)
			}
		}
	}
	r.Prompt = strings.Join(texts, "\n\n")
	if c.Output.Count.Value != nil {
		r.Output.Count = *c.Output.Count.Value
	}
	if g := c.Output.Geometry; g != nil {
		if g.Pixels != nil {
			r.Output.Width, r.Output.Height = int(g.Pixels.Width), int(g.Pixels.Height)
		} else if ic.IsPlatformGeometry(g) {
			pixels, err := ic.PreferredGeometryPixels(g)
			if err != nil {
				return err
			}
			if g.OriginalPixels != nil {
				pixels = *g.OriginalPixels
			}
			r.Output.Width, r.Output.Height = int(pixels.Width), int(pixels.Height)
		}
		if g.AspectRatio != nil {
			r.Output.AspectRatio = fmt.Sprintf("%d:%d", g.AspectRatio.Width, g.AspectRatio.Height)
		}
		if g.RatioLabel != nil {
			r.Output.AspectRatio = g.RatioLabel.Value
		}
	}
	if c.Generation != nil {
		if c.Generation.NegativePrompt != nil {
			r.NegativePrompt = *c.Generation.NegativePrompt
		}
		if c.Generation.Quality != nil {
			r.Output.Quality = c.Generation.Quality.Value
		}
	}
	return nil
}
