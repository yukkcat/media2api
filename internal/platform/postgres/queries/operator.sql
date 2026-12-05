-- Operator Catalog reads are deliberately keyset-paginated. They never use
-- OFFSET, count the full relation, or read Credential secret envelopes.

-- Operator writes are intentionally kept in this file with the catalog reads
-- so the control-plane adapter cannot be reused by the execution hot path.
-- Credential inserts return metadata only; the encrypted envelope is never
-- selected back into an Operator response.

-- Client Key inserts return metadata only. The plaintext token is generated
-- by the control-plane manager; PostgreSQL stores only its verifier and an
-- encrypted envelope used by the explicit operator reveal action.

-- Client Key creation returns metadata and never returns the secret hash. The
-- caller-facing token is generated and shown exactly once by the control-plane
-- manager; grants are inserted in the same transaction as this row.

-- name: InsertOperatorClientKey :one
INSERT INTO client_keys (
    id,
    tenant_id,
    key_prefix,
    secret_hash,
    secret_envelope,
    secret_key_version,
    status,
    protocol_mode,
    allowed_protocols
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(key_prefix),
    sqlc.arg(secret_hash),
    sqlc.arg(secret_envelope),
    sqlc.arg(secret_key_version),
    sqlc.arg(status),
    sqlc.arg(protocol_mode),
    sqlc.arg(allowed_protocols)
)
RETURNING id, tenant_id, key_prefix, status, config_version,
    created_at, updated_at, last_used_at;

-- name: GetOperatorClientKeySecret :one
SELECT secret_envelope, secret_key_version
FROM client_keys
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND deleted_at IS NULL;

-- name: InsertOperatorClientKeyGrant :exec
INSERT INTO client_key_model_grants (tenant_id, client_key_id, public_model_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(client_key_id), sqlc.arg(public_model_id));

-- name: GetOperatorClientKey :one
SELECT
    client.id,
    client.tenant_id,
    client.key_prefix,
    client.status,
    client.config_version,
    client.protocol_mode,
    client.allowed_protocols,
    ARRAY(
        SELECT model.public_id
        FROM client_key_model_grants AS grant_row
        JOIN public_models AS model
          ON model.tenant_id = grant_row.tenant_id
         AND model.id = grant_row.public_model_id
        WHERE grant_row.tenant_id = client.tenant_id
          AND grant_row.client_key_id = client.id
        ORDER BY model.public_id
    )::text[] AS allowed_models,
    client.created_at,
    client.updated_at,
    client.last_used_at
FROM client_keys AS client
WHERE client.tenant_id = sqlc.arg(tenant_id)
  AND client.id = sqlc.arg(id);

-- Lock only this Client Key. NO KEY UPDATE remains compatible with foreign-key
-- references created by already accepted Jobs while serializing status edits.
-- name: LockOperatorClientKeyStatus :one
SELECT status, config_version, protocol_mode, allowed_protocols
FROM client_keys
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- name: UpdateOperatorClientKeyStatus :execrows
UPDATE client_keys
SET status = sqlc.arg(status), config_version = config_version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND deleted_at IS NULL
  AND config_version = sqlc.arg(expected_version);

-- name: DeleteOperatorClientKey :execrows
UPDATE client_keys
SET status = 'DISABLED', deleted_at = clock_timestamp(),
    config_version = config_version + 1, updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND deleted_at IS NULL
  AND config_version = sqlc.arg(expected_version);

-- name: InsertOperatorRoute :one
INSERT INTO model_revision_routes (
    tenant_id,
    model_revision_id,
    channel_id,
    route_priority,
    route_weight,
    upstream_model_id,
    adapter_revision,
    template_revision,
    status
) VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(model_revision_id),
    sqlc.arg(channel_id),
    sqlc.arg(route_priority),
    sqlc.arg(route_weight),
    sqlc.arg(upstream_model_id),
    sqlc.arg(adapter_revision),
    sqlc.arg(template_revision),
    sqlc.arg(status)
)
RETURNING tenant_id, model_revision_id, channel_id, route_priority, route_weight,
    upstream_model_id, adapter_revision, template_revision,
    status, created_at;

-- name: InsertOperatorPublicModel :one
INSERT INTO public_models (id, tenant_id, public_id, status)
VALUES (sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(public_id), sqlc.arg(status))
RETURNING id, tenant_id, public_id, status, active_revision_id, created_at, updated_at;

-- name: LockOperatorPublicModel :one
SELECT id, tenant_id, public_id, status, active_revision_id, created_at, updated_at
FROM public_models
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
FOR UPDATE;

-- name: NextOperatorModelRevision :one
SELECT COALESCE(MAX(revision), 0)::bigint + 1 AS next_revision
FROM model_revisions
WHERE tenant_id = sqlc.arg(tenant_id)
  AND public_model_id = sqlc.arg(public_model_id);

-- name: InsertOperatorModelRevision :one
INSERT INTO model_revisions (
    id, tenant_id, public_model_id, revision, status, scheduling_domain_id,
    capabilities,
    partial_output_policy
) VALUES (
    sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(public_model_id), sqlc.arg(revision),
    sqlc.arg(status), sqlc.arg(scheduling_domain_id), sqlc.arg(capabilities),
    sqlc.arg(partial_output_policy)
)
RETURNING id, tenant_id, public_model_id, revision, status, scheduling_domain_id,
    capabilities,
    partial_output_policy, created_at;

-- name: ActivateOperatorPublicModelRevision :exec
UPDATE public_models
SET active_revision_id = sqlc.arg(revision_id), updated_at = now()
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(public_model_id)
  AND active_revision_id IS NULL;

