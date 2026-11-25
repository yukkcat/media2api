-- name: GetArtifactCompletionHandoff :one
SELECT
    tenant_id,
    job_id,
    attempt_id,
    status,
    version,
    document,
    created_at,
    updated_at
FROM artifact_completion_handoffs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND attempt_id = sqlc.arg(attempt_id);

-- name: GetActiveArtifactCompletionHandoff :one
SELECT
    tenant_id,
    job_id,
    attempt_id,
    status,
    version,
    document,
    created_at,
    updated_at
FROM artifact_completion_handoffs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND status IN ('STAGING', 'READY')
ORDER BY updated_at DESC, attempt_id DESC
LIMIT 1;

-- name: LockArtifactCompletionHandoff :one
SELECT
    tenant_id,
    job_id,
    attempt_id,
    status,
    version,
    document,
    created_at,
    updated_at
FROM artifact_completion_handoffs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND attempt_id = sqlc.arg(attempt_id)
FOR UPDATE;

-- name: InsertArtifactCompletionHandoff :execrows
INSERT INTO artifact_completion_handoffs (
    tenant_id,
    job_id,
    attempt_id,
    status,
    version,
    document,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(attempt_id),
    sqlc.arg(status),
    sqlc.arg(version),
    sqlc.arg(document),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT (tenant_id, attempt_id) DO NOTHING;

-- name: UpdateArtifactCompletionHandoff :one
UPDATE artifact_completion_handoffs
SET status = sqlc.arg(status),
    version = version + 1,
    document = sqlc.arg(document),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND attempt_id = sqlc.arg(attempt_id)
  AND version = sqlc.arg(expected_version)
  AND status IN ('STAGING', 'READY')
RETURNING
    tenant_id,
    job_id,
    attempt_id,
    status,
    version,
    document,
    created_at,
    updated_at;

-- name: MarkArtifactCompletionHandoffCommitted :execrows
UPDATE artifact_completion_handoffs
SET status = 'COMMITTED',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND attempt_id = sqlc.arg(attempt_id)
  AND status IN ('STAGING', 'READY');
