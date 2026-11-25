package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

func jimengDocumentation(client bool) *publicplugin.Documentation {
	base := "https://visual.volcengineapi.com/"
	model := "t2i_v40_jimeng"
	headers := map[string]string{"Content-Type": "application/json", "Authorization": "HMAC-SHA256 Credential=YOUR_ACCESS_KEY_ID/DATE/cn-north-1/cv/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature=COMPUTED_SIGNATURE", "X-Date": "COMPUTED_UTC_TIMESTAMP", "X-Content-Sha256": "COMPUTED_BODY_SHA256"}
	auth := "上游凭据填写 JSON：{\"access_key_id\":\"你的 AK\",\"secret_access_key\":\"你的 SK\"}；临时凭据可加 session_token。平台按请求实时签名，Region=cn-north-1，Service=cv。"
	exampleNote := "供应商格式示例。签名、时间戳、Body 哈希必须用官方 SDK 或签名算法实时计算；示例占位签名不能直接调用。"
	if client {
		base = "https://your-media2api.example.com" + Jimeng.ClientPrefix() + "/"
		model = "your-public-image-model"
		headers = map[string]string{"Content-Type": "application/json", "Authorization": "Bearer YOUR_MEDIA2API_KEY"}
		auth = "使用允许即梦格式的平台 Key（Bearer），无须提供上游 AK/SK。req_key 填平台对外模型，渠道映射填写实际 req_key。"
		exampleNote = "替换平台地址、Key 与对外模型。提交返回平台 task_id，使用同一 Key 和 req_key 查询；上游可以选择任何已接入的图片协议。"
	}
	d := &publicplugin.Documentation{SchemaVersion: publicplugin.DocumentationSchemaVersionV1, Audience: "即梦 API", Summary: "字节跳动即梦官方图片接口；签名提交与查询，共用图片中间态。",
		Overview: []publicplugin.DocField{
			{Name: "厂商与模型", Value: "字节跳动。即梦是产品，Seedream 是模型系列，生图能力存在同源关系；即梦 API 与方舟 Seedream 的鉴权和任务接口不同，分别适配。"},
			{Name: "地址与凭据", Value: auth},
			{Name: "渠道 Base URL", Value: "https://visual.volcengineapi.com"},
			{Name: "转换", Value: "提示词、参考图、宽高／面积、种子和单图约束进入统一中间态；scale、min_ratio、max_ratio 等专属参数同协议还原。跨协议无对应项则省略并记录。模型参数范围由上游决定。"},
			{Name: "参考图", Value: "平台先保存输入素材，再向即梦发送一小时有效的签名访问地址；图生图渠道需要可被上游访问的签名对象存储，不能用本地文件地址。"},
			{Name: "结果与交付", Value: "后台轮询保存最终图片。客户端查询默认返回 binary_data_base64；req_json.return_url=true 返回平台图片地址，需要签名对象存储。"},
			{Name: "当前范围", Value: "图片 4.0 文生图、参考图编辑、提交／查询。未接回调、查询时的水印／隐式标识修改、视频、SSE 或远程取消；当前接口只有提交和查询操作，平台不会伪造取消请求。回调参数和无法应用的查询选项省略；查询省略项在 X-Media2API-Omitted-Fields 返回。"},
			{Name: "恢复与测试", Value: "已知 task_id 可继续查询；提交结果丢失且无 task_id 时进入核对，不自动重复提交。仅模拟上游验证，尚未真实供应商验收。"},
		},
		Models: []publicplugin.DocModel{{ID: "t2i_v40_jimeng", Label: "即梦图片 4.0", Notes: []string{"参考服务标识；是否开通及参数支持由上游决定。"}}},
		Links:  []publicplugin.DocLink{{Label: "即梦图片 4.0 官方接口", URL: "https://www.volcengine.com/docs/85621/1863351"}, {Label: "火山引擎官方签名示例", URL: "https://github.com/volcengine/volc-openapi-demos/blob/main/signature/python/sign.py"}},
	}
	d.Overview = append(Jimeng.interfaceDocumentation(), d.Overview...)
	submitPath := base + "?Action=" + JimengSubmitAction + "&Version=" + JimengVersion
	pollPath := base + "?Action=" + JimengPollAction + "&Version=" + JimengVersion
	fields := []publicplugin.DocField{
		{Name: "请求地址", Value: "POST " + submitPath}, {Name: "鉴权", Value: auth},
		{Name: "req_key", Value: "必填服务标识；平台调用填写对外模型名，路由转换为渠道 req_key。"},
		{Name: "prompt / image_urls", Value: "提示词及可选参考图 URL 数组；平台入口也接受 Data URI 图片，由平台保存为素材。"},
		{Name: "width / height / size", Value: "width 与 height 为像素宽高；size 是像素面积整数（如 4194304），不是 OpenAI size 字符串。宽高同时存在时优先；面积单独输入时跨协议近似为分辨率档位，不强加正方形比例。"},
		{Name: "force_single", Value: "true 强制一张。false 或省略时保留官方组图语义，按最多 15 张冻结额度；跨协议只可精确映射单张，其他数量省略，不伪造精确张数。"},
		{Name: "seed / scale / min_ratio / max_ratio", Value: "seed 进入中间态种子；其他选项保留在即梦扩展，同协议保留 false、0 和未来字段。"},
	}
	d.Operations = []publicplugin.DocOperation{{ID: "submit", Label: "提交图片任务", Fields: fields, Links: d.Links}, {ID: "poll", Label: "查询图片结果", Fields: []publicplugin.DocField{{Name: "请求地址", Value: "POST " + pollPath}, {Name: "req_key / task_id", Value: "必填；使用提交时的模型标识和返回 task_id。平台 task_id 与供应商 task_id 分开，不能混用。"}, {Name: "req_json", Value: "可选 JSON 字符串，如 {\"return_url\":true}；平台查询只应用交付格式，水印及其他可选参数省略并返回响应头提示。"}, {Name: "状态", Value: "code=10000 后读取 data.status：in_queue、generating、done、not_found。code 非 10000 代表错误，不能仅按 done 判断成功。"}}, Links: d.Links}}
	submitHeaders := map[string]string{}
	for k, v := range headers {
		submitHeaders[k] = v
	}
	d.Examples = []publicplugin.DocExample{
		{ID: "edit", Label: "提交参考图编辑", Description: exampleNote, Request: publicplugin.DocRequest{Endpoint: submitPath, Headers: submitHeaders, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"req_key": model, "prompt": "将参考图变成水彩插画", "image_urls": []any{"https://your-image-host.example/reference.png"}, "force_single": true}}}, Response: map[string]any{"code": 10000, "message": "Success", "data": map[string]any{"task_id": "RETURNED_TASK_ID"}}, ResponseNote: "使用与文生图相同的提交和查询流程。参考图由平台接管为素材；即梦渠道发送临时签名地址。"},
		{ID: "submit", Label: "提交文生图", Description: exampleNote, Request: publicplugin.DocRequest{Endpoint: submitPath, Headers: submitHeaders, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"req_key": model, "prompt": "一只蓝色陶瓷杯", "width": 2048, "height": 2048, "force_single": true}}}, Response: map[string]any{"code": 10000, "message": "Success", "data": map[string]any{"task_id": "RETURNED_TASK_ID"}}, ResponseNote: "保存 task_id，随后查询。平台任务 ID 不暴露供应商任务 ID。"},
		{ID: "poll", Label: "查询结果", Description: exampleNote, Request: publicplugin.DocRequest{Endpoint: pollPath, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"req_key": model, "task_id": "RETURNED_TASK_ID", "req_json": `{"return_url":true}`}}}, Response: map[string]any{"code": 10000, "message": "Success", "data": map[string]any{"status": "done", "image_urls": []any{"https://image-host.example/result.png"}}}, ResponseNote: "图片由平台保存后交付；处理中返回 in_queue 或 generating，稍后重查。"},
	}
	return d
}
