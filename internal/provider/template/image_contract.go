package template

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// References are a closed vocabulary. A template must consume every requested
// constraint in Submit; capability flags alone cannot authorize dropping intent.
func imageScalarReference(ref string) bool {
	switch ref {
	case "image.operation", "image.messages[0].parts[0].text",
		"image.output.count.mode", "image.output.count.value",
		"image.output.geometry.mode", "image.output.geometry.pixels.width", "image.output.geometry.pixels.height",
		"image.output.geometry.aspect_ratio.width", "image.output.geometry.aspect_ratio.height",
		"image.output.geometry.ratio_label", "image.output.geometry.resolution",
		"image.output.geometry.original_pixels.width", "image.output.geometry.original_pixels.height",
		"image.output.media_type", "image.output.background", "image.output.text_mode",
		"image.generation.negative_prompt", "image.generation.seed", "image.generation.quality":
		return true
	}
	return false
}

func imageInputReference(ref string) bool {
	return ref == "image.input.base64" || ref == "image.input.url" || ref == "image.input.media_type" || ref == "image.input.role"
}

func imageBodyReferences(v Value) map[string]bool {
	refs := map[string]bool{}
	var walk func(Value)
	walk = func(n Value) {
		if n.kind == valueRef || n.kind == valueEnum {
			refs[n.ref] = true
		}
		if n.forEach != nil {
			refs[n.forEach.path] = true
			walk(n.forEach.item)
		}
		if n.optional != nil {
			walk(*n.optional)
		}
		for _, child := range n.object {
			walk(child)
		}
		for _, child := range n.array {
			walk(child)
		}
	}
	walk(v)
	return refs
}

