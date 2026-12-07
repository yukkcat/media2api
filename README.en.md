<p align="center">
  <img src="frontend/public/favicon.svg" width="108" alt="Media2API logo" />
</p>

<h1 align="center">Media2API</h1>

<p align="center">A self-hosted cross-protocol image API gateway and operator console — connect an image provider once and share it across OpenAI Images, Gemini, async jobs, and native vendor APIs.</p>

<p align="center">
  <a href="./README.md">简体中文</a> &nbsp;|&nbsp; <strong>English</strong>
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
  &nbsp;|&nbsp; <a href="./CHANGELOG.md">Changelog</a>
  &nbsp;|&nbsp; <a href="./docs/protocol-compatibility.zh-CN.md">Protocol Matrix</a>
  &nbsp;|&nbsp; <a href="./docs/README.en.md">Documentation</a>
</p>

> [!WARNING]
> Media2API is currently in Release Candidate (RC) testing. Database schemas and data models may introduce breaking changes between pre-releases; always back up your configuration and data before upgrading.

## Capabilities

|       | Domain               | Highlights                                                                                                              |
| :---: | :------------------- | :---------------------------------------------------------------------------------------------------------------------- |
|  🔌   | Protocol Translation | Bidirectional translation across M2A OpenAI, OpenAI Images, Google Gemini, M2A Async Jobs, and 19 bundled vendor plugins |
|  🎨   | Generation & Editing | Text-to-image, SVG vector & multi-frame GIF generation, single/multi-reference edits, PNG masks, and Gemini PDF/video multimodal inputs |
|  🌊   | Streaming & Async    | OpenAI SSE (`partial_images` + completion frames), Gemini SSE streaming, and asynchronous job submission/polling        |
|  🔀   | Models & Routing     | Custom public model IDs mapped to heterogeneous upstream channels with priority tiers and weighted load balancing       |
|  🛡️   | Concurrency & HA     | Per-channel live concurrency permits (bounded or unlimited), automatic cross-channel failover retries, and cooldowns     |
|  📦   | Storage & Delivery   | Zero-copy passthrough when formats match; automatic URL/Base64 conversion, raster transcoding & CSP-sandboxed SVG hosting on local or S3 / R2 |
|  🧩   | Bundled Plugins      | Built-in packages for OpenAI, Gemini, Imagen, FLUX, Seedream, Jimeng, Qwen, Wan, Hunyuan, Zhipu, Ideogram, Recraft, Grok |
|  🔑   | Client Keys          | Fine-grained per-key protocol permissions, public model allowlists, instant enable/disable, and last-used tracking       |
|  📊   | Full-Chain Tracing   | Captures downstream payloads, normalized contracts, upstream retry attempts, token usage, and one-click Playground replay |
|  🖥️   | Operator Console     | Overview analytics, channels, models, plugins, playground, usage logs, model monitor, masonry media gallery, self-update |

## Console Showcase

<table width="100%">
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/1.png" alt="Overview Dashboard" />
      <br /><sub><strong>Overview</strong> — Live concurrency grid, success rate, and stacked hourly model trends</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/2.png" alt="Upstream Channels" />
      <br /><sub><strong>Upstream Channels</strong> — Multi-vendor pools, live permits, P50/P95 latency, and 24h status rails</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/3.png" alt="Model Management" />
      <br /><sub><strong>Model Management</strong> — Unified public model IDs with multi-channel primary/backup routing</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/7.png" alt="Model Monitor" />
      <br /><sub><strong>Model Monitor</strong> — 24-hour discrete health segments and attention alerts per model</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/4.png" alt="Usage Logs" />
      <br /><sub><strong>Usage Logs</strong> — Stream/Non-stream badges, delivery modes, thumbnails, and HTTP status codes</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/5.png" alt="Failover Request Detail" />
      <br /><sub><strong>Request Inspection</strong> — Automatic 429 cross-channel failover timeline and payload audit</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/images/6.png" alt="Media Gallery" />
      <br /><sub><strong>Media Gallery</strong> — Responsive masonry waterfall gallery, preview, download, and retention</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/images/8.png" alt="System Settings" />
      <br /><sub><strong>System Settings</strong> — Default protocol policies, media conversion, timeouts, and S3 profiles</sub>
    </td>
  </tr>
