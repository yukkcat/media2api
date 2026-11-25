-- Exact hourly upstream Attempt latency and full-window successful Job completion
-- latency. Aggregate Jobs separately so retries never duplicate them.
-- name: GetLatencyStatistics :many
WITH successful_attempts AS (
    SELECT floor(extract(epoch FROM (attempt.terminal_at - sqlc.arg(bucket_origin)::timestamptz)) / sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
           extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000 AS latency_ms
    FROM attempts AS attempt
    WHERE attempt.tenant_id = sqlc.arg(tenant_id)
      AND attempt.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND attempt.terminal_at < sqlc.arg(to_time)::timestamptz
      AND attempt.status = 'SUCCEEDED'
      AND attempt.submitted_at IS NOT NULL
      AND attempt.terminal_at >= attempt.submitted_at
), hourly AS (
    SELECT bucket_index,
           count(*)::bigint AS samples,
           round(percentile_cont(0.50) WITHIN GROUP (ORDER BY latency_ms))::bigint AS p50_ms,
           round(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms))::bigint AS p95_ms
    FROM successful_attempts
    GROUP BY bucket_index
), successful_jobs AS (
    SELECT extract(epoch FROM (job.terminal_at - job.created_at)) * 1000 AS latency_ms
    FROM jobs AS job
    WHERE job.tenant_id = sqlc.arg(tenant_id)
      AND job.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND job.terminal_at < sqlc.arg(to_time)::timestamptz
      AND job.status = 'SUCCEEDED'
      AND job.terminal_at >= job.created_at
), overall AS (
    SELECT count(*)::bigint AS summary_samples,
           coalesce(round(avg(latency_ms)), 0)::bigint AS summary_average_ms,
           coalesce(round(percentile_cont(0.50) WITHIN GROUP (ORDER BY latency_ms)), 0)::bigint AS summary_p50_ms,
           coalesce(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)), 0)::bigint AS summary_p95_ms
    FROM successful_jobs
)
SELECT bucket.value::integer AS bucket_index,
       coalesce(hourly.samples, 0)::bigint AS samples,
       coalesce(hourly.p50_ms, 0)::bigint AS p50_ms,
       coalesce(hourly.p95_ms, 0)::bigint AS p95_ms,
       overall.summary_samples,
       overall.summary_average_ms,
       overall.summary_p50_ms,
       overall.summary_p95_ms
FROM generate_series(0, sqlc.arg(bucket_count)::integer - 1) AS bucket(value)
LEFT JOIN hourly ON hourly.bucket_index = bucket.value
CROSS JOIN overall
ORDER BY bucket.value;
