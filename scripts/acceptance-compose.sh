#!/usr/bin/env bash
set -Eeuo pipefail

# Run the repeatable image acceptance probe against an isolated Compose
# topology.  This script is intentionally Linux-oriented (the same shell
# available on GitHub-hosted runners); it never uses a developer's default
# Compose project or volumes.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

for command_name in docker go curl jq python3 openssl; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "acceptance prerequisite missing: $command_name" >&2
    exit 2
  fi
done

if ! docker compose version >/dev/null 2>&1; then
  echo "acceptance prerequisite missing: docker compose" >&2
  exit 2
fi

pick_port() {
  python3 - <<'PY'
import socket

sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
sock.bind(("127.0.0.1", 0))
try:
    print(sock.getsockname()[1])
finally:
    sock.close()
PY
}

project_name="${MEDIA2API_ACCEPTANCE_PROJECT:-media2api-accept-${GITHUB_RUN_ID:-$(date +%s)-$$}}"
artifact_dir="${MEDIA2API_ACCEPTANCE_ARTIFACT_DIR:-${RUNNER_TEMP:-${TMPDIR:-/tmp}}/media2api-acceptance-${project_name}}"
mkdir -p "$artifact_dir"

api_port="${ACCEPTANCE_API_PORT:-$(pick_port)}"
fake_provider_port="${FAKE_PROVIDER_PORT:-$(pick_port)}"
postgres_port="${POSTGRES_PORT:-$(pick_port)}"
redis_port="${REDIS_PORT:-$(pick_port)}"
minio_api_port="${MINIO_API_PORT:-$(pick_port)}"
minio_console_port="${MINIO_CONSOLE_PORT:-$(pick_port)}"

postgres_db="${POSTGRES_DB:-media2api_acceptance}"
postgres_user="${POSTGRES_USER:-media2api}"
postgres_password="${POSTGRES_PASSWORD:-media2api_acceptance_only}"
minio_root_user="${MINIO_ROOT_USER:-media2api}"
minio_root_password="${MINIO_ROOT_PASSWORD:-media2api_dev_only}"
operator_token="${MEDIA2API_OPERATOR_TOKEN:-$(openssl rand -hex 32 2>/dev/null || date +%s%N)}"
client_key_pepper="${MEDIA2API_CLIENT_KEY_PEPPER:-$(openssl rand -base64 32 2>/dev/null || head -c 32 /dev/urandom | base64 | tr -d '\n')}"
provider_master_key_raw="${MEDIA2API_ACCEPTANCE_PROVIDER_KEY:-0123456789abcdef0123456789abcdef}"

if [[ "${#provider_master_key_raw}" -ne 32 ]]; then
  echo "MEDIA2API_ACCEPTANCE_PROVIDER_KEY must contain exactly 32 bytes" >&2
  exit 2
fi
provider_master_key="$(printf '%s' "$provider_master_key_raw" | base64 | tr -d '\n')"

export ACCEPTANCE_API_PORT="$api_port"
export FAKE_PROVIDER_PORT="$fake_provider_port"
export POSTGRES_PORT="$postgres_port"
export REDIS_PORT="$redis_port"
export MINIO_API_PORT="$minio_api_port"
export MINIO_CONSOLE_PORT="$minio_console_port"
export POSTGRES_DB="$postgres_db"
export POSTGRES_USER="$postgres_user"
export POSTGRES_PASSWORD="$postgres_password"
export MINIO_ROOT_USER="$minio_root_user"
export MINIO_ROOT_PASSWORD="$minio_root_password"
export MEDIA2API_OPERATOR_TOKEN="$operator_token"
export MEDIA2API_CLIENT_KEY_PEPPER="$client_key_pepper"
export MEDIA2API_PROVIDER_MASTER_KEY="$provider_master_key"
export OBJECT_STORE_PUBLIC_ENDPOINT="http://127.0.0.1:${minio_api_port}"
export MEDIA2API_FAKE_PROVIDER_PROCESSING_POLLS="${MEDIA2API_FAKE_PROVIDER_PROCESSING_POLLS:-1}"
export MEDIA2API_OBJECT_STORE_DRIVER="s3"
export OBJECT_STORE_ENDPOINT="http://minio:9000"
export OBJECT_STORE_BUCKET="${OBJECT_STORE_BUCKET:-media2api}"
export OBJECT_STORE_ACCESS_KEY="$minio_root_user"
export OBJECT_STORE_SECRET_KEY="$minio_root_password"
export OBJECT_STORE_PATH_STYLE="true"
# Keep the host-side URL separate.  Exporting it as DATABASE_URL would cause
# Compose to inject 127.0.0.1 into containers, where that address points back
# to the container instead of the PostgreSQL service.
unset DATABASE_URL REDIS_URL
seed_database_url="postgres://${postgres_user}:${postgres_password}@127.0.0.1:${postgres_port}/${postgres_db}?sslmode=disable"

