package gemini

// This documentation snapshot is not a routing allowlist. Runtime capability
// planning remains owned by the provider implementation.
type documentationModel struct {
	id, name                   string
	sizes, ratios              []string
	inputs, references         string
	editScope, note            string
	supportsMultimodalDocVideo bool
	supportsMultiReference     bool
}

var commonDocumentationRatios = []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}
var flashDocumentationRatios = []string{"1:1", "1:4", "1:8", "2:3", "3:2", "3:4", "4:1", "4:3", "4:5", "5:4", "8:1", "9:16", "16:9", "21:9"}

var documentationModels = []documentationModel{
	{
		id:                         "gemini-3.1-flash-image",
		name:                       "Nano Banana 2",
		sizes:                      []string{"512", "1K", "2K", "4K"},
		ratios:                     flashDocumentationRatios,
		inputs:                     "支持文本、PNG / JPEG / GIF / WebP 参考图，以及 application/pdf 文档和 video/*（MP4、WebM、MOV 等）多模态输入；inlineData 使用 mimeType 与原始 Base64 data，fileData 使用 mimeType 与 fileUri（支持 Google Files URI、gs://、YouTube 链接或 HTTPS 媒体地址）。",
		references:                 "最多 14 张参考图（官方区分最多 10 张对象参考与 4 张角色参考），并原生支持 PDF 文档与视频上下文输入。",
		editScope:                  "支持单图/多图参考编辑、结合 PDF 文档或视频片段生成信息图/分镜插图，以及保留思考签名的连续多轮编辑。",
		supportsMultimodalDocVideo: true,
		supportsMultiReference:     true,
	},
	{
		id:                         "gemini-nano-banana-2.1",
		name:                       "Nano Banana 2.1",
		sizes:                      []string{"1K", "2K", "4K"},
		ratios:                     flashDocumentationRatios,
		inputs:                     "支持文本、PNG / JPEG / GIF / WebP 参考图，以及 application/pdf 文档和 video/*（MP4、WebM、MOV 等）多模态输入；支持 inlineData（Base64）与 fileData（URI）两种传入方式。",
		references:                 "最多 14 张参考图，支持 PDF 文档与视频上下文输入，进一步强化视觉质量、文字渲染、多轮角色一致性与 Google 搜索接地。",
		editScope:                  "支持单图/多图参考编辑、结合 PDF 文档或视频片段生成信息图/封面分镜，以及高一致性连续多轮对话编辑。",
		supportsMultimodalDocVideo: true,
		supportsMultiReference:     true,
	},
	{
		id:                         "gemini-3-pro-image",
		name:                       "Nano Banana Pro",
		sizes:                      []string{"1K", "2K", "4K"},
		ratios:                     commonDocumentationRatios,
		inputs:                     "仅支持文本与 PNG / JPEG / GIF / WebP 参考图输入（官方不支持 application/pdf 文档与 video/* 视频输入）；inlineData 使用 mimeType 与原始 Base64 data，fileData 仅用于引用图片资源。",
		references:                 "最多 14 张参考图（高保真对象与人物参考建议不超过 5 张）；不支持 PDF 与视频输入。",
		editScope:                  "面向专业视觉设计、复杂推理构图与高精度文字排版；支持单图/多图参考编辑与保留思考签名的连续多轮编辑（不支持 PDF / 视频理解生图）。",
		supportsMultimodalDocVideo: false,
		supportsMultiReference:     true,
	},
	{
		id:                         "gemini-3.1-flash-lite-image",
		name:                       "Nano Banana 2 Lite",
		sizes:                      []string{"1K"},
		ratios:                     commonDocumentationRatios,
		inputs:                     "支持文本、PNG / JPEG / GIF / WebP 单张参考图，以及 application/pdf 文档和 video/*（MP4、WebM、MOV 等）多模态输入。",
		references:                 "面向高吞吐低延迟单次生图与轻量单图编辑；官方不建议复杂多图参考或连续多轮编辑。",
		editScope:                  "适合单图局部修改或结合单个 PDF / 视频上下文快速生成配图；多图组合与连续多轮精修请改用 gemini-nano-banana-2.1 或 gemini-3.1-flash-image。",
		note:                       "官方正文明确仅支持 1K，但尺寸表另列 512 与额外比例，存在不一致。这里仅提供正文确认的 1K 与常见比例。",
		supportsMultimodalDocVideo: true,
		supportsMultiReference:     false,
	},
	{
		id:                         "gemini-2.5-flash-image",
		name:                       "Nano Banana（旧世代）",
		ratios:                     commonDocumentationRatios,
		inputs:                     "仅支持文本与 PNG / JPEG / GIF / WebP 参考图输入（官方不支持 application/pdf 文档与 video/* 视频输入）。",
		references:                 "官方建议最多 3 张输入参考图以获得稳定效果；不支持 PDF 与视频输入。",
		editScope:                  "支持基础单图编辑与少量（建议不超过 3 张）参考图合成（不支持 PDF / 视频理解生图，官方建议新项目迁移至新世代模型）。",
		note:                       "固定约 1K 输出，不提供 imageSize；实际像素随宽高比变化。",
		supportsMultimodalDocVideo: false,
		supportsMultiReference:     true,
	},
}

