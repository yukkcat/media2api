package openai

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

var openAIVectorAnimatedModels = []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare"}

const openAIModelGuideMarkdown = `## OpenAI GPT Image 模型官方能力对照

根据 [OpenAI Images 官方生成文档](https://developers.openai.com/api/reference/resources/images/methods/generate) 与 [模型参数指南](https://developers.openai.com/api/docs/guides/image-prompting#model-parameters)，不同代际的 GPT Image 模型在输出编码格式（特别是 ` + "`svg`" + ` 与 ` + "`gif`" + `）、质量档位和尺寸规则上存在明确差异：

| 模型 ID | 支持输出格式 (生成) | 支持输出格式 (编辑) | 可选质量档位 (quality) | 尺寸与像素规则 | 透明背景与编辑说明 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| ` + "`gpt-image-2.6-sunburst`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` **` + "`svg`" + `** **` + "`gif`" + `** | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` ` + "`xhigh`" + ` ` + "`max`" + ` | 16 倍数自定义像素（单边 ≤3840，比例 ≤3:1） | 透明背景预览；支持 SVG 矢量（` + "`n=1`" + `）与 GIF 动图（2–16 帧） |
| ` + "`gpt-image-2.6-flare`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` **` + "`svg`" + `** **` + "`gif`" + `** | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` ` + "`xhigh`" + ` ` + "`max`" + ` | 16 倍数自定义像素（单边 ≤3840，比例 ≤3:1） | 透明背景预览；支持 SVG 矢量（` + "`n=1`" + `）与 GIF 动图（2–16 帧） |
| ` + "`gpt-image-2.5-sunburst`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` ` + "`xhigh`" + ` ` + "`max`" + ` | 16 倍数自定义像素（单边 ≤3840，比例 ≤3:1） | 正式支持透明背景；**不支持 ` + "`svg`" + ` 与 ` + "`gif`" + `** |
| ` + "`gpt-image-2.5-flare`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` ` + "`xhigh`" + ` ` + "`max`" + ` | 16 倍数自定义像素（单边 ≤3840，比例 ≤3:1） | 正式支持透明背景；**不支持 ` + "`svg`" + ` 与 ` + "`gif`" + `** |
| ` + "`gpt-image-2`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` | 16 倍数自定义像素（单边 ≤3840，比例 ≤3:1） | 透明背景预览；最高 ` + "`high`" + ` 质量，**不支持 ` + "`svg`" + ` 与 ` + "`gif`" + `** |
| ` + "`gpt-image-1.5`" + ` / ` + "`1`" + ` / ` + "`1-mini`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` ` + "`low`" + ` ` + "`medium`" + ` ` + "`high`" + ` | 固定 ` + "`1024x1024`" + ` / ` + "`1536x1024`" + ` / ` + "`1024x1536`" + ` | 旧世代固定尺寸；编辑接口支持 ` + "`input_fidelity`" + ` (` + "`low`" + ` / ` + "`high`" + `) |

> **联动提示**：在「接口文档」与「调用示例」页签切换 **参考模型** 时，仅 ` + "`gpt-image-2.6-sunburst`" + ` 与 ` + "`gpt-image-2.6-flare`" + ` 会显示 **SVG 矢量生图**、**GIF 动图生成** 场景以及动图帧数控件；切换到 ` + "`2.5`" + ` 或 ` + "`2`" + ` 系列模型时会自动隐藏不支持的格式与示例。

### 专属格式与接口约束

