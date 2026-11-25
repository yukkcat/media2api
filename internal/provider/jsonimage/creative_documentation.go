package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

func (v Vendor) creativeDocumentation(client bool) *publicplugin.Documentation {
	d := &publicplugin.Documentation{SchemaVersion: publicplugin.DocumentationSchemaVersionV1, Audience: v.Name(), Summary: "当前官方图片接口，经图片中间态进行双向转换。", Overview: v.interfaceDocumentation()}
	d.Overview = append(d.Overview,
		publicplugin.DocField{Name: "转换", Value: "Key 选择可调用格式，渠道独立选择上游协议。所有请求和结果经过中间态；同协议保留原生选项，跨协议转换通用字段并省略无对应的可选参数。模型、尺寸和张数的支持范围由上游判断。"},
		publicplugin.DocField{Name: "验证范围", Value: "依据官方文档核对于 2026-09-28；使用模拟上游验证，尚未进行真实付费调用。"})
	base, model, path := "https://external.api.recraft.ai/v1", "recraftv4_1", "/images/generations"
	headers := map[string]string{"Authorization": "Bearer YOUR_UPSTREAM_KEY", "Content-Type": "application/json"}
	payload := map[string]any{"model": model, "prompt": "一只在窗边晒太阳的橘猫", "n": 1, "size": "1536x1024", "image_format": "png", "response_format": "url"}
	response := map[string]any{"created": 1780000000, "data": []any{map[string]string{"url": "https://image-host.example/result.png"}}}
	fields := []publicplugin.DocField{
		{Name: "model / prompt / n", Value: "模型、提示词、张数。model 可省略以使用官方默认模型名对应的平台模型；推荐明确填写。"},
		{Name: "size", Value: "WxH 像素或 w:h 比例。像素及可识别比例进入中间态；同协议保留原值。"},
		{Name: "random_seed / image_format", Value: "随机种子；栅格格式 png / webp。可转换为通用种子和图片 MIME。"},
		{Name: "style / style_id / style_match / controls", Value: "原生风格与控制选项存入 Recraft 扩展；同协议还原。style_id 由供应商账号管理，跨渠道需确保目标账号可以访问。"},
		{Name: "style_reference_urls", Value: "JSON 风格参考图片数组，URL 或 Data URL；先存入平台图片资产。同协议恢复风格用途，跨协议仅作为普通参考图。"},
		{Name: "返回", Value: "url / b64_json 从平台已验证图片重建。此阶段未接 response_format=multipart、SVG 矢量输出、创建风格及旧版专用编辑接口。"},
	}
	if v == Recraft {
		d.Links = []publicplugin.DocLink{{Label: "Recraft 官方接口", URL: "https://www.recraft.ai/docs/api-reference/endpoints"}, {Label: "图片输入与结果", URL: "https://www.recraft.ai/docs/api-reference/image-inputs-and-results"}, {Label: "Recraft V4.1", URL: "https://www.recraft.ai/docs/api-reference/models/recraft-v4-1"}}
	} else {
		base, model, path = "https://firefly-api.adobe.io", "firefly_image", FireflyGeneratePath
		headers["x-api-key"], headers["x-model-version"] = "YOUR_ADOBE_CLIENT_ID", "image5"
		headers["Authorization"] = "Bearer YOUR_ADOBE_ACCESS_TOKEN"
		payload = map[string]any{"modelId": model, "prompt": "一只在窗边晒太阳的橘猫", "aspectRatio": "3:2", "resolutionLevel": "2.4MP", "numVariations": 1, "seeds": []int{42}, "modelSpecificPayload": map[string]string{"prompt_reasoner": "quality"}}
		response = map[string]any{"links": map[string]any{"result": map[string]string{"href": base + "/v3/status/RETURNED_TASK_ID"}}, "progress": 0}
		d.Links = []publicplugin.DocLink{{Label: "Adobe Firefly 官方 API", URL: "https://developer.adobe.com/firefly-services/docs/firefly-api/api/"}, {Label: "官方 OpenAPI 源文件", URL: "https://github.com/AdobeDocs/ffs-firefly-api/blob/main/static/firefly-api.json"}}
		fields = []publicplugin.DocField{
			{Name: "鉴权", Value: "渠道 API Key 填 Adobe S2S access token，渠道请求头 x-api-key 填 Adobe Client ID。插件发送 x-model-version: image5；令牌过期需更新，本阶段不代办 OAuth 换取令牌。"},
			{Name: "modelId / prompt / numVariations / seeds", Value: "模型、提示词、张数、种子数组。单种子可跨协议转换；多种子原值同协议保留。官方当前仅支持一张，由上游判断，平台不拆分多次请求。"},
			{Name: "aspectRatio / resolutionLevel", Value: "比例与总像素量（1MP / 2.4MP / 4MP）。MP 与 1K/2K 不同：跨协议根据像素面积近似换算，同协议保留原值。官方当前比例例：1:1、4:3、3:4、16:9、9:16、auto。"},
			{Name: "referenceBlobs", Value: "source.url 或 source.uploadId，usage=general。官方 Image5 当前支持一个参考图，有参考图时要求 aspectRatio 省略或 auto；平台保留调用参数交上游判断。上传 ID 必须属于当前服务：平台 ID 不能与 Adobe ID 混用。"},
			{Name: "modelSpecificPayload", Value: "localeCode、prompt_reasoner 等原生字段进入协议扩展；跨协议无对应表达时省略。"},
			{Name: "生命周期与范围", Value: "提交后读取 links.result.href，再查询状态和 result.outputs[].image.url。参考图先保存到平台资产，上游调用时重新上传 Adobe。未接旧版 v3 生图/填充/扩图/合成、放大、视频和取消任务。"},
		}
	}
	d.Overview = append(d.Overview, publicplugin.DocField{Name: "渠道 Base URL", Value: base})
	d.Models = []publicplugin.DocModel{{ID: model, Label: model, Notes: []string{"模型名用于示例，不构成运行时白名单。"}}}
	if v == Firefly {
		// Firefly exposes these values in the generation request. Keeping them
		// as declarative controls lets the client playground render the same
		// choices as the protocol documentation and bind them into the example.
		d.Models[0].Controls = []publicplugin.DocControl{
			docChoice("ratio", "宽高比", "4:3", "1:1", "4:3", "3:4", "16:9", "9:16", "auto"),
			docChoice("resolution", "输出分辨率", "2.4MP", "1MP", "2.4MP", "4MP"),
		}
	}
	if client {
		base = "https://your-media2api.example.com" + v.ClientPrefix()
		headers["Authorization"] = "Bearer YOUR_MEDIA2API_KEY"
		delete(headers, "x-api-key")
		if v == Recraft {
			payload["model"] = "image-pro"
		} else {
			payload["modelId"] = "image-pro"
			for i := range fields {
				if fields[i].Name == "鉴权" {
					fields[i].Value = "调用 Media2API 使用 Authorization: Bearer <平台 Key>，保留 x-model-version: image5。Adobe access token 与 Client ID 仅配置在上游渠道，不作为平台调用凭据。"
				}
			}
		}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "平台模型", Value: "Recraft model / Firefly modelId 填平台对外模型 ID；模型最终由渠道路由。平台使用 Bearer Key，Firefly 保留 x-model-version: image5。"})
	}
	if v == Firefly {
		response = map[string]any{"links": map[string]any{"result": map[string]string{"href": base + "/v3/status/RETURNED_TASK_ID"}}, "progress": 0}
		payload["aspectRatio"] = "4:3"
	}
	fields = append([]publicplugin.DocField{{Name: "请求地址", Value: "POST " + base + path}}, fields...)
	d.Operations = []publicplugin.DocOperation{{ID: "generate", Label: "图片生成", Fields: fields, Links: d.Links}}
	d.Examples = []publicplugin.DocExample{{ID: "generate", Label: "图片生成", Request: publicplugin.DocRequest{Endpoint: base + path, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: payload}}, Response: response}}
	if v == Firefly {
		d.Examples[0].Bindings = []publicplugin.DocBinding{
			{Source: "ratio", Target: "body", Path: []string{"aspectRatio"}},
			{Source: "resolution", Target: "body", Path: []string{"resolutionLevel"}},
		}
	}
	edit := map[string]any{}
	for k, value := range payload {
		edit[k] = value
	}
	editPath := path
	if v == Recraft {
		editPath = "/images/imageToImage"
		delete(edit, "size")
		edit["image_url"] = "https://your-image-host.example/reference.png"
		edit["strength"] = 0.5
	} else {
		delete(edit, "aspectRatio")
		edit["referenceBlobs"] = []any{map[string]any{"source": map[string]string{"url": "https://your-image-host.example/reference.png"}, "usage": "general"}}
	}
	editFields := make([]publicplugin.DocField, 0, len(fields)+2)
	for _, field := range fields {
		if v == Recraft && field.Name == "size" {
			continue
		}
		if field.Name == "请求地址" {
			field.Value = "POST " + base + editPath
		}
		editFields = append(editFields, field)
	}
	if v == Recraft {
		editFields = append(editFields, publicplugin.DocField{Name: "image_url / strength", Value: "输入图片与变化强度。官方 strength 为必填；跨协议没有对应值时使用 0.5。支持 JSON，以及 multipart 的 image 文件，其他参数相同。"})
	}
	editFields = append(editFields, publicplugin.DocField{Name: "转换", Value: "参考图字节进入平台图片资产。跨协议不保留专用风格语义。"})
	d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "edit", Label: "参考图编辑", Fields: editFields, Links: d.Links})
	d.Examples = append(d.Examples, publicplugin.DocExample{ID: "edit", Label: "参考图编辑", Request: publicplugin.DocRequest{Endpoint: base + editPath, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: edit}}, Response: response})
	if v == Firefly {
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "upload", Label: "上传参考图", Fields: []publicplugin.DocField{{Name: "请求", Value: "POST " + base + "/v2/storage/image；Content-Type: image/png（或 image/jpeg、image/webp），请求体为图片二进制。返回 images[0].id，作为后续 source.uploadId；平台验证资产归属。"}}}, publicplugin.DocOperation{ID: "poll", Label: "查询任务", Fields: []publicplugin.DocField{{Name: "请求", Value: "GET " + base + "/v3/status/任务ID；与提交使用同一 Key。pending/running 继续查询；succeeded 读取 result.outputs；failed/cancelled/timeout 表示失败。平台查询返回平台任务 ID 与资产 URL。"}}})
	}
	return d
}
