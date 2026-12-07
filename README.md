<p align="center">
  <img src="frontend/public/favicon.svg" width="108" alt="Media2API logo" />
</p>

<h1 align="center">Media2API</h1>

<p align="center"><strong>面向多厂商 AI 生图与改图模型的跨协议 API 网关（2API）与自托管管理控制台</strong><br/>接一次上游渠道，双向打通 OpenAI Images、Google Gemini、FLUX、Seedream、即梦、Grok 等 19+ 图片协议与 S3/R2 托管。</p>

<p align="center">
  <strong>简体中文</strong> &nbsp;|&nbsp; <a href="./README.en.md">English</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/version-v0.1.0--rc.16-111827" alt="Version v0.1.0-rc.16" />
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=111827" alt="React 19" />
  <img src="https://img.shields.io/badge/PostgreSQL-16%2B-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 16+" />
  <img src="https://img.shields.io/badge/Redis-7%2B-DC382D?logo=redis&logoColor=white" alt="Redis 7+" />
  <img src="https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white" alt="Docker ready" />
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0-blue" alt="License AGPL-3.0" /></a>
</p>

<p align="center">
  <a href="https://github.com/yukkcat/media2api/releases/tag/v0.1.0-rc.16">v0.1.0-rc.16 Release</a>
  &nbsp;|&nbsp; <a href="./CHANGELOG.md">更新说明</a>
  &nbsp;|&nbsp; <a href="./docs/protocol-compatibility.zh-CN.md">协议兼容表</a>
  &nbsp;|&nbsp; <a href="./docs/README.md">维护文档</a>
</p>

> [!WARNING]
> 本项目当前处于测试候选（RC）阶段。数据库结构与数据模型仍可能发生不兼容变更，升级前请备份重要配置与数据。

## 核心能力

Media2API 专注于图片生成与图片编辑协议的统一编排、格式互转、故障转移与资产托管。即使你手头只有单一上游渠道（例如 Gemini、Seedream 或 FLUX），也能将其映射为统一的公开模型名，同时供 OpenAI SDK、New API、Gemini 客户端及异步批处理系统调用。

|       | 领域         | 能力                                                                                                                 |
| :---: | :----------- | :------------------------------------------------------------------------------------------------------------------- |
|  🔌   | 跨协议互通   | 同时支持 M2A OpenAI、OpenAI Images、Google Gemini、M2A Async Jobs 及 19 种主流厂商图片协议双向转换                   |
|  🎨   | 生图与编辑   | 支持文生图、SVG 矢量与 GIF 多帧动图生成、单图/多图编辑、PNG 蒙版及 Gemini PDF/视频多模态理解输入 |
|  🌊   | 流式与异步   | 支持 OpenAI SSE（含 `partial_images` 预览帧）与 Gemini 流式返回，同时提供统一异步任务提交、轮询、取图与取消接口       |
|  🔀   | 模型与路由   | 自定义对外公开模型名，支持一对多绑定异构上游渠道，按优先级分层调度、同优先级按权重负载均衡                           |
|  🛡️   | 并发与容灾   | 渠道级实时并发许可控制（支持有限额与不限并发节点）、异常状态码跨渠道自动重试切换、渠道自动冷却保护                   |
|  📦   | 交付与存储   | 智能按需交付：同格式直通零落盘，跨格式自动完成 URL 与 Base64 互转、栅格转码及 SVG 沙箱安全托管，支持本地与 S3 / R2 / OSS |
|  🧩   | 协议插件体系 | 内置 OpenAI、Gemini、Imagen、FLUX、Seedream、即梦、千问、万相、混元、智谱、MiniMax、Ideogram、Recraft、Grok 等插件   |
|  🔑   | 客户端密钥   | 按密钥精细划分允许接入的客户端协议范围与公开模型白名单，支持一键启停与最近调用审计                                   |
|  📊   | 全链路可观测 | 记录下游请求、中间态契约、历次上游重试报文与 Token 消耗，清晰区分流式/非流、499 下游断连与前置拦截，一键带入测试运行 |
|  🖥️   | 管理控制台   | 概览大盘、上游渠道、模型管理、协议插件、测试运行、使用日志、模型监控、瀑布流媒体库、系统设置与在线一键升级           |

## 效果展示