- **SVG 矢量输出 (` + "`output_format: \"svg\"`" + `)**：仅 ` + "`gpt-image-2.6-*`" + ` 的 ` + "`/v1/images/generations`" + ` 接口支持；必须满足 ` + "`n=1`" + ` 且不可开启 ` + "`stream=true`" + `、` + "`partial_images`" + ` 或 ` + "`output_compression`" + `。
- **GIF 动图输出 (` + "`output_format: \"gif\"`" + `)**：仅 ` + "`gpt-image-2.6-*`" + ` 支持；可通过 ` + "`frame_count`" + `（` + "`2–16`" + `，默认 ` + "`9`" + `）与 ` + "`frame_duration_ms`" + `（` + "`20–2000`" + ` ms，默认 ` + "`200`" + `）控制动画节奏，不支持流式输出、蒙版或自定义压缩比。
- **图片编辑与变体**：` + "`/v1/images/edits`" + ` 最多传入 16 张参考图与可选同尺寸 PNG ` + "`mask`" + `，编辑输出仅支持位图编码（` + "`png`" + `、` + "`jpeg`" + `、` + "`webp`" + `）；GPT Image 全系列均不支持 ` + "`/v1/images/variations`" + ` 变体接口。
`

// ProtocolDocumentation returns a fresh, declarative snapshot owned by this
// plugin. Model controls are reference examples, not runtime admission rules.
func ProtocolDocumentation(client bool) *publicplugin.Documentation {
	catalog := documentedImageModels
	baseURL := "https://api.openai.com"
	doc := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, GenerateExample: "generate",
		Summary:       "图片生成、编辑、变体与流式输出",
		Audience:      "OpenAI",
		GuideMarkdown: openAIModelGuideMarkdown,
		Overview: []publicplugin.DocField{
			{Name: "接口格式", Value: "OpenAI Images JSON / multipart"},
			{Name: "已接入", Value: "生图（2.6 支持 SVG 矢量与 GIF 动图）、编辑、变体；流式范围见详情"},
			{Name: "用途", Value: "将平台图片任务转换为 OpenAI 上游请求"},
			{Name: "模型范围", Value: "GPT Image 2.6 / 2.5 sunburst / flare、GPT Image 2"},
			{Name: "接口范围", Value: "图片生成、SVG 矢量与 GIF 动图生成（2.6 专属）、编辑、变体、流式输出"},
			{Name: "文档核对", Value: catalog.CheckedAt},
			{Name: "参数支持", Value: "以下模型取值为官方文档参考；平台不按模型名拦截尺寸、质量或操作，实际支持由上游响应决定。"},
		},
		Links: []publicplugin.DocLink{{Label: "OpenAI 官方生成接口", URL: catalog.Sources.Generation}, {Label: "OpenAI 官方编辑接口", URL: catalog.Sources.Edit}, {Label: "OpenAI 模型参数与尺寸说明", URL: catalog.Sources.Sizes}},
	}
	if client {
		doc.Audience, baseURL = "Media2API", "https://your-media2api.example.com"
		for i := range doc.Overview {
			if doc.Overview[i].Name == "用途" {
				doc.Overview[i].Value = "接收 OpenAI 格式请求，转换为平台图片任务"
			}
		}
	}
	for _, profile := range catalog.Profiles {
		switch profile.ID {
		case "gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2":
		default:
			continue
		}
		model := publicplugin.DocModel{ID: profile.ID, Label: profile.ID, Facts: map[string]string{
			"model_ids": strings.Join(profile.ModelIDs, "、"), "qualities": strings.Join(profile.Qualities, "、"),
			"sizes": strings.Join(profile.ExampleSizes, "、"),
		}}
		size := publicplugin.DocControl{ID: "size", Label: "输出尺寸", Default: "1024x1024", Options: []publicplugin.DocOption{{Value: "auto", Label: "自动 · auto"}}}
		group := "固定尺寸"
		if profile.Sizing.Kind == "custom" {
			group = "常用尺寸"
			r := profile.Sizing
			size.SizeRules = &publicplugin.DocSizeRules{Multiple: r.Multiple, MaxEdge: r.MaxEdge, MinPixels: int(r.MinPixels), MaxPixels: int(r.MaxPixels), MaxAspectRatio: float64(r.MaxAspectRatio), ExperimentalAbovePixels: int(r.ExperimentalAbovePixels)}
			size.Help = fmt.Sprintf("宽高均为 %d 的倍数，单边不超过 %d px，总像素 %d–%d，长短边比例不超过 %d:1；超过 %d 像素为实验性。", r.Multiple, r.MaxEdge, r.MinPixels, r.MaxPixels, r.MaxAspectRatio, r.ExperimentalAbovePixels)
		} else {
			size.Help = "仅支持列出的固定尺寸与 auto，不支持自定义宽高。"
		}
		for _, value := range profile.ExampleSizes {
			label := strings.ReplaceAll(value, "x", " × ")
			switch value {
			case "2048x2048":
				label = "2K · " + label
			case "3840x2160":
				label = "4K 横向 · " + label
			case "2160x3840":
				label = "4K 纵向 · " + label
			}
			if profile.Sizing.ExperimentalAbovePixels > 0 {
				dimensions := strings.Split(value, "x")
				width, _ := strconv.ParseInt(dimensions[0], 10, 64)
				height, _ := strconv.ParseInt(dimensions[1], 10, 64)
				if width*height > profile.Sizing.ExperimentalAbovePixels {
					label += "（实验性）"
				}
			}
			size.Options = append(size.Options, publicplugin.DocOption{Value: value, Label: label, Group: group})
		}
		if size.SizeRules != nil {
			size.Options = append(size.Options, publicplugin.DocOption{Value: "custom", Label: "自定义宽高…"})
		}
		quality := publicplugin.DocControl{ID: "quality", Label: "生成质量", Default: "medium"}
		for _, value := range profile.Qualities {
			quality.Options = append(quality.Options, publicplugin.DocOption{Value: value, Label: value})
		}
		supportedFormats := profile.supportedFormats(catalog.Defaults)
		supportsAnimated := slices.Contains(supportedFormats, "gif")
		format := publicplugin.DocControl{ID: "format", Label: "图片格式", Default: "png"}
		for _, value := range supportedFormats {
			label := value
			switch value {
			case "svg":
				label = "svg · 矢量图"
			case "gif":
				label = "gif · 动图"
			}
			format.Options = append(format.Options, publicplugin.DocOption{Value: value, Label: label})
		}
		editFormat := publicplugin.DocControl{ID: "edit_format", Label: "图片格式", Default: "png"}
		for _, value := range []string{"png", "jpeg", "webp"} {
			editFormat.Options = append(editFormat.Options, publicplugin.DocOption{Value: value, Label: value})
		}
		controls := []publicplugin.DocControl{size, quality, format, editFormat}
		if supportsAnimated {
			frameOptions := []publicplugin.DocOption{
				{Value: "default", Label: "默认 · 不指定"},
				{Value: "4", Label: "4 帧"},
				{Value: "8", Label: "8 帧"},
				{Value: "9", Label: "9 帧（官方默认）"},
				{Value: "12", Label: "12 帧"},
				{Value: "16", Label: "16 帧"},
			}
			durationOptions := []publicplugin.DocOption{
				{Value: "default", Label: "默认 · 不指定"},
				{Value: "100", Label: "100 ms"},
				{Value: "150", Label: "150 ms"},
				{Value: "200", Label: "200 ms（官方默认）"},
				{Value: "300", Label: "300 ms"},
				{Value: "500", Label: "500 ms"},
			}
			frameCount := publicplugin.DocControl{ID: "frame_count", Label: "动图帧数", Default: "default", Options: frameOptions, Help: "仅 output_format=gif 生图可用（2–16 帧，上游默认 9 帧）。"}
			frameDuration := publicplugin.DocControl{ID: "frame_duration_ms", Label: "单帧时长", Default: "default", Options: durationOptions, Help: "仅 output_format=gif 生图可用（20–2000 ms，上游默认 200 ms）。"}
			gifFrameCount := publicplugin.DocControl{ID: "gif_frame_count", Label: "动图帧数", Default: "9", Options: append([]publicplugin.DocOption(nil), frameOptions...), Help: "2–16 帧，选择默认时省略字段并由上游采用默认 9 帧。"}
			gifFrameDuration := publicplugin.DocControl{ID: "gif_frame_duration_ms", Label: "单帧时长", Default: "200", Options: append([]publicplugin.DocOption(nil), durationOptions...), Help: "20–2000 ms，选择默认时省略字段并由上游采用默认 200 ms。"}
			controls = append(controls, frameCount, frameDuration, gifFrameCount, gifFrameDuration)
			model.Facts["output_formats_doc"] = strings.Join(supportedFormats, "、") + "；其中 svg（仅支持 n=1 且不支持流式输出）与 gif 仅在图片生成接口可用。"
		} else {
			model.Facts["output_formats_doc"] = strings.Join(supportedFormats, "、") + "（此模型不支持 svg 矢量与 gif 动图输出）"
		}
		model.Controls = controls
		model.Facts["size_rules"] = size.Help
		if profile.TransparentPreview {
			model.Facts["background_note"] = "此模型的透明背景能力处于预览阶段。"
		} else {
			model.Facts["background_note"] = ""
		}
		doc.Models = append(doc.Models, model)
	}
	for _, operation := range []string{"generate", "edit"} {
		label := "图片生成"
		if operation == "edit" {
			label = "图片编辑"
		}
		modelValue := "{{model_ids}}"
		resultValue := "非流式 GPT Image 响应在 data[].b64_json 返回 Base64 图片；请求不带 response_format 或 style。Media2API 的托管链接交付由平台处理，不传到 GPT Image 上游。"
		if client {
			modelValue = "公开模型 ID，例如 image-pro；参考模型用于查看上游取值范围"
			resultValue = "response_format=b64_json 返回 Base64 图片；url 返回平台托管链接。url 是 Media2API 扩展，不是 GPT Image 上游参数。"
		}
		fields := []publicplugin.DocField{{Name: "model", Value: modelValue}, {Name: "prompt", Value: fmt.Sprintf("必填，最多 %d 个字符", catalog.Defaults.MaxPromptCharacters)}}
		if operation == "edit" {
			fields = append(fields,
				publicplugin.DocField{Name: "image / image[]", Value: fmt.Sprintf("multipart：PNG / JPEG / WebP 参考图，最多 %d 张。", catalog.Defaults.MaxEditImages)},
				publicplugin.DocField{Name: "images", Value: "JSON：每项通过 image_url 或 file_id 引用一张图片。"},
				publicplugin.DocField{Name: "mask", Value: "可选 PNG 蒙版，与第一张参考图尺寸一致；支持文件上传或 JSON 引用。"})
		}
		outputFormatValue := "{{output_formats_doc}}"
		if operation == "edit" {
			outputFormatValue = "png、jpeg、webp（图片编辑接口不支持 svg 与 gif）"
		}
		fields = append(fields,
			publicplugin.DocField{Name: "n", Value: fmt.Sprintf("1–%d 张（gpt-image-2.6 使用 output_format=svg 时固定为 1 张）", catalog.Defaults.MaxOutputs)},
			publicplugin.DocField{Name: "size", Value: "auto 或 {{sizes}}。{{size_rules}}"},
			publicplugin.DocField{Name: "quality", Value: "{{qualities}}"},
			publicplugin.DocField{Name: "output_format", Value: outputFormatValue})
		if operation == "generate" {
			fields = append(fields,
				publicplugin.DocField{Name: "frame_count / frame_duration_ms", Models: openAIVectorAnimatedModels, Value: "仅 gpt-image-2.6 系列在 output_format=gif 时可用：frame_count 为 2–16（默认 9），frame_duration_ms 为 20–2000 毫秒（默认 200）。"})
		}
		fields = append(fields,
			publicplugin.DocField{Name: "background", Value: strings.Join(catalog.Defaults.Backgrounds, "、") + "；透明背景需 png 或 webp。{{background_note}}"},
			publicplugin.DocField{Name: "output_compression", Value: "0–100 的整数，仅 jpeg / webp 可用"},
			publicplugin.DocField{Name: "moderation", Value: strings.Join(catalog.Defaults.Moderation, "、")},
			publicplugin.DocField{Name: "stream / partial_images", Value: "stream=true 开启 SSE；partial_images 为 0–3，控制中间图片数量（output_format=svg 不支持流式输出）。"})
		if operation == "edit" {
			fields = append(fields,
				publicplugin.DocField{Name: "input_fidelity", Value: "输入保真度；GPT Image 1 / 1.5 使用 low 或 high，GPT Image 2 / 2.5 / 2.6 省略此参数。"},
				publicplugin.DocField{Name: "图片变体", Value: "使用独立的 /v1/images/variations 接口，需支持变体的上游模型；GPT Image 系列不支持变体。"})
		}
		fields = append(fields,
			publicplugin.DocField{Name: "返回内容", Value: resultValue},
			publicplugin.DocField{Name: "响应信息", Value: "created、usage、revised_prompt、size、quality、background 和 output_format 按上游实际返回保留。"})
		link := doc.Links[0]
		if operation == "edit" {
			link = doc.Links[1]
		}
		doc.Operations = append(doc.Operations, publicplugin.DocOperation{ID: operation, Label: label, Fields: fields, Links: []publicplugin.DocLink{link}})
	}
	for _, scenario := range []string{"generate", "svg", "gif", "edit", "multi", "mask"} {
		doc.Examples = append(doc.Examples, openAIDocExample(baseURL, client, scenario))
	}
	return doc
}

