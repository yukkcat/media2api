-- name: GetChannelResponseRules :one
SELECT config_version,response_rules FROM channels
WHERE deleted_at IS NULL AND tenant_id=sqlc.arg(tenant_id) AND id=sqlc.arg(channel_id);

-- name: UpdateChannelResponseRules :exec
UPDATE channels SET response_rules=sqlc.arg(response_rules),config_version=config_version+1,updated_at=clock_timestamp()
WHERE deleted_at IS NULL AND tenant_id=sqlc.arg(tenant_id) AND id=sqlc.arg(channel_id);

-- One indexed aggregate for the visible channel batch, never one call per row.
-- Each terminal attempt counts once, regardless of how often it was polled.
-- name: GetChannelStatistics :many
WITH selected AS (
 SELECT channels.id,
  (channels.response_rules->>'mode' = 'custom') AS custom_rules,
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
 WHERE channels.deleted_at IS NULL AND channels.tenant_id=sqlc.arg(tenant_id) AND channels.id=ANY(sqlc.arg(channel_ids)::text[])
), evaluated AS (
 SELECT attempt.channel_id,
  attempt.terminal_at,
  attempt.submitted_at,
  CASE
   WHEN attempt.status = 'SUCCEEDED' THEN
    CASE
     WHEN NOT selected.custom_rules THEN 'SUCCEEDED'
     ELSE COALESCE((
      SELECT CASE
       WHEN EXISTS (SELECT 1 FROM unnest(selected.success_ranges) AS r WHERE r @> ex.response_status) THEN 'SUCCEEDED'
       ELSE 'IGNORED'
      END
      FROM operator_usage_provider_http_exchanges AS ex
      WHERE ex.tenant_id = attempt.tenant_id
        AND ex.job_id = attempt.job_id
        AND ex.attempt_id = attempt.id
        AND ex.operation IN ('submit', 'poll', 'reconcile')
        AND ex.response_status IS NOT NULL
      ORDER BY ex.created_at DESC, ex.request_id DESC
      LIMIT 1
     ), 'SUCCEEDED')
    END
   WHEN attempt.status IN ('REJECTED', 'RETRYABLE_FAILED', 'FAILED') THEN
    CASE
     WHEN NOT selected.custom_rules THEN 'FAILED'
     ELSE (
      SELECT CASE
       WHEN failure_code.code BETWEEN 400 AND 599 THEN
        CASE
         WHEN EXISTS (SELECT 1 FROM unnest(selected.failure_ranges) AS r WHERE r @> failure_code.code) THEN 'FAILED'
         ELSE 'IGNORED'
        END
       ELSE 'FAILED'
      END
      FROM (
       SELECT CASE
        WHEN (attempt.failure->>'upstream_status') ~ '^[0-9]{3}$' THEN (attempt.failure->>'upstream_status')::integer
        WHEN attempt.failure->>'class' = 'invalid_request' THEN 400
        ELSE 0
       END AS code
      ) AS failure_code
     )
    END
   ELSE 'IGNORED'
  END AS outcome
 FROM attempts attempt JOIN selected ON selected.id=attempt.channel_id
 WHERE attempt.tenant_id=sqlc.arg(tenant_id)
  AND attempt.terminal_at>=sqlc.arg(from_time)::timestamptz AND attempt.terminal_at<sqlc.arg(to_time)::timestamptz
  AND attempt.status IN ('SUCCEEDED','REJECTED','RETRYABLE_FAILED','FAILED')
), counts AS (
 SELECT evaluated.channel_id,
  floor(extract(epoch FROM (evaluated.terminal_at-sqlc.arg(bucket_origin)::timestamptz))/sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
  count(*) FILTER (WHERE evaluated.outcome='SUCCEEDED')::bigint AS succeeded,
  count(*) FILTER (WHERE evaluated.outcome='FAILED')::bigint AS failed
 FROM evaluated
 GROUP BY evaluated.channel_id,bucket_index
), latency AS (
 SELECT evaluated.channel_id,
  count(*)::bigint AS latency_samples,
  round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (evaluated.terminal_at - evaluated.submitted_at)) * 1000))::bigint AS latency_p50_ms,
  round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (evaluated.terminal_at - evaluated.submitted_at)) * 1000))::bigint AS latency_p95_ms
 FROM evaluated
 WHERE evaluated.outcome='SUCCEEDED'
  AND evaluated.submitted_at IS NOT NULL
  AND evaluated.terminal_at >= evaluated.submitted_at
 GROUP BY evaluated.channel_id
)
SELECT selected.id, bucket.value::integer AS bucket_index,
 coalesce(counts.succeeded,0)::bigint AS succeeded,
 coalesce(counts.failed,0)::bigint AS failed
 ,coalesce(latency.latency_samples,0)::bigint AS latency_samples
 ,coalesce(latency.latency_p50_ms,0)::bigint AS latency_p50_ms
 ,coalesce(latency.latency_p95_ms,0)::bigint AS latency_p95_ms
FROM selected CROSS JOIN generate_series(0, sqlc.arg(bucket_count)::integer - 1) AS bucket(value)
LEFT JOIN counts ON counts.channel_id=selected.id AND counts.bucket_index=bucket.value
LEFT JOIN latency ON latency.channel_id=selected.id
ORDER BY selected.id,bucket.value;
