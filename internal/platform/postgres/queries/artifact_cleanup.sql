-- name: DiscoverExpiredIngressStaging :many
SELECT
    session.tenant_id,
    artifact.store,
    session.staging_object_key AS object_key,
    'STAGING'::text AS object_kind,
    ''::text AS upload_id,
    ''::text AS artifact_id,
    'expired_ingress_staging'::text AS reason
FROM artifact_ingress_sessions AS session
JOIN artifacts AS artifact
  ON artifact.tenant_id = session.tenant_id
 AND artifact.id = session.artifact_id
WHERE session.status IN ('COMPLETED', 'FAILED', 'EXPIRED')
  AND session.expires_at <= sqlc.arg(eligible_before)
ORDER BY session.expires_at, session.id
LIMIT sqlc.arg(limit_count);

-- name: DiscoverExpiredInputPreparationStaging :many
SELECT
    preparation.tenant_id,
    artifact.store,
    (('tenants/' || preparation.tenant_id || '/input-preparation-staging/' ||
        preparation.job_id || '/' || preparation.artifact_id)::text) AS object_key,
    'STAGING'::text AS object_kind,
    ''::text AS upload_id,
    ''::text AS artifact_id,
    'expired_input_preparation_staging'::text AS reason
FROM input_artifact_preparations AS preparation
JOIN artifacts AS artifact
  ON artifact.tenant_id = preparation.tenant_id
 AND artifact.id = preparation.artifact_id
JOIN jobs AS job
  ON job.tenant_id = preparation.tenant_id
 AND job.id = preparation.job_id
WHERE preparation.status IN ('COMPLETED', 'FAILED', 'CANCELED')
  AND job.terminal_at IS NOT NULL
  AND preparation.updated_at <= sqlc.arg(eligible_before)
ORDER BY preparation.updated_at, preparation.artifact_id
LIMIT sqlc.arg(limit_count);

-- name: DiscoverTerminalCompletionStaging :many
WITH candidates AS (
    SELECT
        attempt.tenant_id,
        COALESCE(output.value->>'store', '')::text AS store,
        COALESCE(output.value->>'object_key', '')::text AS object_key,
        'STAGING'::text AS object_kind,
        ''::text AS upload_id,
        ''::text AS artifact_id,
        'terminal_provider_completion_staging'::text AS reason,
        attempt.updated_at AS discovered_at,
        attempt.id AS discovered_id
    FROM attempts AS attempt
    JOIN jobs AS job
      ON job.tenant_id = attempt.tenant_id
     AND job.id = attempt.job_id
    CROSS JOIN LATERAL jsonb_array_elements(
        CASE
            WHEN jsonb_typeof(attempt.completion->'staged_outputs') = 'array'
                THEN attempt.completion->'staged_outputs'
            ELSE '[]'::jsonb
        END
    ) AS output(value)
    WHERE attempt.terminal_at IS NOT NULL
      AND job.terminal_at IS NOT NULL
      AND attempt.completion IS NOT NULL
      AND attempt.updated_at <= sqlc.arg(eligible_before)
      AND btrim(COALESCE(output.value->>'store', '')) <> ''
      AND btrim(COALESCE(output.value->>'object_key', '')) <> ''
    UNION ALL
    SELECT
        handoff.tenant_id,
        COALESCE(output.value->>'store', '')::text AS store,
        COALESCE(output.value->>'staging_object_key', '')::text AS object_key,
        'STAGING'::text AS object_kind,
        ''::text AS upload_id,
        ''::text AS artifact_id,
        'terminal_provider_completion_handoff_staging'::text AS reason,
        handoff.updated_at AS discovered_at,
        handoff.attempt_id AS discovered_id
    FROM artifact_completion_handoffs AS handoff
    JOIN attempts AS attempt
      ON attempt.tenant_id = handoff.tenant_id
     AND attempt.job_id = handoff.job_id
     AND attempt.id = handoff.attempt_id
    JOIN jobs AS job
      ON job.tenant_id = handoff.tenant_id
     AND job.id = handoff.job_id
    CROSS JOIN LATERAL jsonb_array_elements(
        CASE
            WHEN jsonb_typeof(handoff.document->'outputs') = 'array'
                THEN handoff.document->'outputs'
            ELSE '[]'::jsonb
        END
    ) AS output(value)
    WHERE attempt.terminal_at IS NOT NULL
      AND job.terminal_at IS NOT NULL
      AND handoff.updated_at <= sqlc.arg(eligible_before)
      AND btrim(COALESCE(output.value->>'store', '')) <> ''
      AND btrim(COALESCE(output.value->>'staging_object_key', '')) <> ''
)
SELECT tenant_id, store, object_key, object_kind, upload_id, artifact_id, reason
FROM candidates
ORDER BY discovered_at, discovered_id, object_key
LIMIT sqlc.arg(limit_count);

