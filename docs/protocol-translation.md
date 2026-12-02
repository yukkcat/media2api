# 协议转换与图片中间态

Media2API 将调用方协议和渠道 Provider 协议作为两个独立维度处理。它们通过图片 Canonical/Intermediate Contract 连接，因此接入新协议通常只需要实现与中间态之间的请求、结果映射，不需要为每一对入站协议和上游协议编写专用转换器。

```text
调用方请求
  -> 入站协议适配（Client Key 决定允许的协议）
  -> 图片中间态
  -> Artifact 素材链路
  -> 所选渠道插件编码
  -> 目标上游协议执行
  -> 结果 Artifact
  -> 按入站协议返回
```

## Client Key 与入站协议

Client Key 的协议策略决定调用方可以使用哪些入站协议。请求先通过相应的 Client 适配器解码，再进入统一的图片请求结构。协议选择不会绕过 Key 权限检查，也不会改变渠道路由权限。

例如，Client Key 允许 Gemini 图片协议时，调用方按 Gemini `generateContent` 发送文本和参考图；Gemini Client 适配器把已支持的图片操作解码为平台中间态。选中的 OpenAI 渠道插件再把这份中间态编码成目标 OpenAI 图片接口请求。上游结果回到平台后，结果适配器按原来的 Gemini 入站协议返回。转换的是已支持的图片语义，不是把任意 Gemini 聊天请求改造成图片请求。

## 图片中间态与 Artifact

中间态记录图片操作、提示内容、素材角色、生成约束和结果语义；大块图片内容通过 Artifact 引用传递。URL、Base64 和 multipart 文件可以在图片素材入口材料化为 Artifact。Provider 需要引用素材时，平台按照目标能力选择 bytes、Base64 或 URL 等传输方式；目标不支持所选方式时会明确失败。

因此，如果下游传图片 URL、而目标上游要求图片字节，平台会先在输入准备阶段取得并校验素材、建立 Artifact，再由目标 Provider 从 Artifact 编码上游请求。调用方不需要配置“URL 转 Base64”开关；是否能转换由素材准备能力、目标协议和模型能力共同决定。

中间态保留的是可验证的图片语义，不是“所有协议字段的无损副本”。它让不同协议共享校验、任务执行、用量记录、重试和结果交付边界，同时把供应商专有字段留在版本化扩展或原始协议记录中。

## 远程媒体的获取与生命周期

`internal/inputsource` 统一 URL 输入和图片 MIME 的声明规则：只接受不含凭据或片段的 HTTPS 来源，保留签名 URL 的原始字符串，并把受支持的 PNG、JPEG、GIF、WebP MIME 参数及别名规范化。具体模型和目标协议仍可施加更窄的能力限制。OpenAI JSON 编辑中的 `image_url`、Gemini 普通 HTTPS `fileData.fileUri` 和 Unified Async URL 输入均进入同一个输入准备流程；Provider 凭据范围内的 `file_id` 或 Google Files 引用保留原生能力边界。

`internal/app/remote_images.go` 是远程图片读取的组合根。输入准备、输出物化、Base64 投影和管理预览共享 `artifactfetch.Reader`，按用途设置字节预算。Reader 负责 HTTPS、SSRF 地址检查、DNS 解析结果固定、每次重定向重新检查，以及超时、响应长度和读取字节上限；固定地址的 TLS 连接使用与 HTTP 客户端一致的 HTTP/1.1 ALPN。Reader 不持有 Provider 凭据或执行计划，协议适配器只描述来源。

HTTP MIME 缺失或为 `application/octet-stream` 时，组合根启用的 `AllowUnspecifiedMIME` 允许继续读取，由图片字节校验器确定真实格式。它不会放行明确声明为 HTML 或其他不支持类型的响应，也不会把未验证内容标记为可用图片。声明、HTTP 响应与图片字节存在格式冲突时，物化失败。

URL 输入在接收时只登记持久化准备描述符，不执行网络下载。Worker 在 `PREPARING_INPUTS` 阶段下载、校验并发布 Input Artifact；最终对象键与可清理的 staging 键分开，只有全部输入可用后才产生 `EXECUTE`。默认准备预算为最多 5 次尝试、10 分钟，重试从 1 秒开始指数退避、上限 30 秒，并受 Artifact 更早的过期时间约束。不可重试错误或预算耗尽会持久化失败状态并终结 Job，不会无限停留在准备中。

需要物化的 Provider 输出先登记持久化 completion handoff 和 Artifact 身份，再下载、校验、发布。Firefly 等未声明输出 MIME 的 Provider 只返回远程来源，`image/unknown` 仅表示尚未验证；统一 Artifact 链路根据实际字节写入真实 MIME 后才允许图片可用。恢复以已登记的 handoff 和 staging 证据为依据，不会因下载或存储失败重新发起生成请求。

## 结果交付

是否需要下载由交付格式、图片转换和保存策略决定，不能只看上下游是否使用同一协议。结果仍由原来的入站协议适配器投影。“按需”模式下，若同步请求仍有可用交付通道、图片 MIME 已明确且无需改变图片编码，上下游都使用 URL 时直接返回上游 URL，都使用 Base64 时直接返回图片数据；这两种情况不会保存图片或上游链接。上下游交付方式不同时，URL 转 Base64 会下载并保存图片后返回 Base64，Base64 转 URL 会保存图片后返回平台链接。需要本地转换图片编码或校验未知 MIME 时也会进入统一物化链路。

异步任务需要后续取图，因此始终保存图片。“保存每张图片”模式下，无论交付方式是否一致都保存。实际保存的图片统一使用“图片保留时间”，0 表示不自动删除；平台链接有效期独立控制链接访问时间。直接返回的图片只供当前同步请求使用，不提供后续重新取图。

## 渠道插件与能力边界

所选渠道插件根据目标协议、模型和能力声明，将冻结的中间态投影为上游请求。字段、操作、模型和媒体类型必须由目标能力支持：

- 目标协议无法表达的可选字段，可以被新 codec 省略，并在转换预览或任务结果中留下记录；
- 必需字段、操作或传输方式不受支持时，执行前会拒绝请求；
- 中间态存在某个字段，不代表每个模型都能实现该字段，也不代表所有 Provider 都能消费它；
- 适配成功表示请求格式和可表达字段通过检查，不等于真实上游已经成功执行。

## 当前范围

当前生产链路以图片生成和编辑为主，包含支持的参考图、蒙版和结果 Artifact 子集。Gemini 等协议可以保留图文和多轮结构，但本说明只覆盖已接入的图片能力，不宣称通用聊天能力。

视频会复用 Job、Attempt、Artifact 等基础身份，但需要独立的请求与结果契约、能力矩阵、调度域、Worker 资源和交付校验。在这些能力启用前，中间态不会把视频或其他未声明的媒体能力自动转换为可用功能。

## 相关实现与契约

- [协议组合](protocols.md)：图片请求与结果中间态的边界。
- [架构总览](architecture.md)：入站适配、Provider 执行和 Artifact 边界。
- [插件框架](plugins.md)：插件身份、发布版本和 Provider 能力约束。
- `internal/intake/protocol_policy.go`：Client Key 的入站协议策略。
- `internal/inputsource`、`internal/artifactfetch`、`internal/app/remote_images.go`：来源声明、统一读取契约和应用组合根。
- `internal/inputprep`、`internal/artifact/processor_handoff.go`：输入准备与输出物化的持久化生命周期。
- `internal/provider/reference_format.go`：目标 Provider 的素材引用传输选择。