</table>

## Quick Deployment

Requires Git, Bash, OpenSSL, Docker Engine, and Docker Compose v2 with `docker compose up --wait`. Go, Node.js, and pnpm are not required on the host.

### One-Command Install

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/main/deploy/install.sh \
  | bash -s -- install --install-dir "$HOME/media2api"
```

Pin a specific release tag (e.g., `v0.1.0-rc.16`):

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/v0.1.0-rc.16/deploy/install.sh \
  | bash -s -- install --install-dir "$HOME/media2api" --ref v0.1.0-rc.16
```

### Repository Clone & Docker Compose

```bash
git clone https://github.com/yukkcat/media2api.git
cd media2api
bash deploy/install.sh install
```

| Entrypoint             | Default URL                                    |
| :--------------------- | :--------------------------------------------- |
| Operator Console       | `http://127.0.0.1:8080`                        |
| OpenAI / M2A API       | `http://127.0.0.1:8080/v1`                     |
| Google Gemini API      | `http://127.0.0.1:8080/v1beta`                 |
| Unified Async Jobs API | `http://127.0.0.1:8080/v1/jobs`                |
| Vendor Native Routes   | `http://127.0.0.1:8080/protocols/{plugin}/...` |

Sign in to the console using `MEDIA2API_OPERATOR_TOKEN` generated in `.env`. See the [Deployment Guide](./docs/deployment.md) for upgrades, backups, and manual Compose configuration.

## Architecture

```mermaid
flowchart LR
  Clients["Downstream Apps<br/>OpenAI / M2A / Gemini / Async"] --> Inbound["Inbound Adapters & Image Validation"]
  Admin["Operator"] --> Console["React Operator Console"]
  Console --> OperatorAPI["/operator/v1 Admin API"]
  Inbound --> Contract["Shared Image Contract"]
  Contract --> Scheduler["Priority-Weight Router & Permit Scheduler"]
  Scheduler --> Outbound["Outbound Provider Plugins<br/>OpenAI / Gemini / FLUX / Seedream / Qwen"]
  Outbound --> Delivery["On-Demand Transcoding & Delivery<br/>Direct URL / Local / S3 R2 / Base64"]
  OperatorAPI --> PG["PostgreSQL<br/>Config / Job State / HTTP Audits"]
  Scheduler --> PG
  Scheduler --> Redis["Redis<br/>Live Permits / Sync Stream Relay"]
  Delivery --> Store["Local Object Store / S3 Cloud Storage"]
```

## API

| Endpoint                                       | Method       | Description                                                               |
| :--------------------------------------------- | :----------- | :------------------------------------------------------------------------ |
| `/v1/models`                                   | `GET`        | List public models authorized for the current Client Key                  |
| `/v1/images/generations`                       | `POST`       | Text-to-image & M2A reference generation (JSON or streaming SSE)          |
| `/v1/images/edits`                             | `POST`       | Image editing via `multipart/form-data` or JSON (URL, Base64, masks)      |
| `/v1/images/variations`                        | `POST`       | OpenAI Images variations endpoint                                         |
| `/v1beta/models/{model}:generateContent`       | `POST`       | Google Gemini native image generation and multimodal editing              |
| `/v1beta/models/{model}:streamGenerateContent` | `POST`       | Google Gemini streaming SSE image generation                              |
| `/v1/jobs`                                     | `POST / GET` | M2A Async Jobs submission, status polling, result retrieval, cancellation |
| `/protocols/{plugin}/...`                      | `POST / GET` | Native vendor routes for FLUX, Seedream, Qwen, Ideogram, Firefly, etc.    |

<details>
<summary>OpenAI / M2A Generation Example</summary>

```bash
curl -sS http://127.0.0.1:8080/v1/images/generations \
  -H "Authorization: Bearer <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "A geometric glass art pavilion on an arctic mirror lake under emerald aurora",
    "n": 1,
    "size": "1536x1024",
    "response_format": "url"
  }'
```

