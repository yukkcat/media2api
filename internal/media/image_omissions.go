package media

import (
	"encoding/json"
	"fmt"
	"strings"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// ImageOmission explains which source intent has no representation in a target
// protocol. It never changes the frozen request or the admission output policy.
type ImageOmission struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ImageTargetEvidence records the output constraints actually sent by a
// frozen custom template or trusted code adapter.
type ImageTargetEvidence struct {
	CodecRevision    string    `json:"codec_revision"`
	TemplateRevision string    `json:"template_revision,omitempty"`
	AdapterRevision  string    `json:"adapter_revision,omitempty"`
	Output           ic.Output `json:"output"`
}

func (e ImageTargetEvidence) MatchesRoute(protocol, adapter, template, codec string) bool {
	if protocol != "CUSTOM" || e.CodecRevision != ImageCodecRevision || e.CodecRevision != codec {
		return false
	}
	if template != "" {
		return e.TemplateRevision == template && e.AdapterRevision == ""
	}
	return strings.HasPrefix(adapter, "plugin/") && e.AdapterRevision == adapter && e.TemplateRevision == ""
}

func CloneImageTargetEvidence(value *ImageTargetEvidence) *ImageTargetEvidence {
	if value == nil {
		return nil
	}
	raw, _ := json.Marshal(value)
	var copy ImageTargetEvidence
	_ = json.Unmarshal(raw, &copy)
	return &copy
}

// ImageTargetIntent is shared by encoding, preview and completion validation.
// Only the new codec opts into omission. Persisted older jobs stay strict.
func (r Request) ImageTargetIntent(protocol string) (*ic.Request, []ImageOmission) {
	if r.ImageContract == nil || r.ImageCodecRevision != ImageCodecRevision || (protocol != "OPENAI" && protocol != "GEMINI" && protocol != "MEDIA2API") {
		return r.ImageContract, nil
	}
	c := r.ImageContract.Clone()
	var omitted []ImageOmission
	note := func(path, reason string) { omitted = append(omitted, ImageOmission{path, reason}) }
	if c.Generation != nil {
		if c.Generation.NegativePrompt != nil && protocol != "MEDIA2API" {
			note("generation.negative_prompt", "目标图片接口没有独立的负面提示词参数")
			c.Generation.NegativePrompt = nil
		}
		if c.Generation.Seed != nil {
			note("generation.seed", "目标插件未配置此种子格式的映射")
			c.Generation.Seed = nil
		}
		if q := c.Generation.Quality; q != nil && (protocol == "GEMINI" || q.Profile != "openai.images.quality" || q.Version != imageCodecVersion) {
			if q.Value != "auto" {
				note("generation.quality", "目标图片接口没有对应的质量等级")
			}
			c.Generation.Quality = nil
		}
		if c.Generation.Quality == nil && c.Generation.NegativePrompt == nil {
			c.Generation = nil
		}
	}
	if protocol == "GEMINI" {
		if c.Output.Count.Mode != "auto" {
			note("output.count", "Gemini 没有对应的成图张数参数；省略张数，不拆分请求，返回实际生成的图片")
			c.Output.Count = ic.Count{Mode: "auto"}
		}
		if c.Output.Background != nil {
			if *c.Output.Background != "auto" {
				note("output.background", "Gemini 没有对应的背景参数")
			}
			c.Output.Background = nil
		}
		if c.Output.MediaType != nil {
			note("output.media_type", "Gemini 没有对应的输出编码参数，返回图片的实际格式")
			c.Output.MediaType = nil
		}
	} else {
		if c.Output.Count.Mode == "at_most" {
			note("output.count", "OpenAI n 不能表达最多张数，省略后按默认单图调用")
			c.Output.Count = ic.Count{Mode: "auto"}
		}
		if c.Output.TextMode != nil {
			note("output.text_mode", "OpenAI Images 没有生成附带文本的对应参数")
			c.Output.TextMode = nil
		}
		// The current user message is the representable prompt. Historical and
		// system roles have no Images equivalent; never prepend them as a prompt.
		lastUser := -1
		for i, m := range c.Messages {
			if m.Role == "user" {
				lastUser = i
			}
		}
		if lastUser >= 0 {
			for i := range c.Messages {
				if i != lastUser {
					note(fmt.Sprintf("messages[%d]", i), "OpenAI Images 仅使用最后一条用户消息，省略历史消息和系统指令")
				}
			}
			c.Messages = c.Messages[lastUser : lastUser+1]
		}
	}
	projectImageGeometry(&c, protocol, note)
	allowedExtension := geminiOptions
	if protocol == "OPENAI" || protocol == "MEDIA2API" {
		allowedExtension = openAIOptions
	}
	extensions := c.Extensions[:0]
	for _, ext := range c.Extensions {
		if ext.Namespace == allowedExtension {
			extensions = append(extensions, ext)
		} else {
			note("extensions."+ext.Namespace, "目标协议没有这些专有参数的映射")
		}
	}
	c.Extensions = extensions
	for mi := range c.Messages {
		parts := c.Messages[mi].Parts[:0]
		for pi, p := range c.Messages[mi].Parts {
			path := fmt.Sprintf("messages[%d].parts[%d]", mi, pi)
			if p.Type != "text" && p.Type != "image" {
				note(path, "目标图片接口没有此内容类型的映射")
				continue
			}
			exts := p.Extensions[:0]
			for _, ext := range p.Extensions {
				if protocol == "GEMINI" && ext.Namespace == geminiPart {
					exts = append(exts, ext)
				} else {
					note(path+".extensions."+ext.Namespace, "目标协议没有此内容元数据的映射")
				}
			}
			p.Extensions = exts
			parts = append(parts, p)
		}
		c.Messages[mi].Parts = parts
	}
	if (protocol == "OPENAI" || protocol == "MEDIA2API") && len(c.Messages) == 1 {
		var texts []string
		var pictures []ic.Part
		for _, p := range c.Messages[0].Parts {
			if p.Type == "text" {
				texts = append(texts, *p.Text)
			} else {
				pictures = append(pictures, p)
			}
		}
		text := strings.Join(texts, "\n\n")
		if len(texts) > 1 || (len(c.Messages[0].Parts) > 0 && c.Messages[0].Parts[0].Type != "text") {
			note("messages.parts.order", "文本合并为 prompt，图片保留顺序；省略文本与图片交错的位置关系")
		}
		c.Messages[0].Parts = append([]ic.Part{{Type: "text", Text: &text}}, pictures...)
	}
	usedBindings, usedAssets := map[string]bool{}, map[string]bool{}
	firstSource := ""
	for _, m := range c.Messages {
		for _, p := range m.Parts {
			if p.Type == "image" {
				usedBindings[p.BindingID] = true
				if firstSource == "" {
					firstSource = p.BindingID
				}
			}
		}
	}
	bindings := c.Bindings[:0]
	for _, b := range c.Bindings {
		if b.Role == "mask" {
			validOpenAIMask := (protocol == "OPENAI" || protocol == "MEDIA2API") && b.Mask != nil && *b.Mask == (ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}) && b.TargetBindingID == firstSource
			if !validOpenAIMask {
				note("bindings."+b.ID, "目标接口没有对应的蒙版参数")
				continue
			}
		} else if !usedBindings[b.ID] {
			continue
		}
		if b.Role != "source" && b.Role != "mask" {
			note("bindings."+b.ID+".role", "保留参考图，省略目标接口不能表达的图片角色")
			b.Role = "source"
		}
		if len(b.Extensions) > 0 {
			note("bindings."+b.ID+".extensions", "目标接口没有图片绑定扩展的映射")
			b.Extensions = nil
		}
		usedAssets[b.AssetID] = true
		bindings = append(bindings, b)
	}
	c.Bindings = bindings
	assets := c.Assets[:0]
	for _, a := range c.Assets {
		if usedAssets[a.ID] {
			assets = append(assets, a)
		}
	}
	c.Assets = assets
	if (protocol == "OPENAI" || protocol == "MEDIA2API") && c.Operation == "edit" && firstSource == "" {
		note("operation", "保留下来的用户消息没有图片，按文生图请求转换")
		c.Operation = "generate"
	}
	// Source provenance belongs to the frozen IR, whose paths may no longer
	// exist in the target projection. The separate omissions record the losses.
	c.Provenance = nil
	return &c, omitted
}

