-- name: InsertOutputArtifact :execrows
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
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    'OUTPUT',
    'RESERVED',
    'RETAINED',
    1,
    sqlc.arg(store),
    sqlc.arg(object_key),
    sqlc.arg(media_type),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT (id) DO NOTHING;

-- name: LockAttemptOutputArtifacts :many
SELECT
    artifact.id,
    artifact.tenant_id,
    artifact.job_id,
    link.attempt_id,
    link.position,
    artifact.kind,
    artifact.content_status,
    artifact.retention_status,
    artifact.version,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.metadata,
    artifact.expires_at,
    artifact.created_at,
    artifact.updated_at
FROM attempt_output_artifacts AS link
JOIN artifacts AS artifact
  ON artifact.tenant_id = link.tenant_id
 AND artifact.id = link.artifact_id
WHERE link.tenant_id = sqlc.arg(tenant_id)
  AND link.job_id = sqlc.arg(job_id)
  AND link.attempt_id = sqlc.arg(attempt_id)
ORDER BY link.position
FOR UPDATE OF artifact;

-- name: StartArtifactTransfer :one
UPDATE artifacts AS artifact
SET content_status = 'TRANSFERRING',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.id = sqlc.arg(artifact_id)
  AND artifact.job_id = sqlc.arg(job_id)
  AND artifact.version = sqlc.arg(expected_version)
  AND artifact.content_status = sqlc.arg(expected_status)
  AND artifact.kind = 'OUTPUT'
  AND artifact.retention_status = 'RETAINED'
  AND EXISTS (
      SELECT 1
      FROM attempt_output_artifacts AS link
      WHERE link.tenant_id = artifact.tenant_id
        AND link.job_id = artifact.job_id
        AND link.attempt_id = sqlc.arg(attempt_id)
        AND link.artifact_id = artifact.id
        AND link.position = sqlc.arg(position)
  )
RETURNING artifact.*;

-- name: ResolveReservedOutputArtifactMediaType :one
UPDATE artifacts AS artifact
SET media_type = sqlc.arg(media_type),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.job_id = sqlc.arg(job_id)
  AND artifact.id = sqlc.arg(artifact_id)
  AND artifact.version = sqlc.arg(expected_version)
  AND artifact.media_type = 'image/unknown'
  AND artifact.content_status = 'RESERVED'
  AND artifact.kind = 'OUTPUT'
  AND artifact.retention_status = 'RETAINED'
RETURNING artifact.*;

-- name: MarkArtifactVerifying :one
UPDATE artifacts AS artifact
SET content_status = 'VERIFYING',
    version = version + 1,
    size_bytes = sqlc.arg(size_bytes),
    checksum_sha256 = sqlc.arg(checksum_sha256),
    updated_at = sqlc.arg(updated_at)
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.id = sqlc.arg(artifact_id)
  AND artifact.job_id = sqlc.arg(job_id)
  AND artifact.version = sqlc.arg(expected_version)
  AND artifact.content_status = 'TRANSFERRING'
  AND artifact.kind = 'OUTPUT'
  AND artifact.retention_status = 'RETAINED'
  AND EXISTS (
      SELECT 1
      FROM attempt_output_artifacts AS link
      WHERE link.tenant_id = artifact.tenant_id
        AND link.job_id = artifact.job_id
        AND link.attempt_id = sqlc.arg(attempt_id)
        AND link.artifact_id = artifact.id
        AND link.position = sqlc.arg(position)
  )
RETURNING artifact.*;

-- name: MarkArtifactAvailable :one
UPDATE artifacts AS artifact
SET content_status = 'AVAILABLE',
    version = version + 1,
    media_type = sqlc.arg(media_type),
    width = sqlc.narg(width),
    height = sqlc.narg(height),
    duration_millis = sqlc.narg(duration_millis),
    expires_at = sqlc.narg(expires_at),
    updated_at = sqlc.arg(updated_at)
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.id = sqlc.arg(artifact_id)
  AND artifact.job_id = sqlc.arg(job_id)
  AND artifact.version = sqlc.arg(expected_version)
  AND artifact.content_status = 'VERIFYING'
  AND artifact.kind = 'OUTPUT'
  AND artifact.retention_status = 'RETAINED'
  AND EXISTS (
      SELECT 1
      FROM attempt_output_artifacts AS link
      WHERE link.tenant_id = artifact.tenant_id
        AND link.job_id = artifact.job_id
        AND link.attempt_id = sqlc.arg(attempt_id)
        AND link.artifact_id = artifact.id
        AND link.position = sqlc.arg(position)
  )
RETURNING artifact.*;

-- name: MarkArtifactFailed :one
UPDATE artifacts AS artifact
SET content_status = 'FAILED',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.id = sqlc.arg(artifact_id)
  AND artifact.job_id = sqlc.arg(job_id)
  AND artifact.version = sqlc.arg(expected_version)
  AND artifact.content_status = sqlc.arg(expected_status)
  AND artifact.content_status IN ('TRANSFERRING', 'VERIFYING')
  AND artifact.kind = 'OUTPUT'
  AND artifact.retention_status = 'RETAINED'
  AND EXISTS (
      SELECT 1
      FROM attempt_output_artifacts AS link
      WHERE link.tenant_id = artifact.tenant_id
        AND link.job_id = artifact.job_id
        AND link.attempt_id = sqlc.arg(attempt_id)
        AND link.artifact_id = artifact.id
        AND link.position = sqlc.arg(position)
  )
RETURNING artifact.*;

-- name: InsertArtifactEvent :exec
INSERT INTO artifact_events (
    id,
    tenant_id,
    job_id,
    attempt_id,
    artifact_id,
    artifact_version,
    type,
    payload,
    occurred_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(attempt_id),
    sqlc.arg(artifact_id),
    sqlc.arg(artifact_version),
    sqlc.arg(type),
    sqlc.arg(payload),
    sqlc.arg(occurred_at)
);
