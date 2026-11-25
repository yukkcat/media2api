-- name: InsertProviderHealthObservation :execrows
INSERT INTO provider_health_observations (
    source_attempt_event_id,
    tenant_id,
    job_id,
    attempt_id,
    channel_id,
    credential_id,
    scope,
    signal,
    upstream_status,
    retry_after_milliseconds,
    occurred_at,
    next_attempt_at,
    updated_at
) VALUES (
    sqlc.arg(source_attempt_event_id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(attempt_id),
    sqlc.arg(channel_id),
    sqlc.arg(credential_id),
    sqlc.arg(scope),
    sqlc.arg(signal),
    sqlc.arg(upstream_status),
    sqlc.arg(retry_after_milliseconds),
    sqlc.arg(occurred_at),
    sqlc.arg(occurred_at),
    sqlc.arg(occurred_at)
) ON CONFLICT (source_attempt_event_id) DO NOTHING;

-- name: FailExhaustedProviderHealthLeases :execrows
UPDATE provider_health_observations
SET status = 'FAILED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error = 'delivery_lease_exhausted',
    updated_at = clock_timestamp()
WHERE status = 'DELIVERING'
  AND lease_expires_at <= clock_timestamp()
  AND attempt_count >= sqlc.arg(max_attempts);

-- name: ClaimProviderHealthObservationBatch :many
WITH candidates AS (
    SELECT observation.sequence
    FROM provider_health_observations AS observation
    WHERE observation.attempt_count < sqlc.arg(max_attempts)
      AND (
          (observation.status = 'PENDING' AND observation.next_attempt_at <= clock_timestamp())
          OR
          (observation.status = 'DELIVERING' AND observation.lease_expires_at <= clock_timestamp())
      )
    ORDER BY COALESCE(observation.lease_expires_at, observation.next_attempt_at), observation.sequence
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF observation SKIP LOCKED
)
UPDATE provider_health_observations AS observation
SET status = 'DELIVERING',
    attempt_count = observation.attempt_count + 1,
    lease_owner = sqlc.arg(lease_owner),
    lease_expires_at = clock_timestamp() + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
    last_error = NULL,
    updated_at = clock_timestamp()
FROM candidates
WHERE observation.sequence = candidates.sequence
RETURNING
    observation.sequence,
    observation.source_attempt_event_id,
    observation.tenant_id,
    observation.job_id,
    observation.attempt_id,
    observation.channel_id,
    observation.credential_id,
    observation.scope,
    observation.signal,
    observation.upstream_status,
    observation.retry_after_milliseconds,
    observation.occurred_at,
    observation.attempt_count,
    (SELECT job.cooldown_enabled FROM jobs AS job WHERE job.tenant_id = observation.tenant_id AND job.id = observation.job_id) AS cooldown_enabled,
    (SELECT job.cooldown_status_codes FROM jobs AS job WHERE job.tenant_id = observation.tenant_id AND job.id = observation.job_id) AS cooldown_status_codes,
    (SELECT job.cooldown_seconds FROM jobs AS job WHERE job.tenant_id = observation.tenant_id AND job.id = observation.job_id) AS cooldown_seconds;

-- name: MarkProviderHealthObservationBatchDelivered :many
UPDATE provider_health_observations
SET status = 'DELIVERED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    delivered_at = clock_timestamp(),
    last_error = NULL,
    updated_at = clock_timestamp()
WHERE sequence = ANY(sqlc.arg(sequences)::bigint[])
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
RETURNING sequence;

-- name: RejectProviderHealthObservation :one
UPDATE provider_health_observations
SET status = CASE
        WHEN sqlc.arg(terminal)::boolean OR attempt_count >= sqlc.arg(max_attempts) THEN 'FAILED'
        ELSE 'PENDING'
    END,
    next_attempt_at = CASE
        WHEN sqlc.arg(terminal)::boolean OR attempt_count >= sqlc.arg(max_attempts) THEN next_attempt_at
        ELSE clock_timestamp() + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond'
    END,
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error = sqlc.arg(error_code),
    updated_at = clock_timestamp()
WHERE sequence = sqlc.arg(sequence)
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
RETURNING status;

-- name: ListProviderHealthObservationRebuildPage :many
SELECT
    provider_health_observations.sequence,
    provider_health_observations.source_attempt_event_id,
    provider_health_observations.tenant_id,
    provider_health_observations.job_id,
    provider_health_observations.attempt_id,
    provider_health_observations.channel_id,
    provider_health_observations.credential_id,
    provider_health_observations.scope,
    provider_health_observations.signal,
    provider_health_observations.upstream_status,
    provider_health_observations.retry_after_milliseconds,
    provider_health_observations.occurred_at,
    provider_health_observations.attempt_count,
    (SELECT job.cooldown_enabled FROM jobs AS job WHERE job.tenant_id = provider_health_observations.tenant_id AND job.id = provider_health_observations.job_id) AS cooldown_enabled,
    (SELECT job.cooldown_status_codes FROM jobs AS job WHERE job.tenant_id = provider_health_observations.tenant_id AND job.id = provider_health_observations.job_id) AS cooldown_status_codes,
    (SELECT job.cooldown_seconds FROM jobs AS job WHERE job.tenant_id = provider_health_observations.tenant_id AND job.id = provider_health_observations.job_id) AS cooldown_seconds
FROM provider_health_observations
WHERE provider_health_observations.sequence > sqlc.arg(after_sequence)
  AND provider_health_observations.occurred_at >= sqlc.arg(since)
ORDER BY provider_health_observations.sequence
LIMIT sqlc.arg(page_size);
