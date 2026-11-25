-- Draft reads are locked by the repository before every state transition.
-- Keeping the control-plane queries separate from the runtime catalog query
-- makes accidental use of mutable drafts in a Worker difficult.
-- name: LockProtocolTemplateDraft :one
SELECT
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    version,
    created_at,
    updated_at,
    published_at
FROM protocol_template_drafts
WHERE revision = sqlc.arg(revision)
FOR UPDATE;

-- name: InsertProtocolTemplateDraft :one
INSERT INTO protocol_template_drafts (
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    version,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(revision),
    sqlc.arg(protocol),
    sqlc.arg(adapter_revision),
    sqlc.arg(definition),
    sqlc.arg(checksum_sha256),
    'DRAFT',
    1,
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
RETURNING
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    version,
    created_at,
    updated_at,
    published_at;

-- name: UpdateProtocolTemplateDraft :one
UPDATE protocol_template_drafts
SET definition = sqlc.arg(definition),
    checksum_sha256 = sqlc.arg(checksum_sha256),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE revision = sqlc.arg(revision)
  AND status = 'DRAFT'
  AND version = sqlc.arg(expected_version)
RETURNING
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    version,
    created_at,
    updated_at,
    published_at;

-- name: PublishProtocolTemplateDraft :one
UPDATE protocol_template_drafts
SET status = 'PUBLISHED',
    version = version + 1,
    updated_at = sqlc.arg(published_at),
    published_at = sqlc.arg(published_at)
WHERE revision = sqlc.arg(revision)
  AND status = 'DRAFT'
RETURNING
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    version,
    created_at,
    updated_at,
    published_at;

-- name: LockProtocolTemplateRevision :one
SELECT
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    created_at,
    published_at,
    retired_at
FROM protocol_templates
WHERE revision = sqlc.arg(revision)
FOR UPDATE;

-- name: InsertProtocolTemplateRevision :one
INSERT INTO protocol_templates (
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    created_at,
    published_at
) VALUES (
    sqlc.arg(revision),
    sqlc.arg(protocol),
    sqlc.arg(adapter_revision),
    sqlc.arg(definition),
    sqlc.arg(checksum_sha256),
    'PUBLISHED',
    sqlc.arg(created_at),
    sqlc.arg(published_at)
)
RETURNING
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    created_at,
    published_at,
    retired_at;

-- name: RetireProtocolTemplateRevision :one
UPDATE protocol_templates
SET status = 'RETIRED',
    retired_at = sqlc.arg(retired_at)
WHERE revision = sqlc.arg(revision)
  AND status = 'PUBLISHED'
RETURNING
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status,
    created_at,
    published_at,
    retired_at;
