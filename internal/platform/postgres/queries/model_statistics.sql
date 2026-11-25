-- One indexed aggregate for a bounded batch of public models. A Job is the
-- user-visible unit, so retries in attempts never duplicate these totals.
-- name: GetModelStatistics :many
WITH selected AS (
    SELECT public_models.id
    FROM public_models
    WHERE public_models.deleted_at IS NULL
      AND public_models.tenant_id = sqlc.arg(tenant_id)
      AND public_models.id = ANY(sqlc.arg(model_ids)::text[])
), completed AS (
    SELECT job.public_model_id,
           floor(extract(epoch FROM (job.terminal_at - sqlc.arg(bucket_origin)::timestamptz)) / sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
           count(*) FILTER (WHERE job.status = 'SUCCEEDED')::bigint AS succeeded,
           count(*) FILTER (WHERE job.status = 'FAILED')::bigint AS failed
    FROM jobs AS job
    JOIN selected ON selected.id = job.public_model_id
    WHERE job.tenant_id = sqlc.arg(tenant_id)
      AND job.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND job.terminal_at < sqlc.arg(to_time)::timestamptz
      AND job.status IN ('SUCCEEDED', 'FAILED')
    GROUP BY job.public_model_id, bucket_index
), in_flight AS (
    SELECT job.public_model_id, count(*)::bigint AS in_flight
    FROM jobs AS job
    JOIN selected ON selected.id = job.public_model_id
    WHERE job.tenant_id = sqlc.arg(tenant_id)
      AND job.terminal_at IS NULL
    GROUP BY job.public_model_id
), latency AS (
    SELECT job.public_model_id,
           count(*)::bigint AS latency_samples,
           round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p50_ms,
           round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p95_ms
    FROM attempts AS attempt
    JOIN jobs AS job ON job.tenant_id = attempt.tenant_id AND job.id = attempt.job_id
    JOIN selected ON selected.id = job.public_model_id
    WHERE attempt.tenant_id = sqlc.arg(tenant_id)
      AND attempt.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND attempt.terminal_at < sqlc.arg(to_time)::timestamptz
      AND attempt.status = 'SUCCEEDED'
      AND attempt.submitted_at IS NOT NULL
      AND attempt.terminal_at >= attempt.submitted_at
    GROUP BY job.public_model_id
), latency_hourly AS (
    SELECT job.public_model_id,
           floor(extract(epoch FROM (attempt.terminal_at - sqlc.arg(bucket_origin)::timestamptz)) / sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
           count(*)::bigint AS latency_samples,
           round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p50_ms,
           round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p95_ms
    FROM attempts AS attempt
    JOIN jobs AS job ON job.tenant_id = attempt.tenant_id AND job.id = attempt.job_id
    JOIN selected ON selected.id = job.public_model_id
    WHERE attempt.tenant_id = sqlc.arg(tenant_id)
      AND attempt.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND attempt.terminal_at < sqlc.arg(to_time)::timestamptz
      AND attempt.status = 'SUCCEEDED'
      AND attempt.submitted_at IS NOT NULL
      AND attempt.terminal_at >= attempt.submitted_at
    GROUP BY job.public_model_id, bucket_index
)
SELECT selected.id,
       bucket.value::integer AS bucket_index,
       coalesce(completed.succeeded, 0)::bigint AS succeeded,
       coalesce(completed.failed, 0)::bigint AS failed,
       coalesce(in_flight.in_flight, 0)::bigint AS in_flight,
       coalesce(latency.latency_samples, 0)::bigint AS latency_samples,
       coalesce(latency.latency_p50_ms, 0)::bigint AS latency_p50_ms,
       coalesce(latency.latency_p95_ms, 0)::bigint AS latency_p95_ms,
       coalesce(latency_hourly.latency_samples, 0)::bigint AS hourly_latency_samples,
       coalesce(latency_hourly.latency_p50_ms, 0)::bigint AS hourly_latency_p50_ms,
       coalesce(latency_hourly.latency_p95_ms, 0)::bigint AS hourly_latency_p95_ms
FROM selected
CROSS JOIN generate_series(0, sqlc.arg(bucket_count)::integer - 1) AS bucket(value)
LEFT JOIN completed ON completed.public_model_id = selected.id AND completed.bucket_index = bucket.value
LEFT JOIN in_flight ON in_flight.public_model_id = selected.id
LEFT JOIN latency ON latency.public_model_id = selected.id
LEFT JOIN latency_hourly ON latency_hourly.public_model_id = selected.id AND latency_hourly.bucket_index = bucket.value
ORDER BY selected.id, bucket.value;
