# 插件资料 v1 契约

接口以 `docs/api/operator.yaml` 为准；SDK 类型位于 `sdk/plugin/documentation.go`。
这套资料通过同一精确协议包提供：基础包随构建附带，远程版本通过既有来源检查、安装与发布流程更新；编译执行器的注册目录保持冻结。`GET /operator/v1/plugins` 将版本包资料和实际执行器绑定投影到同一快照。前端没有内置品牌资料的兜底副本。

- `Manifest.documentation` 为可选资料包，跟随精确插件身份发布；无资料时只展示元数据。
- `Manifest.protocol_family` 为可选归属信息，完整包含命名空间 `id`、`name`、`category`、`author`。分类只表示协议来源：官方协议／平台预设／自定义，与运行时内部的 `key.kind` 无关。按 `(origin, family.id)` 合并目录卡片，不合并精确插件版本或资料；详情展示一个统一的协议身份、说明、调用示例和渠道配置入口；通过“文档用途”选择“平台调用文档”或“上游接口文档”，读取同一精确版本各自声明的资料，不借用其他用途或版本的说明和示例。`client` / `provider` 只用于宿主内部解析下游请求和编码上游请求，前端不把它们拆成两个产品入口。完整约束见[插件定义](plugins.md#统一插件定义)。
- `frontend/src/shared/domain/plugin-documentation-types.ts` 引用 Operator OpenAPI 生成类型，不另维护接口形状。
- `summary` 是一行用途；`audience` 为请求目标（OpenAI / Google Gemini / Media2API）。
- 图片插件通过 `overview` 中的“接口格式”和“已接入”提供两侧一致的简要描述；目录卡片和列表直接读取这些字段，不另维护厂商介绍或模型分类。“接口格式”也参与目录搜索。
- 详情分为“概览 / 接口文档 / 调用示例”。概览统一展示 Manifest 中的插件 ID、版本、发布状态、类型、来源、能力，以及 `documentation.overview` 的说明、文档核对日期和 `documentation.links` 的参考资料；API/schema 版本、适配绑定与挂载信息放在概览的“技术元数据”折叠内。
- 移除重复的“支持情况”页签及 `documentation.support` 字段。参数、输入输出和模型限制只在对应 `operations[].fields` 中维护；无资料的插件仍在概览展示注册信息，不提供空页签。
- “接口文档”直接显示操作切换、参数表和参考链接；“调用示例”直接显示场景与参数、请求／返回代码。两处都不再展示独立的接口摘要。
- 移除摘要专用字段：资料顶层的 `base_url`、`authentication`，`operations[]` 的 `method`、`path`、`content_type`，以及 `examples[].operation`。每个示例由自身的 `request.method`（省略时为 POST）、`request.endpoint`、`request.headers` 和 `request.body` 提供完整请求信息。GET / HEAD 使用 `body.kind=none`，无请求体的 POST 也使用此形式；none 不允许 payload、fields、files 或 inline_images。
- `models[].facts` 供接口字段的 `{{name}}` 文本替换，`{{model}}` 为模型 ID。
- `generate_example` 显式指定文本生图的请求示例；未声明时仅识别约定的 `generate` / `submit`，不依赖示例顺序。
- `models[].controls` 驱动共享参数组件；`dimensions` 允许自定义正整数像素宽高，`size_rules` 提供模型已声明的额外尺寸校验。文档、转换预览和测试运行使用同一份参数绑定。
- `depends_on` 指向另一个控件；`option_labels[依赖值][选项值]` 用于比例对应的分辨率标签。
- `examples[].request.endpoint` 可包含 `{{model}}`；其他请求参数通过 bindings 绑定，禁止求值脚本。
- `bindings[].target=body` 的 path 相对于 JSON payload 或 multipart fields；response 相对于返回示例。
- `bindings[].source` 为 model 或控件 ID；值在 omit_values 中时移除对应对象字段。`transform` 仅允许将像素尺寸转为整数 `width` / `height` 或 `size_star` / `size_colon` 字符串，不执行脚本。未提供的控件值采用该参考模型声明的默认值。
- 绑定要求存在参考模型，只能指向已有字符串或数字字段；不接受容器、重复目标或互相覆盖的父子路径。数字字段对应的所有非省略选项必须可转换为有限数字。
- `response_images.path` 支持 `*` 展开数组，定位图片对象；data_field/mime_field 可用点分路径（如 inlineData.data）。skip_field 为该对象上的布尔忽略字段（如 thought）。
- 通用示例渲染器统一处理八种语言；内置品牌页面分支从正式入口移除。
- 资料是文档描述，不赋予插件额外运行权限，也不能覆盖渠道或任务快照。
- GitHub 更新源、检查、SHA256 校验、安装并发布已实现；任意代码热加载与隔离运行时仍未提供。

## 内容归属

- OpenAI：`internal/provider/openai/documentation.go`；模型规则继续来自执行器使用的 `model_profiles.json`。
- Gemini：`internal/provider/gemini/documentation.go` 与 `documentation_models.go`。
- 千问原生 / 万相：`internal/provider/jsonimage/dashscope_documentation.go`，共用同步生图、参考图编辑、异步提交及 GET 查询说明，保留默认数量与模型示例差异。
- Qwen / Seedream / Grok：`internal/provider/jsonimage/documentation.go`；分别维护供应商参数说明、同步生成／单图编辑／多图参考示例，以及当前转换范围。示例直接调用供应商，不复用平台 Key。
- FLUX / Stability / 腾讯混元 / 智谱 / MiniMax：`internal/provider/jsonimage/image_api_documentation.go`，分别维护原生任务、multipart、TC3 签名、同步 JSON 及平台 Key 示例。
- 一个公开插件身份同时承载平台调用示例和渠道配置示例：平台示例使用平台地址、公开模型 `image-pro`、接入 Key；渠道示例使用厂商地址、上游模型和厂商 API Key。资料内部可以按 `client` / `provider` 组织实现，但不再向用户呈现两个方向。
- 可信第三方 Go 插件可在 Manifest 中提供同样的 Documentation；前端无需增加供应商品牌判断。
- 前端只负责参数选择、声明式绑定、八种语言的通用生成、复制、页签和布局。资料不运行 JS，不承载真实密钥或图片字节。
- 插件信息与协议资料使用同一目录快照；概览没有独立的数据副本。资料可通过新版本协议包更新并刷新目录，执行器行为变更需要对应的新执行器。文档核对日期表示资料校对时间，不代表自动检查或安装更新。

## 包与执行器

同一个协议包包含公共 `documentation`、可选 `client_documentation` 和 `provider_documentation`。缺少单侧资料时回退公共资料；填写单侧资料时，公共 overview、links 合并进入该侧，其余内容使用单侧定义。合并后的每份资料同样受 SDK 大小和结构约束。两侧最终资料一致时不展示重复的用途选项。

编译协议的定义使用 `executor: {id, version}` 精确引用本机执行器；声明式协议继续使用双向受限映射，不能混合。包 ID、名称、作者必须对应所引用执行器的同一协议族。描述符的 `package_id` 指向可管理的数据包，`manifest.key.version` 是包版本，`execution_key` 是实际执行器身份。路由、权限、协议分类和 provider binding 始终来自真实执行器。节点诊断检查 execution_key，渠道以 plugin_id/plugin_version 保存选择，不能通过 adapter 字符串推断资料版本。

`plugins/releases/`、`plugins/bundled.json` 和 `plugins/index.json` 从实际注册生成；运行 `go run ./cmd/media2api-plugin-packages -check` 检查同步。当前构建清单里的基础包首次启动幂等登记，历史远程包独立保留，已有版本不被覆盖，退休状态保留。缺少执行器的旧包保留管理记录并标记不可用，不阻塞其他协议的目录。远程纯资料包可继续引用旧执行器版本，禁止原地修改已发布包。

## 校验与回退

SDK 拒绝未知 schema、超过 128 KiB 的资料、非法引用、危险路径、不合法 URL；资料进入
Catalog 时深拷贝，资料变化会影响目录快照标识。资料与精确插件身份一起提供，不能借用
其他版本或同名插件的资料。

前端解析层验证结构与绑定。无资料或无法识别的资料只显示基础信息和技术元数据，仍可读取插件目录；示例生成异常在详情内提示，不影响整个管理页。
文档字段不会修改渠道、凭据、模型路由或任务执行权限。

## 同步与验收

`frontend/tests/fixtures/plugin-documentation.json` 从实际带资料的注册描述导出，仅用于测试，
不打包为前端运行时数据。修改内置资料后，在 PowerShell 中运行：

```powershell
$env:MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE = '1'
go test ./internal/app -run TestBuiltinPluginDocumentationFixture -count=1
Remove-Item Env:MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE
```

常规 Go 测试会检查该样本是否过期；前端测试消费同一份样本，验证真实请求参数、控制项、
返回示例、第三方资料和桌面／手机交互。生成示例不等于执行了付费上游调用。

## 内部转换契约（不作为公开插件入口）

运行时仍使用版本化的图片 Canonical Request/Result 作为协议之间的内部交接结构。
它由宿主在请求解析、渠道规划、上游编码和结果投影时使用；目录不会把它
注册成单独的公开协议或模板；插件页工具菜单提供平台中间态结构说明和离线转换预览。相同的公开插件身份可以同时拥有请求侧和
渠道侧实现，但用户只选择一个精确插件版本。

`POST /operator/v1/image-conversions/preview` 供管理页离线预览与验收工具验证请求、响应转换
规则，不生成图片、不保存任务、不发布模板，也不代表对外提供一个新的协议入口。
扩展范围必须同步修改模板能力检查、执行器和测试；不能只让文档生成器显示一个执行器
尚未支持的字段。