const geminiModelGuideMarkdown = `## Gemini 生图模型官方能力对照

根据 [Google Gemini API 官方模型目录](https://ai.google.dev/gemini-api/docs/models) 与 [原生图片生成文档](https://ai.google.dev/gemini-api/docs/image-generation)，不同 Nano Banana 系列模型支持的输入模态、输出分辨率、宽高比及参考图上限存在明确区分，并非所有模型都接受 PDF 或视频输入：

| 模型代码 (Model ID) | 官方名称 | 支持输入模态 | 可选分辨率 (imageSize) | 宽高比范围 (aspectRatio) | 参考图与场景边界 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| ` + "`gemini-nano-banana-2.1`" + ` | Nano Banana 2.1 | **Text / Image / PDF / Video** | ` + "`1K`" + ` / ` + "`2K`" + ` / ` + "`4K`" + ` | 14 种（含 ` + "`1:4`" + ` ` + "`4:1`" + ` ` + "`1:8`" + ` ` + "`8:1`" + `） | 最多 14 张参考图；主力高性价比款，支持 PDF/视频生图与多轮精修 |
| ` + "`gemini-3.1-flash-image`" + ` | Nano Banana 2 | **Text / Image / PDF / Video** | ` + "`512`" + ` / ` + "`1K`" + ` / ` + "`2K`" + ` / ` + "`4K`" + ` | 14 种（含 ` + "`1:4`" + ` ` + "`4:1`" + ` ` + "`1:8`" + ` ` + "`8:1`" + `） | 最多 14 张（10 张对象 + 4 张角色）；支持 ` + "`0.5K`" + ` (` + "`512`" + `) 至 ` + "`4K`" + ` 及 PDF/视频输入 |
| ` + "`gemini-3-pro-image`" + ` | Nano Banana Pro | **仅 Text / Image** | ` + "`1K`" + ` / ` + "`2K`" + ` / ` + "`4K`" + ` | 常规 10 种（` + "`1:1`" + ` 至 ` + "`21:9`" + `） | 最多 14 张（高保真建议 ≤5 张）；Thinking 深度推理排版，**不支持 PDF 与视频输入** |
| ` + "`gemini-3.1-flash-lite-image`" + ` | Nano Banana 2 Lite | **Text / Image / PDF / Video** | 仅 ` + "`1K`" + ` | 常规 10 种（` + "`1:1`" + ` 至 ` + "`21:9`" + `） | 极速低成本单次生图与单图编辑；**官方不建议复杂多图参考与连续多轮编辑** |
| ` + "`gemini-2.5-flash-image`" + ` | Nano Banana（旧版） | **仅 Text / Image** | 固定约 ` + "`1K`" + `（省略 ` + "`imageSize`" + `） | 常规 10 种（` + "`1:1`" + ` 至 ` + "`21:9`" + `） | 建议 ≤3 张参考图；**不支持 PDF 与视频输入**，亦不可传 ` + "`imageSize`" + ` |

> **选型与排错提示**：在「接口文档」或「调用示例」页签切换 **参考模型** 时，下方参数范围与可运行的示例场景会自动按上表联动过滤。若向上游 ` + "`gemini-3-pro-image`" + ` 或 ` + "`gemini-2.5-flash-image`" + ` 传入 ` + "`application/pdf`" + ` / ` + "`video/*`" + `，Google 上游会直接拒绝并返回 ` + "`400 INVALID_ARGUMENT`" + `。

### 关键参数与多模态输入规范

- **输出模态 (` + "`responseModalities`" + `)**：在 ` + "`generationConfig.responseModalities`" + ` 中传入 ` + "`[\"TEXT\", \"IMAGE\"]`" + ` 或 ` + "`[\"IMAGE\"]`" + `；生成结果位于 ` + "`candidates[].content.parts[].inlineData`" + `。
- **分辨率书写规范 (` + "`imageConfig.imageSize`" + `)**：` + "`1K`" + `、` + "`2K`" + `、` + "`4K`" + ` 中的字母 ` + "`K`" + ` **必须大写**；` + "`0.5K`" + ` 档位在 ` + "`gemini-3.1-flash-image`" + ` 中固定传字符串 ` + "`\"512\"`" + `（不带 ` + "`K`" + `）。` + "`gemini-2.5-flash-image`" + ` 必须省略该字段。
- **PDF 与视频输入方式（仅限支持的模型）**：
  1. **内联字节 (` + "`inlineData`" + `)**：适合中小体积的 PDF 文档或短视频片段，设置 ` + "`mimeType`" + `（如 ` + "`application/pdf`" + `、` + "`video/mp4`" + `）与无前缀 Base64 ` + "`data`" + `。
  2. **远程引用 (` + "`fileData`" + `)**：适合较大体积文件，设置 ` + "`mimeType`" + ` 与 ` + "`fileUri`" + `（支持 Google Files API URI、` + "`gs://`" + `、YouTube 地址或可访问的 HTTPS 媒体链接）。
- **多轮连续编辑 (` + "`thoughtSignature`" + `)**：使用 Thinking 模型（如 ` + "`gemini-3-pro-image`" + `、` + "`gemini-3.1-flash-image`" + `）进行多轮对话改图时，需原样保留上一轮模型返回的 ` + "`thoughtSignature`" + ` 字段；平台已自动透传保留。
- **旧版 Imagen 说明**：Google 官方 Gemini API 中的独立 ` + "`imagen-3.0-*`" + ` / ` + "`imagen-4.0-*`" + ` 接口已停用下线并合并迁移至上述 Nano Banana（` + "`generateContent`" + `）体系；如需对接独立 Vertex / Imagen 兼容渠道，可使用独立 ` + "`Google Imagen`" + ` 协议插件。
`