// Preserve representable geometry components independently. Historical jobs
// never call this projection. Exact pixels remain exact on OpenAI; Gemini
// receives the existing platform ratio/tier approximation.
func projectImageGeometry(c *ic.Request, protocol string, note func(string, string)) {
	g := c.Output.Geometry
	if g == nil || g.Mode == "auto" || ic.IsPlatformGeometry(g) {
		return
	}
	if g.Pixels != nil {
		if g.RatioLabel != nil || g.Resolution != nil {
			note("output.geometry.presets", "使用像素尺寸转换，省略同时指定的尺寸档位")
		}
		if protocol == "OPENAI" || protocol == "MEDIA2API" {
			g.RatioLabel, g.Resolution = nil, nil
		} else {
			c.Output.Geometry, _ = ic.ApproximateGeometry(*g.Pixels)
			note("output.geometry.pixels", "精确像素按平台规则转换为近似比例和分辨率，不要求上游返回相同像素")
		}
		return
	}
	if g.AspectRatio != nil {
		note("output.geometry.aspect_ratio", "目标接口没有精确比例约束，省略精确比例并保留可映射的尺寸档位")
		g.AspectRatio = nil
	}
	for _, field := range []struct {
		name  string
		value **ic.ProfileValue
	}{{"ratio_label", &g.RatioLabel}, {"resolution", &g.Resolution}} {
		v := *field.value
		if v == nil {
			continue
		}
		if v.Profile == geminiProfile && v.Version == imageCodecVersion {
			if protocol == "GEMINI" {
				continue
			}
			candidate := &ic.Geometry{Mode: "constrained"}
			if field.name == "ratio_label" {
				candidate.RatioLabel = ic.GeometryProfileValue(v.Value)
			} else {
				candidate.Resolution = ic.GeometryProfileValue(v.Value)
			}
			if _, err := ic.PreferredGeometryPixels(candidate); err == nil {
				*field.value = ic.GeometryProfileValue(v.Value)
				continue
			}
		}
		note("output.geometry."+field.name, "目标接口没有此尺寸档位的映射")
		*field.value = nil
	}
	if g.RatioLabel == nil && g.Resolution == nil {
		c.Output.Geometry = nil
	}
}

