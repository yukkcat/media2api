# 远程插件目录更新

更新时间：2026-11-09

远程插件目录是本地协议插件的统一更新源：仓库按不可变版本发布 JSON 插件包，管理员检查更新后可把指定版本同步到本地插件集合。
同步会校验来源快照、SHA256 和插件定义，然后原子安装并发布该精确版本；JSON 映射同时写入 Client 与 Provider 运行目录，执行器引用包保留已部署的运行绑定；不下载或运行 Go、JavaScript、Shell 等任意代码。

## 作者发布

仓库提供一份索引和若干版本包。索引格式为 `media2api.plugin-index/1`，插件包格式为 `media2api.protocol-plugin/1`。
每个包包含该精确版本的 Client 与 Provider 声明，并可包含同版本的公共资料 `documentation`、平台调用资料 `client_documentation` 和上游接口资料 `provider_documentation`，例如概览、模型目录、接口文档和调用示例。资料字段直接属于现有 `/1` 格式；仍使用 `/1` 格式和单一校验入口。编辑这些资料后也要发布新的插件版本，用户同步后会一起更新。资料随插件版本保存并不可变；运行时节点状态不属于包内容，由当前实例提供。参考 [索引示例](../examples/protocol-plugin-index.json) 和 [版本包示例](../examples/protocol-plugin-release.json)。

```json
{
  "schema_version": "media2api.plugin-index/1",
  "name": "我的协议插件",
  "plugins": [
    {
      "id": "my-images",
      "name": "My Images",
      "version": "1.0.0",
      "url": "https://github.com/owner/repo/blob/main/plugins/my-images-1.0.0.json",
      "sha256": "替换为版本包实际字节的64位小写SHA256",
      "description": "可选说明"
    }
  ]
}
```

1. 先提交版本包，推荐以新版本文件或不可变 tag 发布，保持旧版本内容可访问。
2. 对实际发布文件的字节计算 SHA256。换行或格式化也会改变摘要；不要对解析后再序列化的对象计算。
3. 把包的精确 `id/name/version`、URL 和 SHA256 加入索引，再发布索引。
4. 发布行为变化时增加版本号，不使用 `latest`、范围或原地覆盖旧版本。

PowerShell 可用 `(Get-FileHash -Algorithm SHA256 -LiteralPath 'plugins/my-images-1.0.0.json').Hash.ToLowerInvariant()` 取得摘要。
仓库需保证上传的文件换行与计算摘要时一致，例如用 `.gitattributes` 为版本包固定 LF。
索引可以放在可更新的 `main` 分支，插件包与索引必须属于同一 owner/repository。索引可同时列出多个精确版本，也允许空数组。

## 用户更新

在“协议插件 → 工具 → 协议包更新”连接一次远程目录。成功后，目录名称、规范化 URL、索引摘要、目录快照、版本号和最近检查时间保存在服务器。

后续流程：

1. **检查更新**：显式读取远程目录的新索引，仅更新目录快照，不安装插件。
2. **同步版本**：选择目录里的精确版本。服务端下载并核对 SHA256、身份及双向定义，再在单一数据库事务中创建不可变版本、发布 Client/Provider 运行定义并写入来源记录。重复同步已由同一来源安装的已发布版本是幂等的；存在同版本本地草稿或其他来源版本时返回冲突，不覆盖本地数据。
3. **使用版本**：已发布的新版本出现在本地协议插件集合中，可供新渠道绑定选择。版本并行保留，不会自动替换已有渠道绑定；已接受的 Job/Attempt 继续使用冻结版本。

旧的 `imports` API 仍可用于显式导入草稿和人工审核；更新界面的同步操作应使用 `install` API。协议包只携带受限 Client/Provider 映射或已安装执行器引用，不包含可执行代码。