-- name: InsertOperatorChannel :one
INSERT INTO channels (
    id,
    tenant_id,
    name,
    protocol,
    adapter_revision,
    template_revision,
    plugin_id,
    plugin_version,
    base_url,
    status,
    priority,
    weight,
    max_remote_operations
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(name),
    sqlc.arg(protocol),
    sqlc.arg(adapter_revision),
    sqlc.arg(template_revision),
    NULLIF(sqlc.arg(plugin_id)::text, ''),
    NULLIF(sqlc.arg(plugin_version)::text, ''),
    sqlc.arg(base_url),
    sqlc.arg(status),
    sqlc.arg(priority),
    sqlc.arg(weight),
    sqlc.arg(max_remote_operations)
)
RETURNING id, tenant_id, name, protocol, adapter_revision, template_revision, COALESCE(plugin_id, '')::text AS plugin_id, COALESCE(plugin_version, '')::text AS plugin_version, base_url, status, config_version, priority, weight, max_remote_operations, created_at, updated_at;

-- name: InsertOperatorCredential :one
INSERT INTO provider_credentials (
    id,
    tenant_id,
    channel_id,
    name,
    secret_envelope,
    key_version,
    status,
    priority,
    weight
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(channel_id),
    sqlc.arg(name),
    sqlc.arg(secret_envelope),
    sqlc.arg(key_version),
    sqlc.arg(status),
    sqlc.arg(priority),
    sqlc.arg(weight)
)
RETURNING
    id,
    tenant_id,
    channel_id,
    name,
    (secret_envelope IS NOT NULL)::boolean AS secret_configured,
    key_version,
    status,
    config_version,
    priority,
    weight,
    created_at,
    updated_at;

-- name: ListOperatorTenants :many
SELECT id, name, status, created_at, updated_at
FROM tenants
WHERE id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(read_limit);

-- Status edits lock only the named configuration row. NO KEY UPDATE remains
-- compatible with references from Attempts and the per-resource projection.
-- name: LockOperatorChannelStatus :one
SELECT status, config_version FROM channels
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR NO KEY UPDATE;

-- name: UpdateOperatorChannelStatus :execrows
UPDATE channels
SET status = sqlc.arg(status), config_version = config_version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
  AND deleted_at IS NULL AND config_version = sqlc.arg(expected_version);

-- name: GetOperatorChannel :one
SELECT id, tenant_id, name, protocol, adapter_revision, template_revision, COALESCE(plugin_id, '')::text AS plugin_id, COALESCE(plugin_version, '')::text AS plugin_version, base_url, status, config_version,
    priority, weight, max_remote_operations, created_at, updated_at
FROM channels
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);

-- name: GetOperatorChannelRuntimeConfigs :many
SELECT id, tenant_id, max_remote_operations
FROM channels
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id)
  AND id = ANY(sqlc.arg(channel_ids)::text[])
ORDER BY id;

-- Channel connection metadata uses the same config_version as status changes.
-- The row is locked before the application compares values and performs this
-- update, so the mutation and its projection stay in one transaction.
-- name: LockOperatorChannelConfig :one
SELECT id, tenant_id, name, protocol, adapter_revision, template_revision, COALESCE(plugin_id, '')::text AS plugin_id, COALESCE(plugin_version, '')::text AS plugin_version, base_url, status, config_version,
    priority, weight, max_remote_operations, created_at, updated_at
FROM channels
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR NO KEY UPDATE;

-- name: UpdateOperatorChannelConfig :execrows
UPDATE channels
SET name = CASE WHEN sqlc.arg(name_set)::boolean THEN sqlc.arg(name) ELSE name END,
    base_url = CASE WHEN sqlc.arg(base_url_set)::boolean THEN sqlc.arg(base_url) ELSE base_url END,
    protocol = CASE WHEN sqlc.arg(protocol_set)::boolean THEN sqlc.arg(protocol) ELSE protocol END,
    adapter_revision = CASE WHEN sqlc.arg(adapter_revision_set)::boolean THEN sqlc.arg(adapter_revision) ELSE adapter_revision END,
    template_revision = CASE WHEN sqlc.arg(template_revision_set)::boolean THEN sqlc.arg(template_revision) ELSE template_revision END,
    plugin_id = CASE WHEN sqlc.arg(plugin_package_set)::boolean THEN NULLIF(sqlc.arg(plugin_id)::text, '') ELSE plugin_id END,
    plugin_version = CASE WHEN sqlc.arg(plugin_package_set)::boolean THEN NULLIF(sqlc.arg(plugin_version)::text, '') ELSE plugin_version END,
    priority = CASE WHEN sqlc.arg(priority_set)::boolean THEN sqlc.arg(priority) ELSE priority END,
    weight = CASE WHEN sqlc.arg(weight_set)::boolean THEN sqlc.arg(weight) ELSE weight END,
    max_remote_operations = CASE WHEN sqlc.arg(max_remote_operations_set)::boolean THEN sqlc.arg(max_remote_operations) ELSE max_remote_operations END,
    config_version = config_version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = sqlc.arg(id)
  AND config_version = sqlc.arg(expected_version);

-- name: LockOperatorCredentialStatus :one
SELECT status, config_version FROM provider_credentials
WHERE tenant_id = sqlc.arg(tenant_id) AND channel_id = sqlc.arg(channel_id)
  AND id = sqlc.arg(id)
FOR NO KEY UPDATE;

-- name: LockOperatorActiveChannelCredentials :many
SELECT id, config_version, name, priority, weight
FROM provider_credentials
WHERE tenant_id = sqlc.arg(tenant_id) AND channel_id = sqlc.arg(channel_id) AND status = 'ACTIVE'
ORDER BY id
FOR NO KEY UPDATE;

-- name: UpdateOperatorCredentialStatus :execrows
UPDATE provider_credentials
SET status = sqlc.arg(status), config_version = config_version + 1,
    updated_at = clock_timestamp()
WHERE tenant_id = sqlc.arg(tenant_id) AND channel_id = sqlc.arg(channel_id)
  AND id = sqlc.arg(id) AND config_version = sqlc.arg(expected_version);

