# 图片协议实现与兼容范围

一个公开模型可以映射到一个上游渠道，同时供多种客户端协议调用。Client Key 控制允许的入口；调用方按所选协议发请求、取结果。当前发行版的 [19 个内置协议包](../plugins/bundled.json)包括 17 种厂商图片格式，以及 M2A OpenAI Images、M2A Async Jobs。每个协议的调用路径和示例可在管理台插件页查看。

**经过 New API 时：** 在 v1.0.0-rc.51 上，同一插件渠道可转发 OpenAI Images 和 Gemini 的同步生图请求。实测仅配置普通渠道的 `meta.relay` 时，`POST /v1/jobs` 和 `POST /protocols/grok/v1/images/generations` 会由 New API 返回 404，Media2API 不会收到请求。要保留这些客户端的原生路径，可直连 Media2API；如果要求统一经过 New API，则需要在前置网关注册相应路由并处理鉴权和任务查询。上游提供商、模型映射和图片转换仍只需在 Media2API 配置一次。

## 协议与插件

| 方向 | 精确身份 | 功能 |
| --- | --- | --- |
| Client | `openai-images-client/v1` | 生成、multipart/JSON 编辑、变体、SSE |
| Client | `gemini-generate-content-client/v1` | v1/v1beta generateContent 与 streamGenerateContent |
| Client | `unified-async/v1` | 创建/查询/取消 Job、Artifact 投影、签名 webhook |
| Client | `custom-client-json/v1` + 模板 revision | 声明式下游契约 |
| Provider | `openai-images-v1` | OpenAI Images 请求、流式及结果解析 |
| Provider | `gemini-native/v1` | Gemini 原生请求、流式及结果解析 |
| Provider | `custom-json/v1` + 模板 revision | 自定义提交、轮询、取消和状态映射 |
| Provider | `plugin/<id>/<version>` | 启动时注册的可信 Go 实现 |

来源（内置/外部作者）、方向（Client/Provider）、协议行为（供应商/平台/自定义）
互相独立。当前 Provider 还保留已存在的中转任务响应、Poll/Cancel 扩展；这些默认
任务路径不是 OpenAI/Google 官方端点。动态下载运行第三方插件、视频 API、
OpenAI Responses API 和 Gemini Interactions API 不属于这次图片接口实现。

## OpenAI Images

| 入口 | 请求与返回 |
| --- | --- |
| `POST /v1/images/generations` | prompt、model、n、size、quality、background、output_format（png/jpeg/webp/svg/gif）、frame_count、frame_duration_ms、output_compression、moderation、user；stream/partial_images |
| `POST /v1/images/edits` | multipart 单图或有序 image[]、PNG mask；JSON images 中的 image_url/file_id；input_fidelity、moderation、生成参数和 SSE |
| `POST /v1/images/variations` | multipart image、model、n、size、response_format、user；选择支持变体的模型 |
| 非流式响应 | created、data、每张 revised_prompt、usage 及尺寸/质量/格式等上游元数据 |
| 流式响应 | 原生 partial-image 事件实时转发；最终图片经 Artifact 校验、存储和任务完成后发送 |

请求字段遵循既有 OpenAI 接口格式。平台不再按上游模型名拦截尺寸、质量、张数、
提示词长度或操作；字段可编码时交给上游判断模型支持情况。
[模型参考表](../internal/provider/openai/model_profiles.json)用于文档展示，不参与能力拦截。
字段类型、标准接口参数约束、转换所需的语义检查和运营者配置的配额仍生效。
平台扩展接口另行设计，不向 OpenAI 标准入口增加 `aspect_ratio` / `image_size`，
也不把 `size` 改为比例或分辨率档位。
省略生成/编辑模型使用实现中的默认模型；生产接入建议明确传平台公开模型 ID。

PNG/JPEG/WebP 编辑输入，以及 PNG/JPEG/WebP/SVG/GIF 生成输出（编辑输出为 PNG/JPEG/WebP）均已接通；SVG 输出经 XML 白名单校验并以 CSP 沙箱响应头安全交付。multipart 蒙版须与第一张图片
同尺寸，透明语义由上游处理。JSON 图片 URL/file ID 使用上游原生引用语义，
data URL 图片物化为 Artifact。file ID 必须属于所选上游账号，平台不实现供应商 Files API。

