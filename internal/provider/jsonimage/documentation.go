package jsonimage

import (
	"strconv"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolDocumentation is descriptive metadata, never an admission allowlist.
// Examples target the vendor API; Media2API callers use their Key-authorized
// protocol entry point and public model, not these upstream credentials.
func (v Vendor) ProtocolDocumentation() *publicplugin.Documentation {
	return v.parameterDocumentation(v.protocolDocumentation())
}

func (v Vendor) protocolDocumentation() *publicplugin.Documentation {
	if v.creative() {
		return v.creativeDocumentation(false)
	}
	if v.imageAPI() {
		return v.imageAPIDocumentation(false)
	}
	if v == Jimeng {
		return jimengDocumentation(false)
	}
	if v.structured() {
		return v.structuredDocumentation(false)
	}
	d := &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1,
		Summary:       "同步图片生成与参考图编辑；各协议经统一图片中间态转换。",
		Overview: []publicplugin.DocField{
			{Name: "用途", Value: "在渠道中选择本插件，将图片中间态编码为供应商请求，再把生成图片交还平台。"},
			{Name: "接入方式", Value: "平台接收 Key 允许的已启用图片协议格式；下方供应商示例使用上游 Key 和上游模型。平台调用地址见调用文档。"},
			{Name: "参数支持", Value: "仅转换有对应表达的参数；其余可选字段省略并记录。模型、尺寸和张数是否支持由上游决定；文档选项不构成运行时白名单。"},
			{Name: "范围", Value: "同步 JSON；同协议扩展进入中间态并还原；跨协议只映射通用字段。SSE 与异步供应商任务尚未接入。"},
			{Name: "文档核对", Value: "2026-09-27；依据官方接口资料与 SDK，并与当前插件编码实现核对。"},
		},
	}
	d.Overview = append(v.interfaceDocumentation(), d.Overview...)
	switch v {
	case Qwen:
		d.Audience = "阿里云百炼 · 千问 OpenAI 兼容接口"
		d.Links = []publicplugin.DocLink{{Label: "千问 3.0 官方接口与参数", URL: "https://help.aliyun.com/en/model-studio/qwen-image-generation-and-editing-api-reference"}}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "Base URL", Value: "https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1；替换工作空间 ID，按模型及 Key 所在区域选择域名。"})
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "千问与万相", Value: "千问官方同时提供 OpenAI 兼容和 DashScope 原生格式。本插件接入前者；原生格式请选择“千问 · DashScope 原生”。千问原生与万相共用 DashScope 编解码，分别保留模型示例、参数和默认张数。"})
		for _, id := range []string{"qwen-image-3.0-pro", "qwen-image-3.0"} {
			d.Models = append(d.Models, publicplugin.DocModel{ID: id, Label: id,
				Controls: []publicplugin.DocControl{docChoice("size", "输出尺寸", "1024x1024", "auto", "1024x1024", "1536x1024", "1024x1536", "2048x2048"), docCount(6), docSeed()},
				Notes:    []string{"size 使用字母 x；官方总像素参考范围 512×512–2048×2048，宽高比 1:8–8:1。选项列举常用尺寸，不表示只能使用这些值。", "编辑时参考图为 1–3 张；模型、API Key 与区域必须对应。示例域名中的 YOUR_WORKSPACE_ID 必须替换。"},
			})
		}
	case Seedream:
		d.Audience = "火山方舟 · 豆包 Seedream"
		d.Links = []publicplugin.DocLink{
			{Label: "火山方舟图片生成接口", URL: "https://www.volcengine.com/docs/82379/1541523"},
			{Label: "火山方舟模型目录", URL: "https://docs.volcengine.com/docs/ark/model-list?lang=zh"},
			{Label: "火山引擎官方 SDK 参数定义", URL: "https://github.com/volcengine/volcengine-go-sdk/blob/master/service/arkruntime/model/images.go"},
			{Label: "火山引擎官方调用示例", URL: "https://github.com/volcengine/volcengine-go-sdk/blob/master/service/arkruntime/example/images/main.go"},
		}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "Base URL", Value: "https://ark.cn-beijing.volces.com/api/v3"}, publicplugin.DocField{Name: "接口范围", Value: "火山方舟是 API 接入平台，豆包 Seedream 是模型系列。本插件实现方舟 /images/generations（API Key）；即梦视觉服务使用 visual.volcengineapi.com、AK/SK 签名和异步任务，是独立的“即梦 API”协议插件。跨协议默认单图；同协议保留组图选项，不拆分调用。"})
		for _, id := range []string{"doubao-seedream-5-0-pro-260628", "doubao-seedream-5-0-flash-260915", "doubao-seedream-5-0-260128", "doubao-seedream-4-5-251128", "doubao-seedream-4-0-250828"} {
			size := docChoice("size", "输出尺寸（示例）", "2048x2048", "default", "2048x2048", "2496x1664", "1664x2496", "4096x4096")
			newSingleImage := strings.Contains(id, "-pro-") || strings.Contains(id, "-flash-")
			if newSingleImage {
				size = docChoice("size", "输出尺寸（示例）", "2048x2048", "default", "1024x1024", "1536x1024", "1024x1536", "2048x2048", "2496x1664")
			}
			seed := docChoice("seed", "随机种子", "default", "default")
			seed.Disabled, seed.Help = true, "这些参考模型不提供 seed 控制，示例省略；旧版 3.0 才支持该参数。"
			format := docChoice("format", "图片格式", "default", "default")
			format.Disabled, format.Help = true, "4.5 / 4.0 不提供 output_format 控制，示例省略。"
			if strings.HasPrefix(id, "doubao-seedream-5-") {
				format = docChoice("format", "图片格式", "default", "default", "png", "jpeg")
			}
			d.Models = append(d.Models, publicplugin.DocModel{ID: id, Label: id,
				Controls: []publicplugin.DocControl{size, seed, format},
				Notes:    []string{"示例使用官方模型 ID，也可替换为已开通的方舟推理接入点 ID。5.0 Lite 另有 doubao-seedream-5-0-lite-260128 别名。", "Pro / Flash 总像素参考范围 921600–4624220；5.0 Lite / 4.5 为 3686400–16777216；4.0 为 921600–16777216。宽高比均为 1:16–16:1，选项仅用于构造示例，不参与运行时拦截。", "跨协议默认单图，不发送组图开关或 n，也不拆分调用。同协议保留组图开关与 max_images；具体模型是否接受由上游判断。参考模型不是实测认证列表。"},
			})
		}
	case Grok:
		d.Audience = "xAI · Grok Images"
		d.Links = []publicplugin.DocLink{
			{Label: "xAI 图片生成", URL: "https://docs.x.ai/developers/model-capabilities/images/generation"},
			{Label: "xAI 单图编辑", URL: "https://docs.x.ai/developers/model-capabilities/images/editing"},
			{Label: "xAI 多图编辑", URL: "https://docs.x.ai/developers/model-capabilities/images/multi-image-editing"},
			{Label: "xAI OpenAPI", URL: "https://docs.x.ai/openapi.json"},
		}
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "Base URL", Value: "https://api.x.ai/v1"}, publicplugin.DocField{Name: "编辑编码", Value: "/images/edits 使用 JSON，不能直接照搬 OpenAI 的 multipart 编辑请求。"})
		d.Models = []publicplugin.DocModel{{ID: "grok-imagine-image-2.0", Label: "grok-imagine-image-2.0",
			Controls: []publicplugin.DocControl{docChoice("ratio", "宽高比", "1:1", "auto", "1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "2:1", "1:2", "19.5:9", "9:19.5", "20:9", "9:20", "21:9", "5:2"), docChoice("resolution", "分辨率", "1k", "1k", "2k"), docCount(10)},
			Notes:    []string{"上游分辨率用小写 1k / 2k；平台中间态中的像素会近似映射为比例与分辨率。官方比例选项不表示每个值都存在跨协议对应关系。", "单张参考图编辑时当前插件省略 aspect_ratio，保留 resolution；多图参考按顺序发送并保留比例。", "quality 等选项由同协议扩展保留，跨协议没有对应项时省略。供应商 file_id 素材仍需单独的素材解析支持；示例演示 URL / Base64 参考图。"},
		}}
	default:
		return nil
	}
	for _, operation := range []string{"generate", "edit"} {
		label := "图片生成"
		if operation == "edit" {
			label = "参考图编辑"
		}
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: operation, Label: label, Fields: v.documentationFields(operation), Links: d.Links})
	}
	for _, scenario := range []string{"generate", "edit", "multi"} {
		d.Examples = append(d.Examples, v.documentationExample(scenario, d.Models[0].ID))
	}
	return d
}

