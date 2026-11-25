-- Bounded current model routing projection. The page CTE applies the cursor
-- before joining routes so pagination is by public model, not route row.
-- name: ListOperatorModelRouting :many
WITH model_page AS MATERIALIZED (
    SELECT public_models.id, public_models.tenant_id, public_models.public_id,
           public_models.status, public_models.active_revision_id, public_models.created_at, public_models.updated_at
    FROM public_models
    WHERE public_models.deleted_at IS NULL AND public_models.tenant_id = sqlc.arg(tenant_id)
      AND public_models.id > sqlc.arg(after_id)
    ORDER BY public_models.id ASC
    LIMIT sqlc.arg(read_limit)
)
SELECT
    model_page.id,
    model_page.tenant_id,
    model_page.public_id,
    model_page.status,
    model_page.active_revision_id,
    model_page.created_at,
    model_page.updated_at,
    revision.id AS revision_id,
    revision.tenant_id AS revision_tenant_id,
    revision.public_model_id AS revision_public_model_id,
    revision.revision AS revision_number,
    revision.status AS revision_status,
    revision.scheduling_domain_id,
    revision.capabilities,
    revision.partial_output_policy,
    revision.created_at AS revision_created_at,
    route.tenant_id AS route_tenant_id,
    route.model_revision_id AS route_model_revision_id,
    route.channel_id AS route_channel_id,
    route.route_priority,
    route.route_weight,
    route.upstream_model_id,
    route.adapter_revision,
    route.template_revision,

    route.status AS route_status,
    route.created_at AS route_created_at
FROM model_page
LEFT JOIN model_revisions AS revision
  ON revision.tenant_id = model_page.tenant_id
 AND revision.id = model_page.active_revision_id
 AND revision.status = 'PUBLISHED'
LEFT JOIN model_revision_routes AS route
  ON route.tenant_id = revision.tenant_id
 AND route.model_revision_id = revision.id
ORDER BY model_page.id ASC, route.channel_id ASC NULLS LAST;
