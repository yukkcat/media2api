# 部署

Media2API 使用 Docker Engine 与 Compose v2。生产镜像只有一个应用容器：Go 同时提供公共 API、Operator API 和内嵌 React 前端。PostgreSQL、Redis 作为独立依赖服务保留。

拆分部署时，API 和 Worker 必须通过 `REDIS_URL` 连接同一个 Redis，以传递同步请求的临时图片结果。API 未配置 Redis 会在启动时报告错误；Compose 默认已配置。

## 安装

### 环境要求

- Bash、Git 和 OpenSSL；远程下载脚本还需要 curl。
- 已安装并启动 Docker Engine，以及支持 `docker compose up --wait` 的 Compose v2。
- 当前用户可以访问 Docker，并对安装目录的父目录有写入权限。

脚本使用已有的 Docker 环境，默认从 GHCR 拉取应用镜像；宿主机无需安装 Go、Node.js 或 pnpm。仅在显式设置 `--image ''` 时才从源码构建。
macOS 可使用 Docker Desktop，Windows 请在 WSL 中运行以下命令。

### 远程脚本安装

无需手动克隆仓库：

```bash
curl -fsSL https://raw.githubusercontent.com/yukkcat/media2api/main/deploy/install.sh \
  | bash -s -- install --install-dir "$HOME/media2api"
```

脚本会按所选 Git ref（默认 `main`）克隆到 `~/media2api` 并安装。首次安装时目标目录应不存在；已经安装
过的目录必须包含项目的 `compose.yaml`。SSH 终端中会提示选择应用端口、安装目录、Git
分支或版本标签，以及官方 GHCR 镜像、自定义镜像站地址或源码构建。直接回车使用方括号
中的默认值。自动化安装可加 `--non-interactive` 并通过参数提供选项。远程运行时省略
`--install-dir` 则使用 `/opt/media2api`。

### 从仓库安装

也可以手动克隆；在已有仓库中执行脚本时，默认使用脚本所在的项目目录：

```bash
git clone https://github.com/yukkcat/media2api.git
cd media2api
bash deploy/install.sh install
```

### 手动使用 Docker Compose

仓库根目录的 `compose.yaml` 默认拉取 `ghcr.io/yukkcat/media2api:latest`，并启动应用、PostgreSQL 和 Redis。数据库初始化与默认租户引导会自动运行；无需在服务器编译应用，也无需填写内部调优参数。

首次部署时，在服务器项目目录生成 `.env` 和随机密钥：

```bash
{
  printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 32)"
  printf 'MEDIA2API_OPERATOR_TOKEN=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
  printf 'MEDIA2API_CLIENT_KEY_PEPPER=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
  printf 'MEDIA2API_PROVIDER_MASTER_KEY=%s\n' "$(openssl rand -base64 32 | tr -d '\n')"
} > .env
chmod 600 .env
```

正常情况下，这四项不用手动编辑。Operator token 是首次登录令牌；Client Key pepper 和 Provider 主密钥需要备份，丢失后现有客户端密钥无法验证或渠道凭据无法解密。

GHCR 镜像公开可拉取，无需登录。启动服务：

```bash
docker compose pull
docker compose up -d --wait
```

当前 `latest` 指向 `v0.1.0-rc.3`；每次发布新版本都会更新。若要固定版本，在 `.env` 中设置 `MEDIA2API_IMAGE=ghcr.io/yukkcat/media2api:v0.1.0-rc.3`。

打开 `http://服务器地址:8080/`，用 `.env` 中的 `MEDIA2API_OPERATOR_TOKEN` 登录。查看服务和日志：

```bash
docker compose ps
docker compose logs -f api
```

`docker compose down` 会移除容器但保留数据库和本地图片卷；不要加 `-v`，否则会删除数据。`.env.example` 列出必需密钥和可选的镜像版本及端口配置。更简单的自动安装方式见上面的 `deploy/install.sh`。

### 启动与登录

首次安装会生成 `.env`、数据库密码、Operator token、Client Key pepper 和 Provider 加密密钥，初始化数据库与默认租户并等待服务健康。默认使用本地对象存储，不需要启动 MinIO。

| 入口 | 默认地址 |
| --- | --- |
| 应用与管理台 | `http://127.0.0.1:8080/` |
| 公共 API | `http://127.0.0.1:8080/v1/...` |
| Operator API | `http://127.0.0.1:8080/operator/v1/...` |