func openAIDocExample(baseURL string, client bool, scenario string) publicplugin.DocExample {
	label, endpoint, prompt := "图片生成", "/v1/images/generations", "A small ceramic cup on a white table, soft natural light."
	outputFormat, mimeType, dataPlaceholder := "png", "image/png", "<BASE64_IMAGE_DATA>"
	description := ""
	var supportedModels []string
	switch scenario {
	case "svg":
		label, prompt = "SVG 矢量生图", "Minimalist geometric mountain logo icon, flat vector style, clean paths."
		outputFormat, mimeType, dataPlaceholder = "svg", "image/svg+xml", "<BASE64_SVG_DATA>"
		description = "生成可无损缩放的 SVG 矢量图形（仅 gpt-image-2.6 系列支持，固定单张 n=1 且不支持流式调用）。"
		supportedModels = openAIVectorAnimatedModels
	case "gif":
		label, prompt = "GIF 动图生成", "A paper lantern gently floating upward in the night sky, subtle looping animation."
		outputFormat, mimeType, dataPlaceholder = "gif", "image/gif", "<BASE64_GIF_DATA>"
		description = "生成多帧 GIF 动图（仅 gpt-image-2.6 系列支持），可通过 frame_count 与 frame_duration_ms 控制帧数和帧间隔。"
		supportedModels = openAIVectorAnimatedModels
	case "edit":
		label, prompt = "单图编辑", "Turn the cup in the reference image into a blue ceramic cup; preserve the composition."
	case "multi":
		label, prompt = "多图参考", "Combine the ceramic cup and the linen tablecloth into one studio photograph."
	case "mask":
		label, prompt = "蒙版编辑", "Replace the masked area with a small green plant; preserve the rest of the image."
	}
	model, key := documentedImageModels.Profiles[0].ID, "YOUR_OPENAI_API_KEY"
	if client {
		model, key = "image-pro", "YOUR_CLIENT_KEY"
	}
	payload := map[string]any{"model": model, "prompt": prompt, "n": 1, "size": "1024x1024", "quality": "medium", "output_format": outputFormat}
	if scenario == "generate" || scenario == "gif" {
		payload["frame_count"] = 9
		payload["frame_duration_ms"] = 200
	}
	if client {
		payload["response_format"] = "b64_json"
	}
	body := publicplugin.DocBody{Kind: "json", Payload: payload}
	isEdit := scenario == "edit" || scenario == "multi" || scenario == "mask"
	if isEdit {
		endpoint = "/v1/images/edits"
		files := []publicplugin.DocFile{{Field: "image[]", File: "reference.png", MimeType: "image/png"}}
		description = "准备 reference.png 参考图。"
		if scenario == "multi" {
			files = []publicplugin.DocFile{{Field: "image[]", File: "reference-1.png", MimeType: "image/png"}, {Field: "image[]", File: "reference-2.png", MimeType: "image/png"}}
			description = "准备 reference-1.png 和 reference-2.png 两张参考图。"
		}
		if scenario == "mask" {
			files = append(files, publicplugin.DocFile{Field: "mask", File: "mask.png", MimeType: "image/png"})
			description += "另准备同尺寸的 mask.png，以透明区域标记要编辑的位置。"
		}
		body = publicplugin.DocBody{Kind: "multipart", Fields: payload, Files: files}
	}
	var bindings []publicplugin.DocBinding
	switch scenario {
	case "generate":
		bindings = append(bindings,
			publicplugin.DocBinding{Source: "format", Target: "body", Path: []string{"output_format"}},
			publicplugin.DocBinding{Source: "format", Target: "response", Path: []string{"output_format"}},
			publicplugin.DocBinding{Source: "frame_count", Optional: true, Target: "body", Path: []string{"frame_count"}, OmitValues: []string{"default"}},
			publicplugin.DocBinding{Source: "frame_duration_ms", Optional: true, Target: "body", Path: []string{"frame_duration_ms"}, OmitValues: []string{"default"}})
	case "gif":
		bindings = append(bindings,
			publicplugin.DocBinding{Source: "gif_frame_count", Target: "body", Path: []string{"frame_count"}, OmitValues: []string{"default"}},
			publicplugin.DocBinding{Source: "gif_frame_duration_ms", Target: "body", Path: []string{"frame_duration_ms"}, OmitValues: []string{"default"}})
	default:
		if isEdit {
			bindings = append(bindings,
				publicplugin.DocBinding{Source: "edit_format", Target: "body", Path: []string{"output_format"}},
				publicplugin.DocBinding{Source: "edit_format", Target: "response", Path: []string{"output_format"}})
		}
	}
	bindings = append(bindings,
		publicplugin.DocBinding{Source: "size", Target: "body", Path: []string{"size"}},
		publicplugin.DocBinding{Source: "quality", Target: "body", Path: []string{"quality"}},
		publicplugin.DocBinding{Source: "size", Target: "response", Path: []string{"size"}, OmitValues: []string{"auto"}},
		publicplugin.DocBinding{Source: "quality", Target: "response", Path: []string{"quality"}, OmitValues: []string{"auto"}})
	if !client {
		bindings = append(bindings, publicplugin.DocBinding{Source: "model", Target: "body", Path: []string{"model"}})
	}
	headers := map[string]string{"Authorization": "Bearer " + key}
	return publicplugin.DocExample{ID: scenario, Label: label, Description: description, Models: supportedModels,
		Request: publicplugin.DocRequest{Endpoint: baseURL + endpoint, Headers: headers, Body: body}, Bindings: bindings,
		Response:       map[string]any{"created": 1790208000, "data": []any{map[string]any{"b64_json": dataPlaceholder}}, "output_format": outputFormat, "size": "1024x1024", "quality": "medium"},
		ResponseNote:   "非流式成功返回示意，Base64 内容已省略。size、quality、usage 等字段按上游实际返回保留。",
		ResponseImages: &publicplugin.DocResponseImages{Path: []string{"data", "*"}, DataField: "b64_json", MimeType: mimeType},
	}
}