# The operator's .env can point at live services; this project owns its dependencies.
compose=(docker compose --env-file /dev/null -f compose.yaml -f compose.build.yaml -f compose.acceptance.yaml -f compose.minio.yaml -f compose.acceptance-clean.yaml --profile acceptance --profile minio -p "$project_name")

run_with_log() {
  local log_file="$1"
  shift
  local status
  if "$@" >"$log_file" 2>&1; then
    return 0
  else
    status=$?
  fi
  echo "Command failed (exit $status): $*" >&2
  tail -n 120 "$log_file" >&2 || true
  return "$status"
}

cleanup() {
  status=$?
  set +e
  "${compose[@]}" ps >"$artifact_dir/compose-ps.txt" 2>&1
  "${compose[@]}" logs --no-color >"$artifact_dir/compose.log" 2>&1
  if [[ "$status" -ne 0 ]]; then
    echo "Recent Compose service logs:" >&2
    tail -n 120 "$artifact_dir/compose.log" >&2 || true
  fi
  if [[ "${MEDIA2API_ACCEPTANCE_KEEP_COMPOSE:-0}" != "1" ]]; then
    "${compose[@]}" down --volumes --remove-orphans --rmi local >"$artifact_dir/compose-down.log" 2>&1
  else
    echo "Compose project kept: $project_name" >&2
  fi
  echo "Acceptance artifacts: $artifact_dir" >&2
  exit "$status"
}
trap cleanup EXIT

wait_http() {
  local name="$1"
  local url="$2"
  local timeout_seconds="${3:-120}"
  local deadline=$((SECONDS + timeout_seconds))
  while (( SECONDS < deadline )); do
    if curl --fail --silent --show-error --max-time 5 "$url" >/dev/null 2>&1; then
      echo "ready: $name ($url)"
      return 0
    fi
    sleep 2
  done
  echo "timed out waiting for $name: $url" >&2
  return 1
}

echo "Starting isolated Compose project $project_name"
echo "Ports: api=$api_port fake=$fake_provider_port postgres=$postgres_port redis=$redis_port minio=$minio_api_port"

run_with_log "$artifact_dir/compose-build.log" "${compose[@]}" build --pull=false api fake-provider minio minio-init
run_with_log "$artifact_dir/minio-up.log" "${compose[@]}" up -d --wait minio
run_with_log "$artifact_dir/minio-init.log" "${compose[@]}" run --rm --no-deps minio-init
run_with_log "$artifact_dir/compose-up.log" "${compose[@]}" up -d api fake-provider

wait_http "fake provider" "http://127.0.0.1:${fake_provider_port}/health"
wait_http "api live" "http://127.0.0.1:${api_port}/health/live"
wait_http "api ready" "http://127.0.0.1:${api_port}/health/ready"
if ! curl --fail --silent --show-error --max-time 5 "http://127.0.0.1:${api_port}/" | grep -q 'id="root"'; then
  echo "application root did not return the embedded console shell" >&2
  exit 1
fi