`response_format=b64_json/url` 决定下游交付方式，不会作为 GPT Image 上游参数发送。
“按需”模式下，同步请求的上下游都使用 URL 或都使用 Base64 且无需本地图片编码转换时，
直接返回上游结果，不保存图片或链接。URL 转 Base64 会下载并保存图片再返回 Base64；
Base64 转 URL 会保存图片并返回平台链接。异步任务和“保存每张图片”始终保存，
所有实际保存的图片统一按图片保留时间清理，0 表示不自动删除。
请求和响应字段以 [OpenAI Images API 契约](api/openai-images.yaml) 为准。

## Gemini 图片

| 入口/字段 | 当前行为 |
| --- | --- |
| `/v1beta/models/{model}:generateContent`、`/v1/models/{model}:generateContent` | 原生同步请求/响应 |
| 两个版本的 `:streamGenerateContent` | SSE 或 JSON 数组流；保留候选顺序和响应字段 |
| contents、role、parts | 多轮 user/model 历史、图文交错、多张参考图、thoughtSignature 保留 |
| inlineData | 图片（PNG/JPEG/GIF/WebP）、PDF（`application/pdf`）与视频（`video/*`）先经魔数校验并存储，提交时从 Artifact 重建 Base64 |
| fileData | 公共 HTTPS 图片通过 Input Preparation；Google Files URI、`gs://`、YouTube 与 HTTPS PDF/视频地址按原生 `fileData` 引用 |
| generationConfig | responseModalities、imageConfig、responseFormat、采样/思考配置等原生字段保留 |
| 图片尺寸 | 按模型支持 512/1K/2K/4K、aspectRatio；两种图片配置形状均保留 |
| systemInstruction、tools、toolConfig、safetySettings、cachedContent | 原生结构保留 |
| 响应 | 文字、图片、候选、finishReason、安全/检索信息、usageMetadata、thoughtSignature、responseId 保留 |

共享输入验证接受 PNG/JPEG/GIF/WebP，Gemini 原生多模态入口额外支持经容器头校验的 PDF（`application/pdf`）与主流视频容器（MP4/MOV/3GPP/WebM/AVI/FLV/WMV/MPEG）。Google Files 引用、cachedContent 和 file ID
仍受真实上游账号和 API 版本权限约束。HEIC/HEIF 等未进入共享图片解码器的格式不能
作为已验证 Artifact 输入；不将可保留 JSON 字段等同于已实现音频/视频交付。

Gemini 可以正常返回文字、安全拦截信息或由模型决定的图片张数，不再把这些响应
强行改写成固定一张图片。原生 responseId 保留上游值，平台任务 ID 单独在
`X-Media2API-Job-ID` 响应头提供。字段定义见 [Gemini API 契约](api/gemini-images.yaml)。

## 持久化、流式与执行用量

请求保存规范化数据与原生信封；图片字节移入 Artifact，信封只保存绑定关系与必要字段。
容量由入站和 Provider HTTP 的字节预算负责；内部原生信封验证 JSON、图片指针与索引，
不再叠加独立的 1 MiB 门槛。SDK 原始中间态 JSON 默认入口预算仍为 1 MiB，宿主可显式
传入自己的入口预算；已经入站的类型只进行结构和语义验证。响应原生元数据和绑定关系随 completion manifest
持久化。已保存的图片可从相同 Artifact 重建响应；按需直接交付的图片只服务当前请求，不提供图片重放。

OpenAI 和 Gemini 流式请求兼容上游返回普通 JSON 成功结果：将其交付为最终事件，不虚构
中间进度。OpenAI 未知非终态事件不会阻断生成，但当前不会转发这些未知事件。

OpenAI、Gemini、Unified Async 和自定义 Client 请求都不要求客户端提供
`Idempotency-Key`。每次任务提交都会创建新的 Job；再次发送相同请求也会创建新任务。
查询已有任务应使用对应协议提供的任务查询接口，不要通过重复提交恢复结果。

API/Worker 必须使用同一 Redis；API 未配置 Redis 时启动失败。中间流事件缓存有时限和字节/事件上限。
“按需”同步请求的同格式图片通过 Redis Pub/Sub 交给当前请求，不写入 Redis 键、流或对象存储；
上游链接或图片字节也不写入任务完成记录。“按需”同步流不缓存图片预览，最终图片仍按原生流格式返回。
格式转换、异步任务和“保存每张”使用托管图片；实际保存的图片统一遵守图片保留时间。
缓存不可用不撤销已发往上游的任务。
断开连接、原生等待超时均不自动取消或重复提交上游请求。