-- name: DiscoverExpiredArtifacts :many
SELECT
    artifact.tenant_id,
    artifact.store,
    artifact.object_key,
    'ARTIFACT'::text AS object_kind,
    ''::text AS upload_id,
    artifact.id AS artifact_id,
    'expired_artifact'::text AS reason
FROM artifacts AS artifact
LEFT JOIN jobs AS job
  ON job.tenant_id = artifact.tenant_id
 AND job.id = artifact.job_id
WHERE artifact.retention_status IN ('RETAINED', 'DELETE_PENDING', 'DELETE_FAILED', 'DELETING')
  AND artifact.expires_at IS NOT NULL
  AND (
      (artifact.retention_status = 'DELETE_PENDING' AND artifact.expires_at <= clock_timestamp())
      OR artifact.expires_at <= sqlc.arg(eligible_before)
  )
  AND (
      (
          artifact.job_id IS NOT NULL
          AND job.terminal_at IS NOT NULL
      )
      OR (
          artifact.job_id IS NULL
          AND NOT EXISTS (
              SELECT 1
              FROM artifact_ingress_sessions AS session
              WHERE session.tenant_id = artifact.tenant_id
                AND session.artifact_id = artifact.id
                AND session.status IN ('OPEN', 'RECEIVING', 'VERIFYING')
          )
          AND NOT EXISTS (
              SELECT 1
              FROM input_artifact_preparations AS preparation
              WHERE preparation.tenant_id = artifact.tenant_id
                AND preparation.artifact_id = artifact.id
                AND preparation.status IN ('PENDING', 'FETCHING', 'RETRY_WAIT')
          )
      )
  )
ORDER BY artifact.expires_at, artifact.id
LIMIT sqlc.arg(limit_count);