内置协议与声明式协议使用同一套 `media2api.protocol-plugin/1` 版本包、来源目录和发布生命周期。仓库在 `plugins/releases/` 保存版本文件，`plugins/bundled.json` 指定本构建的 19 个基础包，Operator 启动时校验并幂等登记为已发布版本；`plugins/index.json` 保存基础包和历史版本的远程索引。重复启动不改写版本、发布时间或退休状态；同版本已有不同内容或本地草稿时报告冲突并保留数据，不能靠重启覆盖。

一个包的双向定义选择同一种执行方式：

- **声明式映射**：继续使用已有受限 Client/Provider JSON，发布时原子写入两套运行目录。
- **已安装执行器引用**：双向定义分别引用本机已编译并注册的精确执行器。允许平台侧和上游侧的执行器 ID 不同，但必须属于同一个协议族。发布数据包不会下载、执行或替换 Go 代码；新增执行能力需要部署对应执行器。

包版本与执行器版本独立。例如 `openai-images@1.1.0` 可以更新资料并继续引用 `openai-images@1.0.0` 的代码。宿主校验精确引用、协议族、名称和作者，不按相似名称或协议字符串猜测兼容；缺少执行器时返回 `plugin_executor_unavailable`，不会创建半个安装记录。部署新构建时应保留已有渠道需要的执行器。缺少执行器的历史包保留在原始管理记录与更新源中，并标为 `executor_available=false`；它不进入可执行选择目录，不阻塞其他可用协议。

界面列出目录中的全部版本及其本地状态，不把“不同版本”直接等同为“更高版本”。来源读取失败时保留先前目录；过期来源版本会返回冲突，需要重新读取再操作。
同一来源同一摘要的重复导入返回当前本地版本，不覆盖本地草稿修改；已有本地版本来自其他来源或没有来源记录时，返回冲突并保留原版本。
来源记录说明首次导入的来源及摘要，本地草稿后续经过编辑时，不代表当前草稿仍逐字等同远程包。

已有“从 GitHub 文件导入”保留为单文件预览：预览后加载编辑器，再手动保存。该入口不创建持久目录，不参与目录检查更新。

## 校验范围

- 只接受公开 `github.com/.../blob/.../*.json` 或 `raw.githubusercontent.com/.../*.json` HTTPS 地址，禁止跳转、用户信息、查询参数、端口和路径穿越。
- 索引上限为 160 KiB，插件包上限为 320 KiB；插件每份资料及合并后的单侧资料最多 128 KiB，索引最多 100 条，服务器最多保存 32 个来源。
- 拒绝非 UTF-8、重复 JSON 键、未知字段、重复 `id/version`、无效语义版本及跨仓库包 URL。
- 导入复用统一协议包校验：精确版本、双向资料、共享运行修订号与受限映射能力，或同协议族的已安装执行器引用；不允许通过 JSON 导入可执行代码。
- 索引摘要不是发布者签名。使用者决定信任哪个公开仓库，不能仅凭通过 SHA256 检查判断作者身份。
- 连续快照中相同版本更换 SHA256 会被拒绝。已导入版本的历史摘要永久保存在来源记录中，即使从索引移除后重加也不能被改写。
- 未导入且已从目录移除的条目没有永久观测历史。列表仅返回当前目录条目对应的导入记录，历史 provenance 仍保留在数据库用于不可变校验。

当前没有定时自动检查、自动迁移渠道绑定、来源删除 API、升级差异视图或一键回滚。同步操作显式安装并发布指定版本。JSON 映射按现有运行目录刷新机制生效；资料包发布后由目录直接读取。节点状态按 `execution_key` 检查实际执行器版本，不能用包版本代替。退休数据包会禁止新的渠道绑定，不卸载已经编译的公开请求路由。

## 接口与持久化

所有接口使用现有 Operator 认证和 no-store 响应策略：

| 操作 | 接口 | 关键请求字段 |
| --- | --- | --- |
| 列表 | `GET /operator/v1/plugin-sources` | 无 |
| 添加 | `POST /operator/v1/plugin-sources` | `url` |
| 检查 | `POST /operator/v1/plugin-sources/{source_id}/check` | `expected_version` |
| 导入 | `POST /operator/v1/plugin-sources/{source_id}/imports` | `plugin_id`、`version`、`expected_source_version` |
| 同步并发布 | `POST /operator/v1/plugin-sources/{source_id}/install` | `plugin_id`、`version`、`expected_source_version` |