Gemini 可变图片结果保留实际生成数量、去除图片载荷的上游元数据和执行警告；图片是否保存
遵守相同的按需规则。平台不计算客户价格、余额或上游费用；没有图片只表示本次
没有可交付产物，不能据此推断供应商是否已经处理请求。

默认输入限制：每张 50 MiB、总解码图片 128 MiB、每个原生处理器在途请求体
192 MiB；具体请求体限制见 OpenAPI 与运行配置。默认原生等待 6 分钟、上游请求
5 分钟、Worker action 330 秒。模型配置、存储和网关上限仍会进一步限制请求。

## 跨协议路由

基础图片请求仍通过 Canonical Request 组合到兼容 Provider，不创建 N×M 转换器。
新的内置图片请求通过平台比例与分辨率档位转换尺寸。例如 OpenAI `1536x1024` →
`3:2 + 1K` → Gemini `aspectRatio=3:2, imageSize=1K`；反向按平台优选尺寸编码。
这是近似转换，实际像素和模型支持由上游决定。OpenAI 同协议保留原始 size，官方入口不添加
`aspect_ratio` / `image_size`。规则表可在插件页的“图片中间态 → 尺寸规则”查看；历史精确
契约保留原语义。

新的内置图片请求使用 `image-codecs/0.3.0`：只转换目标能表达的字段，无法表达的字段
省略并记录。OpenAI → Gemini 省略成图张数、质量、背景、指定输出编码和蒙版；
不把 `n` 映射为 `candidateCount`，不拆分为多次调用，交付实际生成的图片。
Gemini → OpenAI 使用最后一条 user 消息，将文本合并为 prompt，保留其图片顺序；
省略历史、系统指令、签名、候选数、采样等没有对应项的专有参数。
Gemini 同协议仍保留原始历史、签名和原生配置。

转换预览的 `omitted_fields` 与任务结果的 `warnings` 记录省略原因；原始中间态保持不变。
完成和恢复校验按目标实际编码的要求执行，已省略的张数、MIME 或精确像素不会重新导致失败。
可表达的精确张数、MIME 和精确像素约束仍校验实际产物；近似尺寸只记录上游实际像素。
结构非法、必需字段缺失、素材引用错误和运营者配置的配额仍会报错。

流式、厂商文件引用和复杂工具负载仍使用原生路径，尚未完成跨协议转换。
新版 image-codecs/0.3.0 的自定义 Provider JSON 模板按实际映射投影请求：未映射的可选约束和未命中的分类枚举省略并记录；模型、提示词和图片字节仍须映射，素材 MIME 必须与实际素材一致。旧 codec 保留严格规则。蒙版、历史消息等没有映射时按可选内容省略；必需结构、素材引用和 Schema 校验仍会拒绝非法请求。
历史冻结 codec 保留旧规则，已有任务不自动改写。

### 千问、方舟 Seedream 与 Grok 基础转换

OpenAI、Gemini、千问、豆包 / Seedream、Grok 均提供同步图片入口与渠道调用能力，通过 `image-codecs/0.3.0` 中间态组合。同协议请求同样进入中间态，不改变 OpenAI 官方入口字段。模型 ID 直接取渠道映射，
是否支持该尺寸、比例、张数或参考图数量由上游模型决定，平台只做字段转换并记录省略项。
以下为模拟 HTTP 合同测试覆盖的范围，尚未用真实账号逐模型出图。

| 插件 | 基础地址 | 请求映射 | 当前边界 |
| --- | --- | --- | --- |
| 千问 · OpenAI 兼容 | 工作空间的 `https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` | `prompt`、`image`、`n`、`size`、`negative_prompt`、`seed` | 生图、参考图编辑共用 `/images/generations`；返回图片 URL；需配置工作空间地址。 |
| Ark Seedream Images | `https://ark.cn-beijing.volces.com/api/v3` | `prompt`、`image`、`size`、`seed`、`output_format` | 跨协议不把精确张数误映射成 max_images；同协议保留 sequential_image_generation 及组图上限，并以 at_most 进入中间态。这不是即梦视觉服务异步接口。 |
| Grok Images | `https://api.x.ai/v1` | `prompt`、`image`/`images`、`n`、`aspect_ratio`、`resolution` | 编辑走 `/images/edits`；单张参考图时由上游推导比例。 |

