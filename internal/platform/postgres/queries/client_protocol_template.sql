-- Client Template revisions are read with a hard upper bound. The extra row
-- lets startup fail explicitly instead of silently running with a truncated
-- caller-facing catalog.
-- name: ListClientProtocolTemplateRevisions :many
SELECT
    revision,
    protocol,
    adapter_revision,
    definition,
    checksum_sha256,
    status
FROM client_protocol_templates
ORDER BY revision
LIMIT sqlc.arg(read_limit);
