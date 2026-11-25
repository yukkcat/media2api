-- name: ResolveRoutingChannelCandidates :many
SELECT
    route.route_priority,
    route.route_weight,
    route.channel_id,
    route.upstream_model_id,
    route.adapter_revision,
    route.template_revision,

    channel.protocol,
    channel.response_rules,
    channel.processing_policy,
    channel.max_remote_operations AS max_channel_remote_operations,
    COALESCE(policy.version,0)::bigint AS image_rule_version,
    COALESCE(policy.rules,'[]'::jsonb)::jsonb AS image_rules,
    revision.capabilities AS model_capabilities
FROM model_revision_routes AS route
JOIN channels AS channel
  ON channel.tenant_id = route.tenant_id
 AND channel.id = route.channel_id
JOIN model_revisions revision ON revision.tenant_id=route.tenant_id AND revision.id=route.model_revision_id
LEFT JOIN LATERAL (
 SELECT version,rules FROM channel_image_rule_versions
 WHERE tenant_id=channel.tenant_id AND channel_id=channel.id ORDER BY version DESC LIMIT 1
) policy ON true
WHERE route.tenant_id = sqlc.arg(tenant_id)
  AND route.model_revision_id = sqlc.arg(model_revision_id)
  AND (sqlc.arg(target_channel_id)::text = '' OR route.channel_id = sqlc.arg(target_channel_id)::text)
  AND route.status = 'ACTIVE'
  AND channel.status = 'ACTIVE'
  AND (
    (
      channel.protocol IN ('FAKE', 'OPENAI', 'MEDIA2API', 'GEMINI')
      AND route.template_revision = ''
    )
    OR (
      channel.protocol = 'CUSTOM'
      AND (
        (
          route.template_revision = ''
          AND route.adapter_revision ~ '^plugin/[A-Za-z0-9][A-Za-z0-9._~-]{0,127}/[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$'
        )
        OR (
          route.template_revision <> ''
          AND EXISTS (
        SELECT 1
        FROM protocol_templates AS template
        WHERE template.revision = route.template_revision
          AND template.protocol = channel.protocol
          AND template.adapter_revision = route.adapter_revision
          AND template.status = 'PUBLISHED'
          )
        )
      )
    )
  )
ORDER BY route.route_priority, route.channel_id
LIMIT sqlc.arg(candidate_limit);

-- name: ResolveRoutingCredentialCandidates :many
SELECT
    credential.id
FROM provider_credentials AS credential
JOIN channels AS channel ON channel.tenant_id = credential.tenant_id AND channel.id = credential.channel_id
WHERE credential.tenant_id = sqlc.arg(tenant_id)
  AND credential.channel_id = sqlc.arg(channel_id)
  AND credential.status = 'ACTIVE'
ORDER BY credential.id
LIMIT sqlc.arg(candidate_limit);