func docChoice(id, label, selected string, choices ...string) publicplugin.DocControl {
	c := publicplugin.DocControl{ID: id, Label: label, Default: selected}
	for _, value := range choices {
		text := value
		if value == "default" {
			text = "省略 · 使用上游默认"
		}
		c.Options = append(c.Options, publicplugin.DocOption{Value: value, Label: text})
	}
	return c
}
func docCount(max int) publicplugin.DocControl {
	values := make([]string, max)
	for i := range values {
		values[i] = strconv.Itoa(i + 1)
	}
	return docChoice("count", "生成张数", "1", values...)
}
func docSeed() publicplugin.DocControl {
	return docChoice("seed", "随机种子", "default", "default", "42", "123456")
}

func (v Vendor) documentationFields(operation string) []publicplugin.DocField {
	path := "/images/generations"
	if v == Grok && operation == "edit" {
		path = "/images/edits"
	}
	fields := []publicplugin.DocField{
		{Name: "请求地址", Value: "POST " + path + "；拼接概览中的 Base URL。"},
		{Name: "请求头", Value: "Content-Type: application/json；Authorization: Bearer <供应商 API Key>。"},
		{Name: "model", Value: "必填 string，上游模型或推理接入点 ID；参考值 {{model}}。渠道模型映射决定实际发送的 ID。"},
		{Name: "prompt", Value: "必填 string。中间态最后一条 user 消息中的文字按顺序用换行合并；不是把历史对话整体发送给上游。"},
	}
	if operation == "edit" {
		shape := "image 为单个字符串或字符串数组；每项是可公开访问的图片 URL 或 data:image/<格式>;base64,<数据>。顺序保持不变。"
		if v == Grok {
			shape = "单图 image: {url: ...}；多图 images: [{url: ...}, ...]，二者择一。url 可为公开图片 URL 或 Base64 Data URI；使用 JSON，不是 multipart。"
		}
		fields = append(fields, publicplugin.DocField{Name: "参考图", Value: shape}, publicplugin.DocField{Name: "平台输入", Value: "平台先接收并保存参考图，再读取为 Data URI 发送。示例使用 URL 便于阅读；替换为你自己的可访问图片。蒙版与无法表达的引用不会发送。"})
	} else {
		fields = append(fields, publicplugin.DocField{Name: "image / images", Value: "纯文本生成时省略；有参考图时使用“参考图编辑”中的请求结构。"})
	}
	switch v {
	case Qwen:
		fields = append(fields,
			publicplugin.DocField{Name: "模型与区域", Value: "参考模型 qwen-image-3.0-pro / qwen-image-3.0。Base URL 必须包含 /compatible-mode/v1；工作空间、区域、模型及 API Key 需对应。"},
			publicplugin.DocField{Name: "n", Value: "可选 integer，官方 1–6，默认 1；由中间态 exact 张数映射。at_most 不冒充精确张数，省略。"},
			publicplugin.DocField{Name: "size", Value: "可选 string，widthxheight 或 auto；省略由上游选择。像素面积参考 512×512–2048×2048，宽高比 1:8–8:1。中间态比例／分辨率按平台规则转为像素尺寸。"},
			publicplugin.DocField{Name: "negative_prompt", Value: "可选 string；由中间态 generation.negative_prompt 映射。该字段为千问扩展，不修改官方 OpenAI 接口定义。"},
			publicplugin.DocField{Name: "seed", Value: "可选 integer，官方参考 0–2147483647；省略表示随机。映射固定种子并保留整数精度。"},
			publicplugin.DocField{Name: "输入限制", Value: "编辑参考 1–3 张，单图不超过 10 MB，建议宽高 384–2048 px；官方可接收 JPG/JPEG/PNG/BMP/TIFF/WebP/GIF，平台上传能力另以平台说明为准。提示词建议不超过 4500 tokens。"},
			publicplugin.DocField{Name: "response_format", Value: "当前插件固定 url。官方即使收到 b64_json 也仍返回 URL；data[].url 为 PNG 临时链接，官方注明有效期 24 小时。"},
			publicplugin.DocField{Name: "其他官方字段", Value: "prompt_extend（默认 true）、prompt_extend_mode（默认 direct）、enable_thinking、watermark（默认 false）是千问扩展；跨协议不映射；同协议通过中间态扩展保留。"},
			publicplugin.DocField{Name: "返回字段", Value: "created、data[].url、usage（包含图片数量及宽高等计量）；平台下载图片保存为产物，再按调用方格式返回。"},
		)
	case Seedream:
		fields = append(fields,
			publicplugin.DocField{Name: "size", Value: "可选 string；当前映射 widthxheight 像素尺寸。比例／分辨率按平台规则换算。Pro / Flash 官方档位为 1K / 1.5K / 2K（默认 2K），像素面积 921600–4624220；其他模型的范围见调用示例参数说明。"},
			publicplugin.DocField{Name: "seed", Value: "可选 integer；官方仅旧版 Seedream 3.0 / SeedEdit 3.0 支持，参考范围 -1–2147483647。插件可以映射固定种子，但 4.0 / 4.5 / 5.0 的示例省略，不能据此推断模型支持。"},
			publicplugin.DocField{Name: "output_format", Value: "可选 png / jpeg，默认 jpeg；官方 5.0 系列支持，4.0 / 4.5 示例省略。中间态 image/png、image/jpeg 可映射；未指定和其他格式省略。"},
			publicplugin.DocField{Name: "response_format", Value: "官方 url / b64_json；当前插件请求 b64_json，同时能接收 data[].url。它控制传输格式，与 output_format 的图片编码不同。"},
			publicplugin.DocField{Name: "sequential_image_generation", Value: "跨协议省略，沿用上游默认单图；同协议保留。Lite / 4.5 / 4.0 默认 disabled，auto 开启组图；Pro / Flash 不接受此参数。max_images 表达最多张数，不与 OpenAI n 等同；同协议保留 auto 和组图选项，最大张数进入中间态与预算上限。"},
			publicplugin.DocField{Name: "n / 参考图数量", Value: "不向方舟发送 n，也不为 n 拆分调用。官方 5.0 Lite / 4.5 / 4.0 最多 14 张参考图；单张不超过 30 MB。单图、多图参考使用同一个 generations 接口。"},
			publicplugin.DocField{Name: "5.0 Pro / Flash", Value: "新版最多 10 张参考图；模型限制由上游判断；同协议保留图层拆分、透明通道等选项，跨协议只转换有对应表达的字段。"},
			publicplugin.DocField{Name: "watermark", Value: "官方 boolean，默认 true；跨协议不映射；同协议通过中间态扩展保留。"},
			publicplugin.DocField{Name: "background / layer_decomposition", Value: "Pro / Flash 官方提供透明通道与图层拆分；跨协议不映射；同协议保留。transparent 仅适用于单张带透明通道图片的编辑，并需要 PNG 输出，不能当作通用背景参数直接照搬。"},
			publicplugin.DocField{Name: "其他官方字段", Value: "guidance_scale、optimize_prompt / optimize_prompt_options、tools 等见官方 SDK；跨协议不映射，同协议由中间态扩展保留。提示词官方建议中文不超过 300 字、英文不超过 600 词。"},
			publicplugin.DocField{Name: "返回字段", Value: "model、created、data[]（url 或 b64_json，可有 size / output_format）、usage、error。平台保存图片，再转为调用方格式；返回示例为字段示意。"},
		)
	case Grok:
		fields = append(fields,
			publicplugin.DocField{Name: "n", Value: "可选 integer，官方 1–10，默认 1；由中间态 exact 张数映射，at_most 省略。"},
			publicplugin.DocField{Name: "aspect_ratio", Value: "可选 string，官方省略默认 auto；例如 1:1、3:2、16:9。完整参考选项见示例中的宽高比选择器。像素尺寸按平台规则近似映射；单图编辑时本插件省略，多图编辑时保留。"},
			publicplugin.DocField{Name: "resolution", Value: "可选 string，官方 1k / 2k，默认 1k；注意小写。中间态分辨率档位转为小写，是否被当前上游接受由上游判断。"},
			publicplugin.DocField{Name: "response_format", Value: "官方 url / b64_json，省略默认 url；插件固定请求 b64_json，返回 data[].b64_json，同时支持回收 data[].url。临时 URL 应及时保存。"},
			publicplugin.DocField{Name: "参考图数量", Value: "官方多图编辑最多 5 张，按数组顺序引用；单图用 image，多图用 images，示例中不混用这两个字段。"},
			publicplugin.DocField{Name: "quality / file_id", Value: "官方 2.0 模型有 quality=low/medium/auto，Files API 可提供 file_id；当前基本转换尚未映射这两项。seed、negative_prompt、mask 和输出编码格式也没有当前转换规则，省略。"},
			publicplugin.DocField{Name: "返回字段", Value: "data[].b64_json 或 data[].url，可能有 revised_prompt 等元数据；图片实际类型按内容识别。平台保存图片，再按调用方协议返回。"},
		)
	}
	return append(fields, publicplugin.DocField{Name: "错误处理", Value: "400/422 检查参数与模型，401/403 检查 Key，429 为限流；请求已发出后遇到超时、5xx 或不完整结果不会直接重发，以免重复生成。"}, publicplugin.DocField{Name: "当前边界", Value: "只做同步基础转换；无法表达的可选字段省略并记录。同协议专属选项保存在中间态扩展中并还原；SSE、异步轮询、取消和蒙版不在本轮范围。"})
}