`source_id` 是规范化索引 URL 的 SHA256。来源 `version` 是服务器的 int64 乐观锁版本，不是插件版本号；检查、导入及同步必须使用读到的精确版本。
检查更新持有来源写锁；导入与同步持有来源共享锁。同步在一个事务中创建插件版本、写入必要的运行目录和 provenance，避免并发检查绕过摘要校验。任一步失败都会回滚，不产生半个安装记录或只发布单向定义的版本。

插件源表已包含在当前数据库结构中。首次部署配置 `DATABASE_URL` 后初始化：

```sh
go run ./cmd/media2api init-db
```

启动流程会检查当前结构；项目处于开发阶段，不提供旧开发数据库升级或回滚脚本。
本轮验证使用模拟 GitHub 网络覆盖桌面与移动浏览器流程，并运行 `go test ./...`。PostgreSQL 原子性集成用例已添加，但因未配置 `MEDIA2API_TEST_DATABASE_URL` 而跳过，需在隔离测试数据库中运行才能验证实际数据库事务；本轮没有向真实 GitHub 写入或调用上游。

运行此能力需要当前数据库结构和包含 `install` 路由的 Operator。新版本的发布只增加本地精确版本和必要的运行定义，不自动修改现存渠道。渠道以 `plugin_id` / `plugin_version` 保存数据包版本；JSON 映射继续通过 `template_revision` 选择不可变运行定义。代码包切换文档版本时可保持同一 `protocol` / `adapter_revision`，已有模型路由和冻结任务不被改写。部署时同时更新对应服务。

## 公共资料与双向资料

`documentation` 为公共介绍；`client_documentation` 为“平台调用文档”，`provider_documentation` 为“上游接口文档”。未填写单侧资料时使用公共资料，兼容已有单 `documentation` 包。填写单侧资料时，其请求、响应、模型、操作与示例来自该侧；公共 `overview` 和 `links` 合并进入该侧，同名 overview 由单侧覆盖，完全相同链接去重。合并结果也经过 SDK 校验，不能叠加超限。

包的示例定义：

```json
{
  "schema_version": "media2api.protocol-plugin/1",
  "id": "openai-images",
  "name": "OpenAI Images",
  "author": "Media2API",
  "version": "1.1.0",
  "description": "OpenAI Images 协议资料",
  "client_definition": {
    "executor": { "id": "openai-images", "version": "1.0.0" }
  },
  "provider_definition": {
    "executor": { "id": "openai-images", "version": "1.0.0" }
  }
}
```

`revision` 可省略，由服务器按包 ID 和精确版本生成。两侧必须同时使用 executor 引用或同时使用 JSON 映射，禁止混合或在引用定义中夹带映射字段。修改基础包同版本的资料会被拒绝，更新内容应使用新包版本。公共与双向资料完整示例见 `plugins/releases/`。

## 官方包维护

官方基础包由真实执行器注册和资料生成，前端不保存品牌文档副本：

```sh
go run ./cmd/media2api-plugin-packages
go run ./cmd/media2api-plugin-packages -check
```

生成器同时写入基础包清单、版本文件和 SHA256 索引。已有版本文件内容变化会被拒绝；历史版本仍保留在远程索引，但不会自动加入新构建的初始化清单。新包的默认 URL 指向仓库 `main` 的版本路径；发布时可用 `-ref <精确标签或提交>` 固定新包地址，已有版本的地址和 SHA256 保持原值。索引中的版本文件发布后不可原地覆盖，SHA256 校验会阻止客户端接受被改写的同版本包。生成本地文件不会自动提交或发布到 GitHub。

此统一机制使用当前数据库结构，以及配套 Operator、API/Worker 和前端构建。新启动的 Operator 才会登记随构建附带的基础包；不需要为了之后安装纯资料更新而反复重启。
