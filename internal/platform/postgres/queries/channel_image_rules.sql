-- name: GetChannelImageRules :one
SELECT channel.id, COALESCE(policy.version,0)::bigint AS version,
       COALESCE(policy.rules,'[]'::jsonb)::jsonb AS rules
FROM channels channel
LEFT JOIN LATERAL (
 SELECT version,rules FROM channel_image_rule_versions
 WHERE tenant_id=channel.tenant_id AND channel_id=channel.id ORDER BY version DESC LIMIT 1
) policy ON true
WHERE channel.deleted_at IS NULL AND channel.tenant_id=sqlc.arg(tenant_id) AND channel.id=sqlc.arg(channel_id);

-- name: InsertChannelImageRules :exec
INSERT INTO channel_image_rule_versions (tenant_id,channel_id,version,rules)
VALUES (sqlc.arg(tenant_id),sqlc.arg(channel_id),sqlc.arg(version),sqlc.arg(rules));
