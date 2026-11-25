-- name: DiscoverFinalizationRepairCandidates :many
SELECT
    job.tenant_id,
    job.id AS job_id,
    attempt.id AS attempt_id,
    job.version AS job_version,
    attempt.version AS attempt_version,
    'finalizing_terminal_attempt'::text AS reason
FROM jobs AS job
JOIN attempts AS attempt
  ON attempt.tenant_id = job.tenant_id
 AND attempt.job_id = job.id
WHERE job.status = 'FINALIZING'
  AND job.terminal_at IS NULL
  AND job.updated_at <= sqlc.arg(eligible_before)
  AND attempt.status IN ('SUCCEEDED', 'REJECTED', 'RETRYABLE_FAILED', 'FAILED', 'CANCELED')
  AND attempt.terminal_at IS NOT NULL
  AND attempt.sequence = (
      SELECT max(latest.sequence)
      FROM attempts AS latest
      WHERE latest.tenant_id = job.tenant_id
        AND latest.job_id = job.id
  )
ORDER BY job.updated_at, job.id
LIMIT sqlc.arg(limit_count);

-- name: InsertFinalizationRepairTask :execrows
INSERT INTO finalization_repair_tasks (
    id, tenant_id, job_id, attempt_id, job_version, attempt_version, reason, status,
    attempt_count, next_attempt_at, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(job_id), sqlc.arg(attempt_id),
    sqlc.arg(job_version), sqlc.arg(attempt_version), sqlc.arg(reason), 'PENDING', 0,
    sqlc.arg(next_attempt_at), sqlc.arg(created_at), sqlc.arg(updated_at)
)
ON CONFLICT (tenant_id, job_id) DO NOTHING;

-- name: ClaimFinalizationRepairTasks :many
WITH candidates AS (
    SELECT task.id
    FROM finalization_repair_tasks AS task
    WHERE (
        (task.status IN ('PENDING', 'RETRY_WAIT') AND task.next_attempt_at <= clock_timestamp())
        OR
        (task.status = 'REPAIRING' AND task.lease_expires_at <= clock_timestamp())
    )
    ORDER BY COALESCE(task.lease_expires_at, task.next_attempt_at), task.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF task SKIP LOCKED
)
UPDATE finalization_repair_tasks AS task
SET status = 'REPAIRING',
    attempt_count = task.attempt_count + 1,
    lease_owner = sqlc.arg(lease_owner),
    lease_expires_at = clock_timestamp() + sqlc.arg(lease_milliseconds)::bigint * interval '1 millisecond',
    last_error_code = NULL,
    last_error_message = NULL,
    updated_at = clock_timestamp()
FROM candidates
WHERE task.id = candidates.id
RETURNING
    task.id,
    task.tenant_id,
    task.job_id,
    task.attempt_id,
    task.job_version,
    task.attempt_version,
    task.reason,
    task.status,
    task.attempt_count,
    task.next_attempt_at,
    task.lease_owner,
    task.lease_expires_at,
    task.last_error_code,
    task.last_error_message,
    task.created_at,
    task.updated_at,
    task.completed_at;

-- name: LockFinalizationRepairTask :one
SELECT
    id, tenant_id, job_id, attempt_id, job_version, attempt_version, reason, status,
    attempt_count, next_attempt_at, lease_owner, lease_expires_at,
    last_error_code, last_error_message, created_at, updated_at, completed_at
FROM finalization_repair_tasks
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
FOR UPDATE;

-- name: FinalizationRepairTaskLeaseActive :one
SELECT lease_expires_at IS NOT NULL AND lease_expires_at > clock_timestamp()
FROM finalization_repair_tasks
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'REPAIRING';

-- name: LockFinalizationRepairJob :one
SELECT version, status, scheduling_domain_id, terminal_at
FROM jobs
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(job_id)
FOR UPDATE;

-- name: LockFinalizationRepairAttempt :one
SELECT id, version, status, terminal_at
FROM attempts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND job_id = sqlc.arg(job_id)
  AND id = sqlc.arg(attempt_id)
FOR UPDATE;

-- name: ListFinalizationRepairExecuteOutboxes :many
SELECT
    id, aggregate_type, aggregate_version, scheduling_domain_id, action,
    payload, status, attempt_count, available_at, next_attempt_at,
    lease_owner, lease_expires_at
FROM outbox_events
WHERE tenant_id = sqlc.arg(tenant_id)
  AND aggregate_id = sqlc.arg(job_id)
  AND action = 'EXECUTE'
ORDER BY aggregate_version, id
FOR UPDATE;

-- name: FinalizationRepairOutboxLeaseActive :one
SELECT lease_expires_at IS NOT NULL AND lease_expires_at > clock_timestamp()
FROM outbox_events
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND aggregate_id = sqlc.arg(job_id)
  AND aggregate_version = sqlc.arg(aggregate_version)
  AND aggregate_type = 'JOB'
  AND action = 'EXECUTE'
  AND status = 'DELIVERING';

-- name: ResetFinalizationRepairOutbox :execrows
UPDATE outbox_events
SET status = 'PENDING',
    attempt_count = 0,
    scheduling_domain_id = sqlc.arg(scheduling_domain_id),
    payload = sqlc.arg(payload),
    available_at = LEAST(available_at, sqlc.arg(now)),
    next_attempt_at = sqlc.arg(now),
    lease_owner = NULL,
    lease_expires_at = NULL,
    delivered_at = NULL,
    last_error = 'finalization_repair',
    updated_at = GREATEST(updated_at, sqlc.arg(now))
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND aggregate_id = sqlc.arg(job_id)
  AND aggregate_version = sqlc.arg(aggregate_version)
  AND aggregate_type = 'JOB'
  AND action = 'EXECUTE';

-- name: InsertFinalizationRepairOutbox :execrows
INSERT INTO outbox_events (
    id, tenant_id, aggregate_type, aggregate_id, aggregate_version,
    scheduling_domain_id, action, payload, status, available_at,
    next_attempt_at, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(tenant_id), 'JOB', sqlc.arg(job_id),
    sqlc.arg(aggregate_version), sqlc.arg(scheduling_domain_id), 'EXECUTE',
    sqlc.arg(payload), 'PENDING', sqlc.arg(available_at), sqlc.arg(next_attempt_at),
    sqlc.arg(created_at), sqlc.arg(updated_at)
)
ON CONFLICT (tenant_id, aggregate_type, aggregate_id, aggregate_version, action) DO NOTHING;

-- name: CompleteFinalizationRepairTask :execrows
UPDATE finalization_repair_tasks
SET status = 'COMPLETED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = NULL,
    last_error_message = NULL,
    completed_at = sqlc.arg(completed_at),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'REPAIRING'
  AND lease_owner = sqlc.arg(lease_owner);

-- name: MarkFinalizationRepairReview :execrows
UPDATE finalization_repair_tasks
SET status = 'REVIEW_REQUIRED',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(error_code),
    last_error_message = sqlc.arg(error_message),
    updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'REPAIRING'
  AND lease_owner = sqlc.arg(lease_owner);

-- name: RetryFinalizationRepairTask :execrows
UPDATE finalization_repair_tasks
SET status = 'RETRY_WAIT',
    next_attempt_at = clock_timestamp() + sqlc.arg(retry_milliseconds)::bigint * interval '1 millisecond',
    lease_owner = NULL,
    lease_expires_at = NULL,
    last_error_code = sqlc.arg(error_code),
    last_error_message = sqlc.arg(error_message),
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND status = 'REPAIRING'
  AND lease_owner = sqlc.arg(lease_owner);
