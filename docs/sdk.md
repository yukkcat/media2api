# SDK 与插件契约

这份文档说明公开 SDK 当前做到哪里，以及它和运行时 Core 的关系。它不把
“随主程序编译的可信 Adapter”描述成已经可以任意安装的第三方插件。

## 当前分层

```text
sdk/media
  图片 Canonical Request / Result、Artifact 元数据、Usage

sdk/plugin
  精确插件身份、目录快照、Client/Provider 生命周期契约、执行安全结果

internal/
  Job、Attempt、路由、Lease、渠道容量许可、Artifact Transfer、数据库和 Valkey
```

公开包不导入 `internal/`、PostgreSQL、Valkey、对象存储驱动或 HTTP 服务实现。
Core 仍独占 Client Key 鉴权、每次 POST 创建新 Job、Attempt、路由、Provider 重试、渠道容量许可、
Artifact 存储和恢复。

## `sdk/plugin` 的身份

插件由精确三元组识别：

```text
(kind, id, version)
```

Manifest 另外冻结 `api_version` 和 `schema_version`。目录查找不支持 `latest`、
版本范围或隐式回退。`RETIRED` 版本可供历史 Job 使用，但不能被新 Attempt 选择。

当前提供的是不可变的 `CatalogSnapshot`，它用于校验和读取身份；它不是数据库、
安装器或热卸载机制。

## Client / Provider 契约

Client 插件负责：

1. 将受宿主限制的下游请求 `Decode` 成 `sdk/media.Request`；
2. 将宿主提供的 Job/Result/Problem `Render` 成下游响应。

请求和响应体使用流接口，宿主负责大小、超时、Header 和取消策略。Client 不能
创建 Job、选择 Channel 或修改执行记录。

Provider 插件负责：

1. 用无副作用的 `Plan` 声明是否能无损编码；
2. 对同一个冻结 Attempt 执行 `Submit`、`Poll`、`Cancel` 和 `Reconcile`；
3. 用明确的 Provider Outcome 表示上游是否可能已经收到请求。

特别是：

| 结果 | Core 的含义 |
| --- | --- |
| `not_sent` | 证明没有写出请求，可以在策略允许时重试 |
| `completed` | 已得到输出，进入 Artifact Transfer |
| `accepted` | 已得到 Remote Operation，后续只 Poll/Cancel |
| `rejected` | 上游完整响应拒绝，不能复用同一次提交 |
| `ambiguous` | 可能已产生上游责任，只能 Reconcile |
| Poll `pending` | 远端仍在处理，不创建新 Attempt |
| Reconcile `review_required` | 无法证明结果，保留 Provider Liability 并交给策略/人工 |

表中的 `completed` 表示 Core 已经拿到可持久化的输出。实现
`plugin.ArtifactProvider` 的公开 Provider 可通过受限 `ArtifactHost` 交接输入/输出字节；
Bridge 会校验输入 Artifact 归属、图片 MIME、输出数量、声明大小和实际字节上限，再把流交给
现有 Artifact Transfer。没有 Host 或字节校验失败时，仍会保守降级为带责任的
`ambiguous`/`review_required`，不会伪造成功结果。

插件不能在 `ambiguous` 后自行再次 `Submit`。Retry Scope、Failure Stage 和
Provider Liability 必须和结果一起返回，Core 才能决定是否允许下一步。

## Provider Bridge 检查点

公开 Provider 契约已经有一个可信进程内的第一段桥接实现，位于
`internal/pluginbridge`。它在构造时校验并冻结 Manifest，把公开 Provider 的
`Plan`、`Submit`、`Poll`、`Cancel`、`Reconcile` 结果映射到内部
`provider.Executor` 的 outcome/state，并限制插件返回的标识、诊断文本和重试时间。
它还保留 Provider Liability：公开 Provider 声称 `completed`，但尚未交付可由宿主
持久化的 Artifact 字节时，Bridge 会返回保守的 `ambiguous` 或
`review_required`，而不是伪造成功结果。

`pluginbridge.NewTrustedRevision` 可以把该 Bridge 作为启动时的可信 revision 注册到
`provider/builtin.NewCatalogWithTrustedRevisions`。注册后的身份是精确的
`(CUSTOM, plugin/<id>/<version>, "")`。`TrustedProviderRegistration` 不要求调用方
另填 Provider `Protocol`；桥接器固定使用 `CUSTOM`，并可接受宿主明确提供的
AdapterRevision，但该值仍必须符合保留的 `plugin/<id>/<version>` 形状。它与
Capability Planner 和 Executor Factory 绑定到同一个 immutable catalog。该切片只供
随主程序发布、由运营方审计的 Go 代码使用；它不是动态安装、热加载或第三方权限边界。

