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
 SELECT channels.id FROM channels
 WHERE channels.deleted_at IS NULL AND channels.tenant_id=sqlc.arg(tenant_id) AND channels.id=ANY(sqlc.arg(channel_ids)::text[])
), counts AS (
 SELECT attempt.channel_id,
  floor(extract(epoch FROM (attempt.terminal_at-sqlc.arg(bucket_origin)::timestamptz))/sqlc.arg(bucket_seconds)::integer)::integer AS bucket_index,
  count(*) FILTER (WHERE attempt.status='SUCCEEDED')::bigint AS succeeded,
  count(*) FILTER (WHERE attempt.status IN ('REJECTED','RETRYABLE_FAILED','FAILED'))::bigint AS failed
 FROM attempts attempt JOIN selected ON selected.id=attempt.channel_id
 WHERE attempt.tenant_id=sqlc.arg(tenant_id)
  AND attempt.terminal_at>=sqlc.arg(from_time)::timestamptz AND attempt.terminal_at<sqlc.arg(to_time)::timestamptz
  AND attempt.status IN ('SUCCEEDED','REJECTED','RETRYABLE_FAILED','FAILED')
 GROUP BY attempt.channel_id,bucket_index
), latency AS (
 SELECT attempt.channel_id,
  count(*)::bigint AS latency_samples,
  round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p50_ms,
  round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (attempt.terminal_at - attempt.submitted_at)) * 1000))::bigint AS latency_p95_ms
 FROM attempts attempt JOIN selected ON selected.id=attempt.channel_id
 WHERE attempt.tenant_id=sqlc.arg(tenant_id)
  AND attempt.terminal_at>=sqlc.arg(from_time)::timestamptz AND attempt.terminal_at<sqlc.arg(to_time)::timestamptz
  AND attempt.status='SUCCEEDED'
  AND attempt.submitted_at IS NOT NULL
  AND attempt.terminal_at >= attempt.submitted_at
 GROUP BY attempt.channel_id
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
