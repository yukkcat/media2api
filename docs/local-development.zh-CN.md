# 本地开发

Media2API 的默认本地运行形态是一个 Go 进程：它同时提供公共 API、Operator API 和生产前端。PostgreSQL 与 Redis 仍作为依赖服务运行。Vite 只用于前端热更新，不是生产运行时。

## macOS/Linux

准备 Go 1.26、Node.js 22、pnpm 10 和 Docker Desktop，然后在项目根目录执行：

```bash
pnpm --dir frontend install --frozen-lockfile
bash .local-run/dev.sh restart
```

脚本会启动 PostgreSQL 和 Redis，编译 Go 应用，初始化数据库结构和默认租户，再启动：

- Go 应用：`http://127.0.0.1:8080`
- Vite 热更新前端：`http://127.0.0.1:5173`

生产构建的 Go 应用会直接从内嵌静态文件提供前端，因此只启动 Go 进程时仍可访问 `/`；本地开发使用 5173 是为了保留 React 热更新体验。Vite 的 `/v1`、`/v1beta`、`/protocols` 和 `/operator/v1` 请求都代理到 8080。

常用命令：

```bash
bash .local-run/dev.sh status
bash .local-run/dev.sh restart
bash .local-run/dev.sh stop
```

`restart` 会重新编译当前源码；数据库容器只停止和重新启动，不删除数据卷。Docker Desktop 未运行时，脚本会在启动容器阶段报错，不会误杀其他进程。

## Windows/WSL

也可以直接在 WSL 中运行同一套 Go、Node 和 Docker 命令。不要再分别启动 `operator` 8081、API 8080 和管理台 5173 的旧拓扑；Operator 已经挂在同一个应用地址：

```text
http://127.0.0.1:8080/operator/v1/...
```

前端开发时仍可在 `frontend/` 执行：

```bash
pnpm install --frozen-lockfile
pnpm dev
```

## 检查服务

```bash
curl -fsS http://127.0.0.1:8080/health/live
curl -fsS http://127.0.0.1:8080/health/ready
curl -fsS http://127.0.0.1:8080/version
```

Operator 请求需要 `.env` 中的 `MEDIA2API_OPERATOR_TOKEN`：

```bash
curl -H "Authorization: Bearer $MEDIA2API_OPERATOR_TOKEN" \
  http://127.0.0.1:8080/operator/v1/tenants
```

如果返回 `Request does not conform to the Operator API contract`，先确认 8080 的进程已经按当前源码重启。前端刷新不会重新编译 Go 的内嵌 OpenAPI 或路由。

## 数据库与存储

首次运行会执行 `init-db` 和 `bootstrap`。后续启动只会检查当前结构和读取现有数据，不需要保留额外的迁移脚本。默认图片存储是本地目录；MinIO、R2、阿里云 OSS、腾讯云 COS 等 S3 兼容存储在系统设置中单独配置。

## 验证

```bash
go test ./...
pnpm --dir frontend typecheck
pnpm --dir frontend build
python3 -m unittest discover -s deploy
docker compose config
```