`TrustedProviderRegistration` 同时保留两种 trusted 构造语义：不填写
`NewProvider` 时使用启动时的 static Provider（兼容旧注册，忽略 route-scoped
`ExecutorConfig`）；填写 `NewProvider` 时，宿主在每次 `Revision.NewExecutor` 调用中传入
克隆过 `Headers` 的完整 `ExecutorConfig`，构造独立 Provider/Bridge，并拒绝 Manifest
身份、API/schema 或 lifecycle 漂移。后者解决不同 Channel/Credential 之间的 BaseURL、密钥、
Header、轮询/取消参数和 HTTP/InputResolver 串用问题，但仍只属于 audited in-process Go。

## 当前状态

已完成：

- `sdk/media` 图片 DTO、校验和深拷贝；
- `sdk/plugin` Manifest、精确版本、生命周期、不可变目录快照；
- Client/Provider 接口骨架和 Provider Outcome 不变量测试；
- `latest`、版本范围、重复身份和目录可变性测试。
- 根 Go 模块路径已迁移到 `github.com/yukkcat/media2api`，内部引用和生成代码已通过全仓测试；
- `sdk/plugin/conformance` 已提供 Manifest、Plan、Submit/Poll、显式 Cancel/Reconcile、Client
  Decode/Render 的通用检查器；探针不会在终态 Poll 后追加副作用，也不会替插件重试
  `Submit`；
- `examples/echo-provider` 和 `examples/echo-client` 已作为独立 Go module 提供可运行的
  Provider/Client 契约示例，并通过公开 conformance suite 验证。
- `internal/pluginbridge` 已完成公开 Provider 的 outcome/state 转换，
  `internal/provider/builtin` 已提供 trusted exact-revision catalog 注册切片；
  `sdk/plugin.ArtifactHost` 的第一阶段也已接入，合格输出会进入宿主 Artifact Transfer。
- `internal/pluginbridge.Client` 已完成公开 Client 的可信进程内桥接：冻结
  Manifest/Client Protocol identity，将 Decode 结果转换成宿主 `intake.CreateCommand`，
  将 Job/Artifact 元数据映射回 Render，并对插件响应施加字节上限；URL/Base64
  投影仍由 Job Control 在桥外决定。
- `internal/protocol/inbound/clientplugin` 已将 Client Bridge 接入 API runtime。通过
  `Application.RegisterTrustedClient` 在启动前注册精确 revision 和自定义 prefix 后，
  宿主负责 Client Key、共享 admission、请求体限流、Intake、Job 查询/取消和有限同步等待；
  插件只负责 Decode/Render。它仍是可信进程内接线，不是动态安装接口。
- `internal/protocol/inbound/registry` 已把 OpenAI、Gemini、Unified Async、Artifact
  Ingress 和 Custom 的内置 HTTP 入口绑定到公开 Client Manifest，并提供只读目录快照；
  这些入口仍是宿主编译的 Adapter，不是可动态安装的第三方代码。

尚未完成：

- Provider Host Bridge 的真实启动注册、Credential/HTTP 代理和 PostgreSQL/Valkey/Object
  Store 集成验收仍未完成；当前字节桥只对可信进程内注册生效。trusted configured
  per-resolution seam 已完成，但仍没有不可信代码的权限边界；Client Bridge 的真实
  启动期路由接线已完成，但仍缺少外部插件安装和隔离运行时；
- 面向不可信插件的宿主 Credential/HTTP 代理。当前 trusted Factory（包括
  `NewProvider`）仍在进程内接收受控的凭据材料和 HTTP 客户端，不能作为外部插件权限模型；
- 签名包校验、资源限制、权限声明、动态安装/升级/退休，以及进程/WASM 隔离和安装 UI。

当前 SDK 的 Provider 结果可以通过 `ArtifactHost` 交接受限的输入读取器和输出流；Client
Bridge 只传递宿主持有的 Artifact 元数据，不从 Artifact ID 推导 URL 或 Base64。SDK 不提供
凭据代理、对象存储句柄或 Core 持久化权限。它已经足以让可信进程内 Provider 进入真实图片
Artifact Transfer，也足以让可信进程内 Client 进入 Intake/Render seam；外部不可信代码仍
必须等待 Credential/HTTP 代理、签名包和隔离执行层。

因此当前可以用 SDK 固化设计和编译契约，但不能把仓库宣传成第三方插件市场。
