-- name: DeadLetterExhaustedWebhookDeliveries :execrows
UPDATE webhook_deliveries
SET status = 'DEAD_LETTER',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = COALESCE(last_error_code, 'max_attempts_exhausted'),
    last_error_message = COALESCE(last_error_message, 'Webhook delivery attempts exhausted'),
    dead_lettered_at = clock_timestamp(),
    updated_at = clock_timestamp()
WHERE attempt_count >= sqlc.arg(max_attempts)
  AND (
      status IN ('PENDING', 'RETRY_WAIT')
      OR (status = 'DELIVERING' AND lease_expires_at <= clock_timestamp())
  );

-- name: ClaimWebhookDeliveries :many
WITH candidates AS (
    SELECT delivery.id
    FROM webhook_deliveries AS delivery
    WHERE delivery.attempt_count < sqlc.arg(max_attempts)
      AND (
          (delivery.status IN ('PENDING', 'RETRY_WAIT')
              AND delivery.next_attempt_at <= clock_timestamp())
          OR
          (delivery.status = 'DELIVERING'
              AND delivery.lease_expires_at IS NOT NULL
              AND delivery.lease_expires_at <= clock_timestamp())
      )
    ORDER BY COALESCE(delivery.lease_expires_at, delivery.next_attempt_at), delivery.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF delivery SKIP LOCKED
), claimed AS (
    UPDATE webhook_deliveries AS delivery
    SET status = 'DELIVERING',
        attempt_count = delivery.attempt_count + 1,
        lease_owner = sqlc.arg(lease_owner),
        lease_expires_at = clock_timestamp()
            + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
        last_error_code = NULL,
        last_error_message = NULL,
        updated_at = clock_timestamp()
    FROM candidates
    WHERE delivery.id = candidates.id
    RETURNING delivery.*
)
SELECT *
FROM claimed
ORDER BY id;

-- name: MarkWebhookDelivered :execrows
UPDATE webhook_deliveries
SET status = 'DELIVERED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    delivered_at = clock_timestamp(),
    last_error_code = NULL,
    last_error_message = NULL,
    last_http_status = sqlc.narg(http_status),
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- name: RetryWebhookDelivery :execrows
UPDATE webhook_deliveries
SET status = 'RETRY_WAIT',
    next_attempt_at = clock_timestamp()
        + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(error_code),
    last_error_message = sqlc.arg(error_message),
    last_http_status = sqlc.narg(http_status),
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- name: DeadLetterWebhookDelivery :execrows
UPDATE webhook_deliveries
SET status = 'DEAD_LETTER',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(error_code),
    last_error_message = sqlc.arg(error_message),
    last_http_status = sqlc.narg(http_status),
    dead_lettered_at = clock_timestamp(),
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'DELIVERING'
  AND lease_owner = sqlc.arg(lease_owner)
  AND lease_expires_at > clock_timestamp();

-- Replaying a delivered callback is intentionally explicit.  It resets the
-- attempt counter so an operator gets a full retry budget for the replay.
-- A dead-letter row is also replayable after its target or secret is fixed.
-- name: ReplayWebhookDelivery :execrows
UPDATE webhook_deliveries
SET status = 'PENDING',
    attempt_count = 0,
    next_attempt_at = clock_timestamp(),
    lease_owner = NULL,
    lease_expires_at = NULL,
    delivered_at = NULL,
    dead_lettered_at = NULL,
    last_error_code = NULL,
    last_error_message = NULL,
    last_http_status = NULL,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status IN ('DELIVERED', 'DEAD_LETTER');

-- name: GetWebhookDelivery :one
SELECT
    id,
    tenant_id,
    job_id,
    event_type,
    target_url,
    secret_ref,
    payload,
    status,
    attempt_count,
    next_attempt_at,
    lease_owner,
    lease_expires_at,
    last_error_code,
    last_error_message,
    last_http_status,
    delivered_at,
    dead_lettered_at,
    created_at,
    updated_at
FROM webhook_deliveries
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id);
