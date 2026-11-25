-- name: GetClientJob :one
SELECT
    j.id,
    j.tenant_id,
    j.client_key_id,
    j.client_protocol,
    j.client_adapter_revision,
    COALESCE(j.client_template_revision, '') AS client_template_revision,
    j.model_revision_id,
    j.scheduling_domain_id,
    j.request_id,
    j.canonical_request,
    j.delivery,
    j.webhook,
    j.metadata,
    j.status,
    j.version,
    j.cancel_requested,
    j.partial_output_policy,
    j.expected_outputs,
    COALESCE(latest_attempt.status, '') AS attempt_status,
    latest_attempt.failure AS attempt_failure,
    latest_attempt.completion AS attempt_completion,
    latest_attempt.processing_policy_snapshot,
    CAST((
        SELECT min(started.submitted_at)
        FROM attempts AS started
        WHERE started.tenant_id = j.tenant_id
          AND started.job_id = j.id
    ) AS timestamptz) AS started_at,
    j.terminal_at AS completed_at,
    j.created_at,
    j.updated_at
FROM jobs AS j
LEFT JOIN LATERAL (
    SELECT attempt.status, attempt.failure, attempt.completion, attempt.processing_policy_snapshot
    FROM attempts AS attempt
    WHERE attempt.tenant_id = j.tenant_id
      AND attempt.job_id = j.id
    ORDER BY attempt.sequence DESC
    LIMIT 1
) AS latest_attempt ON true
WHERE j.tenant_id = sqlc.arg(tenant_id)
  AND j.client_key_id = sqlc.arg(client_key_id)
  AND j.client_protocol = sqlc.arg(client_protocol)
  AND j.client_adapter_revision = sqlc.arg(client_adapter_revision)
  AND j.client_template_revision IS NOT DISTINCT FROM sqlc.narg(client_template_revision)::text
  AND j.id = sqlc.arg(job_id);

-- name: ListClientJobArtifacts :many
SELECT
    artifact.id,
    artifact.tenant_id,
    artifact.job_id,
    artifact.kind,
    artifact.content_status,
    artifact.retention_status,
    artifact.store,
    artifact.object_key,
    artifact.media_type,
    artifact.size_bytes,
    artifact.checksum_sha256,
    artifact.width,
    artifact.height,
    artifact.duration_millis,
    artifact.created_at,
    artifact.expires_at,
    link.position
FROM jobs AS j
JOIN LATERAL (
    SELECT attempt.id, attempt.processing_policy_snapshot->'media'->>'local_image_total' AS unit_total
    FROM attempts AS attempt
    WHERE attempt.tenant_id = j.tenant_id
      AND attempt.job_id = j.id
    ORDER BY attempt.sequence DESC
    LIMIT 1
) AS latest_attempt ON true
JOIN attempts AS output_attempt
  ON output_attempt.tenant_id = j.tenant_id AND output_attempt.job_id = j.id
 AND (output_attempt.id = latest_attempt.id OR
      (output_attempt.status = 'SUCCEEDED' AND
       output_attempt.processing_policy_snapshot->'media'->>'local_image_total' = latest_attempt.unit_total))
JOIN attempt_output_artifacts AS link
  ON link.tenant_id = j.tenant_id
 AND link.job_id = j.id
 AND link.attempt_id = output_attempt.id
JOIN artifacts AS artifact
  ON artifact.tenant_id = link.tenant_id
 AND artifact.id = link.artifact_id
WHERE j.tenant_id = sqlc.arg(tenant_id)
  AND j.client_key_id = sqlc.arg(client_key_id)
  AND j.client_protocol = sqlc.arg(client_protocol)
  AND j.client_adapter_revision = sqlc.arg(client_adapter_revision)
  AND j.client_template_revision IS NOT DISTINCT FROM sqlc.narg(client_template_revision)::text
  AND j.id = sqlc.arg(job_id)
ORDER BY output_attempt.sequence, link.position;
