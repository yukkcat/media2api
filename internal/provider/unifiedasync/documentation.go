package unifiedasync

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

// ProviderDocumentation describes the upstream-facing Unified Async contract.
func ProviderDocumentation() *publicplugin.Documentation {
	return &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, GenerateExample: "generate",
		Summary:  "通过渠道上游的 M2A Async Jobs API 提交并管理异步媒体任务。",
		Audience: "渠道 · 上游调用",
		Overview: []publicplugin.DocField{
			{Name: "Base URL", Value: "https://your-upstream.example.com/v1；填写 API 基础地址，不包含 /jobs。"},
			{Name: "接口格式", Value: "M2A Async Jobs；渠道地址填写 API 基础地址，例如 https://your-upstream.example.com/v1。"},
			{Name: "用途", Value: "渠道选择此插件后，平台把规范化的媒体请求转换为上游 Jobs 请求，并使用当前渠道保存的 Key。"},
			{Name: "接口", Value: "POST /jobs 提交，GET /jobs/{job_id} 查询，GET /jobs/{job_id}/artifacts 获取结果，POST /jobs/{job_id}/cancel 取消。"},
			{Name: "参考素材", Value: "平台通过已授权的 Artifact 解析器生成临时 URL，再交给上游 Jobs API；不会把平台内部 Artifact ID 发送给上游。"},
			{Name: "支持范围", Value: "当前平台开放图片生成、编辑、变体和放大；上游任务状态和结果由 Worker 持续查询。"},
			{Name: "视频状态", Value: "协议结构包含视频生成字段，但当前平台尚未开放视频任务执行，提交视频任务会被拒绝。"},
			{Name: "鉴权", Value: "Authorization: Bearer <上游 API Key>，使用此渠道保存的上游 Key。"},
		},
		Models: []publicplugin.DocModel{{ID: "image", Label: "通用图片参数", Controls: []publicplugin.DocControl{{ID: "size", Label: "输出尺寸", Default: "default", Dimensions: true, Options: []publicplugin.DocOption{{Value: "default", Label: "使用上游默认"}, {Value: "1024x1024", Label: "1024 × 1024"}}}}}},
		Operations: []publicplugin.DocOperation{
			{ID: "submit", Label: "提交任务", Fields: []publicplugin.DocField{{Name: "接口", Value: "POST /v1/jobs；每次提交创建新的平台任务，返回任务 ID 后通过查询接口读取状态和结果。"}}},
			{ID: "poll", Label: "查询任务", Fields: []publicplugin.DocField{{Name: "接口", Value: "GET /v1/jobs/{job_id}；成功后再读取结果 Artifact。"}}},
			{ID: "artifacts", Label: "获取结果", Fields: []publicplugin.DocField{{Name: "接口", Value: "GET /v1/jobs/{job_id}/artifacts。跟随上游时，显式传入的 output.delivery 会作为 projection（url 或 base64）；未指定或由平台处理时省略，沿用上游任务的返回格式。"}}},
			{ID: "cancel", Label: "取消任务", Fields: []publicplugin.DocField{{Name: "接口", Value: "POST /v1/jobs/{job_id}/cancel；是否成功以返回的任务状态为准。"}}},
		},
		Examples: []publicplugin.DocExample{{
			ID: "generate", Label: "异步图片生成",
			Request: publicplugin.DocRequest{Method: "POST", Endpoint: "https://your-upstream.example.com/v1/jobs", Headers: map[string]string{"Authorization": "Bearer YOUR_UPSTREAM_KEY", "Content-Type": "application/json"}, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{
				"model": "your-upstream-model", "media_kind": "image", "operation": "generate",
				"input":  map[string]any{"prompt": "A lighthouse at sunrise"},
				"output": map[string]any{"count": 1, "delivery": "url", "width": 1024, "height": 1024},
			}}},
			Bindings:     []publicplugin.DocBinding{{Source: "size", Target: "body", Path: []string{"output", "width"}, Transform: "width", OmitValues: []string{"default"}}, {Source: "size", Target: "body", Path: []string{"output", "height"}, Transform: "height", OmitValues: []string{"default"}}},
			Response:     map[string]any{"id": "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", "status": "QUEUED"},
			ResponseNote: "收到任务 ID 后轮询状态；成功后通过 artifacts 接口读取结果。",
		}},
	}
}