<table width="100%">
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/1.png" alt="概览大盘" />
      <br /><sub><strong>概览大盘</strong> — 实时并发格阵、成功率与多模型分时调用趋势</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/2.png" alt="上游渠道" />
      <br /><sub><strong>上游渠道</strong> — 多厂商协议池、实时并发、P50/P95 耗时与 24h 状态轨</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/3.png" alt="模型管理" />
      <br /><sub><strong>模型管理</strong> — 统一公开模型名与跨协议主备渠道路由映射</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/7.png" alt="模型监控" />
      <br /><sub><strong>模型监控</strong> — 各公开模型 24 小时分段健康状态与异常预警</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/4.png" alt="使用日志" />
      <br /><sub><strong>使用日志</strong> — 流式/非流标记、交付方式、缩略图预览与状态码透视</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/5.png" alt="全链路故障转移详情" />
      <br /><sub><strong>请求详情</strong> — 跨渠道 429 自动故障转移重试链路与上下游报文审计</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/6.png" alt="媒体文件库" />
      <br /><sub><strong>媒体文件</strong> — 自适应瀑布流图库、多画幅预览、下载与生命周期管理</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/8.png" alt="系统设置" />
      <br /><sub><strong>系统设置</strong> — 协议默认行为、媒体转码策略、运行超时与云存储配置</sub>
    </td>
  </tr>
</table>

## 快速部署

需要 Git、Bash、OpenSSL、Docker Engine，以及支持 `docker compose up --wait` 的 Docker Compose v2。宿主机无需安装 Go、Node.js 或 pnpm。

### 一键安装

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/main/deploy/install.sh \
  | bash -s -- install --install-dir "$HOME/media2api"
```

首次安装会交互询问应用端口（默认 `8080`）、安装目录、Git 分支或版本标签，以及拉取官方 GHCR 镜像、自定义镜像站或本地源码构建，直接回车即可采用默认值。脚本会自动生成随机密钥、初始化 PostgreSQL 与 Redis，并等待健康检查通过。

固定安装指定版本（例如 `v0.1.0-rc.16`）：

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/v0.1.0-rc.16/deploy/install.sh \
  | bash -s -- install --install-dir "$HOME/media2api" --ref v0.1.0-rc.16
```

### 克隆仓库或手动 Docker Compose

```bash
git clone https://github.com/yukkcat/media2api.git
cd media2api
bash deploy/install.sh install
```

如需手动编排 `.env` 与 `compose.yaml`：

```bash
{
  printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 32)"
  printf 'MEDIA2API_OPERATOR_TOKEN=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
  printf 'MEDIA2API_CLIENT_KEY_PEPPER=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
  printf 'MEDIA2API_PROVIDER_MASTER_KEY=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
} > .env
chmod 600 .env
docker compose pull
docker compose up -d --wait
```

| 入口                 | 默认地址                                       |
| :------------------- | :--------------------------------------------- |
| 管理控制台           | `http://127.0.0.1:8080`                        |
| OpenAI / M2A 兼容口  | `http://127.0.0.1:8080/v1`                     |
| Gemini 原生兼容口    | `http://127.0.0.1:8080/v1beta`                 |
| 统一异步任务入口     | `http://127.0.0.1:8080/v1/jobs`                |
| 厂商协议原生入口     | `http://127.0.0.1:8080/protocols/{plugin}/...` |

首次登录控制台请使用安装目录 `.env` 中的 `MEDIA2API_OPERATOR_TOKEN`。部署完成后可在控制台右上角「版本」中一键在线检测、校验并重启升级；完整运维命令与备份策略见 [部署与运维文档](./docs/deployment.md)。

## 架构

```mermaid
flowchart LR
  Clients["下游应用<br/>OpenAI / M2A / Gemini / Async"] --> Inbound["入站协议适配与参考图校验"]
  Admin["运维管理员"] --> Console["React 管理控制台"]
  Console --> OperatorAPI["/operator/v1 管理接口"]
  Inbound --> Contract["统一图片契约 Image Contract"]
  Contract --> Scheduler["优先级权重路由与并发许可调度"]
  Scheduler --> Outbound["出站协议插件池<br/>OpenAI / Gemini / FLUX / Seedream / 千问 等"]
  Outbound --> Delivery["按需转码与图片交付<br/>直通 URL / 本地托管 / S3 R2 / Base64"]
  OperatorAPI --> PG["PostgreSQL<br/>配置 / 任务状态机 / 审计日志"]
  Scheduler --> PG
  Scheduler --> Redis["Redis<br/>实时并发投影 / 同步流式中转"]
  Delivery --> Store["本地对象存储 / S3 兼容云存储"]
```