-- name: InsertArtifactCleanupTask :exec
INSERT INTO artifact_cleanup_tasks (
    id,
    tenant_id,
    store,
    object_key,
    object_kind,
    upload_id,
    artifact_id,
    reason,
    status,
    attempt_count,
    next_attempt_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(store),
    sqlc.arg(object_key),
    sqlc.arg(object_kind),
    sqlc.narg(upload_id),
    sqlc.narg(artifact_id),
    sqlc.arg(reason),
    'PENDING',
    0,
    sqlc.arg(next_attempt_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT DO NOTHING;

-- name: ClaimArtifactCleanupTasks :many
WITH candidates AS (
    SELECT task.id
    FROM artifact_cleanup_tasks AS task
    WHERE (
        (
            task.status IN ('PENDING', 'DELETE_FAILED')
            AND task.next_attempt_at <= clock_timestamp()
        )
        OR (
            task.status = 'DELETING'
            AND task.lease_expires_at IS NOT NULL
            AND task.lease_expires_at <= clock_timestamp()
        )
    )
    AND task.store = sqlc.arg(store)
    AND (
        task.object_kind NOT IN ('STAGING', 'MULTIPART')
        OR (
            NOT EXISTS (
                SELECT 1
                FROM artifact_ingress_sessions AS session
                JOIN artifacts AS ingress_artifact
                  ON ingress_artifact.tenant_id = session.tenant_id
                 AND ingress_artifact.id = session.artifact_id
                WHERE session.tenant_id = task.tenant_id
                  AND session.staging_object_key = task.object_key
                  AND ingress_artifact.store = task.store
                  AND session.status IN ('OPEN', 'RECEIVING', 'VERIFYING')
            )
            AND NOT EXISTS (
                SELECT 1
                FROM input_artifact_preparations AS preparation
                JOIN artifacts AS preparation_artifact
                  ON preparation_artifact.tenant_id = preparation.tenant_id
                 AND preparation_artifact.id = preparation.artifact_id
                WHERE preparation.tenant_id = task.tenant_id
                  AND ('tenants/' || preparation.tenant_id || '/input-preparation-staging/' ||
                      preparation.job_id || '/' || preparation.artifact_id) = task.object_key
                  AND preparation_artifact.store = task.store
                  AND preparation.status IN ('PENDING', 'FETCHING', 'RETRY_WAIT')
            )
            AND NOT EXISTS (
                SELECT 1
                FROM attempts AS active_attempt
                WHERE active_attempt.tenant_id = task.tenant_id
                  AND active_attempt.terminal_at IS NULL
                  AND active_attempt.completion IS NOT NULL
                  AND EXISTS (
                      SELECT 1
                      FROM jsonb_array_elements(
                          CASE
                              WHEN jsonb_typeof(active_attempt.completion->'staged_outputs') = 'array'
                                  THEN active_attempt.completion->'staged_outputs'
                              ELSE '[]'::jsonb
                          END
                      ) AS output(value)
                      WHERE output.value->>'store' = task.store
                        AND output.value->>'object_key' = task.object_key
                  )
            )
            AND NOT EXISTS (
                SELECT 1
                FROM artifact_completion_handoffs AS active_handoff
                WHERE active_handoff.tenant_id = task.tenant_id
                  AND active_handoff.status IN ('STAGING', 'READY')
                  AND EXISTS (
                      SELECT 1
                      FROM jsonb_array_elements(
                          CASE
                              WHEN jsonb_typeof(active_handoff.document->'outputs') = 'array'
                                  THEN active_handoff.document->'outputs'
                              ELSE '[]'::jsonb
                          END
                      ) AS output(value)
                      WHERE output.value->>'store' = task.store
                        AND output.value->>'staging_object_key' = task.object_key
                  )
            )
        )
    )
    AND (
        task.object_kind <> 'ARTIFACT'
        OR NOT EXISTS (
            SELECT 1
            FROM artifacts AS missing_artifact
            WHERE missing_artifact.tenant_id = task.tenant_id
              AND missing_artifact.id = task.artifact_id
        )
        OR EXISTS (
            SELECT 1
            FROM artifacts AS artifact
            LEFT JOIN jobs AS job
              ON job.tenant_id = artifact.tenant_id
             AND job.id = artifact.job_id
            WHERE artifact.tenant_id = task.tenant_id
              AND artifact.id = task.artifact_id
              AND artifact.store = task.store
              AND artifact.object_key = task.object_key
              AND artifact.retention_status IN ('RETAINED', 'DELETE_PENDING', 'DELETE_FAILED', 'DELETING', 'DELETED')
              AND artifact.expires_at IS NOT NULL
              AND artifact.expires_at <= clock_timestamp()
              AND (
                  (
                      artifact.job_id IS NOT NULL
                      AND job.terminal_at IS NOT NULL
                  )
                  OR (
                      artifact.job_id IS NULL
                      AND NOT EXISTS (
                          SELECT 1
                          FROM artifact_ingress_sessions AS session
                          WHERE session.tenant_id = artifact.tenant_id
                            AND session.artifact_id = artifact.id
                            AND session.status IN ('OPEN', 'RECEIVING', 'VERIFYING')
                      )
                      AND NOT EXISTS (
                          SELECT 1
                          FROM input_artifact_preparations AS preparation
                          WHERE preparation.tenant_id = artifact.tenant_id
                            AND preparation.artifact_id = artifact.id
                            AND preparation.status IN ('PENDING', 'FETCHING', 'RETRY_WAIT')
                      )
                  )
              )
              AND NOT EXISTS (
                  SELECT 1
                  FROM job_input_artifacts AS link
                  JOIN jobs AS linked_job
                    ON linked_job.tenant_id = link.tenant_id
                   AND linked_job.id = link.job_id
                  WHERE link.tenant_id = artifact.tenant_id
                    AND link.artifact_id = artifact.id
                    AND linked_job.terminal_at IS NULL
              )
        )
    )
    ORDER BY task.next_attempt_at, task.created_at, task.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF task SKIP LOCKED
), claimed AS (
    UPDATE artifact_cleanup_tasks AS task
    SET status = 'DELETING',
        attempt_count = task.attempt_count + 1,
        lease_owner = sqlc.arg(lease_owner),
        lease_expires_at = clock_timestamp()
            + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
        last_error_code = NULL,
        last_error_message = NULL,
        updated_at = clock_timestamp()
    FROM candidates
    WHERE task.id = candidates.id
    RETURNING task.*
)
SELECT *
FROM claimed
ORDER BY id;

-- name: LockArtifactCleanupTask :one
SELECT
    id,
    tenant_id,
    store,
    object_key,
    object_kind,
    upload_id,
    artifact_id,
    reason,
    status,
    attempt_count,
    next_attempt_at,
    lease_owner,
    lease_expires_at,
    last_error_code,
    last_error_message,
    created_at,
    updated_at,
    deleted_at
FROM artifact_cleanup_tasks
WHERE id = sqlc.arg(id)
FOR UPDATE;

-- name: ArtifactCleanupTaskLeaseActive :one
SELECT COALESCE(lease_expires_at > clock_timestamp(), false)::boolean AS lease_active
FROM artifact_cleanup_tasks
WHERE id = sqlc.arg(id);

-- name: CompleteArtifactCleanupTask :execrows
UPDATE artifact_cleanup_tasks
SET status = 'DELETED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = NULL,
    last_error_message = NULL,
    deleted_at = clock_timestamp(),
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)
  AND status = 'DELETING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- name: LockArtifactForCleanup :one
SELECT
    id,
    tenant_id,
    job_id,
    kind,
    retention_status,
    store,
    object_key,
    expires_at
FROM artifacts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (
      id = sqlc.arg(artifact_id)
      OR object_key = sqlc.arg(object_key)
  )
ORDER BY (id = sqlc.arg(artifact_id)) DESC
LIMIT 1
FOR UPDATE;

-- name: MarkArtifactCleanupArtifactDeleting :execrows
UPDATE artifacts
SET retention_status = 'DELETING',
    version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND store = sqlc.arg(store)
  AND object_key = sqlc.arg(object_key)
  AND retention_status IN ('RETAINED', 'DELETE_PENDING', 'DELETE_FAILED');

-- name: MarkArtifactCleanupArtifactDeleted :execrows
UPDATE artifacts
SET retention_status = 'DELETED',
    version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND store = sqlc.arg(store)
  AND object_key = sqlc.arg(object_key)
  AND retention_status = 'DELETING';

-- name: ArtifactCleanupStagingEligible :one
SELECT NOT EXISTS (
    SELECT 1
    FROM artifact_ingress_sessions AS session
    JOIN artifacts AS artifact
      ON artifact.tenant_id = session.tenant_id
     AND artifact.id = session.artifact_id
    WHERE session.tenant_id = sqlc.arg(tenant_id)
      AND session.staging_object_key = sqlc.arg(object_key)
      AND session.status IN ('OPEN', 'RECEIVING', 'VERIFYING')
)
AND NOT EXISTS (
    SELECT 1
    FROM input_artifact_preparations AS preparation
    JOIN artifacts AS artifact
      ON artifact.tenant_id = preparation.tenant_id
     AND artifact.id = preparation.artifact_id
    WHERE preparation.tenant_id = sqlc.arg(tenant_id)
      AND ('tenants/' || preparation.tenant_id || '/input-preparation-staging/' ||
          preparation.job_id || '/' || preparation.artifact_id) = sqlc.arg(object_key)
      AND preparation.status IN ('PENDING', 'FETCHING', 'RETRY_WAIT')
)
AND NOT EXISTS (
    SELECT 1
    FROM attempts AS active_attempt
    WHERE active_attempt.tenant_id = sqlc.arg(tenant_id)
      AND active_attempt.terminal_at IS NULL
      AND active_attempt.completion IS NOT NULL
      AND EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                  WHEN jsonb_typeof(active_attempt.completion->'staged_outputs') = 'array'
                      THEN active_attempt.completion->'staged_outputs'
                  ELSE '[]'::jsonb
              END
          ) AS output(value)
          WHERE output.value->>'object_key' = sqlc.arg(object_key)
      )
)
AND NOT EXISTS (
    SELECT 1
    FROM artifact_completion_handoffs AS active_handoff
    WHERE active_handoff.tenant_id = sqlc.arg(tenant_id)
      AND active_handoff.status IN ('STAGING', 'READY')
      AND EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                  WHEN jsonb_typeof(active_handoff.document->'outputs') = 'array'
                      THEN active_handoff.document->'outputs'
                  ELSE '[]'::jsonb
              END
          ) AS output(value)
          WHERE output.value->>'staging_object_key' = sqlc.arg(object_key)
      )
);

