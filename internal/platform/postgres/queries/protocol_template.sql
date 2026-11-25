-- Protocol Template rows are intentionally read with a hard upper bound. The
-- repository asks for one extra row so startup can fail rather than silently
-- running with a truncated Catalog.
-- name: ListProtocolTemplateRevisions :many
SELECT
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status
FROM protocol_templates
ORDER BY revision
LIMIT sqlc.arg(read_limit);
