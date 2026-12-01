#!/usr/bin/env bash
set -Eeuo pipefail

log() { printf '[media2api] %s\n' "$*"; }
die() { printf '[media2api] error: %s\n' "$*" >&2; exit 1; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "missing required command: $1"; }
valid_port() { [[ "$1" =~ ^[0-9]{1,5}$ ]] && (( 1 <= 10#$1 && 10#$1 <= 65535 )); }
has_tty() { ( : < /dev/tty ) > /dev/tty 2>/dev/null; }
prompt_value() {
  local label="$1" default="${2:-}" answer=""
  if [[ -n "$default" ]]; then
    printf '%s [%s]: ' "$label" "$default" > /dev/tty
  else
    printf '%s: ' "$label" > /dev/tty
  fi
  IFS= read -r answer < /dev/tty || true
  printf '%s' "${answer:-$default}"
}

usage() {
  cat <<'EOF'
Media2API Docker Compose installer

Usage: bash deploy/install.sh [action] [options]

Actions:
  install       Prepare .env, pull the application image, and start services (default).
  update        Fetch the saved Git ref, pull the application image, and recreate services.
  start         Start existing images and wait for healthy services.
  stop          Stop services, retaining configuration and data volumes.
  restart       Restart existing services and wait for health; does not rebuild.
  status        Show service status without changing configuration.
  logs          Follow logs; optionally select --service NAME.

Options:
  --install-dir DIR     Deployment directory (current checkout, or /opt/media2api).
  --ref REF             Git branch or version tag (saved for future updates).
  --port PORT           Media2API application port (first install: 8080).
  --image IMAGE         Image to pull; interactive installs offer GHCR, a
                        mirror/custom image, or a source build.
                        Pass --image '' to use a source build without a TTY;
                        in interactive mode it is the default choice.
  --service NAME        Service to inspect with logs.
  --non-interactive     Skip install/update prompts and use supplied or saved values.
  -h, --help            Show this help.

Configuration options apply to install/update only. Omitted values retain the
saved .env configuration. The frontend is embedded in the Media2API application
image. Git, Docker Compose v2 with --wait support,
and (on first install) OpenSSL are required. Data volumes are never deleted.
EOF
}

# Read data without executing the deployment's .env as shell code.
env_value() {
  [[ -f "$INSTALL_DIR/.env" ]] || return 0
  awk -F= -v key="$1" '$1 == key {sub(/^[^=]*=/, ""); sub(/\r$/, ""); print; exit}' "$INSTALL_DIR/.env"
}

env_has_key() {
  [[ -f "$INSTALL_DIR/.env" ]] && awk -F= -v key="$1" '$1 == key { found = 1; exit } END { exit !found }' "$INSTALL_DIR/.env"
}

set_env_value() {
  local key="$1" value="$2" temporary
  [[ "$(env_value "$key")" != "$value" ]] || return 0
  temporary="$(mktemp "$INSTALL_DIR/.env.tmp.XXXXXX")"
  awk -v key="$key" -v value="$value" '
    BEGIN { replaced = 0 }
    $0 ~ "^" key "=" { if (!replaced) print key "=" value; replaced = 1; next }
    { print }
    END { if (!replaced) print key "=" value }
  ' "$INSTALL_DIR/.env" >"$temporary"
  chmod 600 "$temporary"
  mv "$temporary" "$INSTALL_DIR/.env"
}

compose() {
  local compose_files=(-f compose.yaml)
  # An empty image is an explicit request to build from the checkout.
  if [[ -z "${MEDIA2API_IMAGE:-}" ]]; then compose_files+=(-f compose.build.yaml); fi
  docker compose --env-file .env "${compose_files[@]}" -p media2api "$@"
}

start_services() {
  if ! compose up -d --no-build --wait --wait-timeout 180; then
    compose ps --all >&2 || true
    log "startup failed; recent service logs:" >&2
    compose logs --no-color --tail=50 >&2 || true
    die "startup failed; check the logs above; see docs/deployment.md for database password recovery"
  fi
}

main() {
  local action=install log_service="" override=0 image_override=0
  local image_configured=0
  local interactive=1
  local use_interactive=0
  local ref="${MEDIA2API_REF:-}" image="${MEDIA2API_IMAGE:-}"
  local api_port="${MEDIA2API_API_PORT:-}" repo_url="${MEDIA2API_REPO_URL:-https://github.com/yukkcat/media2api.git}"
  local script_root="" ref_requested="${MEDIA2API_REF:-}"
  INSTALL_DIR="${MEDIA2API_INSTALL_DIR:-}"
  if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
    script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
    [[ -f "$script_root/compose.yaml" ]] || script_root=""
  fi
  INSTALL_DIR="${INSTALL_DIR:-${script_root:-/opt/media2api}}"

  while (($# > 0)); do
    case "$1" in
      install|update|start|stop|restart|status|logs) action="$1"; shift ;;
      --install-dir) (($# >= 2)) || die "$1 requires a value"; INSTALL_DIR="$2"; shift 2 ;;
      --ref|--branch|--tag) [[ $# -ge 2 && -n "$2" ]] || die "$1 requires a value"; ref="$2"; ref_requested="$2"; override=1; shift 2 ;;
      --image) (($# >= 2)) || die "$1 requires a value"; image="$2"; image_override=1; override=1; shift 2 ;;
      --port) [[ $# -ge 2 && -n "$2" ]] || die "$1 requires a value"; api_port="$2"; override=1; shift 2 ;;
      --service) (($# >= 2)) || die "$1 requires a value"; log_service="$2"; shift 2 ;;
      --non-interactive) interactive=0; shift ;;
      -h|--help) usage; return ;;
      *) die "unknown argument: $1" ;;
    esac
  done
  [[ -n "$INSTALL_DIR" ]] || die "deployment directory cannot be empty"
  [[ -z "$log_service" || "$action" == logs ]] || die "--service is only valid with logs"
  [[ -z "$log_service" || "$log_service" =~ ^[a-z][a-z0-9-]*$ ]] || die "invalid service name"
  if [[ "$action" != install && "$action" != update ]]; then
    ((override == 0)) || die "configuration options require install or update"
    ref=""; image=""; api_port=""
  fi
  if ((interactive != 0)) && [[ ( "$action" == install || "$action" == update ) ]] && has_tty; then
    INSTALL_DIR="$(prompt_value '安装目录' "$INSTALL_DIR")"
    if [[ "$INSTALL_DIR" == "~" || "$INSTALL_DIR" == "~/"* ]]; then
      INSTALL_DIR="$HOME${INSTALL_DIR#\~}"
    fi
    [[ -n "$INSTALL_DIR" ]] || die "deployment directory cannot be empty"
    use_interactive=1
  fi

  # Resolve saved defaults only after the user has selected the deployment directory.
  ref="${ref:-$(env_value MEDIA2API_INSTALL_REF)}"
  ref="${ref:-main}"
  api_port="${api_port:-$(env_value API_PORT)}"; api_port="${api_port:-8080}"
  if ((image_override == 0)); then
    if [[ -n "$image" ]] || env_has_key MEDIA2API_IMAGE; then image_configured=1; fi
    if [[ -z "$image" ]]; then image="$(env_value MEDIA2API_IMAGE)"; fi
  fi
  if ((image_override == 0 && image_configured == 0)) && [[ -z "$image" ]]; then
    if [[ "$ref" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][a-zA-Z0-9.-]+)?$ ]]; then
      image="ghcr.io/yukkcat/media2api:$ref"
    else
      image="ghcr.io/yukkcat/media2api:latest"
    fi
  fi

  if ((use_interactive != 0)); then
    api_port="$(prompt_value '应用端口' "$api_port")"
    local selected_ref="$ref"
    ref="$(prompt_value 'Git 分支或版本标签' "$ref")"
    if [[ "$ref" != "$selected_ref" ]]; then ref_requested="$ref"; fi
    [[ -n "$ref" ]] || die "Git ref cannot be empty"

    local image_choice default_image_choice=1
    if ((image_override != 0)); then
      if [[ -z "$image" ]]; then default_image_choice=3; else default_image_choice=2; fi
    elif ((image_configured != 0)); then
      if [[ -z "$image" ]]; then
        default_image_choice=3
      elif [[ "$image" != ghcr.io/yukkcat/media2api:* ]]; then
        default_image_choice=2
      fi
    else
      image=""
    fi
    printf '%s\n' '镜像来源：' '  1) 官方 GHCR 镜像（默认）' '  2) 自定义镜像 / 镜像站（填写完整镜像地址）' '  3) 从当前源码构建' > /dev/tty
    image_choice="$(prompt_value '请选择' "$default_image_choice")"
    case "$image_choice" in
      1) image_override=0; image_configured=0; image="" ;;
      2)
        [[ "$image" != ghcr.io/yukkcat/media2api:* ]] || image=""
        image="$(prompt_value '完整镜像地址（例如 mirror.example/ghcr.io/yukkcat/media2api:latest）' "$image")"
        [[ -n "$image" ]] || die "custom image reference cannot be empty"
        image_override=1
        override=1
        ;;
      3) image=""; image_override=1; override=1 ;;
      *) die "invalid image source selection" ;;
    esac
  fi
  if ((image_override == 0)) && [[ "$action" == install || "$action" == update ]]; then
    if ((image_configured == 0)) || [[ -n "$ref_requested" && "$image" == ghcr.io/yukkcat/media2api:* ]]; then
      if [[ "$ref" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][a-zA-Z0-9.-]+)?$ ]]; then
        image="ghcr.io/yukkcat/media2api:$ref"
      else
        image="ghcr.io/yukkcat/media2api:latest"
      fi
    fi
  fi
  valid_port "$api_port" || die "--port must be between 1 and 65535"
  [[ "$ref" =~ ^[a-zA-Z0-9][a-zA-Z0-9._/-]*$ ]] || die "invalid Git ref"
  if [[ -n "$image" && ( "$action" == install || "$action" == update ) ]]; then
    [[ "$image" =~ ^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$ ]] || die "invalid image reference"
  fi

  require_command docker
  docker compose version >/dev/null 2>&1 || die "Docker Compose v2 is required"
  docker info >/dev/null 2>&1 || die "Docker Desktop or the Docker daemon is not running"
  if [[ ! -d "$INSTALL_DIR" ]]; then
    [[ "$action" == install ]] || die "deployment directory does not exist: $INSTALL_DIR"
    require_command git
    mkdir -p "$(dirname "$INSTALL_DIR")"
    log "cloning $repo_url ($ref) into $INSTALL_DIR"
    git clone --depth 1 --branch "$ref" "$repo_url" "$INSTALL_DIR"
    ref_requested=""
  fi
  [[ -f "$INSTALL_DIR/compose.yaml" ]] || die "$INSTALL_DIR is not a Media2API deployment"
  cd "$INSTALL_DIR"
  INSTALL_DIR="$(pwd -P)"

  local key
  if [[ -f .env ]]; then
    if [[ "$action" == install || "$action" == update || "$action" == start || "$action" == restart ]]; then
      for key in MEDIA2API_OPERATOR_TOKEN MEDIA2API_CLIENT_KEY_PEPPER MEDIA2API_PROVIDER_MASTER_KEY; do
        [[ -n "$(env_value "$key")" ]] || die "$key is missing from .env; restore the original secret before starting"
      done
    fi
  else
    [[ "$action" == install ]] || die ".env is missing; restore the deployment configuration before $action"
    require_command openssl
    [[ -f .env.example ]] || die ".env.example is missing"
  fi

  if [[ "$action" == update || ( "$action" == install && -n "$ref_requested" ) ]]; then
    require_command git
    git rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "updating a ref requires a Git checkout"
    [[ -z "$(git status --porcelain --untracked-files=no)" ]] || die "checkout has local changes; commit or revert them before updating"
    log "updating source to $ref"
    git fetch --depth 1 origin "$ref"
    git checkout --detach FETCH_HEAD >/dev/null
  fi

  if [[ "$action" == install || "$action" == update ]]; then
    if [[ ! -f .env ]]; then
      local database_password operator_token client_pepper master_key
      database_password="$(openssl rand -hex 32)"
      operator_token="$(openssl rand -base64 32 | tr -d '\n')"
      client_pepper="$(openssl rand -base64 32 | tr -d '\n')"
      master_key="$(openssl rand -base64 32 | tr -d '\n')"
      (umask 077; cp .env.example .env)
      set_env_value POSTGRES_PASSWORD "$database_password"
      set_env_value MEDIA2API_OPERATOR_TOKEN "$operator_token"
      set_env_value MEDIA2API_CLIENT_KEY_PEPPER "$client_pepper"
      set_env_value MEDIA2API_PROVIDER_MASTER_KEY "$master_key"
      log "created .env with unique deployment credentials"
    fi
    set_env_value API_PORT "$api_port"
    set_env_value MEDIA2API_IMAGE "$image"
    set_env_value MEDIA2API_INSTALL_REF "$ref"
  fi

  # Use the resolved configuration even when the invoking shell exports these names.
  export API_PORT="$api_port" MEDIA2API_IMAGE="$image"
  case "$action" in
    install|update)
      if [[ -n "$image" ]]; then
        log "pulling application image $image"
        compose pull api
      else
        log "building the application image"
        compose build api
      fi
      start_services
      ;;
    start) start_services ;;
    stop) compose stop ;;
    restart) compose stop; start_services ;;
    status) compose ps ;;
    logs) if [[ -n "$log_service" ]]; then compose logs -f --tail=200 "$log_service"; else compose logs -f --tail=200; fi ;;
  esac
  if [[ "$action" == install || "$action" == update || "$action" == start || "$action" == restart ]]; then
    log "service healthy"
    log "console and API: http://127.0.0.1:$api_port"
    log "first login token: $INSTALL_DIR/.env (MEDIA2API_OPERATOR_TOKEN)"
    log "next: add a channel, map a public model, and create a Client Key"
    log "run 'bash deploy/install.sh status' from $INSTALL_DIR; see docs/deployment.md for other actions"
    log "for remote image URLs, set the platform media public address in System Settings > Storage"
  fi
}

# Parse the entire function before a Git update can replace this file.
main "$@"; exit