PostgreSQL 承载渠道、模型版本、客户端密钥、任务状态机与上下游 HTTP 诊断快照；Redis 负责跨节点实时并发许可计数与同步请求数据中转；图片产物与业务元数据解耦存储。详见 [系统架构](./docs/architecture.md) 与 [执行模型](./docs/execution.md)。

## API

客户端调用支持按协议习惯携带鉴权头（OpenAI / M2A / 异步任务使用 `Authorization: Bearer <client-key>`，Gemini 原生支持 `x-goog-api-key: <client-key>`）：

| 接口                                                 | 方法         | 说明                                                                 |
| :--------------------------------------------------- | :----------- | :------------------------------------------------------------------- |
| `/v1/models`                                         | `GET`        | 返回当前 Client Key 被授权访问的公开模型目录                         |
| `/v1/images/generations`                             | `POST`       | 文生图与 M2A 扩展参考图入口，支持同步 JSON、流式 SSE、比例与档位映射 |
| `/v1/images/edits`                                   | `POST`       | 支持 `multipart/form-data` 或 JSON（远程 URL、Base64、多参考图、蒙版）|
| `/v1/images/variations`                              | `POST`       | OpenAI Images 图片变体兼容入口                                       |
| `/v1beta/models/{model}:generateContent`             | `POST`       | Google Gemini 原生文生图与多模态参考图编辑入口                       |
| `/v1beta/models/{model}:streamGenerateContent`       | `POST`       | Google Gemini 流式图片生成入口（`?alt=sse`）                         |
| `/v1/jobs`                                           | `POST / GET` | M2A Async Jobs 异步任务提交、状态轮询、结果获取与取消                |
| `/protocols/{plugin}/...`                            | `POST / GET` | FLUX、Seedream、千问、Ideogram、Firefly 等厂商原生格式入口           |

<details>
<summary>OpenAI / M2A 文生图与流式示例</summary>

```bash
curl -sS http://127.0.0.1:8080/v1/images/generations \
  -H "Authorization: Bearer <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "极地冰川镜面湖上的几何玻璃艺术馆，漫天翡翠极光倒映水面",
    "n": 1,
    "size": "1536x1024",
    "response_format": "url"
  }'
```

开启 SSE 流式返回（`stream: true`）：

```bash
curl -N http://127.0.0.1:8080/v1/images/generations \
  -H "Authorization: Bearer <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "赛博朋克雨夜霓虹巷弄，电影级广角光影",
    "stream": true,
    "partial_images": 2
  }'
```

</details>

<details>
<summary>参考图编辑示例（支持 URL / Base64 / Multipart）</summary>

```bash
curl -sS http://127.0.0.1:8080/v1/images/edits \
  -H "Authorization: Bearer <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "保持主体构图不变，将背景光线改为鎏金落日海面",
    "image": "https://example.com/reference.jpg",
    "n": 1,
    "output_format": "webp"
  }'
```

</details>

<details>
<summary>Google Gemini 原生调用示例</summary>

```bash
curl -sS "http://127.0.0.1:8080/v1beta/models/gemini-3-pro-image-preview:generateContent" \
  -H "x-goog-api-key: <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "contents": [
      {
        "parts": [{"text": "绘制一幅古典植物学对称翡翠莲座几何图鉴插画"}]
      }
    ],
    "generationConfig": {
      "responseModalities": ["TEXT", "IMAGE"],
      "imageConfig": {"aspectRatio": "3:4"}
    }
  }'
```

</details>

各协议组合对参考图、蒙版、流式与尺寸参数的精确支持矩阵见 [协议兼容范围](./docs/protocol-compatibility.zh-CN.md)。

## 关键配置

启动所需的敏感凭据通过 `.env` 提供（由 `deploy/install.sh` 自动生成），运行期策略通过管理控制台「系统设置」实时维护并在约 5 秒内热生效：

