<h1 align="center">Media2API</h1>

<p align="center"><strong>接一次图片渠道，让使用不同协议的应用都能调用它。</strong></p>

<p align="center">
  <img src="https://img.shields.io/badge/Stage-testing-D97706?style=flat-square" alt="测试阶段">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/Docker-Compose_v2-2496ED?style=flat-square&amp;logo=docker&amp;logoColor=white" alt="Docker Compose v2">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0--only-555?style=flat-square" alt="AGPL-3.0-only"></a>
</p>

<p align="center"><a href="README.md">简体中文</a> · <a href="README.en.md">English</a>　|　<a href="#快速开始">快速开始</a> · <a href="docs/protocol-compatibility.zh-CN.md">协议兼容范围</a> · <a href="docs/README.md">全部文档</a></p>

Media2API 是一个可自托管的图片 API 网关。比如，你只有一个 Gemini 生图渠道，却有两个应用：一个调用 OpenAI Images，另一个调用 Gemini。把这个渠道映射到同一个对外模型名后，两个应用就能用各自的接口生图。Media2API 负责转换请求，并把结果整理成各自能读的响应。以后更换渠道，应用仍可沿用原来的接口和模型名。

> [!WARNING]
> 本项目仍处于测试阶段。数据库结构和数据模型可能发生破坏性或不兼容变更，历史记录也可能无法兼容。升级前请备份重要数据；测试数据不保证保留。

## 核心功能

- **生图与编辑：** 应用可用熟悉的接口发送提示词或参考图。网关转换两端都支持的参数；编辑、蒙版和流式输出的支持范围见[协议兼容表](docs/protocol-compatibility.zh-CN.md)。
- **多渠道共用一个模型名：** 自定义对外的模型名，为它绑定一个或多个上游模型。可指定渠道优先级、同级渠道的分流权重，以及并发限制。
- **同步或异步取图：** 应用可以等待生图响应，也可以通过 M2A Async Jobs 提交任务，凭任务 ID 查询进度和结果。
- **按需保存：** 同步请求（含流式响应）中，无需转码时，URL→URL 直接返回原链接，Base64→Base64 直接返回图片内容，均不保存图片或原链接。URL 与 Base64 互转、图片转码、异步任务，以及“保存每张图片”模式都会保存图片，统一遵循图片保留时间（0 表示永久保留）。保存位置默认是本地，也可选择 S3 兼容存储。

## 快速开始

需要 Git、Bash、OpenSSL、Docker Engine，以及支持 `docker compose up --wait` 的 Compose v2。宿主机无需安装 Go、Node.js 或 pnpm。

```bash
git clone https://github.com/yukkcat/media2api.git
cd media2api
bash deploy/install.sh install
```

首次安装会交互询问应用端口、安装目录、Git 分支或标签，以及官方 GHCR、自定义镜像站或源码构建；回车接受显示的默认值。之后脚本会生成配置和密钥并启动 Media2API、PostgreSQL 与 Redis。控制台和 API 默认位于 `http://127.0.0.1:8080`；首次登录令牌保存在安装目录 `.env` 文件的 `MEDIA2API_OPERATOR_TOKEN` 中。完整安装、更新与备份说明见[部署指南](docs/deployment.md)。

支持更新功能的部署可在管理台“版本与更新”中一键下载、校验并重启升级；数据库不兼容时会停止升级。`v0.1.0-rc.1` / `rc.2` 需要先手动更新一次到包含此功能的镜像，具体条件见[更新和回滚](docs/deployment.md#更新和回滚)。

**一键安装：**

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/main/deploy/install.sh | bash -s -- install --install-dir "$HOME/media2api"
```

## 生成第一张图

在控制台完成三项配置：

1. 添加上游图片渠道及其凭据。
2. 创建公开模型，并映射到渠道上的模型名称。
3. 创建 Client Key，并允许要使用的客户端协议。

下面两种调用共用同一个渠道。将 `image-model` 换成你创建的对外模型名，将 `<client-key>` 换成允许这两种协议的密钥。

**OpenAI Images**

```bash
curl -sS http://127.0.0.1:8080/v1/images/generations \
  -H 'Authorization: Bearer <client-key>' \
  -H 'Content-Type: application/json' \
  -d '{"model":"image-model","prompt":"一艘折纸船浮在深蓝色水面上","n":1,"response_format":"url"}'
```

**Gemini**

```bash
curl -sS http://127.0.0.1:8080/v1beta/models/image-model:generateContent \
  -H 'x-goog-api-key: <client-key>' \
  -H 'Content-Type: application/json' \
  -d '{"contents":[{"parts":[{"text":"画一艘浮在深蓝色水面上的折纸船"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}'
```

使用 URL 交付时，OpenAI 调用方从 `data[0].url` 取图；Gemini 内联返回的图片则在 `candidates[].content.parts[]` 的 `inlineData.data` 中，内容为 Base64。

## 协议支持

[内置协议](plugins/bundled.json)涵盖 OpenAI Images、Gemini、Grok、千问、万相、Seedream、FLUX 等厂商格式，以及平台自己的 M2A OpenAI Images 和 M2A Async Jobs。要确认某个组合能否传参考图、使用蒙版或流式返回，请查[协议兼容表](docs/protocol-compatibility.zh-CN.md)。

不同协议并不具备完全相同的字段和能力。跨协议请求中，目标无法表达的可选字段可能被省略；不满足必要条件的请求会明确拒绝。Media2API 专注图片生成和已实现的图片编辑，不是通用聊天或视频 API，也不管理终端用户账户、余额或计费。

## 扩展 Media2API

适配器定义 Media2API 如何解析客户端请求、调用上游渠道并返回结果。简单映射可用受限 JSON 模板；复杂认证、上传或转换可使用可信 Go 适配器并随应用编译。项目不会动态执行任意上传代码。开发说明见[插件指南](docs/plugins.md)和[SDK](docs/sdk.md)。

## 文档

- [部署与运维](docs/deployment.md)：安装脚本、手动 Docker Compose、环境变量、更新和备份
- [协议兼容范围](docs/protocol-compatibility.zh-CN.md)：支持的入口、操作、字段和限制
- [渠道与模型配置](docs/channel-model-workflow.zh-CN.md)：模型映射、优先级、权重和并发
- [协议转换](docs/protocol-translation.md)：客户端请求、上游调用和图片交付
- [插件与 SDK](docs/plugins.md) · [本地开发](docs/local-development.zh-CN.md)
- [API 契约](docs/api/) · [全部文档索引](docs/README.md)

本项目以 [AGPL-3.0-only](LICENSE) 发布，第三方声明见 [NOTICE](NOTICE)。
