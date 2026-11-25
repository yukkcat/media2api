package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

func (v Vendor) imageAPIDocumentation(client bool) *publicplugin.Documentation {
	d := &publicplugin.Documentation{SchemaVersion: publicplugin.DocumentationSchemaVersionV1, Audience: v.Name(), Summary: "官方图片格式经统一中间态转换；渠道与接入 Key 独立选择协议。"}
	d.Overview = append(v.interfaceDocumentation(), []publicplugin.DocField{
		{Name: "转换规则", Value: "提示词、数量、尺寸、种子等有对应字段时转换。同协议参数保存在中间态扩展并还原；跨协议无对应项则省略并记录。模型与参数范围由上游判断。"},
		{Name: "接入 Key", Value: "Key 允许调用格式，渠道独立选择上游插件；同协议和跨协议均经过中间态，最终返回已保存的图片。"},
		{Name: "验证范围", Value: "2026-09-28 核对官方文档；模拟接口验证，尚未真实上游联调。未接 SSE、视频、回调或远程取消。"},
	}...)
	base, model, path := "", "", ""
	headers := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer YOUR_PROVIDER_KEY", "Accept": "application/json"}
	payload := map[string]any{"prompt": "一只蓝色陶瓷杯"}
	var fields []publicplugin.DocField
	response := map[string]any{"data": []any{map[string]any{"url": "https://image-host.example/result.png"}}}
	responseNote := "图片由平台保存后按请求格式交付；同协议保留非媒体元数据。"
	switch v {
	case Flux:
		base, model, path = "https://api.bfl.ai/v1", "flux-2-pro", "/flux-2-pro"
		delete(headers, "Authorization")
		headers["X-Key"] = "YOUR_BFL_KEY"
		payload["width"], payload["height"], payload["output_format"] = 1024, 1024, "png"
		d.Links = []publicplugin.DocLink{{Label: "BFL 官方 OpenAPI", URL: "https://api.bfl.ai/openapi.json"}, {Label: "FLUX 官方任务与查询说明", URL: "https://docs.bfl.ai/api_integration/integration_guidelines"}}
		fields = []publicplugin.DocField{
			{Name: "模型路径 / prompt", Value: "POST /{model}；模型在路径中，prompt 为提示词。当前接入 FLUX.2 的生图及 input_image 系列参考图格式。"},
			{Name: "width / height", Value: "可选整数像素宽高。跨协议按中间态尺寸转换；不在平台限制模型的像素范围或取整倍数。"},
			{Name: "input_image / input_image_2 … input_image_8", Value: "按顺序提供 URL 或 Base64 参考图。输入先保存为平台素材，调用上游时重新编码；超过目标格式数量的图片省略。"},
			{Name: "seed / output_format", Value: "seed 为可选整数种子；output_format 为 png / jpeg / webp 等上游格式。已知格式进入中间态输出类型，其他值同协议保留。"},
			{Name: "disable_pup / safety_tolerance / user", Value: "官方专属参数同协议保留；跨协议没有对应字段时省略。webhook_url / webhook_secret 不执行、不转发，使用轮询。"},
			{Name: "数量", Value: "本接口单任务单图，没有 n；跨协议 n 无对应字段时省略，不拆分付费请求。"},
		}
		response = map[string]any{"id": "RETURNED_TASK_ID", "polling_url": "https://api.bfl.ai/v1/get_result?id=RETURNED_TASK_ID"}
		responseNote = "保存 id 和 polling_url；GET polling_url 查询。BFL 全球入口可能返回其他 BFL 集群地址，后台保存该地址，不能自行拼回全球入口。"
	case Stability:
		base, model, path = "https://api.stability.ai/v2beta", "core", "/stable-image/generate/core"
		delete(headers, "Content-Type")
		payload["aspect_ratio"], payload["output_format"] = "1:1", "png"
		d.Links = []publicplugin.DocLink{{Label: "Stability 官方 API", URL: "https://platform.stability.ai/docs/api-reference"}, {Label: "Stability 官方 OpenAPI", URL: "https://api.stability.ai/v2alpha/openapi"}}
		fields = []publicplugin.DocField{
			{Name: "prompt / negative_prompt", Value: "multipart 表单中的正向及可选负向提示词。Core 文生图，Ultra/SD3 可带原图；编辑、放大、控制接口见下方操作。"},
			{Name: "aspect_ratio", Value: "宽高比字符串，如 1:1、16:9、3:2。Core 没有分辨率或宽高字段；中间态尺寸只转换比例，分辨率省略并记录。"},
			{Name: "seed", Value: "整数随机种子；0 按官方语义为随机。同协议保留原值。"},
			{Name: "style_preset / output_format", Value: "style_preset 为专属风格选项；output_format 可为 png、jpeg、webp。风格仅同协议还原，图片格式可转换。"},
			{Name: "Accept / 返回", Value: "Accept: application/json 返回 image（Base64）、finish_reason、seed；Accept: image/* 或省略返回图片字节。平台渠道固定读取 JSON，再保存图片；平台入口可按 Accept 返回 JSON 或二进制。"},
			{Name: "范围", Value: "当前 v2beta 的生成、编辑、放大、控制接口均经素材和中间态转换；Creative 放大和换背景重打光采用任务查询。没有 n 和分辨率档位时省略。"},
		}
		response = map[string]any{"image": "<BASE64_IMAGE_DATA>", "finish_reason": "SUCCESS", "seed": 42}
	case Hunyuan:
		base, model, path = "https://hunyuan.tencentcloudapi.com", "hunyuan-image", "/"
		payload = map[string]any{"Prompt": "一只蓝色陶瓷杯", "Resolution": "1024:1024", "Num": 1, "Revise": 0}
		headers["Authorization"] = "TC3-HMAC-SHA256 Credential=YOUR_SECRET_ID/DATE/hunyuan/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=COMPUTED_SIGNATURE"
		headers["X-TC-Action"], headers["X-TC-Version"], headers["X-TC-Region"], headers["X-TC-Timestamp"] = HunyuanSubmitAction, HunyuanVersion, "ap-guangzhou", "COMPUTED_UNIX_TIMESTAMP"
		d.Links = []publicplugin.DocLink{{Label: "混元官方提交接口", URL: "https://cloud.tencent.com/document/product/1729/105969"}, {Label: "混元官方查询接口", URL: "https://cloud.tencent.com/document/product/1729/105970"}, {Label: "腾讯云签名 v3", URL: "https://cloud.tencent.com/document/api/213/30654"}}
		fields = []publicplugin.DocField{
			{Name: "Prompt / NegativePrompt", Value: "正向及可选负向提示词；按原生大小写填写。"},
			{Name: "Resolution / Num", Value: "Resolution 是像素宽高字符串，如 1024:1024；Num 是图片数量，官方当前范围 1–4。范围不作为平台白名单。"},
			{Name: "ContentImage", Value: "可选参考图对象，Base64 或 Url；两者均有时优先 Base64。平台保存素材后以 Base64 调用，跨协议只取第一张参考图，其余记录省略。"},
			{Name: "Seed / Revise / Style / Clarity", Value: "Seed 为种子；Revise（扩写开关）、Style（风格）、Clarity（超分）保留在同协议扩展。超分结果不保证等同于其他协议的尺寸约束。"},
			{Name: "LogoAdd / LogoParam", Value: "显式标识开关与配置，同协议还原，跨协议无对应字段时省略。"},
			{Name: "凭据", Value: "渠道凭据 JSON：{\"access_key_id\":\"SecretId\",\"secret_access_key\":\"SecretKey\"}；临时凭据加 session_token。平台计算 TC3-HMAC-SHA256；默认地域 ap-guangzhou。"},
			{Name: "模型与路由", Value: "该官方 Action 不接收 model。平台接入以 /models/{对外模型} 选择路由；上游仍发送官方请求体，不添加 model。"},
		}
		response = map[string]any{"Response": map[string]any{"JobId": "RETURNED_TASK_ID", "RequestId": "REQUEST_ID"}}
		responseNote = "供应商示例签名与时间戳必须实时计算。平台调用只用 Bearer Key，不需要腾讯云签名；保存 JobId 后查询。"
	case Zhipu:
		base, model, path = "https://open.bigmodel.cn/api/paas/v4", "glm-image", "/images/generations"
		payload["model"], payload["size"], payload["quality"], payload["watermark_enabled"] = model, "1280x1280", "hd", true
		d.Links = []publicplugin.DocLink{{Label: "智谱官方图片生成", URL: "https://docs.bigmodel.cn/api-reference/模型-api/图像生成"}}
		fields = []publicplugin.DocField{
			{Name: "model / prompt", Value: "模型与提示词。参考当前模型 glm-image；实际可用性由账号和上游判断。"},
			{Name: "size", Value: "像素宽高字符串，如 1280x1280。不同模型的尺寸范围及倍数不同，平台仅转换尺寸，不做模型白名单拦截。"},
			{Name: "quality", Value: "官方 hd / standard 质量选项，同协议保留；不能直接等同于 OpenAI 的 low / medium / high。"},
			{Name: "watermark_enabled / user_id", Value: "标识开关和终端用户 ID；同协议保留，跨协议无对应字段时省略。"},
			{Name: "返回与范围", Value: "同步文生图返回 created、data[].url、可选 content_filter；异步提交与查询见下方。官方当前单图，无 n、seed、参考图编辑字段，不照搬 OpenAI 扩展。"},
		}
	case MiniMax:
		base, model, path = "https://api.minimax.io/v1", "image-01", "/image_generation"
		payload["model"], payload["aspect_ratio"], payload["n"], payload["response_format"], payload["prompt_optimizer"] = model, "1:1", 1, "url", false
		d.Links = []publicplugin.DocLink{{Label: "MiniMax 官方图片生成", URL: "https://platform.minimax.io/docs/api-reference/image-generation-t2i"}}
		fields = []publicplugin.DocField{
			{Name: "model / prompt", Value: "模型与提示词；参考模型 image-01。"},
			{Name: "aspect_ratio / width / height", Value: "比例或整数宽高。同时提供时 aspect_ratio 优先；跨协议先按此优先级进入中间态，再编码目标尺寸。官方宽高参考范围 512–2048、8 的倍数，由上游判断是否接受。"},
			{Name: "n / seed", Value: "张数与种子；官方当前 n 为 1–9。进入中间态通用字段，平台不拆分多次请求。"},
			{Name: "prompt_optimizer", Value: "是否优化提示词，boolean；false 同样保留，仅同协议还原。"},
			{Name: "response_format", Value: "url 或 base64（不是 b64_json）；分别返回 data.image_urls 或 data.image_base64。平台从保存的图片按调用方选择交付。"},
			{Name: "base_resp / metadata / id", Value: "base_resp.status_code=0 才是业务成功；metadata 描述成功与失败图片数，id 为跟踪 ID。人物参考图使用同一接口的 subject_reference，见下方示例。"},
		}
		response = map[string]any{"data": map[string]any{"image_urls": []any{"https://image-host.example/result.png"}}, "base_resp": map[string]any{"status_code": 0, "status_msg": "success"}, "metadata": map[string]int{"success_count": 1, "failed_count": 0}}
	}
	d.Overview = append(d.Overview, publicplugin.DocField{Name: "渠道 Base URL", Value: base})
	d.Models = []publicplugin.DocModel{{ID: model, Label: model, Notes: []string{"参考模型用于示例，不代表真实账号验收，也不限制其他上游模型。"}}}
	if client {
		base = "https://your-media2api.example.com" + v.ClientPrefix()
		headers["Authorization"] = "Bearer YOUR_MEDIA2API_KEY"
		if v == Flux {
			delete(headers, "Authorization")
			headers["X-Key"] = "YOUR_MEDIA2API_KEY"
			path = "/image-pro"
			response["polling_url"] = base + "/get_result?id=RETURNED_TASK_ID"
		}
		if v == Hunyuan {
			path = "/models/image-pro"
			delete(headers, "X-TC-Timestamp")
			delete(headers, "X-TC-Region")
		}
		if v == Stability {
			path = "/stable-image/generate/image-pro"
		}
		if _, ok := payload["model"]; ok {
			payload["model"] = "image-pro"
		}
		d.Audience = "Media2API · " + v.Name()
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "平台调用", Value: "模型名使用平台对外模型。原生格式保留；厂商签名替换为平台 Key。查询必须使用提交时同一 Key 和协议；返回平台任务 ID，不暴露上游任务 ID。"})
	}
	fields = append([]publicplugin.DocField{{Name: "请求地址", Value: "POST " + base + path}}, fields...)
	d.Operations = []publicplugin.DocOperation{{ID: "generate", Label: "图片生成", Fields: fields, Links: d.Links}}
	body := publicplugin.DocBody{Kind: "json", Payload: payload}
	if v == Stability {
		body = publicplugin.DocBody{Kind: "multipart", Fields: payload}
	}
	d.Examples = []publicplugin.DocExample{{ID: "generate", Label: "图片生成", Description: "替换示例地址、模型与凭据。", Request: publicplugin.DocRequest{Endpoint: base + path, Headers: headers, Body: body}, Response: response, ResponseNote: responseNote}}
	if v == Flux || v == Hunyuan {
		edit := map[string]any{}
		for k, value := range payload {
			edit[k] = value
		}
		if v == Flux {
			edit["input_image"] = "https://your-image-host.example/reference.png"
		} else {
			edit["ContentImage"] = map[string]string{"Url": "https://your-image-host.example/reference.png"}
		}
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "edit", Label: "参考图编辑", Fields: fields, Links: d.Links})
		d.Examples = append(d.Examples, publicplugin.DocExample{ID: "edit", Label: "参考图编辑", Request: publicplugin.DocRequest{Endpoint: base + path, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: edit}}, Response: response, ResponseNote: responseNote})
		pollFields := []publicplugin.DocField{{Name: "查询", Value: "GET 提交返回的 polling_url；X-Key 与提交时相同，无请求体。平台返回以当前请求域名组成的查询地址。反向代理须保留外部 Host；若终止 TLS，调用方可使用平台公开 Base URL 加 /protocols/flux/v1/get_result?id=任务ID。"}, {Name: "状态与结果", Value: "Pending / Reasoning / Generating 表示处理中；Ready 后读取 result.sample；Error 或 Moderated 表示失败。Task not found 不能证明未提交，不应自动重复生成。"}}
		if v == Hunyuan {
			pollFields = []publicplugin.DocField{{Name: "查询地址", Value: "POST " + base + path + "；X-TC-Action: QueryHunyuanImageJob；X-TC-Version: 2023-09-01；JSON 请求体 {\"JobId\":\"提交返回的 ID\"}。"}, {Name: "状态与结果", Value: "Response.JobStatusCode：1 等待、2 运行、4 失败、5 完成。完成后读取 ResultImage、ResultDetails 和 RevisedPrompt；还须检查 Response.Error 与 JobErrorCode。"}}
			queryHeaders := map[string]string{}
			for k, value := range headers {
				queryHeaders[k] = value
			}
			queryHeaders["X-TC-Action"] = HunyuanPollAction
			d.Examples = append(d.Examples, publicplugin.DocExample{ID: "poll", Label: "查询结果", Request: publicplugin.DocRequest{Endpoint: base + path, Headers: queryHeaders, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"JobId": "RETURNED_TASK_ID"}}}, Response: map[string]any{"Response": map[string]any{"JobStatusCode": "5", "ResultImage": []any{"https://image-host.example/result.png"}, "ResultDetails": []any{"Success"}}}, ResponseNote: "使用提交时的 Key 和模型路径。"})
		}
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "poll", Label: "查询任务", Fields: pollFields, Links: d.Links})
	}
	v.appendCurrentImageDocumentation(d, client, base, headers)
	return d
}
