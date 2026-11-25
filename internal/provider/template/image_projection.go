package template

import (
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// projectImageRequest keeps the frozen IR intact and derives only the intent
// represented by this template's submit mapping.
func (template *Template) projectImageRequest(r media.Request) (media.Request, []media.ImageOmission, error) {
	if template == nil || template.definition.ImageContract != ic.RequestVersion || !media.SupportsImageCodec(r.ImageCodecRevision, r.ImageContract) {
		return media.Request{}, nil, fmt.Errorf("exact image template and codec versions are required")
	}
	if err := media.ValidateImageRequest(*r.ImageContract); err != nil {
		return media.Request{}, nil, err
	}
	c := r.ImageContract.Clone()
	refs := imageBodyReferences(template.definition.Submit.Body)
	probe := &renderContext{}
	probe.snapshot.Request = r
	probe.snapshot.Request.ImageContract = &c
	// A profile value is mapped only when its complete profile/version/value
	// matches. Never infer equivalence from labels such as "high" or "2K".
	mapped := func(ref string) bool { return imageReferenceMapped(template.definition.Submit.Body, ref, probe) }
	var omissions []media.ImageOmission
	note := func(path, reason string) {
		omissions = append(omissions, media.ImageOmission{Path: path, Reason: reason})
	}
	lastUser := -1
	for i, message := range c.Messages {
		if message.Role == "user" {
			lastUser = i
		}
	}
	if lastUser < 0 {
		return media.Request{}, nil, fmt.Errorf("image template requires a user prompt")
	}
	for i := range c.Messages {
		if i != lastUser {
			note(fmt.Sprintf("messages[%d]", i), "模板仅映射当前用户消息")
		}
	}
	message := c.Messages[lastUser]
	var texts []string
	var images []ic.Part
	usedBindings := map[string]bool{}
	for i, part := range message.Parts {
		path := fmt.Sprintf("messages[%d].parts[%d]", lastUser, i)
		switch part.Type {
		case "text":
			texts = append(texts, *part.Text)
		case "image":
			images = append(images, ic.Part{Type: "image", BindingID: part.BindingID})
			usedBindings[part.BindingID] = true
			if len(part.Extensions) > 0 {
				note(path+".extensions", "模板未映射图片内容扩展")
			}
		default:
			note(path, "模板未映射此内容类型")
		}
	}
	if len(texts) == 0 {
		return media.Request{}, nil, fmt.Errorf("image template requires a user prompt")
	}
	if len(texts) > 1 || len(message.Parts) == 0 || message.Parts[0].Type != "text" {
		note("messages.parts.order", "文本合并为提示词，图片保留顺序")
	}
	if len(images) > 0 && !refs["image.inputs"] {
		return media.Request{}, nil, fmt.Errorf("image template does not map input image bytes")
	}
	text := strings.Join(texts, "\n\n")
	message.Parts = append([]ic.Part{{Type: "text", Text: &text}}, images...)
	c.Messages = []ic.Message{{Role: "user", Parts: message.Parts}}
	if len(c.Extensions) > 0 {
		note("extensions", "模板未映射协议扩展")
		c.Extensions = nil
	}
	c.Provenance = nil
	bindings := make([]ic.Binding, 0, len(usedBindings))
	usedAssets := map[string]bool{}
	for _, binding := range c.Bindings {
		if !usedBindings[binding.ID] {
			if binding.Role == "mask" {
				note("bindings."+binding.ID, "模板未映射蒙版")
			}
			continue
		}
		if binding.Role == "mask" || binding.Mask != nil || binding.TargetBindingID != "" {
			return media.Request{}, nil, fmt.Errorf("image template cannot send a mask as an input image")
		}
		if len(binding.Extensions) > 0 {
			note("bindings."+binding.ID+".extensions", "模板未映射图片绑定扩展")
			binding.Extensions = nil
		}
		for _, asset := range c.Assets {
			if asset.ID != binding.AssetID {
				continue
			}
			probe.current = &renderInput{role: binding.Role, mediaType: asset.MediaType}
			if binding.Role != "source" && !mapped("image.input.role") {
				note("bindings."+binding.ID+".role", "模板未映射图片角色")
			}
			if !mapped("image.input.media_type") {
				note("assets."+asset.ID+".media_type", "模板未映射输入图片格式")
			}
			probe.current = nil
			break
		}
		bindings = append(bindings, binding)
		usedAssets[binding.AssetID] = true
	}
	c.Bindings = bindings
	assets := make([]ic.Asset, 0, len(usedAssets))
	for _, asset := range c.Assets {
		if usedAssets[asset.ID] {
			assets = append(assets, asset)
		} else {
			note("assets."+asset.ID, "图片素材没有在当前用户消息中使用")
		}
	}
	c.Assets = assets
	if c.Operation == "edit" && len(images) == 0 {
		return media.Request{}, nil, fmt.Errorf("image edit requires an input image")
	}
	if count := c.Output.Count; count.Mode != "auto" {
		if !refs["image.output.count.value"] || count.Mode == "at_most" && !mapped("image.output.count.mode") {
			note("output.count", "模板不能表达该成图张数约束")
			c.Output.Count = ic.Count{Mode: "auto"}
		}
	}
	if geometry := c.Output.Geometry; geometry != nil {
		originalPixelsMapped := refs["image.output.geometry.original_pixels.width"] && refs["image.output.geometry.original_pixels.height"]
		if geometry.OriginalPixels != nil && !originalPixelsMapped {
			note("output.geometry.original_pixels", "模板未映射原始像素尺寸")
			geometry.OriginalPixels = nil
		}
		if geometry.Pixels != nil && (!refs["image.output.geometry.pixels.width"] || !refs["image.output.geometry.pixels.height"]) {
			note("output.geometry.pixels", "模板未同时映射像素宽高")
			geometry.Pixels = nil
		}
		if geometry.AspectRatio != nil && (!refs["image.output.geometry.aspect_ratio.width"] || !refs["image.output.geometry.aspect_ratio.height"]) {
			note("output.geometry.aspect_ratio", "模板未同时映射精确比例的宽高")
			geometry.AspectRatio = nil
		}
		if geometry.RatioLabel != nil && !mapped("image.output.geometry.ratio_label") {
			note("output.geometry.ratio_label", "模板未映射比例档位")
			// original_pixels is valid in the IR only with its derived profile
			// companions. Keep those companions when a provider explicitly
			// consumes the source dimensions; the provider body still omits them.
			if !originalPixelsMapped {
				geometry.RatioLabel = nil
			}
		}
		if geometry.Resolution != nil && !mapped("image.output.geometry.resolution") {
			note("output.geometry.resolution", "模板未映射分辨率档位")
			if !originalPixelsMapped {
				geometry.Resolution = nil
			}
		}
		if geometry.OriginalPixels == nil && geometry.Pixels == nil && geometry.AspectRatio == nil && geometry.RatioLabel == nil && geometry.Resolution == nil && (geometry.Mode != "auto" || !refs["image.output.geometry.mode"]) {
			c.Output.Geometry = nil
		}
	}
	if c.Output.MediaType != nil && !mapped("image.output.media_type") {
		note("output.media_type", "模板未映射输出图片格式")
		c.Output.MediaType = nil
	}
	if c.Output.Background != nil && !mapped("image.output.background") {
		note("output.background", "模板未映射背景")
		c.Output.Background = nil
	}
	if c.Output.TextMode != nil && (*c.Output.TextMode == "require" || !mapped("image.output.text_mode")) {
		note("output.text_mode", "模板没有对应的生成文本结果映射")
		c.Output.TextMode = nil
	}
	if generation := c.Generation; generation != nil {
		if generation.NegativePrompt != nil && !refs["image.generation.negative_prompt"] {
			note("generation.negative_prompt", "模板未映射负面提示词")
			generation.NegativePrompt = nil
		}
		if generation.Seed != nil && !refs["image.generation.seed"] {
			note("generation.seed", "模板未映射随机种子")
			generation.Seed = nil
		}
		if generation.Quality != nil && !mapped("image.generation.quality") {
			note("generation.quality", "模板未映射质量等级")
			generation.Quality = nil
		}
		if generation.NegativePrompt == nil && generation.Seed == nil && generation.Quality == nil {
			c.Generation = nil
		}
	}
	projected, err := media.RequestFromImageContract(c)
	if err != nil {
		return media.Request{}, nil, err
	}
	projected.RequestID = r.RequestID
	// Rendering follows message order, including repeated input images.
	projected.Inputs = nil
	for _, part := range images {
		for _, binding := range c.Bindings {
			if binding.ID != part.BindingID {
				continue
			}
			for _, asset := range c.Assets {
				if asset.ID == binding.AssetID {
					projected.Inputs = append(projected.Inputs, media.ArtifactReference{ArtifactID: asset.Source.ArtifactID, MediaType: asset.MediaType})
				}
			}
		}
	}
	if len(projected.Inputs) > maxArrayItems {
		return media.Request{}, nil, fmt.Errorf("too many image inputs")
	}
	return projected, omissions, nil
}

func imageReferenceMapped(value Value, ref string, context *renderContext) bool {
	if value.ref == ref {
		if value.kind == valueRef {
			return true
		}
		if value.kind == valueEnum {
			resolved, exists, err := context.resolve(ref)
			if err != nil || !exists {
				return false
			}
			_, err = value.enum.Apply(resolved)
			return err == nil
		}
	}
	if value.optional != nil && imageReferenceMapped(*value.optional, ref, context) {
		return true
	}
	for _, child := range value.object {
		if imageReferenceMapped(child, ref, context) {
			return true
		}
	}
	for _, child := range value.array {
		if imageReferenceMapped(child, ref, context) {
			return true
		}
	}
	return false
}

func (contextValue *renderContext) mayOmitImageReference(ref string) bool {
	return contextValue.snapshot.Request.ImageCodecRevision == media.ImageCodecRevision &&
		contextValue.snapshot.Request.ImageContract != nil && strings.HasPrefix(ref, "image.") &&
		ref != "image.messages[0].parts[0].text" && ref != "image.input.base64" && ref != "image.operation"
}

func (template *Template) ImageOmissions(r media.Request) ([]media.ImageOmission, error) {
	_, omissions, err := template.imageRequestWithOmissions(r)
	return omissions, err
}
