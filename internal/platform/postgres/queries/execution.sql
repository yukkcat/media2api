-- name: LockExecutionJob :one
SELECT
    id,
    tenant_id,
    client_key_id,
    client_protocol,
    public_model_id,
    model_revision_id,
    scheduling_domain_id,
    request_id,
    canonical_request,
    delivery,
    status,
    version,
    cancel_requested,
    retry_policy_frozen,
    retry_enabled,
    retry_limit,
    retry_status_codes,
    retry_route_preference,
    cooldown_enabled,
    cooldown_status_codes,
    cooldown_seconds,
    submit_count,
    partial_output_policy,
    expected_outputs,
    terminal_at,
    created_at,
    updated_at
FROM jobs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
FOR UPDATE;

-- name: GetExecutionJob :one
SELECT
    id,
    tenant_id,
    client_key_id,
    client_protocol,
    public_model_id,
    model_revision_id,
    scheduling_domain_id,
    request_id,
    canonical_request,
    delivery,
    status,
    version,
    cancel_requested,
    retry_policy_frozen,
    retry_enabled,
    retry_limit,
    retry_status_codes,
    retry_route_preference,
    cooldown_enabled,
    cooldown_status_codes,
    cooldown_seconds,
    submit_count,
    partial_output_policy,
    expected_outputs,
    terminal_at,
    created_at,
    updated_at
FROM jobs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id);

-- name: GetAttemptCreationRoutingContext :one
SELECT
    job.tenant_id,
    job.model_revision_id,
    job.scheduling_domain_id,
    job.request_id,
    job.canonical_request,
    job.status,
    COALESCE(latest_attempt.status, '') AS latest_attempt_status,
    latest_attempt.next_action_at AS latest_attempt_next_action_at
FROM jobs AS job
LEFT JOIN (
    SELECT attempt.status, attempt.next_action_at
    FROM attempts AS attempt
    WHERE attempt.tenant_id = sqlc.arg(tenant_id)
      AND attempt.job_id = sqlc.arg(job_id)
    ORDER BY attempt.sequence DESC
    LIMIT 1
) AS latest_attempt ON true
WHERE job.tenant_id = sqlc.arg(tenant_id)
  AND job.id = sqlc.arg(job_id)
  AND job.version = sqlc.arg(expected_job_version);

-- name: FreezeExecutionRetryPolicy :execrows
UPDATE jobs
SET retry_policy_frozen = true,
    retry_enabled = sqlc.arg(retry_enabled),
    retry_limit = sqlc.narg(retry_limit),
    retry_status_codes = sqlc.arg(retry_status_codes),
    retry_route_preference = sqlc.arg(retry_route_preference),
    cooldown_enabled = sqlc.arg(cooldown_enabled),
    cooldown_status_codes = sqlc.arg(cooldown_status_codes),
    cooldown_seconds = sqlc.arg(cooldown_seconds)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
  AND NOT retry_policy_frozen;

-- name: GetExecutionRetryPolicy :one
SELECT retry_enabled, retry_status_codes, retry_max_retries, retry_route_preference,
       cooldown_enabled, cooldown_status_codes, cooldown_seconds
FROM system_settings
WHERE id = 1;

-- name: ConsumeExecutionSubmitBudget :one
UPDATE jobs
SET submit_count = submit_count + 1
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
  AND retry_policy_frozen
  AND (retry_limit IS NULL OR submit_count <= retry_limit::bigint + sqlc.arg(completed_units)::bigint)
RETURNING submit_count;

-- name: GetLatestExecutionAttempt :one
SELECT
    id,
    tenant_id,
    job_id,
    sequence,
    status,
    version,
    channel_id,
    credential_id,
    protocol,
    upstream_model_id,
    adapter_revision,
    template_revision,
    max_channel_remote_operations,
    provider_idempotency_key,
    remote_operation_id,
    provider_request_id,
    failure,
    completion,
    next_action_at,
    submitted_at,
    terminal_at,
    created_at,
    updated_at,
    cancellation,
    remote_permits_released_at,
    remote_permit_release_lease_owner,
    remote_permit_release_lease_until,
    remote_permit_release_attempt_count,
    remote_permit_release_next_attempt_at,
    remote_permit_release_last_error_code,
    reconciliation_attempt_count,
    image_rule_snapshot,
    response_rule_snapshot
    , processing_policy_snapshot
FROM attempts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
ORDER BY sequence DESC
LIMIT 1;

-- name: GetExecutionAttempt :one
SELECT
    id,
    tenant_id,
    job_id,
    sequence,
    status,
    version,
    channel_id,
    credential_id,
    protocol,
    upstream_model_id,
    adapter_revision,
    template_revision,
    max_channel_remote_operations,
    provider_idempotency_key,
    remote_operation_id,
    provider_request_id,
    failure,
    completion,
    next_action_at,
    submitted_at,
    terminal_at,
    created_at,
    updated_at,
    cancellation,
    remote_permits_released_at,
    remote_permit_release_lease_owner,
    remote_permit_release_lease_until,
    remote_permit_release_attempt_count,
    remote_permit_release_next_attempt_at,
    remote_permit_release_last_error_code,
    reconciliation_attempt_count,
    image_rule_snapshot,
    response_rule_snapshot
    , processing_policy_snapshot