| 配置                            | 默认值                           | 用途                                                                 |
| :------------------------------ | :------------------------------- | :------------------------------------------------------------------- |
| `MEDIA2API_OPERATOR_TOKEN`      | 安装脚本自动生成（必填）         | 管理控制台登录令牌与 `/operator/v1` 接口鉴权密钥                     |
| `POSTGRES_PASSWORD`             | 安装脚本自动生成（必填）         | Compose 内置 PostgreSQL 数据库密码                                   |
| `MEDIA2API_CLIENT_KEY_PEPPER`   | 安装脚本自动生成（必填）         | 下游 Client Key 哈希校验盐值（升级与迁移时须妥善备份）               |
| `MEDIA2API_PROVIDER_MASTER_KEY` | 安装脚本自动生成（必填）         | 上游渠道密钥、云存储密钥与全局代理的 AES-256-GCM 静态加密主密钥      |
| `API_PORT`                      | `8080`                           | 对外暴露的控制台与公共图片 API 监听端口                              |
| `MEDIA2API_IMAGE`               | `ghcr.io/yukkcat/media2api:latest` | 部署使用的容器镜像，可固定为具体版本标签                             |
| `同步等待超时 / 上游请求超时`   | `360 秒` / `300 秒`（控制台）    | 控制客户端同步生图最长等待窗口与单次请求上游渠道超时（前置反代需大于此值） |
| `失败自动重试 / 渠道异常冷却`   | 开启，最多 `2 次`（控制台）      | 触发指定状态码时优先切换其他可用渠道重试，并对异常渠道执行冷却隔离   |
| `图片保存策略 / 保留时间`       | 按需保存，`168 小时`（控制台）   | 控制本地磁盘或 S3 兼容存储的托管行为、签名 URL 有效期与到期自动清理  |

## 本地开发

```bash
# 1. 启动本地开发依赖（PostgreSQL 与 Redis）并初始化数据库
make init-db
make bootstrap

# 2. 启动 Go 全角色后端（默认监听 127.0.0.1:8080）
make run

# 3. 启动 React 19 + Vite 前端开发服务（默认 http://127.0.0.1:5173）
cd frontend
pnpm install
pnpm dev
```

详细开发调优、代码生成与集成测试说明见 [本地开发指南](./docs/local-development.zh-CN.md)。

## 文档

| 文档                                                         | 内容                                                     |
| :----------------------------------------------------------- | :------------------------------------------------------- |
| [文档总览](./docs/README.md)                                 | 全部架构、协议、运维与开发维护文档索引                   |
| [部署与运维](./docs/deployment.md)                           | 一键脚本、Docker Compose、在线更新、版本回滚与数据备份   |
| [协议兼容范围](./docs/protocol-compatibility.zh-CN.md)       | 各入站与出站协议在生图、编辑、蒙版、流式与参数上的兼容表 |
| [渠道与模型工作流](./docs/channel-model-workflow.zh-CN.md)   | 渠道创建、公开模型映射、优先级分层、分流权重与并发策略   |
| [协议转换与图片交付](./docs/protocol-translation.md)         | 请求归一化、上游调用及 URL / Base64 / S3 交付决策逻辑    |
| [协议插件开发](./docs/plugins.md)                            | 声明式 JSON 协议插件包、插件源索引与可信 Go 适配器扩展   |
| [SDK 与示例](./docs/sdk.md)                                  | Go 契约 SDK 与示例客户端/服务端接入说明                  |

文档与实现细节存在差异时，以当前代码、自动化测试与 OpenAPI 契约为准。

## 相关开源生态

| 项目 | 简介 |
| :--- | :--- |
| [Klong Studio（小恐龙工作台）](https://github.com/yukkcat/klong-studio) | 多智能体对话（Codex / Claude Code / Antigravity）+ AI 生图 + AI 视频 + 提示词库一体化工作台 |
| [Gemini Business2API](https://github.com/yukkcat/gemini-business2api) | Gemini Business 转 OpenAI 兼容多模态 API 网关，支持多号池负载均衡与管理后台 |
| [ChatGPT2API](https://github.com/yukkcat/chatgpt2api) | ChatGPT 纯协议逆向 OpenAI 兼容网关，支持 GPT-Image-2、批量出图与号池调度 |
| [Image Prompt Registry](https://github.com/yukkcat/image-prompts) | 多来源标准化 AI 绘画提示词库与静态 JSON 数据源 |

## 许可证

本项目以 [GNU Affero General Public License v3.0](./LICENSE)（`AGPL-3.0-only`）发布。修改后通过网络对外提供服务时，须按协议要求向服务用户开放对应源代码。第三方组件许可声明见 [NOTICE](./NOTICE)。

## 本项目贡献者

<a href="https://github.com/yukkcat/media2api/graphs/contributors">
  <img alt="Media2API Contributors" src="https://contrib.rocks/image?repo=yukkcat/media2api" />
</a>

## 联系我们

- 💬 点击链接加入群聊【Media2api 交流群】：[1103851046](https://qm.qq.com/q/utPsiwfA3K)
- 问题反馈与功能建议：[GitHub Issues](https://github.com/yukkcat/media2api/issues)
