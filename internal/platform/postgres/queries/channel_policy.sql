-- name: GetChannelPolicy :one
SELECT policy_version, processing_policy FROM channels
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(channel_id);

-- name: LockChannelOutputProfile :one
SELECT id FROM object_store_profiles WHERE id = sqlc.arg(id)
    AND access_key_envelope IS NOT NULL AND secret_key_envelope IS NOT NULL FOR SHARE;

-- name: UpdateChannelPolicy :exec
UPDATE channels SET processing_policy = sqlc.arg(processing_policy),
    policy_version = policy_version + 1, updated_at = clock_timestamp()
WHERE deleted_at IS NULL AND tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(channel_id);
