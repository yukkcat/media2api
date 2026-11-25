package gemini

import (
	"slices"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolDocumentation returns a fresh snapshot of this version's interface,
// model options and request recipes. The console need not recognize Gemini IDs.
func ProtocolDocumentation(client bool) *publicplugin.Documentation {
	baseURL := "https://generativelanguage.googleapis.com"
	doc := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, GenerateExample: "generate",
		Summary: "图片生成、编辑与多轮对话", Audience: "Google Gemini",
		Overview: []publicplugin.DocField{
			{Name: "接口格式", Value: "Gemini generateContent JSON"},
			{Name: "已接入", Value: "生图、编辑；多轮与流式范围见详情"},
			{Name: "用途", Value: "将平台图片任务转换为 Gemini 上游请求"},
			{Name: "参考模型", Value: "Gemini 3.1 Flash Image / Flash Lite Image、3 Pro Image、2.5 Flash Image"},
			{Name: "接口范围", Value: "图片生成、编辑、多轮对话、流式输出"},
			{Name: "文档核对", Value: "2026-09-24"},
		},
		Links: []publicplugin.DocLink{
			{Label: "Google 官方 API 参数参考", URL: "https://ai.google.dev/api/generate-content?hl=en#ImageConfig"},
			{Label: "Google 官方 generateContent 图片文档", URL: "https://ai.google.dev/gemini-api/docs/generate-content/image-generation?hl=en"},
			{Label: "Google 官方 Interactions 图片文档", URL: "https://ai.google.dev/gemini-api/docs/image-generation?hl=en"},
			{Label: "Google 官方模型目录", URL: "https://ai.google.dev/gemini-api/docs/models"},
		},
	}
	if client {
		doc.Audience, baseURL = "Media2API", "https://your-media2api.example.com"
		for i := range doc.Overview {
			if doc.Overview[i].Name == "用途" {
				doc.Overview[i].Value = "接收 Gemini 格式请求，转换为平台图片任务"
			}
		}
	}
	for _, profile := range documentationModels {
		doc.Models = append(doc.Models, geminiDocModel(profile))
	}
	for _, operation := range []string{"generate", "edit"} {
		label := "图片生成"
		if operation == "edit" {
			label = "图片编辑"
		}
		modelValue := "{{model}} · {{name}}"
		returnValue := "candidates[].content.parts[].inlineData，包含 mimeType 和 Base64 data。可能同时返回文字或无图片结果，应检查 finishReason / promptFeedback。通过本插件接入平台时，最终图片同时保存为任务产物。"
		if client {
			modelValue = "路由配置中的公开模型 ID，例如 image-pro；不是 Google 上游模型名"
			returnValue = "candidates[].content.parts[].inlineData，包含 mimeType 和 Base64 data。最终图片同时保存为平台任务产物；X-Media2API-Job-ID 标识平台任务。"
		}
		fields := []publicplugin.DocField{
			{Name: "model", Value: modelValue},
			{Name: "API 版本", Value: "generateContent / streamGenerateContent 均提供 v1beta 与 v1 入口；具体模型与参数以对应版本为准。"},
			{Name: "contents / parts", Value: "支持 user / model 多轮历史、交错的文字与图片、thoughtSignature 和工具内容。"},
		}
		if operation == "edit" {
			fields = append(fields, publicplugin.DocField{Name: "inlineData / fileData", Value: "PNG / JPEG / GIF / WebP；inlineData 使用 mimeType 与原始 Base64 data，fileData 使用 mimeType 与 fileUri。{{references}}"}, publicplugin.DocField{Name: "编辑范围", Value: "通过文本指定修改区域，支持单图、多图参考和保留思考签名的连续编辑。"})
		}
		fields = append(fields,
			publicplugin.DocField{Name: "responseModalities", Value: "generationConfig 下配置 [\"TEXT\", \"IMAGE\"] 或 [\"IMAGE\"]；保留返回文字、图片和思考签名。"},
			publicplugin.DocField{Name: "imageConfig.aspectRatio", Value: "{{ratios}}"},
			publicplugin.DocField{Name: "imageConfig.imageSize", Value: "{{sizes}}"},
			publicplugin.DocField{Name: "流式输出", Value: "使用 :streamGenerateContent?alt=sse，逐段接收官方格式的事件。"},
			publicplugin.DocField{Name: "高级参数", Value: "保留 systemInstruction、safetySettings、tools、toolConfig、generationConfig 及 responseFormat 配置。"},
			publicplugin.DocField{Name: "返回图片", Value: returnValue},
			publicplugin.DocField{Name: "响应信息", Value: "保留文字、候选信息、安全反馈、usageMetadata、responseId 和 thoughtSignature。"})
		doc.Operations = append(doc.Operations, publicplugin.DocOperation{ID: operation, Label: label, Fields: fields, Links: []publicplugin.DocLink{doc.Links[0]}})
	}
	for _, scenario := range []string{"generate", "edit", "multi"} {
		doc.Examples = append(doc.Examples, geminiDocExample(baseURL, client, scenario))
	}
	return doc
}

