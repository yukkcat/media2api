-- name: ResolveProviderInputArtifact :one
SELECT
    artifact.id,
    artifact.tenant_id,
    artifact.kind,
    artifact.content_status,
    artifact.retention_status,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.expires_at
FROM job_input_artifacts AS link
JOIN artifacts AS artifact
  ON artifact.tenant_id = link.tenant_id
 AND artifact.id = link.artifact_id
WHERE link.tenant_id = sqlc.arg(tenant_id)
  AND link.job_id = sqlc.arg(job_id)
  AND link.artifact_id = sqlc.arg(artifact_id)
  AND artifact.kind = 'INPUT'
  AND (artifact.expires_at IS NULL OR artifact.expires_at > CURRENT_TIMESTAMP)
FOR SHARE OF artifact, link;