FROM attempts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND id = sqlc.arg(attempt_id);

-- name: ResolveProviderCredential :one
SELECT
    channel.id AS channel_id,
    channel.tenant_id AS channel_tenant_id,
    channel.protocol,
    channel.base_url,
    channel.status AS channel_status,
    credential.id AS credential_id,
    credential.tenant_id AS credential_tenant_id,
    credential.channel_id AS credential_channel_id,
    credential.secret_envelope,
    credential.key_version,
    credential.status AS credential_status
FROM channels AS channel
JOIN provider_credentials AS credential
  ON credential.tenant_id = channel.tenant_id
 AND credential.channel_id = channel.id
WHERE channel.tenant_id = sqlc.arg(tenant_id)
  AND channel.id = sqlc.arg(channel_id)
  AND credential.id = sqlc.arg(credential_id);

-- name: InsertExecutionAttempt :execrows
INSERT INTO attempts (
    id,
    tenant_id,
    job_id,
    sequence,
    status,
    version,
    channel_id,
    credential_id,
    protocol,
    upstream_model_id,
    adapter_revision,
    template_revision,
    max_channel_remote_operations,
    provider_idempotency_key,
    response_rule_snapshot,
    processing_policy_snapshot,
    image_rule_snapshot,
    next_action_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(sequence),
    sqlc.arg(status),
    sqlc.arg(version),
    sqlc.arg(channel_id),
    sqlc.arg(credential_id),
    sqlc.arg(protocol),
    sqlc.arg(upstream_model_id),
    sqlc.arg(adapter_revision),
    sqlc.arg(template_revision),
    sqlc.arg(max_channel_remote_operations),
    sqlc.arg(provider_idempotency_key),
    sqlc.arg(response_rule_snapshot),
    sqlc.arg(processing_policy_snapshot),
    sqlc.narg(image_rule_snapshot),
    sqlc.narg(next_action_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT (tenant_id, job_id, sequence) DO NOTHING;

-- name: TransitionExecutionJob :one
UPDATE jobs
SET status = sqlc.arg(next_status),
    version = version + 1,
    next_action_at = sqlc.narg(next_action_at),
    terminal_at = sqlc.narg(terminal_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
  AND version = sqlc.arg(expected_version)
  AND status = sqlc.arg(expected_status)
RETURNING status, version, next_action_at, terminal_at, updated_at;

-- name: TransitionExecutionAttempt :one
UPDATE attempts
SET status = sqlc.arg(next_status),
    version = version + 1,
    remote_operation_id = COALESCE(sqlc.narg(remote_operation_id), remote_operation_id),
    provider_request_id = COALESCE(sqlc.narg(provider_request_id), provider_request_id),
    failure = CASE
        WHEN sqlc.arg(clear_failure)::boolean THEN NULL
        ELSE COALESCE(sqlc.narg(failure), failure)
    END,
    completion = COALESCE(sqlc.narg(completion), completion),
    cancellation = COALESCE(sqlc.narg(cancellation), cancellation),
    reconciliation_attempt_count = reconciliation_attempt_count + sqlc.arg(reconciliation_attempt_increment),
    next_action_at = sqlc.narg(next_action_at),
    submitted_at = COALESCE(sqlc.narg(submitted_at), submitted_at),
    terminal_at = sqlc.narg(terminal_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND id = sqlc.arg(attempt_id)
  AND version = sqlc.arg(expected_version)
  AND status = sqlc.arg(expected_status)
RETURNING
    status,
    version,
    remote_operation_id,
    provider_request_id,
    failure,
    completion,
    cancellation,
    reconciliation_attempt_count,
    next_action_at,
    submitted_at,
    terminal_at,
    updated_at;

-- name: InsertExecutionAttemptEvent :exec
INSERT INTO attempt_events (
    id,
    tenant_id,
    job_id,
    attempt_id,
    attempt_version,
    type,
    payload,
    occurred_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(attempt_id),
    sqlc.arg(attempt_version),
    sqlc.arg(type),
    sqlc.arg(payload),
    sqlc.arg(occurred_at)
);

-- name: LinkExecutionOutputArtifact :execrows
INSERT INTO attempt_output_artifacts (
    tenant_id,
    job_id,
    attempt_id,
    artifact_id,
    position,
    created_at
) VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(attempt_id),
    sqlc.arg(artifact_id),
    sqlc.arg(position),
    sqlc.arg(created_at)
)
ON CONFLICT (tenant_id, attempt_id, position) DO NOTHING;