func geminiDocModel(profile documentationModel) publicplugin.DocModel {
	model := publicplugin.DocModel{ID: profile.id, Label: profile.id, Facts: map[string]string{"name": profile.name, "references": profile.references, "ratios": strings.Join(profile.ratios, "、"), "sizes": strings.Join(profile.sizes, "、") + "；K 必须大写，512 不带 K。"}}
	// Both geometry controls are optional in Gemini's generateContent API. Keep
	// an explicit option in the shared documentation so the playground can
	// omit the field and let the upstream model choose its default.
	ratio := publicplugin.DocControl{ID: "ratio", Label: "宽高比", Default: "default", Options: []publicplugin.DocOption{{Value: "default", Label: "使用上游默认"}}}
	for _, value := range profile.ratios {
		ratio.Options = append(ratio.Options, publicplugin.DocOption{Value: value, Label: value})
	}
	size := publicplugin.DocControl{ID: "size", Label: "输出分辨率", Default: "default", DependsOn: "ratio", OptionLabels: map[string]map[string]string{}}
	choices := profile.sizes
	if len(choices) == 0 {
		size.Disabled = true
		model.Facts["sizes"] = "约 1K，具体像素随宽高比变化；省略 imageSize。"
	}
	// The default sentinel is consumed by the example binding's omit_values
	// rule. It is intentionally present for every model, including models that
	// expose selectable resolution tiers, because imageSize is optional.
	size.Options = append(size.Options, publicplugin.DocOption{Value: "default", Label: "使用上游默认"})
	for _, value := range choices {
		label := value
		if value == "default" {
			label = "默认"
		}
		if value == "512" {
			label = "0.5K"
		}
		size.Options = append(size.Options, publicplugin.DocOption{Value: value, Label: label})
		for _, aspectRatio := range profile.ratios {
			dimensions := legacyDocumentationDimensions[aspectRatio]
			if value != "default" {
				dimensions = modernDocumentationDimensions[aspectRatio][slices.Index([]string{"512", "1K", "2K", "4K"}, value)]
			}
			if size.OptionLabels[aspectRatio] == nil {
				size.OptionLabels[aspectRatio] = map[string]string{}
			}
			optionLabel := label
			if aspectRatio != "21:9" || value != "512" {
				optionLabel += " · " + strings.ReplaceAll(dimensions, "x", " × ")
			}
			size.OptionLabels[aspectRatio][value] = optionLabel
		}
	}
	for _, aspectRatio := range profile.ratios {
		if size.OptionLabels[aspectRatio] == nil {
			size.OptionLabels[aspectRatio] = map[string]string{}
		}
		size.OptionLabels[aspectRatio]["default"] = "使用上游默认"
	}
	model.Controls = []publicplugin.DocControl{ratio, size}
	if profile.note != "" {
		model.Notes = []string{profile.note}
	}
	return model
}

func geminiDocExample(baseURL string, client bool, scenario string) publicplugin.DocExample {
	label, prompt := "图片生成", "A small ceramic cup on a white table, soft natural light."
	var files []string
	switch scenario {
	case "edit":
		label, prompt, files = "单图编辑", "Turn the cup blue and preserve the rest of the reference image.", []string{"reference.png"}
	case "multi":
		label, prompt, files = "多图参考", "Combine the cup from the first image and the table from the second image into one photograph.", []string{"reference-1.png", "reference-2.png"}
	}
	parts := []any{map[string]any{"text": prompt}}
	var images []publicplugin.DocInlineImage
	for index, file := range files {
		parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": ""}})
		images = append(images, publicplugin.DocInlineImage{File: file, Path: []any{"contents", 0, "parts", index + 1, "inlineData", "data"}})
	}
	endpoint, key := baseURL+"/v1beta/models/{{model}}:generateContent", "YOUR_GEMINI_API_KEY"
	if client {
		endpoint, key = baseURL+"/v1beta/models/image-pro:generateContent", "YOUR_CLIENT_KEY"
	}
	headers := map[string]string{"x-goog-api-key": key}
	return publicplugin.DocExample{ID: scenario, Label: label,
		Request: publicplugin.DocRequest{Endpoint: endpoint, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{
			"contents":         []any{map[string]any{"role": "user", "parts": parts}},
			"generationConfig": map[string]any{"responseModalities": []any{"TEXT", "IMAGE"}, "imageConfig": map[string]any{"aspectRatio": "1:1", "imageSize": "1K"}},
		}, InlineImages: images}},
		Bindings:       []publicplugin.DocBinding{{Source: "ratio", Target: "body", Path: []string{"generationConfig", "imageConfig", "aspectRatio"}, OmitValues: []string{"default"}}, {Source: "size", Target: "body", Path: []string{"generationConfig", "imageConfig", "imageSize"}, OmitValues: []string{"default"}}},
		Response:       map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": "Here is your image."}, map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "<BASE64_IMAGE_DATA>"}}}}, "finishReason": "STOP", "index": 0}}},
		ResponseNote:   "非流式成功返回示意，Base64 图片内容已省略。文字、用量与签名按上游实际返回保留；无图片时检查 promptFeedback 和 finishReason。",
		ResponseImages: &publicplugin.DocResponseImages{Path: []string{"candidates", "*", "content", "parts", "*"}, DataField: "inlineData.data", MimeField: "inlineData.mimeType", SkipField: "thought"},
	}
}