</details>

<details>
<summary>Google Gemini Native Example</summary>

```bash
curl -sS "http://127.0.0.1:8080/v1beta/models/gemini-3-pro-image-preview:generateContent" \
  -H "x-goog-api-key: <client-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "contents": [{"parts": [{"text": "Draw a botanical geometric mandala on warm parchment"}]}],
    "generationConfig": {"responseModalities": ["TEXT", "IMAGE"]}
  }'
```

</details>

## Key Configuration

| Setting                         | Default                          | Purpose                                                                 |
| :------------------------------ | :------------------------------- | :---------------------------------------------------------------------- |
| `MEDIA2API_OPERATOR_TOKEN`      | Auto-generated (required)        | Operator Console login token and `/operator/v1` bearer secret           |
| `POSTGRES_PASSWORD`             | Auto-generated (required)        | Password for the Compose PostgreSQL service                             |
| `MEDIA2API_CLIENT_KEY_PEPPER`   | Auto-generated (required)        | Secret pepper for hashing Client Keys (back up before migrating)        |
| `MEDIA2API_PROVIDER_MASTER_KEY` | Auto-generated (required)        | AES-256-GCM master key sealing upstream, S3, and proxy secrets          |
| `API_PORT`                      | `8080`                           | Host port serving the Console and public image APIs                     |
| `MEDIA2API_IMAGE`               | `ghcr.io/yukkcat/media2api:latest` | Container image tag used by Docker Compose                            |

## Local Development

```bash
make init-db
make bootstrap
make run

# Frontend dev server (http://127.0.0.1:5173)
cd frontend && pnpm install && pnpm dev
```

## Documentation

| Document                                                   | Contents                                                             |
| :--------------------------------------------------------- | :------------------------------------------------------------------- |
| [Documentation Index](./docs/README.en.md)                 | Entry point for architecture, protocol, and operations guides        |
| [Deployment & Operations](./docs/deployment.md)            | Installer script, Docker Compose, self-update, rollback, and backups |
| [Protocol Compatibility](./docs/protocol-compatibility.zh-CN.md) | Supported operations, reference images, masks, and streaming   |
| [Channels & Model Routing](./docs/channel-model-workflow.zh-CN.md) | Priorities, weights, concurrency limits, and model mapping     |
| [Protocol Translation](./docs/protocol-translation.md)     | Request normalization and URL / Base64 / S3 delivery policies        |
| [Plugins & SDK](./docs/plugins.md)                         | Declarative JSON protocol packages and trusted Go adapters           |

## Related Open-Source Ecosystem

| Project | Description |
| :--- | :--- |
| [Klong Studio](https://github.com/yukkcat/klong-studio) | All-in-one open-source AI workspace combining multi-agent chat (Codex / Claude Code / Antigravity), image/video studio, and prompt gallery |
| [Gemini Business2API](https://github.com/yukkcat/gemini-business2api) | OpenAI-compatible multimodal API gateway for Gemini Business with multi-account load balancing |
| [ChatGPT2API](https://github.com/yukkcat/chatgpt2api) | OpenAI-compatible protocol gateway supporting GPT-Image-2, batch image generation/editing, and account pool management |
| [Image Prompt Registry](https://github.com/yukkcat/image-prompts) | Normalized multi-source AI image prompt registry published as validated static JSON |

## License

Licensed under the [GNU Affero General Public License v3.0](./LICENSE) (`AGPL-3.0-only`). Third-party notices are available in [NOTICE](./NOTICE).

## Contributors

<a href="https://github.com/yukkcat/media2api/graphs/contributors">
  <img alt="Media2API Contributors" src="https://contrib.rocks/image?repo=yukkcat/media2api" />
</a>

## Contact Us

- 💬 Join QQ Group 【Media2api 交流群】: [1103851046](https://qm.qq.com/q/utPsiwfA3K)
- Bug Reports & Feature Requests: [GitHub Issues](https://github.com/yukkcat/media2api/issues)
