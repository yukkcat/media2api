<h1 align="center">Media2API</h1>

<p align="center"><strong>Connect an image provider once and share it across apps that speak different APIs.</strong></p>

<p align="center">
  <img src="https://img.shields.io/badge/Stage-testing-D97706?style=flat-square" alt="Testing stage">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/Docker-Compose_v2-2496ED?style=flat-square&amp;logo=docker&amp;logoColor=white" alt="Docker Compose v2">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0--only-555?style=flat-square" alt="AGPL-3.0-only"></a>
</p>

<p align="center"><a href="README.md">简体中文</a> · <a href="README.en.md">English</a>　|　<a href="#quick-start">Quick start</a> · <a href="docs/protocol-compatibility.zh-CN.md">Protocol coverage</a> · <a href="docs/README.en.md">Documentation</a></p>

Media2API is a self-hosted image API gateway. Suppose you have one Gemini image provider and two apps: one uses OpenAI Images, the other uses Gemini. Give that provider a public model name and both apps can generate images through their existing APIs. Media2API translates the requests and returns the response each app expects. You can switch providers later without changing the apps’ endpoints or model name.

> [!WARNING]
> Media2API is in a testing phase. Database schemas and data models may change incompatibly or destructively, and historical records may not remain compatible. Back up important data before upgrading; test data is not guaranteed to be preserved.

## Core Features

- **Generate and edit images:** Apps send prompts or reference images through the API they already use. The gateway maps parameters supported by both protocols. See the [compatibility matrix](docs/protocol-compatibility.zh-CN.md) for editing, masks, and streaming support.
- **Route several channels under one model name:** Choose the model name your apps see, map it to one or more upstream models, and set channel priorities, weights within each priority, and concurrency limits.
- **Wait for an image or collect it later:** Apps can wait for a synchronous response or submit a job through M2A Async Jobs and use the job ID to check progress and fetch the result.
- **Store images on demand:** For non-streaming requests in on-demand mode, when the provider returns a URL, the client wants a URL, and no format conversion is needed, the gateway passes the link through without downloading or uploading the image. Images that need storage go to local disk by default or to an S3-compatible store. Clients that need Base64 can receive image data in their protocol’s response.

## Quick Start

Requirements: Git, Bash, OpenSSL, Docker Engine, and Docker Compose v2 with `docker compose up --wait` support. Go, Node.js, and pnpm are not required on the host.

```bash
git clone https://github.com/yukkcat/media2api.git
cd media2api
bash deploy/install.sh install
```

On first install, the installer asks for the application port, install directory, Git branch or tag, and whether to use the official GHCR image, a custom mirror, or a source build. Press Enter to accept each displayed default. It then creates configuration and secrets and starts Media2API, PostgreSQL, and Redis. The console and API are available at `http://127.0.0.1:8080` by default. The first login token is stored in `.env` as `MEDIA2API_OPERATOR_TOKEN`. See the [deployment guide](docs/deployment.md) for installation, updates, and backups.

Supported deployments can download, verify, and install updates from the console’s version panel, then wait for the service to restart. Incompatible database schemas stop the update before switching programs. Existing `v0.1.0-rc.1` / `rc.2` installations need one manual image update to a release containing this feature first; see [updates and rollback](docs/deployment.md#更新和回滚).

**One-command install:**

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/main/deploy/install.sh | bash -s -- install --install-dir "$HOME/media2api"
```

## Generate Your First Image

Complete these three steps in the console:

1. Add an upstream image channel and its credentials.
2. Create a public model and map it to a model on that channel.
3. Create a Client Key that allows the client protocols you need.

Both examples use the same channel. Replace `image-model` with the public model name you created and `<client-key>` with a key that allows both protocols.

**OpenAI Images**

```bash
curl -sS http://127.0.0.1:8080/v1/images/generations \
  -H 'Authorization: Bearer <client-key>' \
  -H 'Content-Type: application/json' \
  -d '{"model":"image-model","prompt":"A folded paper boat on deep blue water","n":1,"response_format":"url"}'
```

**Gemini**

```bash
curl -sS http://127.0.0.1:8080/v1beta/models/image-model:generateContent \
  -H 'x-goog-api-key: <client-key>' \
  -H 'Content-Type: application/json' \
  -d '{"contents":[{"parts":[{"text":"Draw a folded paper boat on deep blue water"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}'
```

With URL delivery, the OpenAI caller reads the image link from `data[0].url`. For an inline Gemini image, the caller reads the Base64 content from `inlineData.data` in `candidates[].content.parts[]`.

## Protocol Support

The [bundled protocols](plugins/bundled.json) cover OpenAI Images, Gemini, Grok, Qwen, Wan, Seedream, FLUX, and other provider formats, alongside the platform’s M2A OpenAI Images and M2A Async Jobs. Check the [compatibility matrix](docs/protocol-compatibility.zh-CN.md) for reference images, masks, or streaming on a specific route.

Protocols do not expose identical fields or capabilities. Optional fields that a target protocol cannot express may be omitted; requests that do not meet required conditions are rejected. Media2API focuses on image generation and implemented image-editing capabilities. It is not a general chat or video API and does not provide end-user accounts, balances, or billing.

## Extending Media2API

Adapters define how Media2API parses client requests, calls upstream channels, and returns results. Use bounded JSON templates for simple mappings, or trusted Go adapters compiled into the application for complex authentication, uploads, or transformations. The project does not dynamically execute arbitrary uploaded code. See the [plugin guide](docs/plugins.md) and [SDK](docs/sdk.md).

## Documentation

- [Deployment and operations](docs/deployment.md): installer, manual Docker Compose, environment variables, updates, and backups
- [Protocol coverage](docs/protocol-compatibility.zh-CN.md): supported endpoints, operations, fields, and limits
- [Channels and models](docs/channel-model-workflow.zh-CN.md): model mappings, priorities, weights, and concurrency
- [Protocol translation](docs/protocol-translation.md): client requests, upstream calls, and image delivery
- [Plugins and SDK](docs/plugins.md) · [Local development](docs/local-development.zh-CN.md)
- [API contracts](docs/api/) · [Full documentation index](docs/README.en.md)

Media2API is licensed under [AGPL-3.0-only](LICENSE). See [NOTICE](NOTICE) for third-party notices.
