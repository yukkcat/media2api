-- name: GetJobSnapshot :one
SELECT
    j.id,
    j.tenant_id,
    j.client_key_id,
    j.client_protocol,
    j.client_adapter_revision,
    COALESCE(j.client_template_revision, '') AS client_template_revision,
    j.model_revision_id,
    j.scheduling_domain_id,
    j.request_id,
    j.canonical_request,
    j.delivery,
    j.webhook,
    j.metadata,
    j.status,
    j.version,
    j.cancel_requested,
    j.partial_output_policy,
    j.expected_outputs,
    CAST((
        SELECT min(started.submitted_at)
        FROM attempts AS started
        WHERE started.tenant_id = j.tenant_id
          AND started.job_id = j.id
    ) AS timestamptz) AS started_at,
    j.terminal_at AS completed_at,
    j.created_at,
    j.updated_at
FROM jobs AS j
WHERE j.tenant_id = sqlc.arg(tenant_id)
  AND j.id = sqlc.arg(job_id);

-- name: ResolveActiveModelRevision :one
SELECT
    mr.id,
    mr.tenant_id,
    pm.public_id,
    mr.scheduling_domain_id,
    mr.capabilities,
    mr.partial_output_policy
FROM public_models AS pm
JOIN model_revisions AS mr
  ON mr.tenant_id = pm.tenant_id
 AND mr.public_model_id = pm.id
 AND mr.id = pm.active_revision_id
JOIN client_key_model_grants AS g
  ON g.tenant_id = pm.tenant_id
 AND g.public_model_id = pm.id
WHERE pm.tenant_id = sqlc.arg(tenant_id)
  AND pm.public_id = sqlc.arg(public_id)
  AND pm.status = 'ACTIVE'
  AND pm.deleted_at IS NULL
  AND mr.status = 'PUBLISHED'
  AND g.client_key_id = sqlc.arg(client_key_id);

-- name: ResolveInputArtifacts :many
SELECT id, content_status, retention_status, COALESCE(media_type, '') AS media_type
FROM artifacts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = ANY(sqlc.arg(artifact_ids)::text[]);

-- name: LockClientKey :one
SELECT
    ck.protocol_mode,
    ck.allowed_protocols
FROM client_keys AS ck
JOIN tenants AS t
  ON t.id = ck.tenant_id
WHERE ck.tenant_id = sqlc.arg(tenant_id)
  AND ck.id = sqlc.arg(client_key_id)
  AND ck.status = 'ACTIVE'
  AND t.status = 'ACTIVE'
FOR SHARE OF ck, t;

-- name: LockAcceptedModelRevision :one
SELECT
    pm.id AS public_model_id,
    pm.public_id,
    mr.partial_output_policy,
    mr.scheduling_domain_id
FROM public_models AS pm
JOIN model_revisions AS mr
  ON mr.tenant_id = pm.tenant_id
 AND mr.public_model_id = pm.id
 AND mr.id = pm.active_revision_id
JOIN client_key_model_grants AS g
  ON g.tenant_id = pm.tenant_id
 AND g.public_model_id = pm.id
WHERE pm.tenant_id = sqlc.arg(tenant_id)
  AND pm.public_id = sqlc.arg(public_id)
  AND pm.status = 'ACTIVE'
  AND pm.deleted_at IS NULL
  AND mr.id = sqlc.arg(model_revision_id)
  AND mr.status = 'PUBLISHED'
  AND g.client_key_id = sqlc.arg(client_key_id)
FOR SHARE OF pm, mr, g;

-- name: LockInputArtifacts :many
SELECT id, content_status, retention_status
FROM artifacts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND id = ANY(sqlc.arg(artifact_ids)::text[])
  AND retention_status = 'RETAINED'
-- KEY SHARE permits concurrent accepted Jobs to reuse one Input Artifact while
-- conflicting with cleanup's FOR UPDATE lock. The retention predicate is
-- rechecked after a concurrent cleanup update, so DELETING/DELETED Artifacts
-- cannot acquire a new Job reference.
FOR KEY SHARE;

-- name: InsertJob :exec
INSERT INTO jobs (
    id,
    tenant_id,
    client_key_id,
    client_protocol,
    client_adapter_revision,
    client_template_revision,
    public_model_id,
    model_revision_id,
    scheduling_domain_id,
    request_id,
    canonical_request,
    delivery,
    webhook,
    metadata,
    status,
    version,
    cancel_requested,
    partial_output_policy,
    expected_outputs,
    next_action_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(client_key_id),
    sqlc.arg(client_protocol),
    sqlc.arg(client_adapter_revision),
    sqlc.narg(client_template_revision),
    sqlc.arg(public_model_id),
    sqlc.arg(model_revision_id),
    sqlc.arg(scheduling_domain_id),
    sqlc.arg(request_id),
    sqlc.arg(canonical_request),
    sqlc.arg(delivery),
    sqlc.narg(webhook),
    sqlc.arg(metadata),
    sqlc.arg(status),
    sqlc.arg(version),
    false,
    sqlc.arg(partial_output_policy),
    sqlc.arg(expected_outputs),
    sqlc.arg(next_action_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
);

-- name: InsertJobInputArtifact :exec
INSERT INTO job_input_artifacts (
    tenant_id,
    job_id,
    artifact_id,
    role,
    position,
    created_at
) VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(artifact_id),
    sqlc.arg(role),
    sqlc.arg(position),
    sqlc.arg(created_at)
);

-- name: InsertJobEvent :exec
INSERT INTO job_events (
    id,
    tenant_id,
    job_id,
    job_version,
    type,
    payload,
    occurred_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(job_id),
    sqlc.arg(job_version),
    sqlc.arg(type),
    COALESCE(sqlc.narg(payload), '{}'::jsonb),
    sqlc.arg(occurred_at)
);

-- name: InsertOutboxEvent :exec
INSERT INTO outbox_events (
    id,
    tenant_id,
    aggregate_type,
    aggregate_id,
    aggregate_version,
    scheduling_domain_id,
    action,
    payload,
    status,
    available_at,
    next_attempt_at,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    'JOB',
    sqlc.arg(aggregate_id),
    sqlc.arg(aggregate_version),
    sqlc.arg(scheduling_domain_id),
    sqlc.arg(action),
    sqlc.arg(payload),
    'PENDING',
    sqlc.arg(available_at),
    sqlc.arg(next_attempt_at),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
);

-- name: IntakeStats :one
SELECT (SELECT count(*) FROM jobs) AS jobs,
    (SELECT count(*) FROM job_events) AS events,
    (SELECT count(*) FROM outbox_events) AS outbox;

-- name: FindActiveClientKeyByPrefix :one
SELECT
    ck.id,
    ck.tenant_id,
    ck.secret_hash,
    ck.protocol_mode,
    ck.allowed_protocols
FROM client_keys AS ck
JOIN tenants AS t
  ON t.id = ck.tenant_id
WHERE ck.key_prefix = sqlc.arg(key_prefix)
  AND ck.status = 'ACTIVE'
  AND ck.deleted_at IS NULL
  AND t.status = 'ACTIVE';
