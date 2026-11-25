package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

// One wire description, with explicit per-family defaults and model examples.
func (v Vendor) dashScopeDocumentation(client bool) *publicplugin.Documentation {
	base := "https://YOUR_WORKSPACE_ID.cn-beijing.maas.aliyuncs.com/api/v1"
	key := "Bearer YOUR_PROVIDER_KEY"
	generateModel, editModel, count := "qwen-image-3.0-pro", "qwen-image-3.0-pro", "1"
	links := []publicplugin.DocLink{{Label: "千问原生同步与异步官方接口", URL: "https://help.aliyun.com/en/model-studio/qwen-image-generation-and-editing-api-reference"}}
	if v == Wan {
		generateModel, editModel, count = "wan2.6-t2i", "wan2.6-image", "4"
		links = []publicplugin.DocLink{{Label: "万相 2.6 文生图官方接口", URL: "https://help.aliyun.com/zh/model-studio/text-to-image-v2-api-reference"}, {Label: "万相参考图编辑官方接口", URL: "https://help.aliyun.com/zh/model-studio/wan-image-generation-api-reference"}}
	}
	d := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, Audience: v.Name(), Summary: "DashScope 原生生图与参考图编辑；同步及异步任务统一经过图片中间态。", Links: links,
		Overview: append(v.interfaceDocumentation(), []publicplugin.DocField{
			{Name: "渠道 Base URL", Value: base},
			{Name: "调用格式", Value: "model + input.messages + parameters。Key 允许调用格式，渠道独立选择协议。千问的 OpenAI 兼容格式是另一个插件。"},
			{Name: "渠道同步／异步", Value: "渠道默认同步调用；在渠道凭据 JSON 的 headers 中配置 X-DashScope-Async: enable，改用原生异步提交并由后台查询。调用方使用同步还是异步入口，与渠道选择独立。"},
			{Name: "异步渠道凭据示例", Value: `{"api_key":"YOUR_PROVIDER_KEY","headers":{"X-DashScope-Async":"enable"} }`},
			{Name: "中间态", Value: "提示词、参考图、张数、尺寸、负向提示词、种子进入通用字段。专属参数同协议还原；跨协议没有对应项时省略并记录。模型和参数范围由上游判断。"},
			{Name: "默认张数", Value: "本格式省略 parameters.n 时默认 " + count + " 张，接入时冻结用于额度预留；跨协议没有数量要求时显式请求 1 张。"},
			{Name: "异步恢复", Value: "保存 task_id 后持续查询；提交结果不明且没有 task_id 时进入核对，不自动重发。平台查询使用平台任务 ID、同一 Key 和同一协议。"},
			{Name: "范围与测试", Value: "当前接入新版 DashScope 同步和异步图片接口。官方图片任务文档提供提交、GET 查询和 CANCELED 结果状态，但没有可调用的客户端取消操作；平台不会伪造 DELETE/取消请求，远程取消明确返回不支持。旧版 text2image/image-synthesis、SSE 和回调未接入。2026-09-28 核对官方文档；使用模拟上游测试，真实供应商出图留待统一验证。"},
		}...),
		Models: []publicplugin.DocModel{{ID: generateModel, Label: generateModel, Notes: []string{"文生图参考模型；不作为运行时白名单。"}}},
	}
	if v == Wan {
		d.Models = append(d.Models, publicplugin.DocModel{ID: editModel, Label: editModel, Notes: []string{"参考图编辑；图文混排 SSE 未接入。"}})
	}
	if client {
		base, key = "https://your-media2api.example.com"+v.ClientPrefix(), "Bearer YOUR_MEDIA2API_KEY"
	}
	fields := []publicplugin.DocField{
		{Name: "鉴权", Value: "Authorization: Bearer <Key>；Content-Type: application/json。调用平台使用平台 Key；调用厂商使用对应地域的百炼 Key。"},
		{Name: "model", Value: "必填 string。调用平台填对外模型 ID，渠道模型映射决定上游模型。"},
		{Name: "input.messages", Value: "一个 role=user 消息，content 中一个 text；编辑可含有序 image 参考图。"},
		{Name: "image", Value: "HTTPS URL 或 Base64 Data URI；平台先验证并保存为素材，再从中间态构建上游输入。"},
		{Name: "parameters.n", Value: "正整数，默认 " + count + "。仅进行结构和资源额度校验；模型支持数量由上游判断。"},
		{Name: "parameters.size", Value: "WIDTH*HEIGHT，例如 1536*1024；同协议保留原值，跨协议按中间态比例与分辨率近似转换。"},
		{Name: "parameters.negative_prompt / seed", Value: "负向提示词和整数种子进入通用中间态，保留空字符串和 0。"},
		{Name: "parameters.prompt_extend / watermark", Value: "提示词改写、水印选项进入本协议扩展，同协议还原，保留显式 false。"},
		{Name: "其他参数", Value: "未知专属选项同协议保留，跨协议省略。千问 prompt_extend_mode / enable_thinking 同样保留；SSE 和 enable_interleave=true 不在本次基础图片范围。"},
		{Name: "响应", Value: "output.choices[].message.content[].image；平台返回已保存图片的访问地址，需要可用的签名对象存储。同协议保留 usage 等非媒体元数据。"},
	}
	for _, scenario := range []struct {
		id, label, path, model string
		edit, async            bool
	}{
		{"generate", "同步文生图", DashScopeSyncPath, generateModel, false, false},
		{"edit", "同步参考图编辑", DashScopeSyncPath, editModel, true, false},
		{"submit", "提交异步任务", DashScopeAsyncPath, generateModel, false, true},
	} {
		model := scenario.model
		if client {
			model = "your-public-image-model"
		}
		content := []any{map[string]any{"text": "画一只蓝色陶瓷杯"}}
		if scenario.edit {
			content = append(content, map[string]any{"image": "https://your-image-host.example/reference.png"})
		}
		payload := map[string]any{"model": model, "input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": content}}}, "parameters": map[string]any{"n": 1, "size": "1280*1280", "seed": 0, "watermark": false}}
		headers := map[string]string{"Authorization": key, "Content-Type": "application/json"}
		response := map[string]any{"output": map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"image": "https://image-host.example/result.png"}}}}}}}
		if v == Wan {
			response["output"].(map[string]any)["finished"] = true
		}
		note := "图片从结果中间态和已验证的平台素材重建。"
		if scenario.async {
			headers["X-DashScope-Async"] = "enable"
			response = map[string]any{"output": map[string]string{"task_id": "RETURNED_TASK_ID", "task_status": "PENDING"}}
			note = "保存返回 task_id；GET " + base + "/tasks/{task_id} 查询，使用相同的 Bearer Key。异步响应尚未包含图片。"
		}
		opFields := append([]publicplugin.DocField{{Name: "请求地址", Value: "POST " + base + scenario.path}}, fields...)
		if scenario.async {
			opFields = append(opFields, publicplugin.DocField{Name: "异步请求头", Value: "必须携带 X-DashScope-Async: enable；返回 output.task_id 和 task_status。请求体与同步入口相同。"})
		}
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: scenario.id, Label: scenario.label, Fields: opFields, Links: links})
		d.Examples = append(d.Examples, publicplugin.DocExample{ID: scenario.id, Label: scenario.label, Description: "替换地址、Key 和模型；参考图地址为占位示例。", Request: publicplugin.DocRequest{Endpoint: base + scenario.path, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: payload}}, Response: response, ResponseNote: note})
	}
	d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "poll", Label: "查询异步结果", Links: links, Fields: []publicplugin.DocField{
		{Name: "请求地址", Value: "GET " + base + "/tasks/{task_id}"},
		{Name: "请求头与请求体", Value: "Authorization: Bearer <提交时使用的 Key>；无请求体，不需要 X-DashScope-Async。"},
		{Name: "task_id", Value: "使用提交返回的任务 ID；平台任务与供应商任务 ID 不可混用。"},
		{Name: "output.task_status", Value: "PENDING / RUNNING 表示处理中；SUCCEEDED 后读取 choices 中的图片；FAILED / CANCELED 表示终止；UNKNOWN 表示无法确认，不能盲目重新提交。"},
		{Name: "结果", Value: "成功包含 output.task_id、task_status、choices[].message.content[].image。平台仅返回已验证、已保存的图片，不暴露供应商临时地址。"},
	}})
	return d
}
