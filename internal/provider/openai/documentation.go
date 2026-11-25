package openai

import (
	"fmt"
	"strconv"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolDocumentation returns a fresh, declarative snapshot owned by this
// plugin. Model controls are reference examples, not runtime admission rules.
func ProtocolDocumentation(client bool) *publicplugin.Documentation {
	catalog := documentedImageModels
	baseURL := "https://api.openai.com"
	doc := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, GenerateExample: "generate",
		Summary: "图片生成、编辑、变体与流式输出", Audience: "OpenAI",
		Overview: []publicplugin.DocField{
			{Name: "接口格式", Value: "OpenAI Images JSON / multipart"},
			{Name: "已接入", Value: "生图、编辑、变体；流式范围见详情"},
			{Name: "用途", Value: "将平台图片任务转换为 OpenAI 上游请求"},
			{Name: "模型范围", Value: "GPT Image 2.5 sunburst / flare、GPT Image 2"},
			{Name: "接口范围", Value: "图片生成、编辑、变体、流式输出"},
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
		case "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2":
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
		format := publicplugin.DocControl{ID: "format", Label: "图片格式", Default: "png"}
		for _, value := range catalog.Defaults.OutputFormats {
			format.Options = append(format.Options, publicplugin.DocOption{Value: value, Label: value})
		}
		model.Controls = []publicplugin.DocControl{size, quality, format}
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
		fields = append(fields,
			publicplugin.DocField{Name: "n", Value: fmt.Sprintf("1–%d 张", catalog.Defaults.MaxOutputs)},
			publicplugin.DocField{Name: "size", Value: "auto 或 {{sizes}}。{{size_rules}}"},
			publicplugin.DocField{Name: "quality", Value: "{{qualities}}"},
			publicplugin.DocField{Name: "output_format", Value: strings.Join(catalog.Defaults.OutputFormats, "、")},
			publicplugin.DocField{Name: "background", Value: strings.Join(catalog.Defaults.Backgrounds, "、") + "；透明背景需 png 或 webp。{{background_note}}"},
			publicplugin.DocField{Name: "output_compression", Value: "0–100 的整数，仅 jpeg / webp 可用"},
			publicplugin.DocField{Name: "moderation", Value: strings.Join(catalog.Defaults.Moderation, "、")},
			publicplugin.DocField{Name: "stream / partial_images", Value: "stream=true 开启 SSE；partial_images 为 0–3，控制中间图片数量。"})
		if operation == "edit" {
			fields = append(fields,
				publicplugin.DocField{Name: "input_fidelity", Value: "输入保真度；GPT Image 1 / 1.5 使用 low 或 high，GPT Image 2 / 2.5 省略此参数。"},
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
	for _, scenario := range []string{"generate", "edit", "multi", "mask"} {
		doc.Examples = append(doc.Examples, openAIDocExample(baseURL, client, scenario))
	}
	return doc
}

func openAIDocExample(baseURL string, client bool, scenario string) publicplugin.DocExample {
	label, endpoint, prompt := "图片生成", "/v1/images/generations", "A small ceramic cup on a white table, soft natural light."
	switch scenario {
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
	payload := map[string]any{"model": model, "prompt": prompt, "n": 1, "size": "1024x1024", "quality": "medium", "output_format": "png"}
	if client {
		payload["response_format"] = "b64_json"
	}
	body := publicplugin.DocBody{Kind: "json", Payload: payload}
	description := ""
	if scenario != "generate" {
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
	bindings := []publicplugin.DocBinding{{Source: "format", Target: "body", Path: []string{"output_format"}}, {Source: "size", Target: "body", Path: []string{"size"}}, {Source: "quality", Target: "body", Path: []string{"quality"}}, {Source: "size", Target: "response", Path: []string{"size"}, OmitValues: []string{"auto"}}, {Source: "quality", Target: "response", Path: []string{"quality"}, OmitValues: []string{"auto"}}}
	if !client {
		bindings = append(bindings, publicplugin.DocBinding{Source: "model", Target: "body", Path: []string{"model"}})
	}
	headers := map[string]string{"Authorization": "Bearer " + key}
	return publicplugin.DocExample{ID: scenario, Label: label, Description: description,
		Request: publicplugin.DocRequest{Endpoint: baseURL + endpoint, Headers: headers, Body: body}, Bindings: bindings,
		Response:       map[string]any{"created": 1790208000, "data": []any{map[string]any{"b64_json": "<BASE64_IMAGE_DATA>"}}, "output_format": "png", "size": "1024x1024", "quality": "medium"},
		ResponseNote:   "非流式成功返回示意，Base64 图片内容已省略。size、quality、usage 等字段按上游实际返回保留。",
		ResponseImages: &publicplugin.DocResponseImages{Path: []string{"data", "*"}, DataField: "b64_json", MimeType: "image/png"},
	}
}
