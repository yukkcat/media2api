-- name: InsertPreparedInputArtifact :exec
INSERT INTO artifacts (
    id,
    tenant_id,
    job_id,
    kind,
    content_status,
    retention_status,
    version,
    store,
    object_key,
    media_type,
    metadata,
    expires_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    'INPUT',
    'RESERVED',
    'RETAINED',
    1,
    sqlc.arg(store),
    sqlc.arg(object_key),
    sqlc.narg(media_type),
    '{"source":"URL_PREPARATION"}'::jsonb,
    sqlc.arg(expires_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
);

-- name: InsertInputArtifactPreparation :exec
INSERT INTO input_artifact_preparations (
    tenant_id,
    job_id,
    artifact_id,
    role,
    position,
    source_url,
    declared_media_type,
    status,
    attempt_count,
    next_attempt_at,
    version,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(artifact_id),
    sqlc.arg(role),
    sqlc.arg(position),
    sqlc.arg(source_url),
    sqlc.arg(declared_media_type),
    'PENDING',
    0,
    sqlc.arg(next_attempt_at),
    1,
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
);

-- name: LockInputArtifactPreparation :one
SELECT
    preparation.tenant_id,
    preparation.job_id,
    preparation.artifact_id,
    preparation.role,
    preparation.position,
    preparation.source_url,
    preparation.declared_media_type,
    preparation.status,
    preparation.attempt_count,
    preparation.next_attempt_at,
    preparation.lease_owner,
    preparation.lease_expires_at,
    preparation.last_error_code,
    preparation.last_error_message,
    preparation.version,
    preparation.created_at,
    preparation.updated_at,
    preparation.completed_at,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.content_status AS artifact_content_status,
    artifact.retention_status AS artifact_retention_status,
    artifact.version AS artifact_version,
    artifact.expires_at AS artifact_expires_at
FROM input_artifact_preparations AS preparation
JOIN artifacts AS artifact
  ON artifact.tenant_id = preparation.tenant_id
 AND artifact.id = preparation.artifact_id
 AND artifact.job_id = preparation.job_id
 AND artifact.kind = 'INPUT'
WHERE preparation.tenant_id = sqlc.arg(tenant_id)
  AND preparation.job_id = sqlc.arg(job_id)
  AND preparation.artifact_id = sqlc.arg(artifact_id)
  AND EXISTS (
      SELECT 1
      FROM job_input_artifacts AS link
      WHERE link.tenant_id = preparation.tenant_id
        AND link.job_id = preparation.job_id
        AND link.artifact_id = preparation.artifact_id
        AND link.role = preparation.role
        AND link.position = preparation.position
  )
FOR UPDATE OF preparation, artifact;

-- name: MarkInputArtifactPreparationRetry :execrows
UPDATE input_artifact_preparations
SET status = 'RETRY_WAIT',
    next_attempt_at = sqlc.arg(next_attempt_at),
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(last_error_code),
    last_error_message = sqlc.arg(last_error_message),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND artifact_id = sqlc.arg(artifact_id)
  AND status = 'FETCHING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactPreparationCompleted :execrows
UPDATE input_artifact_preparations
SET status = 'COMPLETED',
    source_url = 'https://redacted.invalid/',
    next_attempt_at = sqlc.arg(updated_at),
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = NULL,
    last_error_message = NULL,
    version = version + 1,
    completed_at = sqlc.arg(completed_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND artifact_id = sqlc.arg(artifact_id)
  AND status = 'FETCHING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactPreparationFailed :execrows
UPDATE input_artifact_preparations
SET status = 'FAILED',
    source_url = 'https://redacted.invalid/',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(last_error_code),
    last_error_message = sqlc.arg(last_error_message),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND artifact_id = sqlc.arg(artifact_id)
  AND status = 'FETCHING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND version = sqlc.arg(expected_version);

-- name: ClaimInputArtifactPreparation :one
WITH candidate AS (
    SELECT tenant_id, job_id, artifact_id, version
    FROM input_artifact_preparations
    WHERE input_artifact_preparations.tenant_id = sqlc.arg(tenant_id)
      AND input_artifact_preparations.job_id = sqlc.arg(job_id)
      AND (
          (
              status IN ('PENDING', 'RETRY_WAIT')
              AND next_attempt_at <= sqlc.arg(now)
          )
          OR (
              status = 'FETCHING'
              AND lease_expires_at IS NOT NULL
              AND lease_expires_at <= sqlc.arg(now)
          )
      )
    ORDER BY next_attempt_at, created_at, artifact_id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE input_artifact_preparations AS preparation
SET status = 'FETCHING',
    attempt_count = preparation.attempt_count + 1,
    lease_owner = sqlc.arg(lease_owner),
    lease_expires_at = sqlc.arg(lease_expires_at),
    last_error_code = NULL,
    last_error_message = NULL,
    version = preparation.version + 1,
    updated_at = sqlc.arg(now)
FROM candidate
WHERE preparation.tenant_id = candidate.tenant_id
  AND preparation.job_id = candidate.job_id
  AND preparation.artifact_id = candidate.artifact_id
  AND preparation.version = candidate.version
RETURNING preparation.tenant_id, preparation.job_id, preparation.artifact_id,
    preparation.role, preparation.position, preparation.source_url,
    preparation.declared_media_type, preparation.status,
    preparation.attempt_count, preparation.next_attempt_at,
    preparation.lease_owner, preparation.lease_expires_at,
    preparation.last_error_code, preparation.last_error_message,
    preparation.version, preparation.created_at, preparation.updated_at,
    preparation.completed_at;

-- name: NextInputArtifactPreparationAttempt :one
SELECT (CASE
    WHEN preparation.status = 'FETCHING' THEN preparation.lease_expires_at
    ELSE preparation.next_attempt_at
END)::timestamptz AS retry_at
FROM input_artifact_preparations AS preparation
JOIN jobs AS job
  ON job.tenant_id = preparation.tenant_id
 AND job.id = preparation.job_id
WHERE preparation.tenant_id = sqlc.arg(tenant_id)
  AND preparation.job_id = sqlc.arg(job_id)
  AND preparation.status IN ('PENDING', 'RETRY_WAIT', 'FETCHING')
  AND job.status = 'PREPARING_INPUTS'
ORDER BY retry_at NULLS FIRST, preparation.artifact_id
LIMIT 1;

-- name: CountIncompleteInputArtifactPreparations :one
SELECT count(*)
FROM input_artifact_preparations
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND status <> 'COMPLETED';

-- name: ListVerifiedJobInputArtifacts :many
SELECT link.role, link.position, link.artifact_id,
       COALESCE(artifact.media_type, '') AS media_type
FROM job_input_artifacts AS link
JOIN artifacts AS artifact
  ON artifact.tenant_id = link.tenant_id
 AND artifact.id = link.artifact_id
WHERE link.tenant_id = sqlc.arg(tenant_id)
  AND link.job_id = sqlc.arg(job_id)
  AND artifact.content_status = 'AVAILABLE'
  AND artifact.retention_status = 'RETAINED'
ORDER BY link.role, link.position;

-- name: LockPreparingJob :one
SELECT id, tenant_id, status, version, scheduling_domain_id, next_action_at,
       updated_at, request_id, canonical_request, client_protocol
FROM jobs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
FOR UPDATE;

-- name: UpdatePreparingJobCanonicalRequest :execrows
UPDATE jobs
SET canonical_request = sqlc.arg(canonical_request)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
  AND status = 'PREPARING_INPUTS'
  AND version = sqlc.arg(expected_version);

-- name: TransitionPreparingJobQueued :execrows
UPDATE jobs
SET status = 'QUEUED',
    version = version + 1,
    next_action_at = sqlc.arg(next_action_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
  AND status = 'PREPARING_INPUTS'
  AND version = sqlc.arg(expected_version);

-- name: InsertInputPreparationJobEvent :execrows
INSERT INTO job_events (
    id,
    tenant_id,
    job_id,
    job_version,
    type,
    payload,
    occurred_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(job_version),
    sqlc.arg(type),
    sqlc.arg(payload),
    sqlc.arg(occurred_at)
)
ON CONFLICT (tenant_id, job_id, job_version, type) DO NOTHING;
