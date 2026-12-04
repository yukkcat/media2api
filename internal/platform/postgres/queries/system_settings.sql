-- System settings are a singleton because object storage is shared by the
-- API, Worker, Reconciler and Operator processes.

-- name: GetSystemSettings :one
SELECT id, config_version, storage_mode, default_storage_profile_id, images_endpoint_protocol, response_delivery_policy, default_output_format,
    image_count_mode, default_image_count, max_image_count, local_count_limit, local_count_overflow_mode, output_format_mode, response_format_mode,
    upload_timeout_seconds, upstream_timeout_seconds, input_download_timeout_seconds, sync_wait_timeout_seconds,
    artifact_url_ttl_seconds, output_save_mode, output_retention_hours,
    local_public_endpoint, outbound_proxy_url_envelope, outbound_proxy_url_version,
    retry_enabled, retry_status_codes, retry_max_retries, retry_route_preference,
    cooldown_enabled, cooldown_status_codes, cooldown_seconds,
    created_at, updated_at
FROM system_settings
WHERE id = 1;

-- name: UpdateSystemSettings :one
UPDATE system_settings
SET storage_mode = sqlc.arg(storage_mode),
    default_storage_profile_id = sqlc.narg(default_storage_profile_id),
    images_endpoint_protocol = sqlc.arg(images_endpoint_protocol),
    response_delivery_policy = sqlc.arg(response_delivery_policy),
    default_output_format = sqlc.arg(default_output_format),
    image_count_mode = sqlc.arg(image_count_mode),
    default_image_count = sqlc.arg(default_image_count),
    max_image_count = sqlc.arg(max_image_count),
    local_count_limit = sqlc.arg(local_count_limit),
    local_count_overflow_mode = sqlc.arg(local_count_overflow_mode),
    output_format_mode = sqlc.arg(output_format_mode),
    response_format_mode = sqlc.arg(response_format_mode),
    upload_timeout_seconds = sqlc.arg(upload_timeout_seconds),
    upstream_timeout_seconds = sqlc.arg(upstream_timeout_seconds),
    input_download_timeout_seconds = sqlc.arg(input_download_timeout_seconds),
    sync_wait_timeout_seconds = sqlc.arg(sync_wait_timeout_seconds),
    artifact_url_ttl_seconds = sqlc.arg(artifact_url_ttl_seconds),
    output_save_mode = sqlc.arg(output_save_mode),
    output_retention_hours = COALESCE(sqlc.narg(output_retention_hours)::integer, output_retention_hours),
    local_public_endpoint = sqlc.arg(local_public_endpoint),
    outbound_proxy_url_envelope = CASE WHEN sqlc.arg(outbound_proxy_set)::boolean
        THEN sqlc.arg(outbound_proxy_url_envelope) ELSE outbound_proxy_url_envelope END,
    outbound_proxy_url_version = CASE WHEN sqlc.arg(outbound_proxy_set)::boolean
        THEN sqlc.arg(outbound_proxy_url_version) ELSE outbound_proxy_url_version END,
    retry_enabled = sqlc.arg(retry_enabled),
    retry_status_codes = sqlc.arg(retry_status_codes),
    retry_max_retries = sqlc.arg(retry_max_retries),
    retry_route_preference = sqlc.arg(retry_route_preference),
    cooldown_enabled = sqlc.arg(cooldown_enabled),
    cooldown_status_codes = sqlc.arg(cooldown_status_codes),
    cooldown_seconds = sqlc.arg(cooldown_seconds),
    config_version = config_version + 1,
    updated_at = clock_timestamp()
WHERE id = 1 AND config_version = sqlc.arg(expected_version)
RETURNING id, config_version, storage_mode, default_storage_profile_id, images_endpoint_protocol, response_delivery_policy, default_output_format,
    image_count_mode, default_image_count, max_image_count, local_count_limit, local_count_overflow_mode, output_format_mode, response_format_mode,
    upload_timeout_seconds, upstream_timeout_seconds, input_download_timeout_seconds, sync_wait_timeout_seconds,
    artifact_url_ttl_seconds, output_save_mode, output_retention_hours,
    local_public_endpoint, outbound_proxy_url_envelope, outbound_proxy_url_version,
    retry_enabled, retry_status_codes, retry_max_retries, retry_route_preference,
    cooldown_enabled, cooldown_status_codes, cooldown_seconds,
    created_at, updated_at;
