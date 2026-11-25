-- A bounded current-mapping projection; no remote model discovery or secrets.
-- name: OperatorChannelExists :one
SELECT EXISTS (SELECT 1 FROM channels WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(channel_id));

-- name: ListOperatorChannelModels :many
SELECT
    sqlc.embed(public_models),
    sqlc.embed(model_revisions),
    sqlc.embed(model_revision_routes)
FROM model_revision_routes
JOIN model_revisions
  ON model_revisions.tenant_id = model_revision_routes.tenant_id
 AND model_revisions.id = model_revision_routes.model_revision_id
JOIN public_models
  ON public_models.tenant_id = model_revisions.tenant_id
 AND public_models.id = model_revisions.public_model_id
 AND public_models.active_revision_id = model_revisions.id
 AND public_models.deleted_at IS NULL
WHERE model_revision_routes.tenant_id = sqlc.arg(tenant_id)
  AND model_revision_routes.channel_id = sqlc.arg(channel_id)
  AND model_revisions.status = 'PUBLISHED'
  AND public_models.id > sqlc.arg(after_id)
ORDER BY public_models.id ASC
LIMIT sqlc.arg(read_limit);
