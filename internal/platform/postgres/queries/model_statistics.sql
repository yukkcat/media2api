-- One indexed aggregate for a bounded batch of public models. A Job is the
-- user-visible unit, so retries in attempts never duplicate these totals.
-- name: GetModelStatistics :many
WITH selected AS (
    SELECT public_models.id
    FROM public_models
    WHERE public_models.deleted_at IS NULL
      AND public_models.tenant_id = sqlc.arg(tenant_id)
      AND public_models.id = ANY(sqlc.arg(model_ids)::text[])
), custom_channels AS MATERIALIZED (
    SELECT channels.id,
           COALESCE((
               SELECT array_agg(int4range(parsed.m[1]::integer, COALESCE(parsed.m[2]::integer, parsed.m[1]::integer), '[]'))
               FROM unnest(string_to_array(COALESCE(channels.response_rules->>'success_codes', ''), ',')) AS raw_token
               CROSS JOIN LATERAL (SELECT regexp_match(btrim(raw_token), '^([0-9]{3})(?:\s*-\s*([0-9]{3}))?$') AS m) AS parsed
               WHERE parsed.m IS NOT NULL
           ), '{}'::int4range[]) AS success_ranges,
           COALESCE((
               SELECT array_agg(int4range(parsed.m[1]::integer, COALESCE(parsed.m[2]::integer, parsed.m[1]::integer), '[]'))
               FROM unnest(string_to_array(COALESCE(channels.response_rules->>'failure_codes', ''), ',')) AS raw_token
               CROSS JOIN LATERAL (SELECT regexp_match(btrim(raw_token), '^([0-9]{3})(?:\s*-\s*([0-9]{3}))?$') AS m) AS parsed
               WHERE parsed.m IS NOT NULL
           ), '{}'::int4range[]) AS failure_ranges
    FROM channels
    WHERE channels.tenant_id = sqlc.arg(tenant_id)
      AND channels.response_rules->>'mode' = 'custom'
), evaluated_jobs AS (
    SELECT job.public_model_id,
           job.terminal_at,
           CASE
               WHEN job.status = 'SUCCEEDED' THEN
                   CASE
                       WHEN NOT EXISTS (SELECT 1 FROM custom_channels) THEN 'SUCCEEDED'
                       ELSE COALESCE((
                           SELECT CASE
                               WHEN cc.id IS NULL THEN 'SUCCEEDED'
                               ELSE COALESCE((
                                   SELECT CASE
                                       WHEN EXISTS (SELECT 1 FROM unnest(cc.success_ranges) AS r WHERE r @> ex.response_status) THEN 'SUCCEEDED'
                                       ELSE 'IGNORED'
                                   END
                                   FROM operator_usage_provider_http_exchanges AS ex
                                   WHERE ex.tenant_id = latest.tenant_id
                                     AND ex.job_id = latest.job_id
                                     AND ex.attempt_id = latest.id
                                     AND ex.operation IN ('submit', 'poll', 'reconcile')
                                     AND ex.response_status IS NOT NULL
                                   ORDER BY ex.created_at DESC, ex.request_id DESC
                                   LIMIT 1
                               ), 'SUCCEEDED')
                           END
                           FROM (
                               SELECT attempt.id, attempt.tenant_id, attempt.job_id, attempt.channel_id
                               FROM attempts AS attempt
                               WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
                               ORDER BY attempt.sequence DESC
                               LIMIT 1
                           ) AS latest
                           LEFT JOIN custom_channels AS cc ON cc.id = latest.channel_id
                       ), 'SUCCEEDED')
                   END
               WHEN job.status = 'FAILED' THEN
                   CASE
                       WHEN NOT EXISTS (SELECT 1 FROM custom_channels) THEN 'FAILED'
                       ELSE COALESCE((
                           SELECT CASE
                               WHEN cc.id IS NULL THEN 'FAILED'
                               WHEN latest.failure_code BETWEEN 400 AND 599 THEN
                                   CASE
                                       WHEN EXISTS (SELECT 1 FROM unnest(cc.failure_ranges) AS r WHERE r @> latest.failure_code) THEN 'FAILED'
                                       ELSE 'IGNORED'
                                   END
                               ELSE 'FAILED'
                           END
                           FROM (
                               SELECT attempt.channel_id,
                                      CASE
                                          WHEN (attempt.failure->>'upstream_status') ~ '^[0-9]{3}$' THEN (attempt.failure->>'upstream_status')::integer
                                          WHEN attempt.failure->>'class' = 'invalid_request' THEN 400
                                          ELSE 0
                                      END AS failure_code
                               FROM attempts AS attempt
                               WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
                               ORDER BY attempt.sequence DESC
                               LIMIT 1
                           ) AS latest
                           LEFT JOIN custom_channels AS cc ON cc.id = latest.channel_id
                       ), 'FAILED')
                   END
               ELSE 'IGNORED'
           END AS outcome
    FROM jobs AS job
    JOIN selected ON selected.id = job.public_model_id
    WHERE job.tenant_id = sqlc.arg(tenant_id)
      AND job.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND job.terminal_at < sqlc.arg(to_time)::timestamptz
      AND job.status IN ('SUCCEEDED', 'FAILED')
), completed AS (
    SELECT evaluated_jobs.public_model_id,
           floor(extract(epoch FROM (evaluated_jobs.terminal_at - sqlc.arg(bucket_origin)::timestamptz)) / sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
           count(*) FILTER (WHERE evaluated_jobs.outcome = 'SUCCEEDED')::bigint AS succeeded,
           count(*) FILTER (WHERE evaluated_jobs.outcome = 'FAILED')::bigint AS failed
    FROM evaluated_jobs
    GROUP BY evaluated_jobs.public_model_id, bucket_index
), in_flight AS (
    SELECT job.public_model_id, count(*)::bigint AS in_flight
    FROM jobs AS job
    JOIN selected ON selected.id = job.public_model_id
    WHERE job.tenant_id = sqlc.arg(tenant_id)
      AND job.terminal_at IS NULL
    GROUP BY job.public_model_id
), successful_attempts AS (
    SELECT job.public_model_id,
           attempt.terminal_at,
           attempt.submitted_at
    FROM attempts AS attempt
    JOIN jobs AS job ON job.tenant_id = attempt.tenant_id AND job.id = attempt.job_id
    JOIN selected ON selected.id = job.public_model_id
    LEFT JOIN custom_channels AS cc ON cc.id = attempt.channel_id
    WHERE attempt.tenant_id = sqlc.arg(tenant_id)
      AND attempt.terminal_at >= sqlc.arg(from_time)::timestamptz
      AND attempt.terminal_at < sqlc.arg(to_time)::timestamptz
      AND attempt.status = 'SUCCEEDED'
      AND attempt.submitted_at IS NOT NULL
      AND attempt.terminal_at >= attempt.submitted_at
      AND (cc.id IS NULL OR COALESCE((
          SELECT EXISTS (SELECT 1 FROM unnest(cc.success_ranges) AS r WHERE r @> ex.response_status)
          FROM operator_usage_provider_http_exchanges AS ex
          WHERE ex.tenant_id = attempt.tenant_id
            AND ex.job_id = attempt.job_id
            AND ex.attempt_id = attempt.id
            AND ex.operation IN ('submit', 'poll', 'reconcile')
            AND ex.response_status IS NOT NULL
          ORDER BY ex.created_at DESC, ex.request_id DESC
          LIMIT 1
      ), TRUE))
), latency AS (
    SELECT successful_attempts.public_model_id,
           count(*)::bigint AS latency_samples,
           round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (successful_attempts.terminal_at - successful_attempts.submitted_at)) * 1000))::bigint AS latency_p50_ms,
           round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (successful_attempts.terminal_at - successful_attempts.submitted_at)) * 1000))::bigint AS latency_p95_ms
    FROM successful_attempts
    GROUP BY successful_attempts.public_model_id
), latency_hourly AS (
    SELECT successful_attempts.public_model_id,
           floor(extract(epoch FROM (successful_attempts.terminal_at - sqlc.arg(bucket_origin)::timestamptz)) / sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
           count(*)::bigint AS latency_samples,
           round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (successful_attempts.terminal_at - successful_attempts.submitted_at)) * 1000))::bigint AS latency_p50_ms,
           round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (successful_attempts.terminal_at - successful_attempts.submitted_at)) * 1000))::bigint AS latency_p95_ms
    FROM successful_attempts
    GROUP BY successful_attempts.public_model_id, bucket_index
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
