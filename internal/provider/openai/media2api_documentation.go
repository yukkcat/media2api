package openai

import (
	"slices"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

const media2APIModelGuideMarkdown = `## M2A OpenAI 扩展协议与参考模型说明

M2A OpenAI Images 在完整保留 [OpenAI Images 官方格式](https://developers.openai.com/api/reference/resources/images/methods/generate) 的基础上，提供统一跨协议扩展字段（比例 ` + "`aspect_ratio`" + `、分辨率档位 ` + "`image_size`" + `、JSON URL/Base64 参考图、托管链接 ` + "`response_format: \"url\"`" + ` 与异步任务查询/取消）。当路由到不同 GPT Image 上游模型时，官方编码与参数支持范围如下：

| 参考模型 ID | 生成编码格式 (output_format) | 编辑编码格式 | 质量档位 | 专属能力与上游边界 |
| :--- | :--- | :--- | :--- | :--- |
| ` + "`gpt-image-2.6-sunburst`" + ` / ` + "`2.6-flare`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` **` + "`svg`" + `** **` + "`gif`" + `** | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` 至 ` + "`max`" + ` | 支持 SVG 矢量图（` + "`n=1`" + `）与 GIF 动图（` + "`frame_count`" + ` / ` + "`frame_duration_ms`" + `） |
| ` + "`gpt-image-2.5-sunburst`" + ` / ` + "`2.5-flare`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` 至 ` + "`max`" + ` | 正式支持透明背景；**不支持 ` + "`svg`" + ` 与 ` + "`gif`" + `** |
| ` + "`gpt-image-2`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`png`" + ` ` + "`jpeg`" + ` ` + "`webp`" + ` | ` + "`auto`" + ` 至 ` + "`high`" + ` | 最高 ` + "`high`" + ` 质量；**不支持 ` + "`svg`" + ` 与 ` + "`gif`" + `** |

> **跨协议路由提示**：若将公开模型路由到 Gemini 或国产上游，平台会自动将 ` + "`aspect_ratio`" + `、` + "`image_size`" + `、` + "`negative_prompt`" + ` 和参考图转换为目标上游所需格式，目标协议无法表达的可选字段会自动安全省略。
`

// Media2APIProtocolDocumentation describes Media2API's caller-facing image contract.
// The request and response keep the OpenAI Images shape because that is the
// most widely supported image client format, while platform-only fields are
// normalized into the shared image intermediate contract before a model route
// projects them to an upstream protocol.
func Media2APIProtocolDocumentation() *publicplugin.Documentation {
	doc := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1, GenerateExample: "generate",
		Summary:       "GPT Image / OpenAI Images 兼容协议的扩展版：保留官方请求形状，并增加比例、分辨率、参考图和交付策略字段。",
		Audience:      "GPT Image · 平台扩展",
		GuideMarkdown: media2APIModelGuideMarkdown,
		Links: []publicplugin.DocLink{
			{Label: "OpenAI Images 官方文档", URL: "https://developers.openai.com/api/reference/resources/images/methods/generate"},
			{Label: "GPT Image 扩展 OpenAPI", URL: "https://github.com/yukkcat/media2api/blob/main/docs/api/platform-images.yaml"},
			{Label: "图片中间态契约", URL: "https://github.com/yukkcat/media2api/blob/main/docs/design/image-intermediate-contract-v0.1.zh-CN.md"},
		},
		Overview: []publicplugin.DocField{
			{Name: "接口格式", Value: "GPT Image / OpenAI Images 请求和响应形状；平台在此基础上增加可选扩展字段。"},
			{Name: "用途", Value: "调用方仍按 GPT Image / OpenAI Images 调用；请求先进入图片中间态，再由模型路由转换到 OpenAI、Gemini 或其他上游。它和官方 OpenAI Images 共用 /v1/images/* 入口，使用 X-Media2API-Protocol: MEDIA2API 选择平台协议，Client Key 必须允许该协议。仅允许 MEDIA2API 的 Key 可省略此请求头；未指定时其他 Key 使用 OpenAI 协议。"},
			{Name: "模型", Value: "使用已配置的模型名称，例如 gpt-image-2.6-sunburst、gpt-image-2.6-flare、gpt-image-2.5-sunburst 或 gpt-image-2。有渠道映射时按映射调用；也可以把 gpt-image-2.6 配置为自己的模型别名。"},
			{Name: "GPT Image 基础", Value: "沿用 /v1/images/generations 和 /v1/images/edits，以及 model、prompt、n、size、quality、image 等字段。响应使用 created 和 data[]。"},
			{Name: "平台扩展", Value: "negative_prompt、aspect_ratio、image_size、resolution，以及 JSON 形式的参考图 URL、Data URL 和裸 Base64；这些是平台在官方 GPT Image 形状上增加的可选输入。"},
			{Name: "尺寸优先级", Value: "明确像素 size 优先；省略或传 auto 时才使用 aspect_ratio 和 image_size。resolution 是 image_size 的兼容别名，同时传入时 image_size 优先。未指定尺寸时使用上游默认值。"},
			{Name: "参数转换", Value: "有对应字段才转换；目标协议无法表达的可选字段直接省略，由上游决定实际支持范围。"},
			{Name: "参考图", Value: "OpenAI 编辑语义仍使用 image；平台同时接受 image_url、images、reference_images 和 input_images，支持 HTTPS URL、data:image/*;base64、裸 Base64，以及包含 url、image_url、b64_json、base64 或 data 的对象。"},
			{Name: "图片交付", Value: "平台扩展 response_format，支持 url 和 b64_json；GPT Image 官方返回 Base64，URL 由平台保存图片后提供。默认策略只补未指定值，强制策略覆盖请求值。"},
			{Name: "输出编码", Value: "output_format 表示图片编码 png、jpeg、webp、svg 或 gif；gif 生成还支持 frame_count 与 frame_duration_ms。平台按系统或渠道的图片处理策略保留上游编码、按请求转换或强制转换（svg 与动图 gif 在保持上游编码策略下原样交付）。"},
			{Name: "超时恢复", Value: "请求通常直接返回 OpenAI Images 结果；如果上游处理超过同步等待时间，响应会带平台 job ID，可用 GET /v1/images/jobs/{id} 查询或 POST /cancel 取消。"},
		},
		Models: []publicplugin.DocModel{{
			Facts: map[string]string{
				"role":       "GPT Image 模型示例；调用时使用已配置的模型名称或别名。",
				"conversion": "统一中间态转换；不可表达的可选字段省略。",
			},
			Controls: []publicplugin.DocControl{
				{ID: "size", Label: "像素尺寸", Default: "auto", Options: []publicplugin.DocOption{
					{Value: "1024x1024", Label: "1024 × 1024"},
					{Value: "1536x1024", Label: "1536 × 1024"},
					{Value: "1024x1536", Label: "1024 × 1536"},
					{Value: "auto", Label: "自动"},
				}, Dimensions: true, Help: "可传任意正整数 WIDTHxHEIGHT；这里的选项只是常用示例，不是上游能力白名单。size 优先于比例和分辨率；不传时不补默认值。"},
				{ID: "aspect_ratio", Label: "宽高比", Default: "auto", Options: []publicplugin.DocOption{
					{Value: "auto", Label: "自动"},
					{Value: "1:1", Label: "1:1"}, {Value: "3:2", Label: "3:2"}, {Value: "2:3", Label: "2:3"},
					{Value: "4:3", Label: "4:3"}, {Value: "3:4", Label: "3:4"}, {Value: "16:9", Label: "16:9"},
					{Value: "9:16", Label: "9:16"}, {Value: "21:9", Label: "21:9"},
				}, Help: "没有明确 size 时传给能表达比例的上游；不传时不补默认值。不同上游的可用比例由渠道能力决定。"},
				{ID: "image_size", Label: "分辨率档位", Default: "auto", Options: []publicplugin.DocOption{
					{Value: "auto", Label: "自动"},
					{Value: "1K", Label: "1K"}, {Value: "2K", Label: "2K"}, {Value: "4K", Label: "4K"},
				}, Help: "image_size 表示 1K、2K、4K 等分辨率档位；只在没有明确 size 时参与换算，不传时不补默认值。"},
				{ID: "output_format", Label: "图片编码", Default: "none", Options: []publicplugin.DocOption{
					{Value: "none", Label: "不指定"},
					{Value: "png", Label: "PNG"}, {Value: "jpeg", Label: "JPEG"}, {Value: "webp", Label: "WebP"},
					{Value: "svg", Label: "SVG · 矢量图"}, {Value: "gif", Label: "GIF · 动图"},
				}, Help: "表示目标图片编码，不决定返回 URL 还是 Base64；不指定时交给上游决定。svg 与 gif 仅支持图片生成，目标上游不支持时会省略或按上游能力报错。"},
				{ID: "edit_output_format", Label: "图片编码", Default: "none", Options: []publicplugin.DocOption{
					{Value: "none", Label: "不指定"},
					{Value: "png", Label: "PNG"}, {Value: "jpeg", Label: "JPEG"}, {Value: "webp", Label: "WebP"},
				}, Help: "参考图编辑支持 PNG、JPEG 或 WebP 输出编码。"},
				{ID: "frame_count", Label: "动图帧数", Default: "default", Options: []publicplugin.DocOption{
					{Value: "default", Label: "默认 · 不指定"},
					{Value: "4", Label: "4 帧"}, {Value: "8", Label: "8 帧"}, {Value: "9", Label: "9 帧（官方默认）"},
					{Value: "12", Label: "12 帧"}, {Value: "16", Label: "16 帧"},
				}, Help: "仅 output_format=gif 图片生成可用（2–16 帧）。"},
				{ID: "frame_duration_ms", Label: "单帧时长", Default: "default", Options: []publicplugin.DocOption{
					{Value: "default", Label: "默认 · 不指定"},
					{Value: "100", Label: "100 ms"}, {Value: "150", Label: "150 ms"}, {Value: "200", Label: "200 ms（官方默认）"},
					{Value: "300", Label: "300 ms"}, {Value: "500", Label: "500 ms"},
				}, Help: "仅 output_format=gif 图片生成可用（20–2000 ms）。"},
				{ID: "gif_frame_count", Label: "动图帧数", Default: "9", Options: []publicplugin.DocOption{
					{Value: "default", Label: "默认 · 不指定"},
					{Value: "4", Label: "4 帧"}, {Value: "8", Label: "8 帧"}, {Value: "9", Label: "9 帧（官方默认）"},
					{Value: "12", Label: "12 帧"}, {Value: "16", Label: "16 帧"},
				}, Help: "2–16 帧；选择默认时省略此字段。"},
				{ID: "gif_frame_duration_ms", Label: "单帧时长", Default: "200", Options: []publicplugin.DocOption{
					{Value: "default", Label: "默认 · 不指定"},
					{Value: "100", Label: "100 ms"}, {Value: "150", Label: "150 ms"}, {Value: "200", Label: "200 ms（官方默认）"},
					{Value: "300", Label: "300 ms"}, {Value: "500", Label: "500 ms"},
				}, Help: "20–2000 ms；选择默认时省略此字段。"},
				{ID: "background", Label: "背景", Default: "auto", Options: []publicplugin.DocOption{
					{Value: "auto", Label: "自动"}, {Value: "transparent", Label: "透明"}, {Value: "opaque", Label: "不透明"},
				}, Help: "OpenAI Images 官方字段；目标上游不支持时省略。"},
			},
			Notes: []string{
				"选项是平台请求示例，不代表每个 GPT Image 模型都支持所有取值；具体能力由上游判断。",
				"moderation、input_fidelity、user 和 output_compression 保留在已注册的 OpenAI 扩展中；Gemini 等目标没有对应字段时会省略。",
				"平台不把上游模型名拼接到 model；请在模型路由中显式配置映射。",
			},
		}},
		Operations: []publicplugin.DocOperation{
			{ID: "generate", Label: "图片生成", Fields: []publicplugin.DocField{
				{Name: "model", Value: "已配置的模型名称，例如 {{model}}；有渠道映射时使用对应的上游模型名。"},
				{Name: "prompt", Value: "图片描述。文生图必填；传入参考图时可省略。"},
				{Name: "n", Value: "请求图片数量，默认 1；上游是否支持该数量由渠道决定。"},
				{Name: "size", Value: "像素尺寸，例如 1536x1024；明确像素优先于比例和分辨率。省略或传 auto 时使用其他尺寸字段。"},
				{Name: "aspect_ratio", Value: "宽高比，例如 1:1、3:2、16:9；没有 size 时转换到目标协议能表达的比例字段。"},
				{Name: "image_size", Value: "分辨率档位，例如 1K、2K、4K；没有 size 时参与目标协议转换。"},
				{Name: "resolution", Value: "image_size 的兼容别名，表示同一个分辨率档位；同时传入时 image_size 优先。"},
				{Name: "quality", Value: "图片质量，例如 auto、low、medium、high；具体取值由上游模型决定。"},
				{Name: "response_format", Value: "返回 url 或 b64_json。省略时使用默认返回策略；强制返回策略可覆盖请求值。URL 返回是平台扩展能力。"},
				{Name: "output_format", Value: "{{output_formats_doc}}"},
				{Name: "frame_count / frame_duration_ms", Models: openAIVectorAnimatedModels, Value: "仅 gpt-image-2.6 系列在 output_format=gif 生图时可用：frame_count 为 2–16（默认 9），frame_duration_ms 为 20–2000 毫秒（默认 200）。"},
				{Name: "output_compression", Value: "图片压缩质量，整数 0–100；由支持此参数的上游处理。"},
				{Name: "background", Value: "背景要求：auto、transparent 或 opaque；具体支持范围由上游决定。"},
				{Name: "moderation", Value: "审核级别：auto 或 low；有对应字段时传给上游。"},
				{Name: "negative_prompt", Value: "平台扩展：描述不希望出现的内容；目标协议没有对应字段时省略。"},
				{Name: "user", Value: "调用方提供的用户标识；有对应字段时传给上游。"},
				{Name: "响应", Value: "返回 created、model 和 data[]；每项为 url 或 b64_json。"},
			}},
			{ID: "edit", Label: "参考图编辑", Fields: []publicplugin.DocField{
				{Name: "model", Value: "已配置的模型名称，例如 {{model}}。"},
				{Name: "prompt", Value: "描述希望对参考图做出的修改；当前平台也接受只传参考图。"},
				{Name: "image", Value: "主要参考图字段。支持文件上传；JSON 请求可传 HTTPS URL、Data URL、裸 Base64 或对象，单张和数组均可。"},
				{Name: "image_url", Value: "平台兼容字段：也可用它传入参考图 URL。"},
				{Name: "images", Value: "image 的兼容写法，可传多张参考图。"},
				{Name: "reference_images", Value: "image 的兼容写法，可传多张参考图。"},
				{Name: "input_images", Value: "image 的兼容写法，可传多张参考图。同一张图只需使用一种字段。"},
				{Name: "input_fidelity", Value: "参考图保真度：low 或 high；由支持此参数的上游处理。"},
				{Name: "参考图对象", Value: "可使用 url、image_url、b64_json、base64 或 data 属性。下游 URL、Base64 和上传文件先进入平台 Artifact 中间态；平台再按目标上游协议与模型能力选择可用的素材传输方式，无需在渠道手动配置 URL/Base64 转换。"},
				{Name: "其他参数", Value: "n、size、aspect_ratio、image_size、resolution、quality、response_format、output_format 等与图片生成相同。"},
				{Name: "响应", Value: "与图片生成相同，按交付策略返回 data[].url 或 data[].b64_json。"},
			}},
			{ID: "job", Label: "任务查询与取消", Fields: []publicplugin.DocField{
				{Name: "查询", Value: "GET /v1/images/jobs/{id}；处理中返回 202 和 status=pending，完成后返回统一图片结果。"},
				{Name: "取消", Value: "POST /v1/images/jobs/{id}/cancel；取消只作用于平台任务。"},
			}},
		},
		Examples: []publicplugin.DocExample{
			platformExample("generate", "生成 · URL 返回", "/v1/images/generations", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "一只在窗边晒太阳的橘猫", "response_format": "url", "n": 1,
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "data": []any{map[string]any{"url": "https://your-media2api.example.com/images/RESULT_ID"}}}, "返回平台保存后的图片地址。明确像素 size 优先；要使用比例和分辨率组合，请将像素尺寸设为自动。"),
			platformExample("generate-base64", "生成 · Base64 返回", "/v1/images/generations", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "一只在窗边晒太阳的橘猫", "response_format": "b64_json", "n": 1,
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "data": []any{map[string]any{"b64_json": "<BASE64_IMAGE_DATA>"}}}, "data[].b64_json 是图片的 Base64 内容，不包含 Data URL 前缀。"),
			platformSpecialFormatExample("generate-svg", "生成 · SVG 矢量图", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "极简几何山峰品牌图标，扁平矢量线条", "output_format": "svg", "response_format": "url", "n": 1,
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "output_format": "svg", "data": []any{map[string]any{"url": "https://your-media2api.example.com/images/RESULT_ID"}}}, "SVG 矢量输出仅支持图片生成且 n=1；平台通过安全沙箱响应头托管交付 image/svg+xml。", false),
			platformSpecialFormatExample("generate-gif", "生成 · GIF 动图", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "夜空中缓缓升起的纸灯笼，柔和循环动画", "output_format": "gif", "frame_count": 9, "frame_duration_ms": 200, "response_format": "url", "n": 1,
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "output_format": "gif", "data": []any{map[string]any{"url": "https://your-media2api.example.com/images/RESULT_ID"}}}, "GIF 动图支持 frame_count（2–16）与 frame_duration_ms（20–2000 毫秒）；平台完整保留多帧动图并托管交付。", true),
			platformExample("edit", "编辑 · URL 参考图", "/v1/images/edits", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "把杯子改成蓝色，保持构图", "image": "https://your-image-host.example/reference.png", "response_format": "url",
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "data": []any{map[string]any{"url": "https://your-media2api.example.com/images/RESULT_ID"}}}, "沿用 image 字段，用 URL 提供参考图。请求中的参考图格式与响应返回方式互不影响。"),
			platformExample("edit-base64", "编辑 · Base64 参考图", "/v1/images/edits", map[string]any{
				"model": "gpt-image-2.6-sunburst", "prompt": "把杯子改成蓝色，保持构图", "image": map[string]any{"b64_json": "<BASE64_IMAGE_DATA>"}, "response_format": "b64_json",
			}, map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "data": []any{map[string]any{"b64_json": "<BASE64_IMAGE_DATA>"}}}, "image 也可直接传裸 Base64 或 data:image/png;base64,...；多张参考图使用数组。"),
			{ID: "poll", Label: "查询任务", Description: "当同步等待超时后查询平台任务。", Request: publicplugin.DocRequest{Method: "GET", Endpoint: "https://your-media2api.example.com/v1/images/jobs/RETURNED_JOB_ID", Headers: map[string]string{"Authorization": "Bearer YOUR_CLIENT_KEY", "X-Media2API-Protocol": "MEDIA2API"}, Body: publicplugin.DocBody{Kind: "none"}}, Bindings: []publicplugin.DocBinding{{Source: "model", Target: "response", Path: []string{"model"}}}, Response: map[string]any{"created": 1790467200, "model": "gpt-image-2.6-sunburst", "data": []any{map[string]any{"url": "https://your-media2api.example.com/images/RESULT_ID"}}}, ResponseNote: "使用提交时返回的 X-Media2API-Job-ID；处理中返回 HTTP 202 和 status=pending，成功后返回图片结果。"},
			{ID: "cancel", Label: "取消任务", Request: publicplugin.DocRequest{Method: "POST", Endpoint: "https://your-media2api.example.com/v1/images/jobs/RETURNED_JOB_ID/cancel", Headers: map[string]string{"Authorization": "Bearer YOUR_CLIENT_KEY", "X-Media2API-Protocol": "MEDIA2API"}, Body: publicplugin.DocBody{Kind: "none"}}, Response: map[string]any{"id": "RETURNED_JOB_ID", "status": "canceled"}, ResponseNote: "确认取消后返回 status=canceled；仍在处理时返回 HTTP 202 和 status=pending，已经完成则返回图片结果。"},
		},
	}
	template := doc.Models[0]
	doc.Models = nil
	for _, reference := range ProtocolDocumentation(true).Models {
		supportsAnimated := slices.Contains(openAIVectorAnimatedModels, reference.ID)
		model := template
		model.ID, model.Label = reference.ID, reference.Label
		model.Facts = map[string]string{
			"role":       template.Facts["role"],
			"conversion": template.Facts["conversion"],
		}
		if supportsAnimated {
			model.Facts["output_formats_doc"] = "请求图片编码：png、jpeg、webp、svg 或 gif（svg 与 gif 仅图片生成可用，svg 需 n=1）；平台是否转换由系统或渠道的图片处理策略决定。"
		} else {
			model.Facts["output_formats_doc"] = "请求图片编码：png、jpeg、webp（当前参考模型不支持 svg 与 gif）；平台是否转换由系统或渠道的图片处理策略决定。"
		}
		controls := make([]publicplugin.DocControl, 0, len(template.Controls))
		for _, ctrl := range template.Controls {
			if !supportsAnimated && (ctrl.ID == "frame_count" || ctrl.ID == "frame_duration_ms" || ctrl.ID == "gif_frame_count" || ctrl.ID == "gif_frame_duration_ms") {
				continue
			}
			copied := ctrl
			if ctrl.ID == "output_format" && !supportsAnimated {
				copied.Options = []publicplugin.DocOption{
					{Value: "none", Label: "不指定"},
					{Value: "png", Label: "PNG"},
					{Value: "jpeg", Label: "JPEG"},
					{Value: "webp", Label: "WebP"},
				}
				copied.Help = "表示目标图片编码，不决定返回 URL 还是 Base64；当前参考模型支持 PNG、JPEG 或 WebP。"
			}
			controls = append(controls, copied)
		}
		model.Controls = controls
		doc.Models = append(doc.Models, model)
	}
	return doc
}

// Media2APIProviderDocumentation describes the same wire format from the
// channel's perspective. Its address, credentials and model are upstream-owned.
func Media2APIProviderDocumentation() *publicplugin.Documentation {
	doc := Media2APIProtocolDocumentation()
	doc.Audience = "渠道 · 上游调用"
	doc.Summary = "通过 M2A OpenAI Images 调用兼容上游：支持 URL / Base64 参考图、扩展尺寸字段和图片任务查询、取消。"
	doc.Overview = []publicplugin.DocField{
		{Name: "接口格式", Value: "GPT Image / OpenAI Images 扩展格式；渠道地址填写上游 API 基础地址，例如 https://your-upstream.example.com/v1。"},
		{Name: "用途", Value: "渠道选择此插件后，平台把请求转换为 M2A OpenAI Images 格式发送给上游，固定携带 X-Media2API-Protocol: MEDIA2API。"},
		{Name: "模型", Value: "model 使用渠道映射后的上游模型名称，示例模型与官方 OpenAI Images 一致。"},
		{Name: "鉴权", Value: "Authorization: Bearer YOUR_UPSTREAM_KEY，使用此渠道保存的上游 Key。"},
		{Name: "参考图", Value: "JSON image 支持 URL 和 Base64。平台先将输入材料化为 Artifact，再按目标上游能力编码；例如 OpenAI 上游支持 Base64/文件输入时，下游 URL 会先被平台获取并转为素材字节，再以 Base64/文件方式提交。无需手动配置 URL/Base64 转换。"},
		{Name: "异步任务", Value: "HTTP 202 返回 id 和 status=pending；插件通过 GET /images/jobs/{id} 查询原任务，通过 POST /images/jobs/{id}/cancel 请求取消。"},
		{Name: "结果", Value: "成功返回 data[].url 或 data[].b64_json；平台保存结果后，按下游协议和渠道交付配置返回。"},
	}
	for index := range doc.Operations {
		operation := &doc.Operations[index]
		if operation.ID == "job" {
			operation.Fields = []publicplugin.DocField{
				{Name: "查询", Value: "GET /v1/images/jobs/{id}；id 使用上游提交响应中的任务 ID，处理中返回 202 和 status=pending，完成后返回上游图片结果。"},
				{Name: "取消", Value: "POST /v1/images/jobs/{id}/cancel；请求取消上游任务。status=canceled 表示已确认取消，pending 表示仍在处理，已完成的任务返回原结果。"},
			}
		}
	}
	for index := range doc.Examples {
		example := &doc.Examples[index]
		example.Request.Endpoint = strings.ReplaceAll(example.Request.Endpoint, "your-media2api.example.com", "your-upstream.example.com")
		example.Request.Headers["Authorization"] = "Bearer YOUR_UPSTREAM_KEY"
		if data, ok := example.Response["data"].([]any); ok {
			for _, item := range data {
				if image, ok := item.(map[string]any); ok {
					if value, ok := image["url"].(string); ok {
						image["url"] = strings.ReplaceAll(value, "your-media2api.example.com", "your-upstream.example.com")
					}
				}
			}
		}
		switch example.ID {
		case "poll":
			example.Description = "查询上游提交响应中返回的原任务 ID。"
			example.ResponseNote = "处理中返回 HTTP 202 和 status=pending；完成后返回上游图片结果。查询不会重复提交生图请求。"
		case "cancel":
			example.ResponseNote = "上游确认取消后返回 status=canceled；仍在处理时返回 HTTP 202 和 status=pending，已经完成则返回上游图片结果。"
		case "generate":
			example.ResponseNote = "示例为上游同步成功结果；异步接受可返回 HTTP 202、id 和 status=pending。"
		case "edit":
			example.ResponseNote = "以 JSON image 字段向上游传入 URL 参考图，返回上游图片地址。参考图格式与响应返回方式独立设置。"
		}
	}
	return doc
}

func platformExample(id, label, path string, payload, response map[string]any, note string) publicplugin.DocExample {
	bindings := []publicplugin.DocBinding{
		{Source: "model", Target: "body", Path: []string{"model"}},
		{Source: "model", Target: "response", Path: []string{"model"}},
	}
	formatControl := "output_format"
	if path == "/v1/images/edits" {
		formatControl = "edit_output_format"
	}
	for _, field := range []string{"size", "aspect_ratio", "image_size", "output_format", "background"} {
		payload[field] = "auto"
		source := field
		if field == "output_format" {
			source = formatControl
		}
		bindings = append(bindings, publicplugin.DocBinding{Source: source, Target: "body", Path: []string{field}, OmitValues: []string{"auto", "none"}})
	}
	if path == "/v1/images/generations" {
		payload["frame_count"] = 9
		payload["frame_duration_ms"] = 200
		bindings = append(bindings,
			publicplugin.DocBinding{Source: "frame_count", Optional: true, Target: "body", Path: []string{"frame_count"}, OmitValues: []string{"default"}},
			publicplugin.DocBinding{Source: "frame_duration_ms", Optional: true, Target: "body", Path: []string{"frame_duration_ms"}, OmitValues: []string{"default"}})
	}
	return publicplugin.DocExample{
		ID: id, Label: label,
		Request: publicplugin.DocRequest{
			Endpoint: "https://your-media2api.example.com" + path,
			Headers:  map[string]string{"Authorization": "Bearer YOUR_CLIENT_KEY", "X-Media2API-Protocol": "MEDIA2API", "Content-Type": "application/json"},
			Body:     publicplugin.DocBody{Kind: "json", Payload: payload},
		},
		Bindings: bindings, Response: response, ResponseNote: note,
	}
}

func platformSpecialFormatExample(id, label string, payload, response map[string]any, note string, animated bool) publicplugin.DocExample {
	bindings := []publicplugin.DocBinding{
		{Source: "model", Target: "body", Path: []string{"model"}},
		{Source: "model", Target: "response", Path: []string{"model"}},
	}
	for _, field := range []string{"size", "aspect_ratio", "image_size"} {
		payload[field] = "auto"
		bindings = append(bindings, publicplugin.DocBinding{Source: field, Target: "body", Path: []string{field}, OmitValues: []string{"auto", "none"}})
	}
	if animated {
		bindings = append(bindings,
			publicplugin.DocBinding{Source: "gif_frame_count", Target: "body", Path: []string{"frame_count"}, OmitValues: []string{"default"}},
			publicplugin.DocBinding{Source: "gif_frame_duration_ms", Target: "body", Path: []string{"frame_duration_ms"}, OmitValues: []string{"default"}})
	}
	return publicplugin.DocExample{
		ID: id, Label: label, Models: openAIVectorAnimatedModels,
		Request: publicplugin.DocRequest{
			Endpoint: "https://your-media2api.example.com/v1/images/generations",
			Headers:  map[string]string{"Authorization": "Bearer YOUR_CLIENT_KEY", "X-Media2API-Protocol": "MEDIA2API", "Content-Type": "application/json"},
			Body:     publicplugin.DocBody{Kind: "json", Payload: payload},
		},
		Bindings: bindings, Response: response, ResponseNote: note,
	}
}
