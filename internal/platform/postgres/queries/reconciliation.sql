-- name: ClaimTerminalRemotePermitReleases :many
WITH candidates AS (
    SELECT
        attempt.tenant_id,
        attempt.job_id,
        attempt.id AS attempt_id,
        job.client_key_id,
        job.public_model_id,
        job.scheduling_domain_id
    FROM attempts AS attempt
    JOIN jobs AS job
      ON job.tenant_id = attempt.tenant_id
     AND job.id = attempt.job_id
    WHERE job.scheduling_domain_id = sqlc.arg(scheduling_domain_id)
      AND attempt.terminal_at IS NOT NULL
      AND attempt.status IN (
          'SUCCEEDED', 'REJECTED', 'RETRYABLE_FAILED', 'FAILED', 'CANCELED'
      )
      AND attempt.remote_permits_released_at IS NULL
      AND (
          attempt.remote_permit_release_next_attempt_at IS NULL
          OR attempt.remote_permit_release_next_attempt_at <= statement_timestamp()
      )
      AND (
          attempt.remote_permit_release_lease_until IS NULL
          OR attempt.remote_permit_release_lease_until <= statement_timestamp()
      )
    ORDER BY
        COALESCE(attempt.remote_permit_release_next_attempt_at, attempt.terminal_at),
        attempt.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF attempt SKIP LOCKED
),
claimed AS (
    UPDATE attempts AS attempt
    SET remote_permit_release_lease_owner = sqlc.arg(lease_owner),
        remote_permit_release_lease_until = clock_timestamp()
            + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
        remote_permit_release_attempt_count = attempt.remote_permit_release_attempt_count + 1
    FROM candidates AS candidate
    WHERE attempt.tenant_id = candidate.tenant_id
      AND attempt.job_id = candidate.job_id
      AND attempt.id = candidate.attempt_id
    RETURNING
        attempt.id AS attempt_id,
        attempt.tenant_id,
        attempt.job_id,
        candidate.client_key_id,
        candidate.public_model_id,
        candidate.scheduling_domain_id,
        attempt.channel_id,
        attempt.credential_id,
        attempt.upstream_model_id,
        attempt.max_channel_remote_operations,
        attempt.remote_permit_release_attempt_count,
        attempt.remote_permit_release_lease_until
)
SELECT *
FROM claimed
ORDER BY attempt_id;

-- name: CompleteTerminalRemotePermitRelease :execrows
UPDATE attempts
SET remote_permits_released_at = clock_timestamp(),
    remote_permit_release_lease_owner = NULL,
    remote_permit_release_lease_until = NULL,
    remote_permit_release_next_attempt_at = NULL,
    remote_permit_release_last_error_code = NULL
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND id = sqlc.arg(attempt_id)
  AND terminal_at IS NOT NULL
  AND remote_permits_released_at IS NULL
  AND remote_permit_release_lease_owner = sqlc.arg(lease_owner);

-- name: RetryTerminalRemotePermitRelease :execrows
UPDATE attempts
SET remote_permit_release_lease_owner = NULL,
    remote_permit_release_lease_until = NULL,
    remote_permit_release_next_attempt_at = clock_timestamp()
        + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond',
    remote_permit_release_last_error_code = sqlc.arg(error_code)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND id = sqlc.arg(attempt_id)
  AND terminal_at IS NOT NULL
  AND remote_permits_released_at IS NULL
  AND remote_permit_release_lease_owner = sqlc.arg(lease_owner);