Qwen/Seedream 的比例加分辨率按平台优选像素转换为 `size=宽x高`；Grok 把精确像素按
平台规则近似为比例和分辨率。没有对应参数时逐项省略，不改变冻结的原始中间态。
平台入口如下；使用平台接入 Key 与对外模型名，Key 可允许一种、多种或全部格式，渠道协议独立选择。路径前缀用来区分请求格式，避免多格式 Key 在同名路径上产生歧义。

| 客户格式 | 平台请求地址 | Key 权限身份 |
| --- | --- | --- |
| 千问 | `/protocols/qwen/v1/images/generations`（含参考图编辑） | `QWEN_IMAGES` |
| 豆包 / Seedream | `/protocols/seedream/v1/images/generations`（含参考图编辑） | `SEEDREAM_IMAGES` |
| Grok | `/protocols/grok/v1/images/generations`、`/protocols/grok/v1/images/edits` | `GROK_IMAGES` |

同协议专属参数进入中间态 `extensions`，仅匹配的插件还原，包括 false、0、null、嵌套对象和未知新增选项。跨协议时省略没有对应项的扩展；原始中间态保持不变。响应非媒体元数据同样经结果扩展持久化还原，图片始终来自平台验证后的产物，model 使用对外模型。
这批插件未新增 SSE、供应商异步任务、蒙版或历史对话转换；无法确认的提交不会自动重发。[Qwen 官方文档](https://help.aliyun.com/en/model-studio/qwen-image-generation-and-editing-api-reference)、
[方舟图片 API](https://docs.volcengine.com/docs/ark/image-generation-api)、
[xAI 图片生成](https://docs.x.ai/developers/model-capabilities/images/generation)。

### 千问兼容入口的当前边界

千问图像的 OpenAI 兼容**文生图**入口可复用现有 `openai-images-v1` Provider：
渠道协议选 `OPENAI`，`base_url` 配为所用地域的阿里云
`https://dashscope.aliyuncs.com/compatible-mode/v1`（其他地域使用其对应域名），
凭据填该地域的 API Key，上游模型 ID 填实际开通的千问图片模型。
平台会向 `/images/generations` 发送 `model/prompt/n` 和有值的 `size`，
再把 `data[].url` 交给统一图片结果处理。Gemini 入站也能经中间态投影到此路径；
比例与分辨率档位按平台尺寸表近似编码成 `size`，上游决定是否接受。
这一路径已有本地模拟 HTTP 合同测试，尚未用真实阿里云账号验证。

这条复用 OpenAI Provider 的路径不等于千问完整接入。千问兼容图生图使用同一
`/images/generations` 的 `image` 扩展字段，不是 OpenAI `/images/edits`；需选择上文
专用“千问 · OpenAI 兼容”插件才能映射参考图、负面提示词与种子。`prompt_extend` 等专属参数在千问同协议调用时通过中间态扩展保留，跨协议没有对应项则省略；
千问兼容接口即使收到 `response_format=b64_json` 也仍返回 URL。
其他厂商也要按具体端点和操作核对兼容范围，不能按厂商品牌整体标记为 OpenAI 兼容。
接口依据：[阿里云千问图片生成与编辑 API](https://help.aliyun.com/en/model-studio/qwen-image-generation-and-editing-api-reference)。

## 配置演进

项目仍处开发期，此次在已有内置身份内补齐图片实现，没有创建多代产品、迁移渠道、
改写冻结任务或自动重提交。后续将中转特殊提交/轮询行为从供应商协议展示中清楚区分；
声明式模板处理受限 JSON，复杂签名/上传使用代码插件。
已有任务恢复使用其冻结身份和证据，不依赖展示名称或 latest 回退。

## 验证入口

- [OpenAI OpenAPI](api/openai-images.yaml)、[Gemini OpenAPI](api/gemini-images.yaml)。
- Client/Provider 原生契约、multipart/JSON、流事件、上游参数决定与响应保真测试。
- PostgreSQL 协议组合、输入/输出 Artifact 持久化与执行事实测试。
- Redis 进度事件的租户隔离、过期、游标和容量测试。
- 插件示例、桌面/手机交互以及前端构建检查。

可重复的协议组合测试见 [一致性测试](conformance.md)。本地 HTTP 测试上游与真实
PostgreSQL/Redis 的验证，不等于已经向付费供应商逐模型出图。