-- name: ArtifactCleanupEligible :one
SELECT EXISTS (
    SELECT 1
    FROM artifacts AS artifact
    LEFT JOIN jobs AS job
      ON job.tenant_id = artifact.tenant_id
     AND job.id = artifact.job_id
    WHERE artifact.tenant_id = sqlc.arg(tenant_id)
      AND artifact.id = sqlc.arg(artifact_id)
      AND artifact.store = sqlc.arg(store)
      AND artifact.object_key = sqlc.arg(object_key)
      AND artifact.retention_status IN ('RETAINED', 'DELETE_PENDING', 'DELETE_FAILED', 'DELETING')
      AND artifact.expires_at IS NOT NULL
      AND artifact.expires_at <= clock_timestamp()
      AND NOT EXISTS (
          SELECT 1 FROM artifacts AS other
          WHERE other.tenant_id = artifact.tenant_id
            AND other.id <> artifact.id
            AND other.object_key = artifact.object_key
            AND other.retention_status <> 'DELETED'
      )
      AND (
          (
              artifact.job_id IS NOT NULL
              AND job.terminal_at IS NOT NULL
          )
          OR (
              artifact.job_id IS NULL
              AND NOT EXISTS (
                  SELECT 1
                  FROM artifact_ingress_sessions AS session
                  WHERE session.tenant_id = artifact.tenant_id
                    AND session.artifact_id = artifact.id
                    AND session.status IN ('OPEN', 'RECEIVING', 'VERIFYING')
              )
              AND NOT EXISTS (
                  SELECT 1
                  FROM input_artifact_preparations AS preparation
                  WHERE preparation.tenant_id = artifact.tenant_id
                    AND preparation.artifact_id = artifact.id
                    AND preparation.status IN ('PENDING', 'FETCHING', 'RETRY_WAIT')
              )
          )
      )
      AND NOT EXISTS (
          SELECT 1
          FROM job_input_artifacts AS link
          JOIN jobs AS linked_job
            ON linked_job.tenant_id = link.tenant_id
           AND linked_job.id = link.job_id
          WHERE link.tenant_id = artifact.tenant_id
            AND link.artifact_id = artifact.id
            AND linked_job.terminal_at IS NULL
      )
      AND NOT EXISTS (
          SELECT 1
          FROM attempts AS active_attempt
          WHERE active_attempt.tenant_id = artifact.tenant_id
            AND active_attempt.terminal_at IS NULL
            AND active_attempt.completion IS NOT NULL
            AND EXISTS (
                SELECT 1
                FROM jsonb_array_elements(
                    CASE
                        WHEN jsonb_typeof(active_attempt.completion->'staged_outputs') = 'array'
                            THEN active_attempt.completion->'staged_outputs'
                        ELSE '[]'::jsonb
                    END
                ) AS output(value)
                WHERE output.value->>'object_key' = artifact.object_key
            )
      )
      AND NOT EXISTS (
          SELECT 1
          FROM artifact_completion_handoffs AS active_handoff
          WHERE active_handoff.tenant_id = artifact.tenant_id
            AND active_handoff.status IN ('STAGING', 'READY')
            AND EXISTS (
                SELECT 1
                FROM jsonb_array_elements(
                    CASE
                        WHEN jsonb_typeof(active_handoff.document->'outputs') = 'array'
                            THEN active_handoff.document->'outputs'
                        ELSE '[]'::jsonb
                    END
                ) AS output(value)
                WHERE output.value->>'artifact_id' = artifact.id
                   OR output.value->>'staging_object_key' = artifact.object_key
            )
      )
);

-- name: RetryArtifactCleanupTask :execrows
UPDATE artifact_cleanup_tasks
SET status = 'DELETE_FAILED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    next_attempt_at = clock_timestamp()
        + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond',
    last_error_code = sqlc.arg(last_error_code),
    last_error_message = sqlc.arg(last_error_message),
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)
  AND status = 'DELETING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- name: DeferArtifactCleanupTask :execrows
UPDATE artifact_cleanup_tasks
SET status = 'PENDING',
    lease_owner = NULL,
    lease_expires_at = NULL,
    next_attempt_at = clock_timestamp()
        + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond',
    last_error_code = NULL,
    last_error_message = NULL,
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)
  AND status = 'DELETING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- name: MarkArtifactCleanupArtifactDeleteFailed :execrows
UPDATE artifacts
SET retention_status = 'DELETE_FAILED',
    version = version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(artifact_id)
  AND store = sqlc.arg(store)
  AND object_key = sqlc.arg(object_key)
  AND retention_status = 'DELETING';
