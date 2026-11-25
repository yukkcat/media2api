-- name: FailExhaustedOutboxLeases :execrows
UPDATE outbox_events
SET status = 'FAILED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error = 'delivery_lease_exhausted',
    updated_at = clock_timestamp()
WHERE scheduling_domain_id = sqlc.arg(scheduling_domain_id)
  AND status = 'DELIVERING'
  AND lease_expires_at <= clock_timestamp()
  AND attempt_count >= sqlc.arg(max_attempts);

-- name: RecoverFailedOutbox :execrows
-- Re-open only projection/lease failures for a still-live Job whose Outbox
-- version is current. Terminal and legacy-ambiguous failures remain closed.
WITH locked_jobs AS MATERIALIZED (
    -- Finalization Repair locks Job before its Outbox rows. Keep the same order
    -- here so recovery and repair cannot wait on the same pair in reverse.
    SELECT event.id AS event_id
    FROM outbox_events AS event
    JOIN jobs AS job
      ON job.tenant_id = event.tenant_id
     AND job.id = event.aggregate_id
     AND job.scheduling_domain_id = event.scheduling_domain_id
    WHERE event.scheduling_domain_id = sqlc.arg(scheduling_domain_id)
      AND event.status = 'FAILED'
      AND event.last_error IN ('redis_projection_retryable', 'delivery_lease_exhausted')
      AND event.aggregate_version = job.version
      AND job.terminal_at IS NULL
      AND event.updated_at <= clock_timestamp() - sqlc.arg(recovery_milliseconds)::bigint * interval '1 millisecond'
    ORDER BY event.updated_at, event.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF job SKIP LOCKED
), candidates AS MATERIALIZED (
    SELECT event.id
    FROM locked_jobs AS locked
    JOIN outbox_events AS event ON event.id = locked.event_id
    WHERE event.status = 'FAILED'
      AND event.last_error IN ('redis_projection_retryable', 'delivery_lease_exhausted')
    ORDER BY event.updated_at, event.id
    FOR UPDATE OF event SKIP LOCKED
)
UPDATE outbox_events AS event
SET status = 'PENDING',
    attempt_count = 0,
    next_attempt_at = clock_timestamp(),
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error = 'delivery_recovery_reset',
    updated_at = clock_timestamp()
FROM candidates
WHERE event.id = candidates.id;

-- name: ClaimOutboxBatch :many
WITH candidates AS (
    SELECT event.id
    FROM outbox_events AS event
    WHERE event.scheduling_domain_id = sqlc.arg(scheduling_domain_id)
      AND event.attempt_count < sqlc.arg(max_attempts)
      AND (
          (event.status = 'PENDING' AND event.next_attempt_at <= clock_timestamp())
          OR
          (event.status = 'DELIVERING' AND event.lease_expires_at <= clock_timestamp())
      )
    ORDER BY COALESCE(event.lease_expires_at, event.next_attempt_at), event.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF event SKIP LOCKED
)
UPDATE outbox_events AS event
SET status = 'DELIVERING',
    attempt_count = event.attempt_count + 1,
    lease_owner = sqlc.arg(lease_owner),
    lease_expires_at = clock_timestamp() + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
    last_error = NULL,
    updated_at = clock_timestamp()
FROM candidates
WHERE event.id = candidates.id
RETURNING
    event.id,
    event.tenant_id,
    event.aggregate_id,
    event.aggregate_version,
    event.scheduling_domain_id,
    event.action,
    event.payload,
    event.attempt_count;

-- name: MarkOutboxDeliveredBatch :many
UPDATE outbox_events
SET status = 'DELIVERED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    delivered_at = clock_timestamp(),
    last_error = NULL,
    updated_at = clock_timestamp()
WHERE id = ANY(sqlc.arg(outbox_ids)::text[])
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
RETURNING id;

-- name: RejectOutboxDelivery :one
UPDATE outbox_events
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
WHERE id = sqlc.arg(outbox_id)
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
RETURNING status;

-- name: ListLatestNonterminalOutbox :many
SELECT DISTINCT ON (event.aggregate_id)
    event.id,
    event.tenant_id,
    event.aggregate_id,
    event.aggregate_version,
    event.scheduling_domain_id,
    event.action,
    event.payload,
    event.attempt_count
FROM outbox_events AS event
JOIN jobs AS job
  ON job.tenant_id = event.tenant_id
 AND job.id = event.aggregate_id
WHERE event.scheduling_domain_id = sqlc.arg(scheduling_domain_id)
  AND event.aggregate_id > sqlc.arg(after_job_id)
  AND job.terminal_at IS NULL
ORDER BY event.aggregate_id, event.aggregate_version DESC, event.id DESC
LIMIT sqlc.arg(page_size);

-- name: ListActiveRemotePermitSnapshots :many
SELECT
    attempt.id AS attempt_id,
    job.tenant_id,
    job.client_key_id,
    job.public_model_id,
    job.scheduling_domain_id,
    attempt.channel_id,
    attempt.credential_id,
    attempt.upstream_model_id,
    attempt.max_channel_remote_operations
FROM attempts AS attempt
JOIN jobs AS job
  ON job.tenant_id = attempt.tenant_id
 AND job.id = attempt.job_id
WHERE job.scheduling_domain_id = sqlc.arg(scheduling_domain_id)
  AND attempt.id > sqlc.arg(after_attempt_id)
  AND attempt.status IN (
      'SUBMITTING', 'ACCEPTED', 'COMPLETION_PENDING', 'AMBIGUOUS', 'CANCEL_REQUESTED'
  )
  AND attempt.terminal_at IS NULL
ORDER BY attempt.id
LIMIT sqlc.arg(page_size);