echo "Bootstrapping an isolated tenant"
# The dedicated seed tool creates the model for the OpenAI-compatible
# acceptance request. The general load-test example intentionally exercises
# aspect-ratio negotiation and is not guaranteed to be lossless for OpenAI.
# Bootstrap creates only the tenant; the seed tool adds the test model and its
# single upstream credential. Zero means no pending cap.
"${compose[@]}" run --rm --no-deps api bootstrap \
  --profile acceptance-ci \
  --tenant-name "Acceptance Tenant" \
  >"$artifact_dir/bootstrap.json"

tenant_id="$(jq -er '.tenant_id' "$artifact_dir/bootstrap.json")"

echo "Installing the encrypted acceptance credential and trusted OpenAI route"
DATABASE_URL="$seed_database_url" MEDIA2API_PROVIDER_MASTER_KEY="$provider_master_key" \
  go run ./cmd/media2api-acceptance-seed \
  --database-url "$seed_database_url" \
  --tenant-id "$tenant_id" \
  --model-id image-pro \
  --base-url "http://fake-provider:8090/v1" \
  --master-key "$provider_master_key_raw" \
  >"$artifact_dir/seed.json"

public_model_resource_id="$(jq -er '.public_model_resource_id' "$artifact_dir/seed.json")"
echo "Creating an isolated Client Key through the Operator API"
client_key_response="$(curl --fail --silent --show-error \
  -H "Authorization: Bearer $operator_token" \
  -H 'Content-Type: application/json' \
  --data "$(jq -nc --arg model_id "$public_model_resource_id" '{allowed_public_model_ids: [$model_id]}')" \
  "http://127.0.0.1:${api_port}/operator/v1/tenants/${tenant_id}/client-keys")"
client_key="$(jq -er '.client_key' <<<"$client_key_response")"

# The provider keyring and route snapshot are loaded during process startup.
# Restarting the single application makes the acceptance boundary explicit
# and avoids depending on refresh timing.
run_with_log "$artifact_dir/compose-restart.log" "${compose[@]}" restart api
wait_http "api ready after seed" "http://127.0.0.1:${api_port}/health/ready"

echo "Running the 100-way independent-job and artifact acceptance probe"
MEDIA2API_ACCEPTANCE_TOKEN="$client_key" go run ./cmd/media2api-acceptance \
  --url "http://127.0.0.1:${api_port}/v1/jobs" \
  --provider-stats-url "http://127.0.0.1:${fake_provider_port}/stats" \
  --body-file "docs/examples/image-acceptance-job.json" \
  --requests "${MEDIA2API_ACCEPTANCE_REQUESTS:-100}" \
  --concurrency "${MEDIA2API_ACCEPTANCE_CONCURRENCY:-20}" \
  --request-timeout "${MEDIA2API_ACCEPTANCE_REQUEST_TIMEOUT:-30s}" \
  --poll-timeout "${MEDIA2API_ACCEPTANCE_POLL_TIMEOUT:-2m}" \
  --poll-interval "${MEDIA2API_ACCEPTANCE_POLL_INTERVAL:-250ms}" \
  --report json \
  >"$artifact_dir/acceptance.json"
cp "$artifact_dir/acceptance.json" ./output/media2api-acceptance-latest.json 2>/dev/null || true

if ! jq -e '
  (.planned_requests > 0) and
  (.accepted_jobs == .planned_requests) and
  (.provider_submit_delta == .planned_requests) and
  (.provider_poll_delta >= .planned_requests) and
  (.artifacts >= .planned_requests)
' "$artifact_dir/acceptance.json" >/dev/null; then
  echo "Acceptance report did not meet the required counts:" >&2
  jq '.' "$artifact_dir/acceptance.json" >&2 || true
  exit 1
fi

echo "Acceptance passed"
jq '{job_id, planned_requests, accepted_jobs, concurrency, provider_submit_delta, provider_poll_delta, artifacts, elapsed_ms}' "$artifact_dir/acceptance.json"