func (v Vendor) documentationExample(scenario, model string) publicplugin.DocExample {
	label, prompt := "图片生成", "A blue ceramic cup on a wooden table, soft natural light."
	description := "直连供应商的同步 HTTP 示例；替换供应商 API Key 与模型。使用 Media2API 时请查看本插件的 Media2API 调用文档，使用平台 Key 与对外模型。"
	var images []string
	if scenario == "edit" {
		label, prompt = "单图编辑", "Turn the cup blue and preserve the rest of the image."
		images = []string{"https://your-image-host.example/reference.png"}
	}
	if scenario == "multi" {
		label, prompt = "多图参考", "Combine the cup in the first image and the table in the second into one photograph."
		images = []string{"https://your-image-host.example/reference-1.png", "https://your-image-host.example/reference-2.png"}
	}
	if len(images) > 0 {
		description += " 将示例图片 URL 替换为真实公开链接，也可用 data:image/png;base64,<图片数据>；这不是本地文件路径。"
	}
	p := projection{body: map[string]any{"model": model, "prompt": prompt}, path: "/images/generations"}
	v.bindImages(&p, images)
	base, key := "", ""
	bindings := []publicplugin.DocBinding{{Source: "model", Target: "body", Path: []string{"model"}}}
	bind := func(source, field string, omit ...string) {
		bindings = append(bindings, publicplugin.DocBinding{Source: source, Target: "body", Path: []string{field}, OmitValues: omit})
	}
	response := map[string]any{"data": []any{map[string]any{"b64_json": "<BASE64_IMAGE_DATA>"}}}
	note := "成功响应的最小示意；Base64 内容已省略，不代表真实生成结果，其他元数据以实际返回为准。"
	switch v {
	case Qwen:
		base, key = "https://YOUR_WORKSPACE_ID.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", "YOUR_DASHSCOPE_API_KEY"
		description += " 替换域名中的 YOUR_WORKSPACE_ID，按实际区域调整域名。"
		p.body["size"], p.body["n"], p.body["seed"], p.body["response_format"] = "1024x1024", 1, 42, "url"
		bind("size", "size")
		bind("count", "n")
		bind("seed", "seed", "default")
		response = map[string]any{"created": 1790467200, "data": []any{map[string]any{"url": "https://image-host.example/generated.png"}}}
		note = "成功响应的最小示意；url 为占位链接，真实返回是临时 PNG 链接，需及时下载。usage 等字段按上游实际返回。"
	case Seedream:
		base, key = "https://ark.cn-beijing.volces.com/api/v3", "YOUR_ARK_API_KEY"
		description += " 可替换为控制台已开通的模型或推理接入点 ID。"
		p.body["size"], p.body["seed"], p.body["output_format"] = "2048x2048", 42, "png"
		p.body["response_format"] = "b64_json"
		bind("size", "size", "default")
		bind("seed", "seed", "default")
		bind("format", "output_format", "default")
	case Grok:
		base, key = "https://api.x.ai/v1", "YOUR_XAI_API_KEY"
		if len(images) > 0 {
			p.path = "/images/edits"
		}
		p.body["n"], p.body["resolution"], p.body["response_format"] = 1, "1k", "b64_json"
		bind("count", "n")
		bind("resolution", "resolution")
		if len(images) != 1 {
			p.body["aspect_ratio"] = "1:1"
			bind("ratio", "aspect_ratio")
		} else {
			description += " 此场景忽略宽高比选择，单图编辑不发送 aspect_ratio。"
		}
	}
	return publicplugin.DocExample{ID: scenario, Label: label, Description: description, Request: publicplugin.DocRequest{Endpoint: base + p.path, Headers: map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}, Body: publicplugin.DocBody{Kind: "json", Payload: p.body}}, Bindings: bindings, Response: response, ResponseNote: strings.TrimSpace(note)}
}
