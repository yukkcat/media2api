-- name: InsertInputArtifact :exec
INSERT INTO artifacts (
    id,
    tenant_id,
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
    'INPUT',
    'RESERVED',
    'RETAINED',
    1,
    sqlc.arg(store),
    sqlc.arg(object_key),
    sqlc.arg(media_type),
    '{"source":"INGRESS"}'::jsonb,
    sqlc.arg(expires_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
);

-- name: InsertArtifactIngressSession :execrows
INSERT INTO artifact_ingress_sessions (
    id,
    tenant_id,
    client_key_id,
    artifact_id,
    idempotency_scope,
    idempotency_key,
    fingerprint_version,
    payload_hash,
    status,
    encoding,
    media_kind,
    declared_media_type,
    staging_object_key,
    max_bytes,
    version,
    expires_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(client_key_id),
    sqlc.arg(artifact_id),
    sqlc.arg(idempotency_scope),
    sqlc.arg(idempotency_key),
    sqlc.arg(fingerprint_version),
    sqlc.arg(payload_hash),
    'OPEN',
    sqlc.arg(encoding),
    sqlc.arg(media_kind),
    sqlc.arg(declared_media_type),
    sqlc.arg(staging_object_key),
    sqlc.arg(max_bytes),
    1,
    sqlc.arg(expires_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT (tenant_id, client_key_id, idempotency_scope, idempotency_key) DO NOTHING;

-- name: GetArtifactIngressSession :one
SELECT
    session.id,
    session.tenant_id,
    session.client_key_id,
    session.artifact_id,
    session.idempotency_scope,
    session.idempotency_key,
    session.fingerprint_version,
    session.payload_hash,
    session.status,
    session.encoding,
    session.media_kind,
    session.declared_media_type,
    session.staging_object_key,
    session.max_bytes,
    session.version,
    session.error_code,
    session.expires_at,
    session.completed_at,
    session.created_at,
    session.updated_at,
    artifact.content_status AS artifact_status,
    artifact.version AS artifact_version,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.expires_at AS artifact_expires_at
FROM artifact_ingress_sessions AS session
JOIN artifacts AS artifact
  ON artifact.tenant_id = session.tenant_id
 AND artifact.id = session.artifact_id
WHERE session.tenant_id = sqlc.arg(tenant_id)
  AND session.client_key_id = sqlc.arg(client_key_id)
  AND session.id = sqlc.arg(session_id);

-- name: GetArtifactIngressSessionByIdempotency :one
SELECT
    session.id,
    session.tenant_id,
    session.client_key_id,
    session.artifact_id,
    session.idempotency_scope,
    session.idempotency_key,
    session.fingerprint_version,
    session.payload_hash,
    session.status,
    session.encoding,
    session.media_kind,
    session.declared_media_type,
    session.staging_object_key,
    session.max_bytes,
    session.version,
    session.error_code,
    session.expires_at,
    session.completed_at,
    session.created_at,
    session.updated_at,
    artifact.content_status AS artifact_status,
    artifact.version AS artifact_version,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.expires_at AS artifact_expires_at
FROM artifact_ingress_sessions AS session
JOIN artifacts AS artifact
  ON artifact.tenant_id = session.tenant_id
 AND artifact.id = session.artifact_id
WHERE session.tenant_id = sqlc.arg(tenant_id)
  AND session.client_key_id = sqlc.arg(client_key_id)
  AND session.idempotency_scope = sqlc.arg(idempotency_scope)
  AND session.idempotency_key = sqlc.arg(idempotency_key);

-- name: LockArtifactIngressSession :one
WITH locked_session AS MATERIALIZED (
    SELECT session_row.*
    FROM artifact_ingress_sessions AS session_row
    WHERE session_row.tenant_id = sqlc.arg(tenant_id)
      AND session_row.client_key_id = sqlc.arg(client_key_id)
      AND session_row.id = sqlc.arg(session_id)
    FOR UPDATE
)
SELECT
    session.id,
    session.tenant_id,
    session.client_key_id,
    session.artifact_id,
    session.idempotency_scope,
    session.idempotency_key,
    session.fingerprint_version,
    session.payload_hash,
    session.status,
    session.encoding,
    session.media_kind,
    session.declared_media_type,
    session.staging_object_key,
    session.max_bytes,
    session.version,
    session.error_code,
    session.expires_at,
    session.completed_at,
    session.created_at,
    session.updated_at,
    artifact.content_status AS artifact_status,
    artifact.version AS artifact_version,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.expires_at AS artifact_expires_at
FROM locked_session AS session
JOIN artifacts AS artifact
  ON artifact.tenant_id = session.tenant_id
 AND artifact.id = session.artifact_id
FOR UPDATE OF artifact;

-- name: StartInputArtifactTransfer :execrows
UPDATE artifacts
SET content_status = 'TRANSFERRING',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND kind = 'INPUT'
  AND retention_status = 'RETAINED'
  AND content_status = 'RESERVED'
  AND version = sqlc.arg(expected_version);

-- name: MarkArtifactIngressReceiving :execrows
UPDATE artifact_ingress_sessions
SET status = 'RECEIVING',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(session_id)
  AND status = 'OPEN'
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactVerifying :execrows
UPDATE artifacts
SET content_status = 'VERIFYING',
    size_bytes = sqlc.arg(size_bytes),
    checksum_sha256 = sqlc.arg(checksum_sha256),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND kind = 'INPUT'
  AND retention_status = 'RETAINED'
  AND content_status = 'TRANSFERRING'
  AND version = sqlc.arg(expected_version);

-- name: MarkArtifactIngressVerifying :execrows
UPDATE artifact_ingress_sessions
SET status = 'VERIFYING',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(session_id)
  AND status = 'RECEIVING'
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactAvailable :execrows
UPDATE artifacts
SET content_status = 'AVAILABLE',
    media_type = sqlc.arg(media_type),
    width = sqlc.arg(width),
    height = sqlc.arg(height),
    duration_millis = sqlc.arg(duration_millis),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND kind = 'INPUT'
  AND retention_status = 'RETAINED'
  AND content_status = 'VERIFYING'
  AND version = sqlc.arg(expected_version);

-- name: MarkArtifactIngressCompleted :execrows
UPDATE artifact_ingress_sessions
SET status = 'COMPLETED',
    version = version + 1,
    completed_at = sqlc.arg(completed_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(session_id)
  AND status = 'VERIFYING'
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactFailed :execrows
UPDATE artifacts
SET content_status = 'FAILED',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND kind = 'INPUT'
  AND retention_status = 'RETAINED'
  AND content_status = sqlc.arg(expected_status)
  AND content_status IN ('RESERVED', 'TRANSFERRING', 'VERIFYING')
  AND version = sqlc.arg(expected_version);

-- name: MarkArtifactIngressFailed :execrows
UPDATE artifact_ingress_sessions
SET status = 'FAILED',
    error_code = sqlc.arg(error_code),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(session_id)
  AND status = sqlc.arg(expected_status)
  AND status IN ('RECEIVING', 'VERIFYING')
  AND version = sqlc.arg(expected_version);

-- name: MarkInputArtifactExpired :execrows
UPDATE artifacts
SET content_status = 'FAILED',
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND kind = 'INPUT'
  AND retention_status = 'RETAINED'
  AND content_status = sqlc.arg(expected_status)
  AND content_status IN ('RESERVED', 'TRANSFERRING', 'VERIFYING')
  AND version = sqlc.arg(expected_version);

-- name: MarkArtifactIngressExpired :execrows
UPDATE artifact_ingress_sessions
SET status = 'EXPIRED',
    error_code = sqlc.arg(error_code),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(session_id)
  AND status = sqlc.arg(expected_status)
  AND status IN ('OPEN', 'RECEIVING', 'VERIFYING')
  AND version = sqlc.arg(expected_version);

-- name: InsertArtifactIngressEvent :exec
INSERT INTO artifact_ingress_events (
    id,
    tenant_id,
    session_id,
    artifact_id,
    session_version,
    artifact_version,
    type,
    payload,
    occurred_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(session_id),
    sqlc.arg(artifact_id),
    sqlc.arg(session_version),
    sqlc.arg(artifact_version),
    sqlc.arg(type),
    sqlc.arg(payload),
    sqlc.arg(occurred_at)
);