登录使用 `.env` 中的 `MEDIA2API_OPERATOR_TOKEN`。应用自身监听 8080，并直接提供页面、公共 API 与 Operator API。

## 管理命令

先进入安装目录。以下使用远程安装示例的目录；自行克隆时请换成实际仓库目录：

```bash
cd "$HOME/media2api"
bash deploy/install.sh status
bash deploy/install.sh logs --service api
bash deploy/install.sh stop
bash deploy/install.sh start
bash deploy/install.sh restart
bash deploy/install.sh update
```

`restart` 只重启现有镜像；`update` 拉取保存的 Git 分支或标签，并拉取 `.env` 指定的应用镜像
（默认 GHCR `latest`）后启动。`stop` 保留容器和数据卷，之后可用 `start`
恢复。脚本不会删除数据库或对象存储数据卷。测试阶段数据库结构和历史数据可能发生
破坏性变更，升级前请备份。

## 端口和版本

分支、端口和镜像配置仅用于 `install` / `update`；省略时保留 `.env` 中已保存的值：

| 参数 | 作用与首次安装默认值 |
| --- | --- |
| `--install-dir DIR` | 部署目录；仓库内执行使用脚本所在项目，远程执行使用 `/opt/media2api` |
| `--ref REF` | Git 分支或版本标签，默认 `main`；后续更新沿用此值 |
| `--port PORT` | 应用入口端口，默认 `8080` |
| `--image IMAGE` | 使用指定的镜像地址，也可填写镜像站；首次默认 `main` 使用 GHCR `latest`，版本标签使用对应版本镜像 |
| `--image ''` | 无终端交互时从源码构建；交互模式中将源码构建预选为默认项 |

`--install-dir` 也可用于其他管理命令，`--service NAME` 仅用于 `logs`。运行
`bash deploy/install.sh --help` 可查看完整帮助。加上 `--non-interactive` 可在有终端时也跳过
提问，所有值都从命令行参数、环境变量或现有 `.env` 读取。例如，在已有部署中修改入口端口：

```bash
bash deploy/install.sh update --port 8080
```

管理台、公共 API 和 Operator API 共用该端口。使用官方版本镜像时选择对应版本标签；
镜像站可填写其提供的完整地址：

```bash
bash deploy/install.sh update \
  --ref v0.1.0-rc.3 \
  --image ghcr.io/yukkcat/media2api:v0.1.0-rc.3
```

从 `main` 源码构建：

```bash
bash deploy/install.sh update --ref main --image ''
```

推送与 `VERSION` 一致的语义化版本标签时，Release workflow 会先运行代码验证，再发布镜像。同一镜像地址支持 Linux amd64 和 arm64；每次发布版本都会同时更新 `latest`。GitHub Release 同时提供包含前端的 `media2api_linux_amd64`、`media2api_linux_arm64` 和 `SHA256SUMS`，供管理台下载并校验。普通分支推送和 PR 不会启动工作流；在 Actions 手动选择普通分支只运行验证，选择 `v*` 标签则会发布。

## 数据库密码认证失败

如果 `init-db` 报 `password authentication failed`（`SQLSTATE 28P01`），表示应用使用的
数据库密码与 PostgreSQL 中保存的密码不一致。PostgreSQL 显示 `Healthy` 只代表服务可响应，
不验证应用密码。

Compose 固定使用 `media2api` 项目及其数据卷。删除或更换源码目录不会删除这些卷；重新安装
生成新的 `.env` 后，仍可能连接到上次部署的数据库。`POSTGRES_PASSWORD` 只在空数据目录
首次初始化时设置数据库密码，重建容器不会修改已有数据库角色的密码。

优先把原部署或备份中的 `.env` 恢复到当前安装目录，再执行
`bash deploy/install.sh start`。原 `.env` 同时包含 Client Key pepper 和渠道加密密钥；
只修复数据库密码不能恢复丢失的这两项密钥。

如果没有原 `.env`，且要保留数据库并改用当前生成的密码，可在当前安装目录执行以下命令。
此步骤适用于默认的 Compose PostgreSQL，本地 socket 认证需保持官方镜像的默认配置：

