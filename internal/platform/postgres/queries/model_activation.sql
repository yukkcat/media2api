-- name: LockOperatorActivationRevision :one
SELECT status
FROM model_revisions
WHERE tenant_id = sqlc.arg(tenant_id)
  AND public_model_id = sqlc.arg(public_model_id)
  AND id = sqlc.arg(revision_id)
FOR SHARE;

-- name: LockOperatorActivationRoute :one
SELECT route.channel_id
FROM model_revision_routes AS route
JOIN channels AS channel ON channel.tenant_id = route.tenant_id AND channel.id = route.channel_id
WHERE route.tenant_id = sqlc.arg(tenant_id)
  AND route.model_revision_id = sqlc.arg(revision_id)
  AND route.status = 'ACTIVE'
  AND channel.status = 'ACTIVE'
ORDER BY route.channel_id
LIMIT 1
FOR SHARE OF route, channel;

-- name: SwitchOperatorActiveRevision :one
UPDATE public_models
SET active_revision_id = sqlc.arg(revision_id), updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND deleted_at IS NULL
  AND id = sqlc.arg(public_model_id)
  AND active_revision_id IS NOT DISTINCT FROM sqlc.narg(expected_active_revision_id)::text
RETURNING id, tenant_id, public_id, status, active_revision_id, created_at, updated_at;