-- name: GetOperatorCredential :one
SELECT id, tenant_id, channel_id, name,
    (secret_envelope IS NOT NULL)::boolean AS secret_configured,
    key_version, status, config_version, priority, weight,
    created_at, updated_at
FROM provider_credentials
WHERE tenant_id = sqlc.arg(tenant_id) AND channel_id = sqlc.arg(channel_id)
  AND id = sqlc.arg(id);

-- name: ListOperatorClientKeys :many
SELECT
    client.id,
    client.tenant_id,
    client.key_prefix,
    client.status,
    client.config_version,
    client.protocol_mode,
    client.allowed_protocols,
    ARRAY(
        SELECT model.public_id
        FROM client_key_model_grants AS grant_row
        JOIN public_models AS model
          ON model.tenant_id = grant_row.tenant_id
         AND model.id = grant_row.public_model_id
        WHERE grant_row.tenant_id = client.tenant_id
          AND grant_row.client_key_id = client.id
        ORDER BY model.public_id
    )::text[] AS allowed_models,
    client.created_at,
    client.updated_at,
    client.last_used_at
FROM client_keys AS client
WHERE client.tenant_id = sqlc.arg(tenant_id)
  AND client.id > sqlc.arg(after_id)
  AND client.deleted_at IS NULL
ORDER BY client.id
LIMIT sqlc.arg(read_limit);

-- name: ListOperatorPublicModels :many
SELECT id, tenant_id, public_id, status, active_revision_id, created_at, updated_at
FROM public_models
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id)
  AND id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(read_limit);

-- name: ListOperatorPublicModelsByIDs :many
SELECT id, tenant_id, public_id, status, active_revision_id, created_at, updated_at
FROM public_models
WHERE deleted_at IS NULL
  AND tenant_id = sqlc.arg(tenant_id)
  AND id = ANY(sqlc.arg(model_ids)::text[])
ORDER BY id;

-- name: ListOperatorModelRevisions :many
SELECT
    id,
    tenant_id,
    public_model_id,
    revision,
    status,
    scheduling_domain_id,
    capabilities,
    partial_output_policy,
    created_at
FROM model_revisions
WHERE tenant_id = sqlc.arg(tenant_id)
  AND public_model_id = sqlc.arg(parent_id)
  AND id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(read_limit);

-- name: ListOperatorChannels :many
SELECT channels.id, channels.tenant_id, channels.name, channels.protocol, channels.adapter_revision, channels.template_revision, COALESCE(channels.plugin_id, '')::text AS plugin_id, COALESCE(channels.plugin_version, '')::text AS plugin_version, channels.base_url, channels.status, channels.config_version, channels.priority, channels.weight, channels.max_remote_operations, channels.created_at, channels.updated_at,
    (SELECT count(*)
     FROM channels AS total_channels
     WHERE total_channels.deleted_at IS NULL
       AND total_channels.tenant_id = channels.tenant_id
       AND (sqlc.arg(adapter_revision)::text = '' OR total_channels.adapter_revision = sqlc.arg(adapter_revision))
       AND (sqlc.arg(protocol)::text = '' OR total_channels.protocol = sqlc.arg(protocol))) AS total_count,
    (SELECT count(*)
     FROM model_revision_routes AS route
     JOIN model_revisions AS revision
       ON revision.tenant_id = route.tenant_id AND revision.id = route.model_revision_id
     JOIN public_models AS model
       ON model.tenant_id = revision.tenant_id AND model.id = revision.public_model_id
      AND model.active_revision_id = revision.id AND model.deleted_at IS NULL
     WHERE route.tenant_id = channels.tenant_id AND route.channel_id = channels.id
       AND revision.status = 'PUBLISHED') AS model_count
FROM channels
WHERE channels.deleted_at IS NULL AND channels.tenant_id = sqlc.arg(tenant_id)
  AND channels.id > sqlc.arg(after_id)
  AND (sqlc.arg(adapter_revision)::text = '' OR channels.adapter_revision = sqlc.arg(adapter_revision))
  AND (sqlc.arg(protocol)::text = '' OR channels.protocol = sqlc.arg(protocol))
ORDER BY channels.id
LIMIT sqlc.arg(read_limit);

-- name: ListOperatorCredentials :many
SELECT
    id,
    tenant_id,
    channel_id,
    name,
    (secret_envelope IS NOT NULL)::boolean AS secret_configured,
    key_version,
    status,
    config_version,
    priority,
    weight,
    created_at,
    updated_at
FROM provider_credentials
WHERE tenant_id = sqlc.arg(tenant_id)
  AND channel_id = sqlc.arg(parent_id)
  AND status = 'ACTIVE'
  AND id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(read_limit);

-- name: ListOperatorRoutes :many
SELECT
    tenant_id,
    model_revision_id,
    channel_id,
    route_priority,
    route_weight,
    upstream_model_id,
    adapter_revision,
    template_revision,
    status,
    created_at
FROM model_revision_routes
WHERE tenant_id = sqlc.arg(tenant_id)
  AND model_revision_id = sqlc.arg(parent_id)
  AND channel_id > sqlc.arg(after_id)
ORDER BY channel_id
LIMIT sqlc.arg(read_limit);