// Columns are the official 512 / 1K / 2K / 4K documentation values.
var modernDocumentationDimensions = map[string][4]string{
	"1:1":  {"512x512", "1024x1024", "2048x2048", "4096x4096"},
	"1:4":  {"256x1024", "512x2048", "1024x4096", "2048x8192"},
	"1:8":  {"192x1536", "384x3072", "768x6144", "1536x12288"},
	"2:3":  {"424x632", "848x1264", "1696x2528", "3392x5056"},
	"3:2":  {"632x424", "1264x848", "2528x1696", "5056x3392"},
	"3:4":  {"448x600", "896x1200", "1792x2400", "3584x4800"},
	"4:1":  {"1024x256", "2048x512", "4096x1024", "8192x2048"},
	"4:3":  {"600x448", "1200x896", "2400x1792", "4800x3584"},
	"4:5":  {"464x576", "928x1152", "1856x2304", "3712x4608"},
	"5:4":  {"576x464", "1152x928", "2304x1856", "4608x3712"},
	"8:1":  {"1536x192", "3072x384", "6144x768", "12288x1536"},
	"9:16": {"384x688", "768x1376", "1536x2752", "3072x5504"},
	"16:9": {"688x384", "1376x768", "2752x1536", "5504x3072"},
	"21:9": {"792x168", "1584x672", "3168x1344", "6336x2688"},
}
var legacyDocumentationDimensions = map[string]string{
	"1:1": "1024x1024", "2:3": "832x1248", "3:2": "1248x832", "3:4": "864x1184", "4:3": "1184x864",
	"4:5": "896x1152", "5:4": "1152x896", "9:16": "768x1344", "16:9": "1344x768", "21:9": "1536x672",
}
