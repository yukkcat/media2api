package unifiedasyncin

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

// ProtocolDocumentation describes the existing public async client contract.
// It does not expose the in-process fallback mount as a callable API endpoint.
func ProtocolDocumentation() *publicplugin.Documentation {
	return &publicplugin.Documentation{
		SchemaVersion: "v1", GenerateExample: "generate",
		Summary:  "平台统一异步任务协议，定义提交、查询、结果和取消；可作为下游调用格式，也可参与上游渠道的中间态协议转换。",
		Audience: "下游调用方与上游渠道；平台 API Key 和渠道上游 Key 分别管理。",
		Overview: []publicplugin.DocField{
			{Name: "认证", Value: "Authorization: Bearer <API Key>"},
			{Name: "任务生命周期", Value: "提交返回任务 ID；查询进度、读取结果和取消使用同一个 Key 与协议。"},
			{Name: "渠道", Value: "默认使用模型路由；可用 X-Media2API-Channel 指定已有的启用渠道，不扩大模型授权。"},
			{Name: "部署", Value: "此协议由服务端内置实现；更新实现需要升级服务端。协议包文档更新不热替换 Go 代码。"},
		},
		Models: []publicplugin.DocModel{{ID: "image", Label: "通用图片参数", Controls: []publicplugin.DocControl{{ID: "size", Label: "输出尺寸", Default: "default", Dimensions: true, Options: []publicplugin.DocOption{{Value: "default", Label: "使用上游默认"}, {Value: "1024x1024", Label: "1024 × 1024"}}}}}},
		Operations: []publicplugin.DocOperation{
			{ID: "submit", Label: "提交任务", Fields: []publicplugin.DocField{{Name: "接口", Value: "POST /v1/jobs；每次 POST 创建新任务。"}}},
			{ID: "status", Label: "查询状态", Fields: []publicplugin.DocField{{Name: "接口", Value: "GET /v1/jobs/{job_id}"}}},
			{ID: "artifacts", Label: "获取图片", Fields: []publicplugin.DocField{{Name: "接口", Value: "GET /v1/jobs/{job_id}/artifacts"}, {Name: "投影", Value: "省略 projection 沿用任务的交付格式；可显式选择 url 或 base64，渠道的强制设置优先。metadata 只返回元数据。"}}},
			{ID: "cancel", Label: "取消任务", Fields: []publicplugin.DocField{{Name: "接口", Value: "POST /v1/jobs/{job_id}/cancel"}}},
		},
		Examples: []publicplugin.DocExample{{
			ID: "generate", Label: "异步文生图",
			Request: publicplugin.DocRequest{Method: "POST", Endpoint: "https://your-media2api.example.com/v1/jobs", Headers: map[string]string{"Authorization": "Bearer <API_KEY>", "Content-Type": "application/json"}, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{
				"model": "your-public-model", "media_kind": "image", "operation": "generate",
				"input":  map[string]any{"prompt": "A lighthouse at sunrise"},
				"output": map[string]any{"count": 1, "delivery": "url", "width": 1024, "height": 1024},
			}}},
			Bindings:     []publicplugin.DocBinding{{Source: "size", Target: "body", Path: []string{"output", "width"}, Transform: "width", OmitValues: []string{"default"}}, {Source: "size", Target: "body", Path: []string{"output", "height"}, Transform: "height", OmitValues: []string{"default"}}},
			Response:     map[string]any{"id": "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", "status": "QUEUED"},
			ResponseNote: "响应示意；收到任务 ID 后轮询状态，成功后读取 artifacts。model 必须替换为此 Key 授权的对外模型。",
		}},
	}
}