// ValidateImageCompletionForProtocol checks only requirements actually encoded
// for this frozen route, including across completion recovery and replay.
func (r Request) ValidateImageCompletionForProtocol(result Result, protocol string) error {
	projected, err := r.completionIntent(result, protocol)
	if err != nil {
		return err
	}
	return projected.ValidateImageCompletion(result)
}

type ImageCompletionPolicy struct {
	OutputMIME  string
	RelaxCount  bool
	RelaxFormat bool
}

// ValidateProcessedImageCompletion checks verified platform output after local
// encoding. It preserves the supplier's count/geometry evidence and substitutes
// only the frozen delivery MIME, without changing caller intent or provenance.
func (r Request) ValidateProcessedImageCompletion(result Result, protocol, outputMIME string) error {
	return r.ValidateProcessedImageCompletionWithPolicy(result, protocol, ImageCompletionPolicy{OutputMIME: outputMIME})
}

func (r Request) ValidateProcessedImageCompletionWithPolicy(result Result, protocol string, policy ImageCompletionPolicy) error {
	projected, err := r.completionIntent(result, protocol)
	if err != nil {
		return err
	}
	if r.Kind == KindImage && policy.OutputMIME != "" {
		for _, artifact := range result.Artifacts {
			if artifact.MediaType != policy.OutputMIME {
				return fmt.Errorf("processed image MIME does not match the frozen output format")
			}
		}
		if projected.ImageContract != nil {
			contract := projected.ImageContract.Clone()
			contract.Output.MediaType = &policy.OutputMIME
			projected.ImageContract = &contract
		}
	} else if policy.RelaxFormat && projected.ImageContract != nil {
		contract := projected.ImageContract.Clone()
		contract.Output.MediaType = nil
		projected.ImageContract = &contract
	}
	if policy.RelaxCount && projected.ImageContract != nil {
		contract := projected.ImageContract.Clone()
		contract.Output.Count = ic.Count{Mode: "auto"}
		projected.ImageContract = &contract
	}
	return projected.ValidateImageCompletion(result)
}

func (r Request) completionIntent(result Result, protocol string) (Request, error) {
	r.ImageContract, _ = r.ImageTargetIntent(protocol)
	if protocol == "CUSTOM" && r.ImageContract != nil && result.ImageTarget != nil {
		if r.ImageCodecRevision != ImageCodecRevision || result.ImageTarget.CodecRevision != r.ImageCodecRevision || (result.ImageTarget.TemplateRevision == "" && result.ImageTarget.AdapterRevision == "") || (result.ImageTarget.TemplateRevision != "" && result.ImageTarget.AdapterRevision != "") {
			return Request{}, fmt.Errorf("custom image target evidence does not match the frozen codec")
		}
		projected := r.ImageContract.Clone()
		projected.Output = result.ImageTarget.Output
		r.ImageContract = &projected
	}
	return r, nil
}