```bash
docker compose exec -T --user postgres postgres \
  sh -eu -c 'exec psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' <<'SQL'
\getenv db_user POSTGRES_USER
\getenv db_password POSTGRES_PASSWORD
ALTER ROLE :"db_user" WITH PASSWORD :'db_password';
SQL

bash deploy/install.sh start
```

命令通过容器内的本地连接，把数据库角色密码设置为当前 PostgreSQL 容器中的
`POSTGRES_PASSWORD`，不输出密码、不删除库表。认证通过后，如果仍启动失败，脚本会直接
显示服务日志；也可执行 `docker compose logs --no-color --tail=100 init-db postgres` 查看。

## 可选对象存储

默认配置写入本地目录。需要 S3 兼容存储时，在系统设置中添加一个存储配置并选择它作为交付目标；MinIO 仅用于本地或自托管 S3 测试：

```bash
docker compose --profile minio up -d minio-init
```

首次启用此配置会从 MinIO 官方 GitHub Releases 下载指定版本的服务端和客户端，校验 SHA-256 后构建本地依赖镜像。默认部署和应用镜像发布不包含这些镜像。

R2、阿里云 OSS、腾讯云 COS 以及 MinIO 都可以使用 S3 兼容配置，区别只在 endpoint、region、凭据和 path-style 设置。没有选择云存储时，不会启动或访问 MinIO。

## 更新和回滚

更新前备份 `.env`、PostgreSQL 数据卷和本地对象目录。不要更换 `MEDIA2API_CLIENT_KEY_PEPPER` 或 `MEDIA2API_PROVIDER_MASTER_KEY`，否则已有 Client Key 将无法通过验证，或渠道凭据无法解密。

### 管理台一键更新

支持此功能的版本可在管理台“版本与更新”中检查新版本，点击“一键更新”并确认。服务端会下载对应架构的官方发布文件，校验 SHA-256 与版本号，再用新程序只读检查当前数据库结构。检查通过后才停止当前服务并切换程序；重启期间页面会等待服务恢复。更新状态保存在磁盘，刷新页面后仍可查看。

数据库结构不兼容、下载或校验失败时，更新会停止，当前程序继续运行；新程序启动健康检查失败时，会恢复上一份程序并报告失败。此流程不迁移或清空数据库，也不保证不兼容版本之间可以回滚。重启有短暂服务中断，应在空闲时执行。

官方镜像通过监督进程运行服务，更新文件与状态默认保存在 `/data/updates`。该目录须可写、可执行并持久化；默认 Compose 的 `/data` 数据卷已满足持久化要求。更新使用 GitHub 官方发布文件，不需要挂载 Docker socket。自定义部署必须启用 `MEDIA2API_SELF_UPDATE_DIR` 并通过程序入口启动监督进程；不满足条件时，管理台会说明原因。每个应用实例应使用独立更新目录；多实例部署请通过部署系统协调升级。

**已有的 `v0.1.0-rc.1` 和 `v0.1.0-rc.2` 只支持检查版本。** 必须先用安装脚本或 Compose 手动更新到包含本功能的发布镜像，之后才能使用按钮。仅刷新旧版页面不会增加服务端更新能力。目标 Release 也必须包含上述二进制和校验文件。

管理台更新替换的是持久化目录中的应用程序，不会修改 Compose 配置或镜像标签。同一镜像重建容器会继续使用已更新的程序；更换为不同版本的镜像时，监督进程会改用该镜像内的程序。需要升级容器基础环境或部署配置时，仍使用安装脚本更新镜像。

### 手动更新与回滚

在安装目录运行 `bash deploy/install.sh update`，或按前面的示例指定版本及镜像。回滚时使用目标标签重新执行 `update`；若配置了发布镜像，也需要同步指定对应的 `--image`。测试阶段不保证旧数据库结构可被新旧版本双向读取；遇到结构不兼容应按目标版本说明恢复匹配的数据库备份。

若要强制运行镜像内的原始程序（包括回到管理台升级前使用的同一镜像版本），可在 `.env` 中设置 `MEDIA2API_SELF_UPDATE_DIR=`，再重建应用容器。该空值会关闭管理台更新功能并跳过持久化程序，已有更新文件仍保留；恢复原目录设置后会重新使用它们。要重新启用并以所选镜像重新开始，可改用新的持久化目录，例如 `MEDIA2API_SELF_UPDATE_DIR=/data/updates-reset`。
