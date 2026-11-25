-- name: AcquireBootstrapLock :exec
SELECT pg_advisory_xact_lock(sqlc.arg(lock_id)::bigint);

-- name: GetBootstrapProfile :one
SELECT
    profile.name,
    profile.tenant_id,
    profile.client_key_id,
    profile.created_at
FROM bootstrap_profiles AS profile
WHERE profile.name = sqlc.arg(name);

-- name: InsertBootstrapTenant :exec
INSERT INTO tenants (id, name)
VALUES (sqlc.arg(id), sqlc.arg(name));

-- name: InsertBootstrapProfile :exec
INSERT INTO bootstrap_profiles (
    name,
    tenant_id,
    client_key_id
)
VALUES (
    sqlc.arg(name),
    sqlc.arg(tenant_id),
    sqlc.arg(client_key_id)
);