-- One row per accepted Job for the Operator usage log. Attempt and Artifact
-- details are aggregated here so internal retries never become log entries.
-- name: ListOperatorUsageLogs :many
WITH page AS MATERIALIZED (
SELECT
    job.id,
    job.tenant_id,
    job.client_key_id,
    client.key_prefix AS client_key_prefix,
    COALESCE(model.public_id, job.public_model_id) AS public_model_id,
    job.request_id,
    job.client_protocol,
    COALESCE(job.canonical_request->>'kind', 'unknown')::text AS media_kind,
    COALESCE(job.canonical_request->>'operation', 'unknown')::text AS operation,
    (COALESCE(job.canonical_request #>> '{native_request,stream}', 'false') = 'true')::boolean AS is_stream,
    job.status,
    job.created_at,
    job.updated_at,
    job.terminal_at,
    job.expected_outputs,
    COALESCE((SELECT exchange.response_status
     FROM operator_usage_http_exchanges AS exchange
     WHERE exchange.tenant_id = job.tenant_id AND exchange.job_id = job.id
     ORDER BY exchange.created_at DESC, exchange.request_id DESC LIMIT 1), 0)::integer AS client_status_code,
    COALESCE((SELECT exchange.response_status
     FROM operator_usage_provider_http_exchanges AS exchange
     WHERE exchange.tenant_id = job.tenant_id AND exchange.job_id = job.id
     ORDER BY exchange.created_at DESC, exchange.request_id DESC LIMIT 1), 0)::integer AS upstream_status_code,
    COALESCE((SELECT SUM((attempt.completion #>> '{result,token_usage,input_tokens}')::numeric)::text
     FROM attempts AS attempt
     WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
       AND attempt.completion #>> '{result,token_usage,input_tokens}' ~ '^[0-9]+$'), '')::text AS input_tokens,
    COALESCE((SELECT SUM((attempt.completion #>> '{result,token_usage,output_tokens}')::numeric)::text
     FROM attempts AS attempt
     WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
       AND attempt.completion #>> '{result,token_usage,output_tokens}' ~ '^[0-9]+$'), '')::text AS output_tokens,
    CASE latest.resolved_delivery
        WHEN 'FORCE_URL' THEN 'URL'
        WHEN 'FORCE_BASE64' THEN 'BASE64'
        ELSE CASE job.delivery
            WHEN 'url' THEN 'URL'
            WHEN 'base64' THEN 'BASE64'
            WHEN 'auto' THEN 'AUTO'
            ELSE 'ARTIFACT'
        END
    END::text AS response_format,
    delivery.mode::text AS delivery_mode,
    delivery.upstream_format::text AS upstream_delivery_format,
    delivery.storage_profile_name::text AS storage_profile_name,
    COALESCE(latest.channel_id, '')::text AS channel_id,
    channel.name AS channel_name,
    COALESCE(latest.protocol, '')::text AS provider_protocol,
    COALESCE(latest.upstream_model_id, '')::text AS upstream_model_id
FROM jobs AS job
JOIN client_keys AS client
  ON client.tenant_id = job.tenant_id AND client.id = job.client_key_id
LEFT JOIN public_models AS model
  ON model.tenant_id = job.tenant_id AND model.id = job.public_model_id
LEFT JOIN LATERAL (
    SELECT attempt.id, attempt.channel_id, attempt.protocol, attempt.upstream_model_id,
           attempt.processing_policy_snapshot #>> '{media,delivery}' AS resolved_delivery,
           attempt.completion AS completion
    FROM attempts AS attempt
    WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
    ORDER BY attempt.sequence DESC
    LIMIT 1
) AS latest ON TRUE
CROSS JOIN LATERAL (
    SELECT
        resolved.mode,
        CASE
            WHEN job.status <> 'SUCCEEDED' THEN ''
            WHEN resolved.mode = 'UPSTREAM_URL' THEN 'URL'
            WHEN resolved.mode = 'BASE64_DIRECT' THEN 'BASE64'
            WHEN resolved.provider_has_inline THEN 'BASE64'
            WHEN resolved.provider_has_body THEN 'URL'
            WHEN latest.protocol IN ('GEMINI', 'IMAGEN') THEN 'BASE64'
            ELSE ''
        END AS upstream_format,
        resolved.storage_profile_name
    FROM (
        SELECT
            CASE
                WHEN job.status <> 'SUCCEEDED' THEN ''
                WHEN fmt.val = 'BASE64' OR (
                    fmt.val = 'AUTO' AND (
                        job.client_protocol IN ('GEMINI', 'IMAGEN') OR storage_facts.client_has_inline
                    )
                ) THEN
                    CASE WHEN storage_facts.has_object OR storage_facts.has_local THEN 'BASE64_STORED' ELSE 'BASE64_DIRECT' END
                WHEN fmt.val = 'ARTIFACT' THEN
                    CASE
                        WHEN storage_facts.has_object THEN 'OBJECT_URL'
                        WHEN storage_facts.has_local THEN 'LOCAL_URL'
                        WHEN storage_facts.has_external_link THEN 'UPSTREAM_URL'
                        ELSE 'ARTIFACT'
                    END
                ELSE
                    CASE
                        WHEN storage_facts.has_object THEN 'OBJECT_URL'
                        WHEN storage_facts.has_local THEN 'LOCAL_URL'
                        ELSE 'UPSTREAM_URL'
                    END
            END AS mode,
            storage_facts.provider_has_inline,
            storage_facts.provider_has_body,
            storage_facts.storage_profile_name
        FROM (
            SELECT CASE latest.resolved_delivery
                WHEN 'FORCE_URL' THEN 'URL'
                WHEN 'FORCE_BASE64' THEN 'BASE64'
                ELSE CASE job.delivery
                    WHEN 'url' THEN 'URL'
                    WHEN 'base64' THEN 'BASE64'
                    WHEN 'auto' THEN 'AUTO'
                    ELSE 'ARTIFACT'
                END
            END AS val
        ) AS fmt, (
            SELECT
                EXISTS (
                    SELECT 1 FROM operator_usage_http_exchanges AS ex
                    WHERE ex.tenant_id = job.tenant_id AND ex.job_id = job.id
                      AND strpos(ex.response_body, '[image data omitted]') > 0
                ) AS client_has_inline,
                EXISTS (
                    SELECT 1 FROM operator_usage_provider_http_exchanges AS ex
                    WHERE ex.tenant_id = job.tenant_id AND ex.job_id = job.id
                      AND (latest.id IS NULL OR ex.attempt_id = latest.id)
                      AND strpos(ex.response_body, '[image data omitted]') > 0
                ) AS provider_has_inline,
                EXISTS (
                    SELECT 1 FROM operator_usage_provider_http_exchanges AS ex
                    WHERE ex.tenant_id = job.tenant_id AND ex.job_id = job.id
                      AND (latest.id IS NULL OR ex.attempt_id = latest.id)
                      AND ex.response_status BETWEEN 200 AND 299
                      AND ex.response_body <> ''
                ) AS provider_has_body,
                EXISTS (
                    SELECT 1 FROM artifacts AS a
                    WHERE a.tenant_id = job.tenant_id AND a.job_id = job.id
                      AND a.kind = 'OUTPUT' AND a.content_status = 'AVAILABLE'
                      AND a.store IS NOT NULL AND a.store <> 'local'
                ) AS has_object,
                EXISTS (
                    SELECT 1 FROM artifacts AS a
                    WHERE a.tenant_id = job.tenant_id AND a.job_id = job.id
                      AND a.kind = 'OUTPUT' AND a.content_status = 'AVAILABLE'
                      AND a.store = 'local'
                ) AS has_local,
                EXISTS (
                    SELECT 1 FROM public_image_links AS l
                    WHERE l.tenant_id = job.tenant_id AND l.job_id = job.id
                ) AS has_external_link,
                COALESCE((
                    SELECT p.name
                    FROM artifacts AS a
                    JOIN object_store_profiles AS p ON p.id = a.storage_profile_id
                    WHERE a.tenant_id = job.tenant_id AND a.job_id = job.id
                      AND a.kind = 'OUTPUT' AND a.content_status = 'AVAILABLE'
                    ORDER BY a.id DESC
                    LIMIT 1
                ), '') AS storage_profile_name
        ) AS storage_facts
    ) AS resolved
) AS delivery
LEFT JOIN channels AS channel
  ON channel.tenant_id = job.tenant_id AND channel.id = latest.channel_id
WHERE job.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(after_id)::text = '' OR job.id < sqlc.arg(after_id)::text)
  AND (sqlc.arg(job_id)::text = '' OR job.id = sqlc.arg(job_id)::text)
  AND (sqlc.arg(include_hidden)::boolean OR NOT EXISTS (
      SELECT 1 FROM operator_usage_log_hidden AS hidden
      WHERE hidden.tenant_id = job.tenant_id AND hidden.job_id = job.id
  ))
  AND (NOT sqlc.arg(managed_images_only)::boolean OR (job.status = 'SUCCEEDED' AND EXISTS (
      SELECT 1 FROM artifacts AS retained_image
      WHERE retained_image.tenant_id = job.tenant_id AND retained_image.job_id = job.id
        AND retained_image.kind = 'OUTPUT'
        AND retained_image.content_status = 'AVAILABLE' AND retained_image.retention_status = 'RETAINED'
        AND retained_image.media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml')
        AND (retained_image.expires_at IS NULL OR retained_image.expires_at > statement_timestamp())
  )))
  AND (cardinality(sqlc.arg(statuses)::text[]) = 0 OR job.status = ANY(sqlc.arg(statuses)::text[]))
  AND (sqlc.arg(delivery_mode)::text = '' OR (job.status = 'SUCCEEDED' AND delivery.mode = sqlc.arg(delivery_mode)::text))
  AND (sqlc.arg(model)::text = '' OR model.public_id = sqlc.arg(model)::text)
  AND (sqlc.arg(client_key_id)::text = '' OR job.client_key_id = sqlc.arg(client_key_id)::text)
  AND (sqlc.arg(channel_id)::text = '' OR EXISTS (
      SELECT 1 FROM attempts AS matching
      JOIN channels AS matching_channel ON matching_channel.tenant_id = matching.tenant_id AND matching_channel.id = matching.channel_id
      WHERE matching.tenant_id = job.tenant_id AND matching.job_id = job.id AND matching.channel_id = sqlc.arg(channel_id)::text
      AND (sqlc.arg(channel_outcome)::text = '' OR
           (sqlc.arg(channel_outcome)::text = 'success' AND matching.status = 'SUCCEEDED' AND (
               COALESCE(matching_channel.response_rules->>'mode', 'plugin') <> 'custom' OR COALESCE((
                   SELECT EXISTS (
                       SELECT 1
                       FROM unnest(string_to_array(COALESCE(matching_channel.response_rules->>'success_codes', ''), ',')) AS raw_token
                       CROSS JOIN LATERAL (SELECT regexp_match(btrim(raw_token), '^([0-9]{3})(?:\s*-\s*([0-9]{3}))?$') AS m) AS parsed
                       WHERE parsed.m IS NOT NULL
                         AND ex.response_status BETWEEN parsed.m[1]::integer AND COALESCE(parsed.m[2]::integer, parsed.m[1]::integer)
                   )
                   FROM operator_usage_provider_http_exchanges AS ex
                   WHERE ex.tenant_id = matching.tenant_id
                     AND ex.job_id = matching.job_id
                     AND ex.attempt_id = matching.id
                     AND ex.operation IN ('submit', 'poll', 'reconcile')
                     AND ex.response_status IS NOT NULL
                   ORDER BY ex.created_at DESC, ex.request_id DESC
                   LIMIT 1
               ), TRUE)
           )) OR
           (sqlc.arg(channel_outcome)::text = 'failure' AND matching.status IN ('REJECTED','RETRYABLE_FAILED','FAILED') AND (
               COALESCE(matching_channel.response_rules->>'mode', 'plugin') <> 'custom' OR (
                   SELECT CASE
                       WHEN failure_code.code BETWEEN 400 AND 599 THEN EXISTS (
                           SELECT 1
                           FROM unnest(string_to_array(COALESCE(matching_channel.response_rules->>'failure_codes', ''), ',')) AS raw_token
                           CROSS JOIN LATERAL (SELECT regexp_match(btrim(raw_token), '^([0-9]{3})(?:\s*-\s*([0-9]{3}))?$') AS m) AS parsed
                           WHERE parsed.m IS NOT NULL
                             AND failure_code.code BETWEEN parsed.m[1]::integer AND COALESCE(parsed.m[2]::integer, parsed.m[1]::integer)
                       )
                       ELSE TRUE
                   END
                   FROM (
                       SELECT CASE
                           WHEN (matching.failure->>'upstream_status') ~ '^[0-9]{3}$' THEN (matching.failure->>'upstream_status')::integer
                           WHEN matching.failure->>'class' = 'invalid_request' THEN 400
                           ELSE 0
                       END AS code
                   ) AS failure_code
               )
           )))
      AND (sqlc.arg(channel_outcome)::text = '' OR (
           (sqlc.narg(created_from)::timestamptz IS NULL OR matching.terminal_at >= sqlc.narg(created_from)::timestamptz)
       AND (sqlc.narg(created_to)::timestamptz IS NULL OR matching.terminal_at < sqlc.narg(created_to)::timestamptz)))
  ))
  AND (sqlc.arg(channel_outcome)::text <> '' OR sqlc.narg(created_from)::timestamptz IS NULL OR (
      CASE WHEN sqlc.arg(time_field)::text = 'terminal_at' THEN job.terminal_at >= sqlc.narg(created_from)::timestamptz
           ELSE job.created_at >= sqlc.narg(created_from)::timestamptz END
  ))
  AND (sqlc.arg(channel_outcome)::text <> '' OR sqlc.narg(created_to)::timestamptz IS NULL OR (
      CASE WHEN sqlc.arg(time_field)::text = 'terminal_at' THEN job.terminal_at < sqlc.narg(created_to)::timestamptz
           ELSE job.created_at < sqlc.narg(created_to)::timestamptz END
  ))
  AND (sqlc.arg(search)::text = '' OR strpos(lower(concat_ws(' ', 'job_' || job.id, 'req_' || job.request_id, model.public_id, 'ck_' || client.id, client.key_prefix, 'chn_' || latest.channel_id, channel.name, latest.upstream_model_id)), lower(sqlc.arg(search)::text)) > 0)
ORDER BY job.id DESC
LIMIT sqlc.arg(read_limit)
)
SELECT page.*, counts.artifact_count::integer AS artifact_count,
    CASE WHEN page.status <> 'SUCCEEDED' THEN 0
         ELSE GREATEST(
             counts.artifact_count,
             COALESCE((
                 SELECT CASE
                     WHEN jsonb_typeof(attempt.completion #> '{result,image_contract,assets}') = 'array'
                         THEN jsonb_array_length(attempt.completion #> '{result,image_contract,assets}')
                     WHEN jsonb_typeof(attempt.completion #> '{result,artifacts}') = 'array'
                         THEN jsonb_array_length(attempt.completion #> '{result,artifacts}')
                     WHEN (attempt.completion #>> '{result,image_contract,outcome}') IN ('no_output', 'refused')
                         THEN 0
                     ELSE page.expected_outputs
                 END
                 FROM attempts AS attempt
                 WHERE attempt.tenant_id = page.tenant_id AND attempt.job_id = page.id AND attempt.status = 'SUCCEEDED'
                 ORDER BY attempt.sequence DESC LIMIT 1
             ), 0)
         )
    END::integer AS delivered_outputs
FROM page
CROSS JOIN LATERAL (
    SELECT ((
        SELECT count(*) FROM artifacts AS artifact
        WHERE artifact.tenant_id = page.tenant_id AND artifact.job_id = page.id
          AND artifact.kind = 'OUTPUT' AND artifact.content_status <> 'RESERVED'
    ) + (
        SELECT count(*) FROM jsonb_array_elements((
            SELECT CASE WHEN attempt.status = 'SUCCEEDED' THEN attempt.completion #> '{result,artifacts}' END
            FROM attempts AS attempt WHERE attempt.tenant_id = page.tenant_id AND attempt.job_id = page.id
            ORDER BY attempt.sequence DESC LIMIT 1
        )) AS accepted(item)
        JOIN public_image_links AS link ON link.tenant_id = page.tenant_id AND link.job_id = page.id
            AND link.id = accepted.item->>'artifact_id'
        WHERE page.status = 'SUCCEEDED' AND accepted.item @> '{"external":true}'::jsonb
    ))::integer AS artifact_count
) AS counts
ORDER BY page.id DESC;

-- name: GetOperatorUsagePrompt :one
SELECT left(COALESCE(job.canonical_request->>'prompt', ''), 65536)::text AS prompt,
       (length(COALESCE(job.canonical_request->>'prompt', '')) > 65536)::boolean AS prompt_truncated,
       left(COALESCE(preparation.last_error_code, ''),256)::text AS error_code,
       left(COALESCE(preparation.last_error_message, ''),4096)::text AS error_message,
       (job.canonical_request->'image_contract')::jsonb AS image_request,
       (CASE WHEN latest.status = 'SUCCEEDED' THEN latest.image_result END)::jsonb AS image_result
FROM jobs AS job
LEFT JOIN LATERAL (
    SELECT last_error_code, last_error_message FROM input_artifact_preparations
    WHERE tenant_id=job.tenant_id AND job_id=job.id AND status='FAILED'
    ORDER BY updated_at DESC, position ASC LIMIT 1
) AS preparation ON TRUE
LEFT JOIN LATERAL (
    SELECT attempt.status, (attempt.completion->'result'->'image_contract')::jsonb AS image_result
    FROM attempts AS attempt
    WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
    ORDER BY attempt.sequence DESC LIMIT 1
) AS latest ON TRUE
WHERE job.tenant_id = sqlc.arg(tenant_id) AND job.id = sqlc.arg(job_id);

-- name: ListOperatorUsageAttempts :many
SELECT attempt.id, attempt.sequence, attempt.channel_id, channel.name AS channel_name,
    attempt.protocol, attempt.upstream_model_id, attempt.status,
    COALESCE(attempt.provider_request_id, '')::text AS provider_request_id,
    CASE WHEN attempt.status = 'SUCCEEDED' THEN ''
         ELSE left(COALESCE(attempt.failure->>'code', ''), 256) END::text AS error_code,
    CASE WHEN attempt.status = 'SUCCEEDED' THEN ''
         ELSE left(COALESCE(attempt.failure->>'message', ''), 4096) END::text AS error_message,
    COALESCE(NULLIF(attempt.failure->>'upstream_status', '')::integer, 0)::integer AS upstream_status,
    COALESCE(attempt.failure->>'class', '')::text AS failure_class,
    COALESCE(attempt.failure->>'retry', '')::text AS retry_scope,
    COALESCE(attempt.failure->>'liability', '')::text AS provider_liability,
    attempt.created_at, attempt.submitted_at, attempt.terminal_at
FROM attempts AS attempt
JOIN channels AS channel ON channel.tenant_id = attempt.tenant_id AND channel.id = attempt.channel_id
WHERE attempt.tenant_id = sqlc.arg(tenant_id) AND attempt.job_id = sqlc.arg(job_id)
ORDER BY attempt.sequence ASC LIMIT 101;

-- name: ListOperatorUsageArtifactsByJobs :many
WITH selected_jobs AS MATERIALIZED (
    SELECT j.tenant_id, j.id, j.status FROM jobs AS j
    WHERE j.tenant_id = sqlc.arg(tenant_id) AND j.id = ANY(sqlc.arg(job_ids)::text[])
), accepted AS MATERIALIZED (
    SELECT j.id AS job_id, item->>'artifact_id' AS id, item @> '{"external":true}'::jsonb AS external, position
    FROM selected_jobs AS j
    CROSS JOIN LATERAL jsonb_array_elements((
        SELECT CASE WHEN attempt.status = 'SUCCEEDED' THEN attempt.completion #> '{result,artifacts}' END
        FROM attempts AS attempt WHERE attempt.tenant_id = j.tenant_id AND attempt.job_id = j.id
        ORDER BY attempt.sequence DESC LIMIT 1
    )) WITH ORDINALITY AS outputs(item, position)
    WHERE j.status = 'SUCCEEDED'
)
SELECT job.id AS job_id, output.id, output.content_status, output.retention_status,
       COALESCE(output.media_type, '')::text AS media_type,
       output.size_bytes, output.width, output.height, output.created_at, output.expires_at,
       CASE WHEN output.store IS NULL THEN 'NONE'
            WHEN output.store = 'local' THEN 'LOCAL'
            ELSE 'OBJECT' END::text AS storage_location
FROM selected_jobs AS job
CROSS JOIN LATERAL (
    SELECT artifact.id, artifact.content_status, artifact.retention_status,
           artifact.media_type, artifact.size_bytes, artifact.width, artifact.height, artifact.created_at,
           artifact.expires_at, artifact.store, accepted.position
    FROM artifacts AS artifact
    LEFT JOIN accepted ON accepted.job_id = artifact.job_id AND accepted.id = artifact.id AND NOT accepted.external
    WHERE artifact.tenant_id = job.tenant_id AND artifact.job_id = job.id AND artifact.kind = 'OUTPUT'
      AND artifact.content_status <> 'RESERVED'
      AND (NOT sqlc.arg(managed_images_only)::boolean OR (
          artifact.content_status = 'AVAILABLE' AND artifact.retention_status = 'RETAINED'
          AND artifact.media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml')
          AND (artifact.expires_at IS NULL OR artifact.expires_at > statement_timestamp())
      ))
    UNION ALL
    SELECT link.id, 'EXTERNAL', 'UNMANAGED', link.media_type, NULL, NULL, NULL, link.created_at, NULL, NULL::text, accepted.position
    FROM accepted JOIN public_image_links AS link ON link.tenant_id = job.tenant_id AND link.job_id = job.id AND link.id = accepted.id
    WHERE accepted.external AND accepted.job_id = job.id AND NOT sqlc.arg(managed_images_only)::boolean
    ORDER BY position NULLS LAST, id LIMIT sqlc.arg(per_job_limit)::integer
) AS output
ORDER BY job.id, output.position NULLS LAST, output.id;

-- Only on an explicit preview request may an external URL leave the database.
-- The latest successful completion can reference outputs from previous image units.
-- name: GetOperatorUsageExternalImage :one
SELECT link.url, link.media_type
FROM public_image_links AS link
JOIN jobs AS job ON job.tenant_id = link.tenant_id AND job.id = link.job_id
JOIN LATERAL (
    SELECT attempt.status, attempt.completion #> '{result,artifacts}' AS outputs
    FROM attempts AS attempt WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
    ORDER BY attempt.sequence DESC LIMIT 1
) AS latest ON latest.status = 'SUCCEEDED'
WHERE link.tenant_id = sqlc.arg(tenant_id) AND link.job_id = sqlc.arg(job_id) AND link.id = sqlc.arg(artifact_id)
    AND job.status = 'SUCCEEDED'
    AND latest.outputs @> jsonb_build_array(jsonb_build_object('artifact_id',link.id,'external',true));

-- Hiding is an operator-console concern. It retains the immutable execution
-- record and artifacts so the Media Center can still request their content.
-- name: HideOperatorUsageLogs :execrows
INSERT INTO operator_usage_log_hidden (tenant_id, job_id)
SELECT job.tenant_id, job.id
FROM jobs AS job
WHERE job.tenant_id = sqlc.arg(tenant_id)
  AND job.id = ANY(sqlc.arg(job_ids)::text[])
ON CONFLICT (tenant_id, job_id) DO NOTHING;

-- Lock exact saved output images belonging to a completed successful Job.
-- The media library also includes files left by earlier attempts; they remain
-- removable even when the final completion does not reference them.
-- External links are stored separately and cannot match this projection.
-- name: LockOperatorUsageArtifactsForDeletion :many
WITH requested AS MATERIALIZED (
    SELECT entry.value->>'job_id' AS job_id, entry.value->>'artifact_id' AS artifact_id
    FROM jsonb_array_elements(sqlc.arg(artifacts)::text::jsonb) AS entry(value)
)
SELECT artifact.job_id, artifact.id
FROM requested
JOIN jobs AS job ON job.tenant_id = sqlc.arg(tenant_id) AND job.id = requested.job_id
JOIN artifacts AS artifact
  ON artifact.tenant_id = job.tenant_id
 AND artifact.job_id = job.id
 AND artifact.id = requested.artifact_id
 AND artifact.kind = 'OUTPUT'
 AND artifact.media_type LIKE 'image/%'
 AND artifact.content_status = 'AVAILABLE'
 AND artifact.retention_status IN ('RETAINED', 'DELETE_PENDING')
WHERE job.status = 'SUCCEEDED'
  AND job.terminal_at IS NOT NULL
ORDER BY artifact.tenant_id, artifact.job_id, artifact.id
FOR UPDATE OF artifact;

-- name: MarkOperatorUsageArtifactsDeletePending :execrows
WITH requested AS MATERIALIZED (
    SELECT entry.value->>'job_id' AS job_id, entry.value->>'artifact_id' AS artifact_id
    FROM jsonb_array_elements(sqlc.arg(artifacts)::text::jsonb) AS entry(value)
)
UPDATE artifacts AS artifact
SET retention_status = 'DELETE_PENDING',
    expires_at = clock_timestamp(),
    updated_at = GREATEST(artifact.updated_at, clock_timestamp()),
    version = artifact.version + 1
FROM requested
WHERE artifact.tenant_id = sqlc.arg(tenant_id)
  AND artifact.job_id = requested.job_id
  AND artifact.id = requested.artifact_id
  AND artifact.kind = 'OUTPUT'
  AND artifact.media_type LIKE 'image/%'
  AND artifact.content_status = 'AVAILABLE'
  AND artifact.retention_status IN ('RETAINED', 'DELETE_PENDING');

-- Lock accepted external image references selected for removal. These rows
-- contain only upstream URLs; removing them does not affect provider storage.
-- name: LockOperatorUsageExternalImagesForDeletion :many
WITH requested AS MATERIALIZED (
    SELECT entry.value->>'job_id' AS job_id, entry.value->>'artifact_id' AS artifact_id
    FROM jsonb_array_elements(sqlc.arg(artifacts)::text::jsonb) AS entry(value)
)
SELECT link.job_id, link.id
FROM requested
JOIN jobs AS job ON job.tenant_id = sqlc.arg(tenant_id) AND job.id = requested.job_id AND job.status = 'SUCCEEDED'
JOIN LATERAL (
    SELECT attempt.completion #> '{result,artifacts}' AS outputs
    FROM attempts AS attempt
    WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
    ORDER BY attempt.sequence DESC
    LIMIT 1
) AS latest ON TRUE
JOIN public_image_links AS link
  ON link.tenant_id = job.tenant_id AND link.job_id = job.id AND link.id = requested.artifact_id
WHERE EXISTS (
    SELECT 1
    FROM jsonb_array_elements(COALESCE(latest.outputs, '[]'::jsonb)) AS output(item)
    WHERE output.item->>'artifact_id' = link.id
      AND output.item->'external' = 'true'::jsonb
)
ORDER BY link.tenant_id, link.job_id, link.id
FOR UPDATE OF link;

-- Remove selected links still accepted by the latest successful completion.
-- Historical attempt completion data remains immutable.
-- name: DeleteOperatorUsageExternalImages :execrows
WITH requested AS MATERIALIZED (
    SELECT entry.value->>'job_id' AS job_id, entry.value->>'artifact_id' AS artifact_id
    FROM jsonb_array_elements(sqlc.arg(artifacts)::text::jsonb) AS entry(value)
), candidates AS MATERIALIZED (
    SELECT link.tenant_id, link.job_id, link.id
    FROM requested
    JOIN jobs AS job ON job.tenant_id = sqlc.arg(tenant_id) AND job.id = requested.job_id AND job.status = 'SUCCEEDED'
    JOIN LATERAL (
        SELECT attempt.completion #> '{result,artifacts}' AS outputs
        FROM attempts AS attempt
        WHERE attempt.tenant_id = job.tenant_id AND attempt.job_id = job.id
        ORDER BY attempt.sequence DESC
        LIMIT 1
    ) AS latest ON TRUE
    JOIN public_image_links AS link
      ON link.tenant_id = job.tenant_id AND link.job_id = job.id AND link.id = requested.artifact_id
    WHERE EXISTS (
        SELECT 1
        FROM jsonb_array_elements(COALESCE(latest.outputs, '[]'::jsonb)) AS output(item)
        WHERE output.item->>'artifact_id' = link.id
          AND output.item->'external' = 'true'::jsonb
    )
)
DELETE FROM public_image_links AS link
USING candidates
WHERE link.tenant_id = candidates.tenant_id
  AND link.job_id = candidates.job_id
  AND link.id = candidates.id;

-- name: UpdateOperatorClientKeyPolicy :execrows
UPDATE client_keys SET protocol_mode=sqlc.arg(protocol_mode), allowed_protocols=sqlc.arg(allowed_protocols),
    config_version=config_version+1, updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant_id) AND id=sqlc.arg(id) AND deleted_at IS NULL AND config_version=sqlc.arg(expected_version);