func validateImageTemplate(d Definition) error {
	if d.ImageContract != "" && d.ImageContract != ic.RequestVersion {
		return fmt.Errorf("unsupported image contract version")
	}
	var walk func(Value, bool) error
	walk = func(v Value, inLoop bool) error {
		switch v.kind {
		case valueEnum:
			if d.ImageContract == "" || !imageEnumReference(v.ref) {
				return fmt.Errorf("$enum requires an image categorical reference; model, prompt, counts and image bytes must remain direct references")
			}
			return walk(Value{kind: valueRef, ref: v.ref}, inLoop)
		case valueRef:
			if d.ImageContract != "" && inLoop && !imageInputReference(v.ref) {
				return fmt.Errorf("image input loops can read only image.input fields")
			}
			if d.ImageContract == "" {
				if strings.HasPrefix(v.ref, "image.") {
					return fmt.Errorf("image references require image_contract")
				}
			} else if imageInputReference(v.ref) {
				if !inLoop {
					return fmt.Errorf("image.input references require an image.inputs loop")
				}
			} else if !imageScalarReference(v.ref) && v.ref != "route.model" && v.ref != "request.request_id" && v.ref != "remote.id" && v.ref != "remote.provider_request_id" {
				return fmt.Errorf("image templates cannot read legacy semantic reference %q", v.ref)
			}
		case valueForEach:
			if v.forEach == nil {
				return fmt.Errorf("missing loop")
			}
			if d.ImageContract != "" {
				if inLoop || v.forEach.path != "image.inputs" {
					return fmt.Errorf("image templates support one level of image.inputs iteration")
				}
				refs := imageBodyReferences(v.forEach.item)
				if refs["image.input.base64"] == refs["image.input.url"] {
					return fmt.Errorf("image input loop must consume exactly one of image.input.base64 or image.input.url")
				}
			} else if strings.HasPrefix(v.forEach.path, "image.") {
				return fmt.Errorf("image loop requires image_contract")
			}
			return walk(v.forEach.item, true)
		case valueMissingOptional:
			if d.ImageContract == "" || v.optional == nil || (v.optional.kind != valueRef && v.optional.kind != valueEnum) || !imageScalarReference(v.optional.ref) || v.optional.ref == "image.messages[0].parts[0].text" || v.optional.ref == "image.output.count.value" {
				return fmt.Errorf("$omit_if_missing requires an optional image scalar reference")
			}
			return walk(*v.optional, inLoop)
		case valueBase64, valueOptional:
			if d.ImageContract != "" {
				return fmt.Errorf("image templates require image.input references and $omit_if_missing")
			}
			if v.optional != nil {
				return walk(*v.optional, inLoop)
			}
		case valueObject:
			for _, child := range v.object {
				if err := walk(child, inLoop); err != nil {
					return err
				}
			}
		case valueArray:
			for _, child := range v.array {
				if err := walk(child, inLoop); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(d.Submit.Body, false); err != nil {
		return err
	}
	if d.ImageContract != "" {
		refs := imageBodyReferences(d.Submit.Body)
		for _, ref := range []string{"image.messages[0].parts[0].text"} {
			if !refs[ref] {
				return fmt.Errorf("image template must consume %s in its submit body", ref)
			}
		}
		if !refs["route.model"] && !strings.Contains(d.Submit.Path, "{model}") {
			return fmt.Errorf("image template must consume the frozen upstream model")
		}
		if len(d.Capability.Kinds) != 1 || d.Capability.Kinds[0] != media.KindImage || len(d.Capability.Operations) == 0 {
			return fmt.Errorf("image template requires image capabilities")
		}
		for op := range d.Capability.Operations {
			if op != media.OperationGenerate && op != media.OperationEdit {
				return fmt.Errorf("image template supports generate and edit only")
			}
		}
		if len(d.Capability.Operations) > 1 && !refs["image.operation"] {
			return fmt.Errorf("multi-operation image template must consume image.operation")
		}
	}
	if d.Poll != nil {
		if err := walk(d.Poll.Body, false); err != nil {
			return err
		}
	}
	if d.Cancel != nil {
		if err := walk(d.Cancel.Body, false); err != nil {
			return err
		}
	}
	return nil
}

func (template *Template) imageRequest(r media.Request) (media.Request, error) {
	projected, _, err := template.imageRequestWithOmissions(r)
	return projected, err
}

func (template *Template) imageRequestWithOmissions(r media.Request) (media.Request, []media.ImageOmission, error) {
	if r.ImageCodecRevision == media.ImageCodecRevision && r.ImageContract != nil {
		return template.projectImageRequest(r)
	}
	projected, err := template.strictImageRequest(r)
	return projected, nil, err
}

func (template *Template) strictImageRequest(r media.Request) (media.Request, error) {
	if template == nil || template.definition.ImageContract != ic.RequestVersion || r.ImageContract == nil || !media.SupportsImageCodec(r.ImageCodecRevision, r.ImageContract) {
		return media.Request{}, fmt.Errorf("exact image template and codec versions are required")
	}
	c := r.ImageContract
	if err := media.ValidateImageRequest(*c); err != nil {
		return media.Request{}, err
	}
	if (c.Operation != "generate" && c.Operation != "edit") || len(c.Messages) != 1 || c.Messages[0].Role != "user" || len(c.Messages[0].Parts) == 0 || c.Messages[0].Parts[0].Type != "text" {
		return media.Request{}, fmt.Errorf("image template requires one user text followed by input images")
	}
	if len(c.Extensions) != 0 {
		return media.Request{}, fmt.Errorf("image template cannot consume extensions")
	}
	refs := imageBodyReferences(template.definition.Submit.Body)
	required := []string{"image.output.count.value"}
	need := func(ref string) { required = append(required, ref) }
	if c.Output.Count.Mode == "at_most" {
		// The completion lifecycle currently requires the requested output count.
		// Do not claim bounded-count semantics until that lifecycle opts in too.
		return media.Request{}, fmt.Errorf("image template execution currently requires exact or auto output counts")
	}
	if g := c.Output.Geometry; g != nil {
		if g.Mode == "auto" {
			need("image.output.geometry.mode")
		}
		if g.Pixels != nil {
			need("image.output.geometry.pixels.width")
			need("image.output.geometry.pixels.height")
		}
		if g.OriginalPixels != nil {
			need("image.output.geometry.original_pixels.width")
			need("image.output.geometry.original_pixels.height")
		}
		if g.AspectRatio != nil {
			need("image.output.geometry.aspect_ratio.width")
			need("image.output.geometry.aspect_ratio.height")
		}
		if g.RatioLabel != nil {
			need("image.output.geometry.ratio_label")
		}
		if g.Resolution != nil {
			need("image.output.geometry.resolution")
		}
	}
	if c.Output.MediaType != nil {
		need("image.output.media_type")
	}
	if c.Output.Background != nil {
		need("image.output.background")
	}
	if c.Output.TextMode != nil {
		if *c.Output.TextMode == "require" {
			return media.Request{}, fmt.Errorf("image template result mapping cannot promise required generated text")
		}
		need("image.output.text_mode")
	}
	if g := c.Generation; g != nil {
		if g.NegativePrompt != nil {
			need("image.generation.negative_prompt")
		}
		if g.Seed != nil {
			need("image.generation.seed")
		}
		if g.Quality != nil {
			need("image.generation.quality")
		}
	}
	// Admission's projection deduplicates assets. Encoding follows message order,
	// including repeats, rather than trusting a stale flat input list or catalog order.
	assets := map[string]ic.Asset{}
	bindings := map[string]ic.Binding{}
	usedAssets, usedBindings := map[string]bool{}, map[string]bool{}
	for _, a := range c.Assets {
		assets[a.ID] = a
	}
	for _, b := range c.Bindings {
		if (b.Role != "source" && b.Role != "reference") || b.Mask != nil || b.TargetBindingID != "" || len(b.Extensions) != 0 {
			return media.Request{}, fmt.Errorf("image template cannot consume masks, specialized bindings or binding extensions")
		}
		bindings[b.ID] = b
	}
	inputs := []media.ArtifactReference{}
	for index, p := range c.Messages[0].Parts {
		if len(p.Extensions) != 0 || p.Extension != nil {
			return media.Request{}, fmt.Errorf("image template cannot consume part extensions")
		}
		if index == 0 {
			continue
		}
		if p.Type != "image" {
			return media.Request{}, fmt.Errorf("image template cannot flatten interleaved text or history")
		}
		b := bindings[p.BindingID]
		a := assets[b.AssetID]
		if a.Source.Kind != "artifact" {
			return media.Request{}, fmt.Errorf("image inputs require host artifacts")
		}
		usedAssets[a.ID], usedBindings[b.ID] = true, true
		inputs = append(inputs, media.ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
	}
	if len(usedAssets) != len(assets) || len(usedBindings) != len(bindings) {
		return media.Request{}, fmt.Errorf("image template cannot drop unreferenced assets or bindings")
	}
	if len(inputs) > maxArrayItems {
		return media.Request{}, fmt.Errorf("too many image inputs")
	}
	if len(inputs) > 0 {
		need("image.inputs")
		need("image.input.media_type")
		need("image.input.role")
	}
	for _, ref := range required {
		if !refs[ref] {
			return media.Request{}, fmt.Errorf("image template does not consume %s", ref)
		}
	}
	projected, err := media.RequestFromImageContract(*c)
	if err != nil {
		return media.Request{}, err
	}
	projected.Inputs = inputs
	projected.RequestID = r.RequestID
	if err := checkImageEnums(template.definition.Submit.Body, &renderContext{snapshot: provider.ExecutionSnapshot{Request: projected}}); err != nil {
		return media.Request{}, err
	}
	return projected, nil
}

// resolveImage reads only validated IR. Profile values remain complete objects;
// equal label strings do not establish equivalence between provider profiles.
func (contextValue *renderContext) resolveImage(ref string) (any, bool, error) {
	if imageInputReference(ref) {
		if contextValue.current == nil {
			return nil, false, fmt.Errorf("image.input requires an input loop")
		}
		if ref == "image.input.role" {
			return contextValue.current.role, true, nil
		}
		return inputField(*contextValue.current, strings.TrimPrefix(ref, "image.input."))
	}
	if ref == "image.inputs" {
		items := make([]any, len(contextValue.snapshot.Request.Inputs))
		return items, true, nil
	}
	if ref == "image.messages[0].parts[0].text" {
		return *contextValue.snapshot.Request.ImageContract.Messages[0].Parts[0].Text, true, nil
	}
	if ref == "image.output.count.value" {
		if contextValue.snapshot.Request.ImageCodecRevision == media.ImageCodecRevision && contextValue.snapshot.Request.ImageContract.Output.Count.Mode == "auto" {
			return nil, false, nil
		}
		return contextValue.snapshot.Request.Output.Count, true, nil
	}
	raw, err := json.Marshal(contextValue.snapshot.Request.ImageContract)
	if err != nil {
		return nil, false, err
	}
	root, err := decodeJSONValue(raw)
	if err != nil {
		return nil, false, err
	}
	values, err := lookupPath(root, strings.TrimPrefix(ref, "image."))
	if err != nil || len(values) != 1 {
		return nil, false, err
	}
	return values[0], true, nil
}

// PreviewImageRequest uses the same capability check and evaluator as Submit,
// with only built-in sample assets, no credentials or HTTP client. It cannot issue a Job.
func (template *Template) PreviewImageRequest(request media.Request, upstreamModel string) (json.RawMessage, error) {
	if template == nil {
		return nil, fmt.Errorf("template is required")
	}
	snapshot := provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: AdapterRevision,
		TemplateRevision: template.definition.Revision, UpstreamModelID: upstreamModel, Request: request}
	if strings.TrimSpace(upstreamModel) == "" {
		return nil, fmt.Errorf("upstream model is required")
	}
	if template.definition.ImageContract == "" {
		return nil, fmt.Errorf("preview requires an image template")
	}
	if decision := template.PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		return nil, fmt.Errorf("%s: %s", decision.Issue.Param, decision.Issue.Message)
	}
	if err := previewassets.Validate(request); err != nil {
		return nil, err
	}
	value, include, err := template.definition.Submit.Body.eval(newRenderContext(context.Background(), snapshot, &Executor{template: template, inputResolver: previewassets.Resolver{}, maxInputBytes: 1 << 20}, nil))
	if err != nil {
		return nil, err
	}
	if !include {
		return nil, fmt.Errorf("image request body was omitted")
	}
	return json.Marshal(value)
}

// Only categorical fields may be rewritten by an explicit table. Open-ended
// intent (prompt, model, count, bytes, dimensions, seed) cannot become constants.
func imageEnumReference(ref string) bool {
	switch ref {
	case "image.operation", "image.output.count.mode", "image.output.geometry.mode",
		"image.output.geometry.ratio_label", "image.output.geometry.resolution",
		"image.output.media_type", "image.output.background", "image.output.text_mode",
		"image.generation.quality", "image.input.media_type", "image.input.role":
		return true
	}
	return false
}

// Run enum checks before any Artifact reads or upstream I/O, including in loops.
func checkImageEnums(v Value, c *renderContext) error {
	switch v.kind {
	case valueEnum:
		_, _, err := v.eval(c)
		return err
	case valueMissingOptional:
		if v.optional.kind == valueEnum {
			_, _, err := v.eval(c)
			return err
		}
	case valueForEach:
		for _, p := range c.snapshot.Request.ImageContract.Messages[0].Parts[1:] {
			for _, b := range c.snapshot.Request.ImageContract.Bindings {
				if b.ID != p.BindingID {
					continue
				}
				for _, a := range c.snapshot.Request.ImageContract.Assets {
					if a.ID == b.AssetID {
						c.current = &renderInput{role: b.Role, mediaType: a.MediaType}
						if err := checkImageEnums(v.forEach.item, c); err != nil {
							return err
						}
					}
				}
			}
		}
		c.current = nil
	}
	for _, child := range v.object {
		if err := checkImageEnums(child, c); err != nil {
			return err
		}
	}
	for _, child := range v.array {
		if err := checkImageEnums(child, c); err != nil {
			return err
		}
	}
	return nil
}
