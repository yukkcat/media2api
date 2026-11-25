package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

func (v Vendor) structuredDocumentation(client bool) *publicplugin.Documentation {
	if v.DashScope() {
		return v.dashScopeDocumentation(client)
	}
	d := &publicplugin.Documentation{SchemaVersion: publicplugin.DocumentationSchemaVersionV1, Audience: v.Name(), Summary: "基础同步图片接口，经统一图片中间态转换；具体操作范围见文档。",
		Overview: []publicplugin.DocField{
			{Name: "转换", Value: "提示词、图片素材、数量、尺寸、负向提示词、种子等有对应项时转换；专属选项进入本协议中间态扩展，同协议还原，跨协议省略。尺寸按平台近似规则处理，模型接受范围由供应商判断。"},
			{Name: "接入 Key", Value: "平台 Key 选择允许的调用格式，接口路径识别格式；渠道独立选择供应商协议。"},
			{Name: "测试状态", Value: "官方文档核对日期 2026-09-28；模拟接口测试，尚未真实付费生图验证。本插件当前仅接同步基础图片接口。"},
		},
	}
	d.Overview = append(v.interfaceDocumentation(), d.Overview...)
	base, model, path, auth := "", "", "", "Authorization"
	key := "Bearer YOUR_PROVIDER_KEY"
	var payload map[string]any
	var fields []publicplugin.DocField
	var response map[string]any
	operation, label := "generate", "图片生成"
	switch v {
	case Imagen:
		base, model = "https://REGION-aiplatform.googleapis.com/v1/projects/YOUR_PROJECT/locations/REGION/publishers/google", "imagen-4.0-generate-001"
		path = "/models/" + model + ":predict"
		key = "Bearer YOUR_GOOGLE_ACCESS_TOKEN"
		payload = map[string]any{"instances": []any{map[string]any{"prompt": "A blue ceramic cup."}}, "parameters": map[string]any{"sampleCount": 1, "aspectRatio": "1:1", "sampleImageSize": "1K", "outputOptions": map[string]any{"mimeType": "image/png"}}}
		d.Links = []publicplugin.DocLink{{Label: "Vertex AI Imagen 官方生图文档", URL: "https://docs.cloud.google.com/vertex-ai/generative-ai/docs/image/generate-images"}, {Label: "Google 官方 SDK 字段映射", URL: "https://github.com/googleapis/python-genai/blob/main/google/genai/models.py"}}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "平台与模型", Value: "Imagen 是 Google 的图片模型系列，Vertex AI 是提供此接口的 Google Cloud 平台。此插件使用 predict 格式；Gemini 插件使用 generateContent，二者通过同一图片中间态转换。"})
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "范围", Value: "Vertex AI Imagen :predict 文生图，独立于 Gemini generateContent。渠道 Base URL 包含项目、区域及 publishers/google；凭据填 OAuth access token，本轮不自动刷新。只接收内联图片结果，GCS 存取和参考图编辑另行接入。"})
		fields = []publicplugin.DocField{
			{Name: "模型路径", Value: "POST /models/{model}:predict；model 在 URL 中，平台调用填对外模型 ID。"},
			{Name: "instances[0].prompt", Value: "提示词 string；本基础接口处理单个 instance。"},
			{Name: "parameters.sampleCount", Value: "本接入要求显式图片数量，冻结额度和输出数量；官方示例使用 1–4，不在平台建立模型白名单。"},
			{Name: "parameters.aspectRatio / sampleImageSize", Value: "比例及分辨率档位，如 16:9 / 2K。像素尺寸经平台规则近似为比例和档位，供应商决定是否接受。"},
			{Name: "parameters.negativePrompt / seed", Value: "负向提示词、种子进入通用中间态；具体模型支持由上游判断。"},
			{Name: "parameters.outputOptions", Value: "mimeType 为 image/png 或 image/jpeg 时转换输出类型；compressionQuality 等专属选项同协议保留。"},
			{Name: "其他 parameters", Value: "addWatermark、enhancePrompt、personGeneration、safetySetting、includeRaiReason、includeSafetyAttributes 等同协议还原；跨协议无等价字段时省略。storageUri 需要尚未接入的 GCS 素材流程。"},
			{Name: "响应", Value: "predictions[].bytesBase64Encoded / mimeType，由已验证的图片产物重建，保留本协议的非媒体元数据。"},
		}
		response = map[string]any{"predictions": []any{map[string]any{"bytesBase64Encoded": "<BASE64_IMAGE_DATA>", "mimeType": "image/png"}}}
	case Ideogram:
		base, model, path, auth, key = "https://api.ideogram.ai/v1", "ideogram-v4", "/ideogram-v4/generate", "Api-Key", "YOUR_IDEOGRAM_KEY"
		payload = map[string]any{"text_prompt": "A blue ceramic cup.", "resolution": "1024x1024"}
		d.Links = []publicplugin.DocLink{{Label: "Ideogram 4.0 官方生图接口", URL: "https://developer.ideogram.ai/api-reference/generate-images/generate-v4"}, {Label: "Ideogram 4.0 Remix 官方接口", URL: "https://developer.ideogram.ai/api-reference/edit-images/remix-v4"}}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "范围", Value: "Ideogram 4.0 multipart 生图与单张参考图 Remix；3.0 和旧版请求字段不同，不能把 4.0 的 text_prompt 发送到 3.0 接口。渠道模型填 ideogram-v4，平台调用的模型路径填对外模型 ID。"})
		fields = []publicplugin.DocField{
			{Name: "text_prompt / json_prompt", Value: "生图采用自然语言或 4.0 结构化提示词。text_prompt 进入通用提示词；json_prompt 同协议保留，跨协议无对应结构时省略。"},
			{Name: "resolution", Value: "WIDTHxHEIGHT；转换中间态尺寸。具体模型支持的尺寸交给上游判断。"},
			{Name: "rendering_speed / enable_copyright_detection", Value: "速度枚举、版权检测开关；作为协议专属选项保留，不映射到其他供应商。"},
			{Name: "image / image_weight", Value: "Remix 使用 image 文件及可选 image_weight；文件先成为中间态素材。仅支持一个 image，多图跨协议转换保留第一张并记录其余省略。"},
			{Name: "张数与种子", Value: "4.0 当前所查基础请求未提供 num_images / seed，跨协议省略；不能照搬 3.0 的字段。"},
			{Name: "响应", Value: "created 为时间字符串，data[].url 返回已保存图片地址；prompt、resolution、seed 等供应商结果元数据同协议保留。"},
		}
		response = map[string]any{"created": "2026-09-27T00:00:00Z", "response_type": "url", "data": []any{map[string]any{"url": "https://image-host.example/result.png", "prompt": "A blue ceramic cup.", "resolution": "1024x1024", "is_image_safe": true, "seed": 42}}}
	}
	d.Models = []publicplugin.DocModel{{ID: model, Label: model, Notes: []string{"参考模型和选项来自官方文档；不代表账号已开通或经过真实供应商测试。"}}}
	d.Overview = append(d.Overview, publicplugin.DocField{Name: "渠道 Base URL", Value: base})
	if client {
		base = "https://your-media2api.example.com" + v.ClientPrefix()
		key = "Bearer YOUR_MEDIA2API_KEY"
		if v == Ideogram {
			path, key = "/your-public-image-model/generate", "YOUR_MEDIA2API_KEY"
		}
		if v == Imagen {
			path = "/models/your-public-image-model:predict"
		}
	}
	contentType := "application/json"
	body := publicplugin.DocBody{Kind: "json", Payload: payload}
	if v == Ideogram {
		contentType = "multipart/form-data"
		body = publicplugin.DocBody{Kind: "multipart", Fields: payload}
	}
	headers := map[string]string{auth: key}
	if v != Ideogram {
		headers["Content-Type"] = contentType
	}
	d.Operations = []publicplugin.DocOperation{{ID: operation, Label: label, Fields: append([]publicplugin.DocField{{Name: "请求地址", Value: "POST " + base + path}, {Name: "请求头", Value: auth + ": <Key>；Content-Type: " + contentType}}, fields...), Links: d.Links}}
	d.Examples = []publicplugin.DocExample{{ID: operation, Label: label, Description: "替换地址、凭据和模型；示例图片地址和图片数据均为占位内容。", Request: publicplugin.DocRequest{Endpoint: base + path, Headers: headers, Body: body}, Response: response, ResponseNote: "成功结果结构示意；平台返回经过验证和保存的图片。"}}
	if v == Ideogram {
		e := d.Examples[0]
		e.ID, e.Label = "edit", "单图 Remix"
		e.Request.Endpoint = base + "/ideogram-v4/remix"
		if client {
			e.Request.Endpoint = base + "/your-public-image-model/remix"
		}
		e.Request.Body = publicplugin.DocBody{Kind: "multipart", Fields: map[string]any{"text_prompt": "Turn the cup blue."}, Files: []publicplugin.DocFile{{Field: "image", File: "reference.png", MimeType: "image/png"}}}
		d.Examples = append(d.Examples, e)
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "edit", Label: "单图 Remix", Fields: []publicplugin.DocField{{Name: "请求地址", Value: "POST " + e.Request.Endpoint}, {Name: "请求体", Value: "multipart/form-data：image 文件、text_prompt；可选 image_weight、resolution、rendering_speed、enable_copyright_detection。"}}, Links: d.Links})
	}
	return d
}
