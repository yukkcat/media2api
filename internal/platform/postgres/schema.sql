-- Current database schema. New installations start directly from this structure.

CREATE FUNCTION client_protocol_template_drafts_transition() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision
       OR NEW.protocol IS DISTINCT FROM OLD.protocol
       OR NEW.adapter_revision IS DISTINCT FROM OLD.adapter_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'client protocol template draft identity is immutable';
    END IF;

    IF OLD.status = 'PUBLISHED' THEN
        IF NEW.definition IS DISTINCT FROM OLD.definition
           OR NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256
           OR NEW.status IS DISTINCT FROM OLD.status
           OR NEW.version IS DISTINCT FROM OLD.version
           OR NEW.updated_at IS DISTINCT FROM OLD.updated_at
           OR NEW.published_at IS DISTINCT FROM OLD.published_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'published client protocol template drafts cannot be changed';
        END IF;
        RETURN NEW;
    END IF;

    IF OLD.status <> 'DRAFT' OR NEW.status NOT IN ('DRAFT', 'PUBLISHED') THEN
        RAISE EXCEPTION USING
            MESSAGE = 'client protocol template drafts may only transition from DRAFT to PUBLISHED';
    END IF;
    IF NEW.version <= OLD.version THEN
        RAISE EXCEPTION USING
            MESSAGE = 'client protocol template draft version must increase';
    END IF;
    IF NEW.updated_at < OLD.updated_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'client protocol template draft updated_at cannot move backwards';
    END IF;
    IF NEW.status = 'DRAFT' AND NEW.published_at IS NOT NULL THEN
        RAISE EXCEPTION USING
            MESSAGE = 'draft client protocol templates cannot have published_at';
    END IF;
    IF NEW.status = 'PUBLISHED'
       AND (NEW.published_at IS NULL OR NEW.published_at < OLD.created_at) THEN
        RAISE EXCEPTION USING
            MESSAGE = 'published client protocol template drafts require a valid published_at';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION client_protocol_templates_immutable_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision
       OR NEW.protocol IS DISTINCT FROM OLD.protocol
       OR NEW.adapter_revision IS DISTINCT FROM OLD.adapter_revision
       OR NEW.definition IS DISTINCT FROM OLD.definition
       OR NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256
       OR NEW.created_at IS DISTINCT FROM OLD.created_at
       OR NEW.published_at IS DISTINCT FROM OLD.published_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'client protocol template revision identity is immutable';
    END IF;

    IF OLD.status = 'RETIRED' THEN
        IF NEW.status IS DISTINCT FROM OLD.status
           OR NEW.retired_at IS DISTINCT FROM OLD.retired_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'retired client protocol template revisions cannot be changed';
        END IF;
    ELSIF OLD.status = 'PUBLISHED' THEN
        IF NEW.status = 'PUBLISHED' AND NEW.retired_at IS NULL THEN
            RETURN NEW;
        END IF;
        IF NEW.status <> 'RETIRED'
           OR NEW.retired_at IS NULL
           OR NEW.retired_at < OLD.published_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'client protocol template revisions may only transition from PUBLISHED to RETIRED';
        END IF;
    ELSE
        RAISE EXCEPTION USING MESSAGE = 'client protocol template status is invalid';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION media2api_enqueue_job_webhook() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    event_name text;
    event_id text;
    callback_url text;
    callback_secret_ref text;
    occurred_at timestamptz;
BEGIN
    -- terminal_at is the durable edge.  This also protects against a caller
    -- issuing a repeated no-op UPDATE after a terminal Job was committed.
    IF TG_OP = 'UPDATE' AND OLD.terminal_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    IF NEW.terminal_at IS NULL THEN
        RETURN NEW;
    END IF;
    IF NEW.status NOT IN ('SUCCEEDED', 'FAILED', 'CANCELED') THEN
        RETURN NEW;
    END IF;

    callback_url := COALESCE(
        NULLIF(btrim(NEW.webhook->>'url'), ''),
        NULLIF(btrim(NEW.webhook->>'URL'), ''),
        ''
    );
    IF callback_url = '' THEN
        RETURN NEW;
    END IF;
    callback_secret_ref := COALESCE(
        NULLIF(btrim(NEW.webhook->>'secret_ref'), ''),
        NULLIF(btrim(NEW.webhook->>'SecretRef'), ''),
        ''
    );
    event_name := 'JOB_' || NEW.status;
    event_id := NEW.id || ':' || lower(event_name);
    occurred_at := COALESCE(NEW.terminal_at, clock_timestamp());

    INSERT INTO webhook_deliveries (
        id, tenant_id, job_id, event_type, target_url, secret_ref, payload,
        status, attempt_count, next_attempt_at, created_at, updated_at
    ) VALUES (
        event_id, NEW.tenant_id, NEW.id, event_name, callback_url,
        callback_secret_ref,
        media2api_job_webhook_payload(NEW, event_name, event_id),
        'PENDING', 0, occurred_at, occurred_at, occurred_at
    )
    ON CONFLICT (tenant_id, job_id, event_type) DO NOTHING;
    RETURN NEW;
END;
$$;

CREATE TABLE jobs (
    id text NOT NULL,
    tenant_id text NOT NULL,
    client_key_id text NOT NULL,
    public_model_id text NOT NULL,
    model_revision_id text NOT NULL,
    scheduling_domain_id text NOT NULL,
    request_id text NOT NULL,
    canonical_request jsonb NOT NULL,
    delivery text NOT NULL,
    webhook jsonb,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text NOT NULL,
    version bigint NOT NULL,
    cancel_requested boolean DEFAULT false NOT NULL,
    partial_output_policy text NOT NULL,
    expected_outputs integer NOT NULL,
    next_action_at timestamp with time zone,
    terminal_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    client_protocol text NOT NULL,
    client_adapter_revision text NOT NULL,
    client_template_revision text,
    retry_policy_frozen boolean DEFAULT false NOT NULL,
    retry_limit integer,
    submit_count bigint DEFAULT 0 NOT NULL,
    retry_enabled boolean DEFAULT true NOT NULL,
    retry_status_codes text,
    retry_route_preference text DEFAULT 'OTHER_CHANNELS_FIRST'::text NOT NULL,
    cooldown_enabled boolean DEFAULT true NOT NULL,
    cooldown_status_codes text DEFAULT '401-407,423,429,500-503,505-523,525-599'::text NOT NULL,
    cooldown_seconds integer DEFAULT 0 NOT NULL,
    CONSTRAINT jobs_canonical_request_object CHECK ((jsonb_typeof(canonical_request) = 'object'::text)),
    CONSTRAINT jobs_client_adapter_revision_valid CHECK ((client_adapter_revision ~ '^[A-Za-z0-9][A-Za-z0-9._~/-]{0,127}$'::text)),
    CONSTRAINT jobs_client_protocol_valid CHECK ((client_protocol ~ '^[A-Z][A-Z0-9_]{0,63}$'::text)),
    CONSTRAINT jobs_client_template_identity_consistent CHECK (((client_protocol = 'CUSTOM_CLIENT'::text) = (client_template_revision IS NOT NULL))),
    CONSTRAINT jobs_client_template_revision_valid CHECK (((client_template_revision IS NULL) OR (client_template_revision ~ '^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$'::text))),
    CONSTRAINT jobs_cooldown_seconds_valid CHECK (((cooldown_seconds >= 0) AND (cooldown_seconds <= 86400))),
    CONSTRAINT jobs_cooldown_status_codes_valid CHECK ((length(cooldown_status_codes) <= 512)),
    CONSTRAINT jobs_delivery_valid CHECK ((delivery = ANY (ARRAY['artifact'::text, 'url'::text, 'base64'::text, 'auto'::text]))),
    CONSTRAINT jobs_domain_not_blank CHECK ((btrim(scheduling_domain_id) <> ''::text)),
    CONSTRAINT jobs_expected_outputs_positive CHECK ((expected_outputs >= 1)),
    CONSTRAINT jobs_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT jobs_metadata_object CHECK ((jsonb_typeof(metadata) = 'object'::text)),
    CONSTRAINT jobs_partial_policy_valid CHECK ((partial_output_policy = ANY (ARRAY['REQUIRE_ALL'::text, 'ALLOW_AVAILABLE'::text]))),
    CONSTRAINT jobs_request_id_ulid CHECK ((request_id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT jobs_retry_limit_valid CHECK (((retry_limit IS NULL) OR ((retry_limit >= 0) AND (retry_limit <= 100)))),
    CONSTRAINT jobs_retry_policy_frozen_consistent CHECK ((retry_policy_frozen OR (retry_limit IS NULL))),
    CONSTRAINT jobs_retry_route_preference_valid CHECK ((retry_route_preference = ANY (ARRAY['ORIGINAL_CHANNEL_FIRST'::text, 'OTHER_CHANNELS_FIRST'::text, 'PRIORITY_WEIGHT'::text]))),
    CONSTRAINT jobs_retry_status_codes_frozen CHECK ((retry_policy_frozen = (retry_status_codes IS NOT NULL))),
    CONSTRAINT jobs_retry_status_codes_valid CHECK (((retry_status_codes IS NULL) OR (length(retry_status_codes) <= 512))),
    CONSTRAINT jobs_status_valid CHECK ((status = ANY (ARRAY['CREATED'::text, 'PREPARING_INPUTS'::text, 'QUEUED'::text, 'RUNNING'::text, 'PROVIDER_PENDING'::text, 'STORING_ARTIFACTS'::text, 'FINALIZING'::text, 'RETRY_WAIT'::text, 'RECONCILING'::text, 'REVIEW_REQUIRED'::text, 'CANCEL_REQUESTED'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'CANCELED'::text]))),
    CONSTRAINT jobs_submit_count_nonnegative CHECK ((submit_count >= 0)),
    CONSTRAINT jobs_terminal_time_consistent CHECK (((status = ANY (ARRAY['SUCCEEDED'::text, 'FAILED'::text, 'CANCELED'::text])) = (terminal_at IS NOT NULL))),
    CONSTRAINT jobs_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT jobs_version_positive CHECK ((version >= 1)),
    CONSTRAINT jobs_webhook_object CHECK (((webhook IS NULL) OR (jsonb_typeof(webhook) = 'object'::text)))
);

CREATE OR REPLACE FUNCTION media2api_job_webhook_payload(job_row jobs, event_name text, event_id text) RETURNS jsonb
    LANGUAGE sql
    AS $$
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'event_id', event_id,
        'event_type', event_name,
        'occurred_at', COALESCE(job_row.terminal_at, clock_timestamp()),
        'job', jsonb_build_object(
            'id', job_row.id,
            'tenant_id', job_row.tenant_id,
            'request_id', job_row.request_id,
            'model', job_row.public_model_id,
            'status', job_row.status,
            'version', job_row.version,
            'delivery', job_row.delivery,
            'metadata', job_row.metadata
        ),
        'artifacts', COALESCE((
            SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
                'id', artifact.id,
                'media_type', artifact.media_type,
                'size_bytes', artifact.size_bytes,
                'width', artifact.width,
                'height', artifact.height,
                'duration_millis', artifact.duration_millis,
                'checksum_sha256', CASE
                    WHEN artifact.checksum_sha256 IS NULL THEN NULL
                    ELSE encode(artifact.checksum_sha256, 'hex')
                END
            )) ORDER BY output_attempt.sequence, link.position)
            FROM attempts AS latest_attempt
            JOIN attempts AS output_attempt
              ON output_attempt.tenant_id = latest_attempt.tenant_id AND output_attempt.job_id = latest_attempt.job_id
             AND (output_attempt.id = latest_attempt.id OR
                  (output_attempt.status = 'SUCCEEDED' AND
                   output_attempt.processing_policy_snapshot->'media'->>'local_image_total'
                   = latest_attempt.processing_policy_snapshot->'media'->>'local_image_total'))
            JOIN attempt_output_artifacts AS link
              ON link.tenant_id = latest_attempt.tenant_id
             AND link.job_id = latest_attempt.job_id
             AND link.attempt_id = output_attempt.id
            JOIN artifacts AS artifact
              ON artifact.tenant_id = link.tenant_id
             AND artifact.id = link.artifact_id
            WHERE latest_attempt.tenant_id = job_row.tenant_id
              AND latest_attempt.job_id = job_row.id
              AND latest_attempt.sequence = (
                  SELECT max(candidate.sequence)
                  FROM attempts AS candidate
                  WHERE candidate.tenant_id = job_row.tenant_id
                    AND candidate.job_id = job_row.id
              )
        ), '[]'::jsonb),
        'error', CASE
            WHEN job_row.status = 'FAILED' THEN COALESCE((
                SELECT jsonb_strip_nulls(jsonb_build_object(
                    'code', NULLIF(latest_attempt.failure->>'code', ''),
                    'param', NULLIF(latest_attempt.failure->>'param', '')
                ))
                FROM attempts AS latest_attempt
                WHERE latest_attempt.tenant_id = job_row.tenant_id
                  AND latest_attempt.job_id = job_row.id
                ORDER BY latest_attempt.sequence DESC
                LIMIT 1
            ), '{}'::jsonb)
            ELSE NULL
        END
    ));
$$;

CREATE TABLE model_revision_routes (
    tenant_id text NOT NULL,
    model_revision_id text NOT NULL,
    channel_id text NOT NULL,
    route_priority integer NOT NULL,
    route_weight integer DEFAULT 1 NOT NULL,
    upstream_model_id text NOT NULL,
    adapter_revision text NOT NULL,
    template_revision text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT model_revision_routes_v2_adapter_not_blank CHECK ((btrim(adapter_revision) <> ''::text)),
    CONSTRAINT model_revision_routes_v2_priority_nonnegative CHECK ((route_priority >= 0)),
    CONSTRAINT model_revision_routes_v2_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT model_revision_routes_v2_upstream_model_not_blank CHECK ((btrim(upstream_model_id) <> ''::text)),
    CONSTRAINT model_revision_routes_v2_weight_positive CHECK ((route_weight >= 1))
);

CREATE FUNCTION model_revision_route_is_active_clone(candidate model_revision_routes) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM model_revisions target
        JOIN public_models model ON model.tenant_id=target.tenant_id AND model.id=target.public_model_id
        JOIN model_revisions source ON source.tenant_id=model.tenant_id AND source.id=model.active_revision_id
        JOIN model_revision_routes source_route ON source_route.tenant_id=source.tenant_id AND source_route.model_revision_id=source.id
        WHERE target.tenant_id=candidate.tenant_id AND target.id=candidate.model_revision_id
          AND source.public_model_id=target.public_model_id AND target.revision>source.revision
          AND target.id IS DISTINCT FROM model.active_revision_id
          AND to_jsonb(source_route)-'model_revision_id'=to_jsonb(candidate)-'model_revision_id'
    );
$$;

CREATE FUNCTION model_revision_routes_validate_channel_binding() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    channel_adapter_revision text;
BEGIN
    IF TG_OP = 'INSERT' AND model_revision_route_is_active_clone(NEW) THEN
        RETURN NEW;
    END IF;

    SELECT adapter_revision INTO channel_adapter_revision
    FROM channels
    WHERE tenant_id = NEW.tenant_id AND id = NEW.channel_id;

    IF channel_adapter_revision <> '' AND NEW.adapter_revision <> channel_adapter_revision THEN
        RAISE EXCEPTION USING
            MESSAGE = 'model revision route adapter revision does not match its Channel Provider plugin binding';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION model_revision_routes_validate_protocol_template() RETURNS trigger
    LANGUAGE plpgsql
    AS $_$
DECLARE
    channel_protocol text;
    template_adapter_revision text;
    template_status text;
BEGIN
    IF TG_OP = 'INSERT' AND model_revision_route_is_active_clone(NEW) THEN
        RETURN NEW;
    END IF;

    SELECT protocol INTO channel_protocol
    FROM channels
    WHERE tenant_id = NEW.tenant_id AND id = NEW.channel_id;

    IF channel_protocol IS NULL THEN
        RAISE EXCEPTION USING
            MESSAGE = 'model revision route references a missing Channel';
    END IF;

    IF channel_protocol IN ('FAKE', 'OPENAI', 'GEMINI', 'MEDIA2API') THEN
        IF NEW.template_revision <> '' THEN
            RAISE EXCEPTION USING
                MESSAGE = 'built-in protocol routes must not reference a Protocol Template';
        END IF;
        RETURN NEW;
    END IF;

    IF channel_protocol = 'CUSTOM'
       AND NEW.template_revision = ''
       AND NEW.adapter_revision ~ '^plugin/[A-Za-z0-9][A-Za-z0-9._~-]{0,127}/[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$' THEN
        RETURN NEW;
    END IF;

    IF channel_protocol <> 'CUSTOM' OR NEW.template_revision = '' THEN
        RAISE EXCEPTION USING
            MESSAGE = 'custom protocol routes require a Protocol Template revision';
    END IF;

    SELECT adapter_revision, status INTO template_adapter_revision, template_status
    FROM protocol_templates WHERE revision = NEW.template_revision;
    IF NOT FOUND THEN
        RAISE EXCEPTION USING
            MESSAGE = 'model revision route references a missing Protocol Template';
    END IF;
    IF template_adapter_revision <> NEW.adapter_revision THEN
        RAISE EXCEPTION USING
            MESSAGE = 'model revision route adapter revision does not match its Protocol Template';
    END IF;
    IF NEW.status = 'ACTIVE' AND template_status <> 'PUBLISHED' THEN
        RAISE EXCEPTION USING
            MESSAGE = 'active model revision routes must reference a published Protocol Template';
    END IF;
    RETURN NEW;
END;
$_$;

CREATE FUNCTION protect_attempt_image_rule_snapshot() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.image_rule_snapshot IS DISTINCT FROM OLD.image_rule_snapshot THEN
        RAISE EXCEPTION 'attempt image rule snapshot is immutable';
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION protect_attempt_processing_policy() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.processing_policy_snapshot IS DISTINCT FROM OLD.processing_policy_snapshot THEN
        RAISE EXCEPTION 'attempt processing policy snapshot is immutable';
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION protect_attempt_response_rule_snapshot() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.response_rule_snapshot IS DISTINCT FROM OLD.response_rule_snapshot THEN
        RAISE EXCEPTION 'attempt response rule snapshot is immutable';
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION protect_channel_image_rule_version() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'channel image rule versions are immutable';
END $$;

CREATE FUNCTION protocol_plugin_versions_immutable() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.plugin_id<>OLD.plugin_id OR NEW.version<>OLD.version OR NEW.runtime_revision<>OLD.runtime_revision OR NEW.created_at<>OLD.created_at THEN
        RAISE EXCEPTION 'plugin version identity is immutable';
    END IF;
    IF OLD.status<>'DRAFT' AND (NEW.client_definition<>OLD.client_definition OR NEW.provider_definition<>OLD.provider_definition OR NEW.description<>OLD.description OR NEW.documentation IS DISTINCT FROM OLD.documentation OR NEW.client_documentation IS DISTINCT FROM OLD.client_documentation OR NEW.provider_documentation IS DISTINCT FROM OLD.provider_documentation OR NEW.published_at IS DISTINCT FROM OLD.published_at) THEN
        RAISE EXCEPTION 'published plugin package is immutable';
    END IF;
    IF (OLD.status='RETIRED' AND NEW.status<>'RETIRED') OR (OLD.status='PUBLISHED' AND NEW.status NOT IN ('PUBLISHED','RETIRED')) OR (OLD.status='DRAFT' AND NEW.status NOT IN ('DRAFT','PUBLISHED')) THEN
        RAISE EXCEPTION 'invalid plugin lifecycle transition';
    END IF;
    RETURN NEW;
END; $$;

CREATE FUNCTION protocol_template_drafts_transition() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision
       OR NEW.protocol IS DISTINCT FROM OLD.protocol
       OR NEW.adapter_revision IS DISTINCT FROM OLD.adapter_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'protocol template draft identity is immutable';
    END IF;

    IF OLD.status = 'PUBLISHED' THEN
        IF NEW.definition IS DISTINCT FROM OLD.definition
           OR NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256
           OR NEW.status IS DISTINCT FROM OLD.status
           OR NEW.version IS DISTINCT FROM OLD.version
           OR NEW.updated_at IS DISTINCT FROM OLD.updated_at
           OR NEW.published_at IS DISTINCT FROM OLD.published_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'published protocol template drafts cannot be changed';
        END IF;
        RETURN NEW;
    END IF;

    IF OLD.status <> 'DRAFT' OR NEW.status NOT IN ('DRAFT', 'PUBLISHED') THEN
        RAISE EXCEPTION USING
            MESSAGE = 'protocol template drafts may only transition from DRAFT to PUBLISHED';
    END IF;
    IF NEW.version <= OLD.version THEN
        RAISE EXCEPTION USING
            MESSAGE = 'protocol template draft version must increase';
    END IF;
    IF NEW.updated_at < OLD.updated_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'protocol template draft updated_at cannot move backwards';
    END IF;
    IF NEW.status = 'DRAFT' AND NEW.published_at IS NOT NULL THEN
        RAISE EXCEPTION USING
            MESSAGE = 'draft protocol templates cannot have published_at';
    END IF;
    IF NEW.status = 'PUBLISHED'
       AND (NEW.published_at IS NULL OR NEW.published_at < OLD.created_at) THEN
        RAISE EXCEPTION USING
            MESSAGE = 'published protocol template drafts require a valid published_at';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION protocol_templates_immutable_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision
       OR NEW.protocol IS DISTINCT FROM OLD.protocol
       OR NEW.adapter_revision IS DISTINCT FROM OLD.adapter_revision
       OR NEW.definition IS DISTINCT FROM OLD.definition
       OR NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256
       OR NEW.created_at IS DISTINCT FROM OLD.created_at
       OR NEW.published_at IS DISTINCT FROM OLD.published_at THEN
        RAISE EXCEPTION USING
            MESSAGE = 'protocol template revision identity is immutable';
    END IF;

    IF OLD.status = 'RETIRED' THEN
        IF NEW.status IS DISTINCT FROM OLD.status
           OR NEW.retired_at IS DISTINCT FROM OLD.retired_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'retired protocol template revisions cannot be changed';
        END IF;
    ELSIF OLD.status = 'PUBLISHED' THEN
        IF NEW.status = 'PUBLISHED' AND NEW.retired_at IS NULL THEN
            RETURN NEW;
        END IF;
        IF NEW.status <> 'RETIRED'
           OR NEW.retired_at IS NULL
           OR NEW.retired_at < OLD.published_at THEN
            RAISE EXCEPTION USING
                MESSAGE = 'protocol template revisions may only transition from PUBLISHED to RETIRED';
        END IF;
    ELSE
        RAISE EXCEPTION USING MESSAGE = 'protocol template status is invalid';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TABLE artifact_cleanup_tasks (
    id text NOT NULL,
    tenant_id text NOT NULL,
    store text NOT NULL,
    object_key text NOT NULL,
    object_kind text NOT NULL,
    upload_id text,
    artifact_id text,
    reason text NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    last_error_code text,
    last_error_message text,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT artifact_cleanup_tasks_artifact_not_blank CHECK (((artifact_id IS NULL) OR (btrim(artifact_id) <> ''::text))),
    CONSTRAINT artifact_cleanup_tasks_attempt_nonnegative CHECK ((attempt_count >= 0)),
    CONSTRAINT artifact_cleanup_tasks_deleted_consistent CHECK (((status = 'DELETED'::text) = (deleted_at IS NOT NULL))),
    CONSTRAINT artifact_cleanup_tasks_error_consistent CHECK (((status = 'DELETE_FAILED'::text) = (last_error_code IS NOT NULL))),
    CONSTRAINT artifact_cleanup_tasks_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT artifact_cleanup_tasks_key_not_blank CHECK ((btrim(object_key) <> ''::text)),
    CONSTRAINT artifact_cleanup_tasks_kind_identity CHECK ((((object_kind = 'ARTIFACT'::text) = (artifact_id IS NOT NULL)) AND ((object_kind = 'MULTIPART'::text) = (upload_id IS NOT NULL)) AND ((object_kind <> 'MULTIPART'::text) OR (artifact_id IS NULL)))),
    CONSTRAINT artifact_cleanup_tasks_kind_valid CHECK ((object_kind = ANY (ARRAY['ARTIFACT'::text, 'STAGING'::text, 'MULTIPART'::text]))),
    CONSTRAINT artifact_cleanup_tasks_lease_consistent CHECK (((lease_owner IS NULL) = (lease_expires_at IS NULL))),
    CONSTRAINT artifact_cleanup_tasks_next_after_creation CHECK ((next_attempt_at >= created_at)),
    CONSTRAINT artifact_cleanup_tasks_reason_valid CHECK ((((char_length(reason) >= 1) AND (char_length(reason) <= 128)) AND (reason = btrim(reason)))),
    CONSTRAINT artifact_cleanup_tasks_status_valid CHECK ((status = ANY (ARRAY['PENDING'::text, 'DELETING'::text, 'DELETE_FAILED'::text, 'DELETED'::text]))),
    CONSTRAINT artifact_cleanup_tasks_store_not_blank CHECK ((btrim(store) <> ''::text)),
    CONSTRAINT artifact_cleanup_tasks_tenant_not_blank CHECK ((btrim(tenant_id) <> ''::text)),
    CONSTRAINT artifact_cleanup_tasks_time_order CHECK (((updated_at >= created_at) AND ((deleted_at IS NULL) OR (deleted_at >= created_at)))),
    CONSTRAINT artifact_cleanup_tasks_upload_not_blank CHECK (((upload_id IS NULL) OR ((btrim(upload_id) <> ''::text) AND (char_length(upload_id) <= 1024))))
);

CREATE TABLE artifact_completion_handoffs (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    status text DEFAULT 'STAGING'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    document jsonb NOT NULL,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT artifact_completion_handoffs_document_object CHECK ((jsonb_typeof(document) = 'object'::text)),
    CONSTRAINT artifact_completion_handoffs_status_valid CHECK ((status = ANY (ARRAY['STAGING'::text, 'READY'::text, 'COMMITTED'::text]))),
    CONSTRAINT artifact_completion_handoffs_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT artifact_completion_handoffs_version_positive CHECK ((version >= 1))
);

CREATE TABLE artifact_events (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    artifact_id text NOT NULL,
    artifact_version bigint NOT NULL,
    type text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    CONSTRAINT artifact_events_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT artifact_events_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT artifact_events_type_not_blank CHECK ((btrim(type) <> ''::text)),
    CONSTRAINT artifact_events_version_positive CHECK ((artifact_version >= 1))
);

CREATE TABLE artifact_ingress_events (
    id text NOT NULL,
    tenant_id text NOT NULL,
    session_id text NOT NULL,
    artifact_id text NOT NULL,
    session_version bigint NOT NULL,
    artifact_version bigint NOT NULL,
    type text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    CONSTRAINT artifact_ingress_events_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT artifact_ingress_events_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT artifact_ingress_events_type_not_blank CHECK ((btrim(type) <> ''::text)),
    CONSTRAINT artifact_ingress_events_versions_positive CHECK (((session_version >= 1) AND (artifact_version >= 1)))
);

CREATE TABLE artifact_ingress_sessions (
    id text NOT NULL,
    tenant_id text NOT NULL,
    client_key_id text NOT NULL,
    artifact_id text NOT NULL,
    idempotency_scope text NOT NULL,
    idempotency_key text NOT NULL,
    fingerprint_version text NOT NULL,
    payload_hash bytea NOT NULL,
    status text NOT NULL,
    encoding text NOT NULL,
    media_kind text NOT NULL,
    declared_media_type text NOT NULL,
    staging_object_key text NOT NULL,
    max_bytes bigint NOT NULL,
    version bigint NOT NULL,
    error_code text,
    expires_at timestamp with time zone NOT NULL,
    completed_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT artifact_ingress_sessions_completion_consistent CHECK (((status = 'COMPLETED'::text) = (completed_at IS NOT NULL))),
    CONSTRAINT artifact_ingress_sessions_encoding_valid CHECK ((encoding = ANY (ARRAY['RAW'::text, 'BASE64'::text]))),
    CONSTRAINT artifact_ingress_sessions_error_consistent CHECK (((status = ANY (ARRAY['FAILED'::text, 'EXPIRED'::text])) = (error_code IS NOT NULL))),
    CONSTRAINT artifact_ingress_sessions_expiry_after_creation CHECK ((expires_at > created_at)),
    CONSTRAINT artifact_ingress_sessions_fingerprint_version_not_blank CHECK ((btrim(fingerprint_version) <> ''::text)),
    CONSTRAINT artifact_ingress_sessions_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT artifact_ingress_sessions_key_valid CHECK ((((char_length(idempotency_key) >= 8) AND (char_length(idempotency_key) <= 128)) AND (idempotency_key ~ '^[A-Za-z0-9._:-]+$'::text))),
    CONSTRAINT artifact_ingress_sessions_max_bytes_positive CHECK ((max_bytes >= 1)),
    CONSTRAINT artifact_ingress_sessions_media_kind_valid CHECK ((media_kind = 'image'::text)),
    CONSTRAINT artifact_ingress_sessions_media_type_not_blank CHECK ((btrim(declared_media_type) <> ''::text)),
    CONSTRAINT artifact_ingress_sessions_payload_hash_length CHECK ((octet_length(payload_hash) = 32)),
    CONSTRAINT artifact_ingress_sessions_scope_valid CHECK ((((char_length(idempotency_scope) >= 1) AND (char_length(idempotency_scope) <= 128)) AND (idempotency_scope ~ '^/[A-Za-z0-9._~:/#-]+$'::text))),
    CONSTRAINT artifact_ingress_sessions_staging_key_not_blank CHECK ((btrim(staging_object_key) <> ''::text)),
    CONSTRAINT artifact_ingress_sessions_status_valid CHECK ((status = ANY (ARRAY['OPEN'::text, 'RECEIVING'::text, 'VERIFYING'::text, 'COMPLETED'::text, 'FAILED'::text, 'EXPIRED'::text]))),
    CONSTRAINT artifact_ingress_sessions_time_order CHECK (((updated_at >= created_at) AND ((completed_at IS NULL) OR (completed_at >= created_at)))),
    CONSTRAINT artifact_ingress_sessions_version_positive CHECK ((version >= 1))
);

CREATE TABLE artifacts (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text,
    kind text NOT NULL,
    content_status text NOT NULL,
    retention_status text DEFAULT 'RETAINED'::text NOT NULL,
    store text NOT NULL,
    object_key text NOT NULL,
    media_type text,
    size_bytes bigint,
    checksum_sha256 bytea,
    width integer,
    height integer,
    duration_millis bigint,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    storage_profile_id text GENERATED ALWAYS AS (CASE WHEN left(store, 8) = 'profile:' AND store <> 'profile:environment' THEN substring(store FROM 9) ELSE NULL END) STORED,
    CONSTRAINT artifacts_available_image_dimensions_present CHECK (((content_status <> 'AVAILABLE'::text) OR (media_type IS NULL) OR (media_type !~~ 'image/%'::text) OR ((width IS NOT NULL) AND (height IS NOT NULL)))),
    CONSTRAINT artifacts_checksum_length CHECK (((checksum_sha256 IS NULL) OR (octet_length(checksum_sha256) = 32))),
    CONSTRAINT artifacts_content_status_valid CHECK ((content_status = ANY (ARRAY['RESERVED'::text, 'TRANSFERRING'::text, 'VERIFYING'::text, 'AVAILABLE'::text, 'FAILED'::text, 'QUARANTINED'::text]))),
    CONSTRAINT artifacts_duration_nonnegative CHECK (((duration_millis IS NULL) OR (duration_millis >= 0))),
    CONSTRAINT artifacts_height_positive CHECK (((height IS NULL) OR (height >= 1))),
    CONSTRAINT artifacts_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT artifacts_kind_valid CHECK ((kind = ANY (ARRAY['INPUT'::text, 'OUTPUT'::text]))),
    CONSTRAINT artifacts_materialized_metadata_present CHECK (((content_status <> ALL (ARRAY['VERIFYING'::text, 'AVAILABLE'::text, 'QUARANTINED'::text])) OR ((size_bytes IS NOT NULL) AND (size_bytes >= 1) AND (checksum_sha256 IS NOT NULL)))),
    CONSTRAINT artifacts_metadata_object CHECK ((jsonb_typeof(metadata) = 'object'::text)),
    CONSTRAINT artifacts_object_key_not_blank CHECK ((btrim(object_key) <> ''::text)),
    CONSTRAINT artifacts_output_media_type_present CHECK (((kind <> 'OUTPUT'::text) OR ((media_type IS NOT NULL) AND (btrim(media_type) <> ''::text)))),
    CONSTRAINT artifacts_retention_status_valid CHECK ((retention_status = ANY (ARRAY['RETAINED'::text, 'DELETE_PENDING'::text, 'DELETING'::text, 'DELETE_FAILED'::text, 'DELETED'::text]))),
    CONSTRAINT artifacts_size_nonnegative CHECK (((size_bytes IS NULL) OR (size_bytes >= 0))),
    CONSTRAINT artifacts_store_not_blank CHECK ((btrim(store) <> ''::text)),
    CONSTRAINT artifacts_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT artifacts_version_positive CHECK ((version >= 1)),
    CONSTRAINT artifacts_width_positive CHECK (((width IS NULL) OR (width >= 1)))
);

CREATE TABLE attempt_events (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    attempt_version bigint NOT NULL,
    type text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    CONSTRAINT attempt_events_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT attempt_events_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT attempt_events_type_not_blank CHECK ((btrim(type) <> ''::text)),
    CONSTRAINT attempt_events_version_positive CHECK ((attempt_version >= 1))
);

CREATE TABLE attempt_output_artifacts (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    artifact_id text NOT NULL,
    "position" integer NOT NULL,
    created_at timestamp with time zone NOT NULL,
    CONSTRAINT attempt_output_artifacts_position_nonnegative CHECK (("position" >= 0))
);

CREATE TABLE attempts (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    sequence integer NOT NULL,
    status text NOT NULL,
    version bigint NOT NULL,
    channel_id text NOT NULL,
    credential_id text NOT NULL,
    protocol text NOT NULL,
    upstream_model_id text NOT NULL,
    adapter_revision text NOT NULL,
    template_revision text DEFAULT ''::text NOT NULL,
    max_channel_remote_operations integer NOT NULL,
    provider_idempotency_key text NOT NULL,
    remote_operation_id text,
    provider_request_id text,
    failure jsonb,
    completion jsonb,
    next_action_at timestamp with time zone,
    submitted_at timestamp with time zone,
    terminal_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    cancellation jsonb,
    remote_permits_released_at timestamp with time zone,
    remote_permit_release_lease_owner text,
    remote_permit_release_lease_until timestamp with time zone,
    remote_permit_release_attempt_count integer DEFAULT 0 NOT NULL,
    remote_permit_release_next_attempt_at timestamp with time zone,
    remote_permit_release_last_error_code text,
    reconciliation_attempt_count integer DEFAULT 0 NOT NULL,
    image_rule_snapshot jsonb,
    response_rule_snapshot jsonb DEFAULT '{"mode": "plugin", "failure_codes": "", "success_codes": ""}'::jsonb NOT NULL,
    processing_policy_snapshot jsonb DEFAULT '{"media": {}, "errors": {}, "request": {}}'::jsonb NOT NULL,
    storage_profile_id text GENERATED ALWAYS AS (NULLIF(NULLIF(processing_policy_snapshot #>> '{media,storage_profile_id}', ''), 'environment')) STORED,
    CONSTRAINT attempts_accepted_remote CHECK (((status <> 'ACCEPTED'::text) OR (remote_operation_id IS NOT NULL))),
    CONSTRAINT attempts_cancellation_object CHECK (((cancellation IS NULL) OR (jsonb_typeof(cancellation) = 'object'::text))),
    CONSTRAINT attempts_channel_limit_nonnegative CHECK ((max_channel_remote_operations >= 0)),
    CONSTRAINT attempts_completion_object CHECK (((completion IS NULL) OR (jsonb_typeof(completion) = 'object'::text))),
    CONSTRAINT attempts_failure_object CHECK (((failure IS NULL) OR (jsonb_typeof(failure) = 'object'::text))),
    CONSTRAINT attempts_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT attempts_image_rule_snapshot_object CHECK (((image_rule_snapshot IS NULL) OR (jsonb_typeof(image_rule_snapshot) = 'object'::text))),
    CONSTRAINT attempts_processing_policy_snapshot_check CHECK ((jsonb_typeof(processing_policy_snapshot) = 'object'::text)),
    CONSTRAINT attempts_provider_request_not_blank CHECK (((provider_request_id IS NULL) OR (btrim(provider_request_id) <> ''::text))),
    CONSTRAINT attempts_reconciliation_attempt_count_nonnegative CHECK ((reconciliation_attempt_count >= 0)),
    CONSTRAINT attempts_remote_not_blank CHECK (((remote_operation_id IS NULL) OR (btrim(remote_operation_id) <> ''::text))),
    CONSTRAINT attempts_remote_permit_release_attempt_count_nonnegative CHECK ((remote_permit_release_attempt_count >= 0)),
    CONSTRAINT attempts_remote_permit_release_completion_clears_retry CHECK (((remote_permits_released_at IS NULL) OR ((terminal_at IS NOT NULL) AND (remote_permit_release_lease_owner IS NULL) AND (remote_permit_release_lease_until IS NULL) AND (remote_permit_release_next_attempt_at IS NULL) AND (remote_permit_release_last_error_code IS NULL)))),
    CONSTRAINT attempts_remote_permit_release_error_code_valid CHECK (((remote_permit_release_last_error_code IS NULL) OR ((length(remote_permit_release_last_error_code) >= 1) AND (length(remote_permit_release_last_error_code) <= 128)))),
    CONSTRAINT attempts_remote_permit_release_lease_pair CHECK ((((remote_permit_release_lease_owner IS NULL) AND (remote_permit_release_lease_until IS NULL)) OR ((remote_permit_release_lease_owner IS NOT NULL) AND ((length(remote_permit_release_lease_owner) >= 1) AND (length(remote_permit_release_lease_owner) <= 128)) AND (remote_permit_release_lease_until IS NOT NULL)))),
    CONSTRAINT attempts_response_rule_snapshot_check CHECK ((jsonb_typeof(response_rule_snapshot) = 'object'::text)),
    CONSTRAINT attempts_route_fields_not_blank CHECK (((protocol = ANY (ARRAY['FAKE'::text, 'OPENAI'::text, 'GEMINI'::text, 'MEDIA2API'::text, 'CUSTOM'::text])) AND (btrim(upstream_model_id) <> ''::text) AND (btrim(adapter_revision) <> ''::text) AND (btrim(provider_idempotency_key) <> ''::text))),
    CONSTRAINT attempts_sequence_positive CHECK ((sequence >= 1)),
    CONSTRAINT attempts_status_valid CHECK ((status = ANY (ARRAY['CREATED'::text, 'SUBMITTING'::text, 'SUBMIT_RETRY_WAIT'::text, 'ACCEPTED'::text, 'COMPLETION_PENDING'::text, 'AMBIGUOUS'::text, 'REVIEW_REQUIRED'::text, 'CANCEL_REQUESTED'::text, 'SUCCEEDED'::text, 'REJECTED'::text, 'RETRYABLE_FAILED'::text, 'FAILED'::text, 'CANCELED'::text]))),
    CONSTRAINT attempts_succeeded_completion CHECK (((status <> 'SUCCEEDED'::text) OR (completion IS NOT NULL))),
    CONSTRAINT attempts_terminal_time_consistent CHECK (((status = ANY (ARRAY['SUCCEEDED'::text, 'REJECTED'::text, 'RETRYABLE_FAILED'::text, 'FAILED'::text, 'CANCELED'::text])) = (terminal_at IS NOT NULL))),
    CONSTRAINT attempts_time_order CHECK (((updated_at >= created_at) AND ((submitted_at IS NULL) OR (submitted_at >= created_at)) AND ((terminal_at IS NULL) OR (terminal_at >= created_at)))),
    CONSTRAINT attempts_version_positive CHECK ((version >= 1))
);

CREATE TABLE bootstrap_profiles (
    name text NOT NULL,
    tenant_id text NOT NULL,
    client_key_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT bootstrap_profiles_name_valid CHECK ((((char_length(name) >= 1) AND (char_length(name) <= 63)) AND (name ~ '^[a-z][a-z0-9-]*$'::text)))
);

CREATE TABLE channel_image_rule_versions (
    tenant_id text NOT NULL,
    channel_id text NOT NULL,
    version bigint NOT NULL,
    rules jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT channel_image_rule_versions_rules_check CHECK (((jsonb_typeof(rules) = 'array'::text) AND (octet_length((rules)::text) <= 32768))),
    CONSTRAINT channel_image_rule_versions_version_check CHECK ((version > 0))
);

CREATE TABLE channels (
    id text NOT NULL,
    tenant_id text NOT NULL,
    name text NOT NULL,
    protocol text NOT NULL,
    base_url text,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    max_remote_operations integer NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    config_version bigint DEFAULT 1 NOT NULL,
    adapter_revision text DEFAULT ''::text NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    weight integer DEFAULT 1 NOT NULL,
    response_rules jsonb DEFAULT '{"mode": "plugin", "failure_codes": "", "success_codes": ""}'::jsonb NOT NULL,
    processing_policy jsonb DEFAULT '{"media": {}, "errors": {}, "request": {}}'::jsonb NOT NULL,
    policy_version bigint DEFAULT 1 NOT NULL,
    template_revision text DEFAULT ''::text NOT NULL,
    deleted_at timestamp with time zone,
    plugin_id text,
    plugin_version text,
    CONSTRAINT channels_adapter_revision_valid CHECK (((btrim(adapter_revision) = adapter_revision) AND (octet_length(adapter_revision) <= 256) AND (adapter_revision !~ '[[:cntrl:]]'::text))),
    CONSTRAINT channels_base_url_not_blank CHECK (((base_url IS NULL) OR (btrim(base_url) <> ''::text))),
    CONSTRAINT channels_config_version_positive CHECK ((config_version >= 1)),
    CONSTRAINT channels_deleted_disabled CHECK (((deleted_at IS NULL) OR (status = 'DISABLED'::text))),
    CONSTRAINT channels_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT channels_name_not_blank CHECK ((btrim(name) <> ''::text)),
    CONSTRAINT channels_plugin_package_pair CHECK ((((plugin_id IS NULL) AND (plugin_version IS NULL)) OR ((plugin_id IS NOT NULL) AND (plugin_version IS NOT NULL) AND (plugin_id <> ''::text) AND (plugin_version <> ''::text)))),
    CONSTRAINT channels_policy_version_check CHECK ((policy_version > 0)),
    CONSTRAINT channels_priority_check CHECK (((priority >= 0) AND (priority <= 1000000))),
    CONSTRAINT channels_processing_policy_check CHECK (((jsonb_typeof(processing_policy) = 'object'::text) AND (octet_length((processing_policy)::text) <= 98304))),
    CONSTRAINT channels_protocol_valid CHECK ((protocol = ANY (ARRAY['FAKE'::text, 'OPENAI'::text, 'GEMINI'::text, 'MEDIA2API'::text, 'CUSTOM'::text]))),
    CONSTRAINT channels_remote_limit_positive CHECK ((max_remote_operations >= 0)),
    CONSTRAINT channels_response_rules_check CHECK (((jsonb_typeof(response_rules) = 'object'::text) AND (octet_length((response_rules)::text) <= 4096))),
    CONSTRAINT channels_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT channels_template_binding_valid CHECK (((template_revision = ''::text) OR ((protocol = 'CUSTOM'::text) AND (adapter_revision = 'custom-json/v1'::text)))),
    CONSTRAINT channels_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT channels_weight_check CHECK (((weight >= 1) AND (weight <= 1000000)))
);

COMMENT ON COLUMN channels.plugin_id IS 'Explicit installed protocol package identity; does not replace the frozen executor adapter binding.';

COMMENT ON COLUMN channels.plugin_version IS 'Exact installed package version selected by the operator.';

CREATE TABLE client_key_model_grants (
    tenant_id text NOT NULL,
    client_key_id text NOT NULL,
    public_model_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE client_keys (
    id text NOT NULL,
    tenant_id text NOT NULL,
    key_prefix text NOT NULL,
    secret_hash bytea NOT NULL,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone,
    config_version bigint DEFAULT 1 NOT NULL,
    protocol_mode text DEFAULT 'ALL'::text NOT NULL,
    allowed_protocols text[] DEFAULT '{}'::text[] NOT NULL,
    deleted_at timestamp with time zone,
    secret_envelope bytea,
    secret_key_version text,
    CONSTRAINT client_keys_config_version_positive CHECK ((config_version >= 1)),
    CONSTRAINT client_keys_deleted_disabled CHECK (((deleted_at IS NULL) OR (status = 'DISABLED'::text))),
    CONSTRAINT client_keys_hash_length CHECK ((octet_length(secret_hash) = 32)),
    CONSTRAINT client_keys_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT client_keys_prefix_valid CHECK ((key_prefix ~ '^[A-Za-z0-9]{8,32}$'::text)),
    CONSTRAINT client_keys_protocol_policy_check CHECK ((((protocol_mode = 'ALL'::text) AND (cardinality(allowed_protocols) = 0)) OR ((protocol_mode = 'SELECTED'::text) AND ((cardinality(allowed_protocols) >= 1) AND (cardinality(allowed_protocols) <= 64)) AND (array_position(allowed_protocols, NULL::text) IS NULL)))),
    CONSTRAINT client_keys_secret_envelope_pair CHECK ((((secret_envelope IS NULL) AND (secret_key_version IS NULL)) OR ((secret_envelope IS NOT NULL) AND (secret_key_version IS NOT NULL)))),
    CONSTRAINT client_keys_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT client_keys_time_order CHECK ((updated_at >= created_at))
);

CREATE TABLE client_protocol_template_drafts (
    revision text NOT NULL,
    protocol text DEFAULT 'CUSTOM_CLIENT'::text NOT NULL,
    adapter_revision text DEFAULT 'custom-client-json/v1'::text NOT NULL,
    definition jsonb NOT NULL,
    checksum_sha256 bytea NOT NULL,
    status text DEFAULT 'DRAFT'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone,
    CONSTRAINT client_protocol_template_drafts_adapter_revision_valid CHECK ((adapter_revision = 'custom-client-json/v1'::text)),
    CONSTRAINT client_protocol_template_drafts_checksum_length CHECK ((octet_length(checksum_sha256) = 32)),
    CONSTRAINT client_protocol_template_drafts_definition_identity_valid CHECK ((NOT ((definition ->> 'revision'::text) IS DISTINCT FROM revision))),
    CONSTRAINT client_protocol_template_drafts_definition_object CHECK ((jsonb_typeof(definition) = 'object'::text)),
    CONSTRAINT client_protocol_template_drafts_protocol_valid CHECK ((protocol = 'CUSTOM_CLIENT'::text)),
    CONSTRAINT client_protocol_template_drafts_revision_valid CHECK ((revision ~ '^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$'::text)),
    CONSTRAINT client_protocol_template_drafts_status_time_valid CHECK ((((status = 'DRAFT'::text) AND (published_at IS NULL)) OR ((status = 'PUBLISHED'::text) AND (published_at IS NOT NULL)))),
    CONSTRAINT client_protocol_template_drafts_status_valid CHECK ((status = ANY (ARRAY['DRAFT'::text, 'PUBLISHED'::text]))),
    CONSTRAINT client_protocol_template_drafts_time_order CHECK (((updated_at >= created_at) AND ((published_at IS NULL) OR (published_at >= created_at)))),
    CONSTRAINT client_protocol_template_drafts_version_positive CHECK ((version >= 1))
);

CREATE TABLE client_protocol_templates (
    revision text NOT NULL,
    protocol text DEFAULT 'CUSTOM_CLIENT'::text NOT NULL,
    adapter_revision text DEFAULT 'custom-client-json/v1'::text NOT NULL,
    definition jsonb NOT NULL,
    checksum_sha256 bytea NOT NULL,
    status text DEFAULT 'PUBLISHED'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone DEFAULT now() NOT NULL,
    retired_at timestamp with time zone,
    CONSTRAINT client_protocol_templates_adapter_revision_valid CHECK ((adapter_revision = 'custom-client-json/v1'::text)),
    CONSTRAINT client_protocol_templates_checksum_length CHECK ((octet_length(checksum_sha256) = 32)),
    CONSTRAINT client_protocol_templates_definition_identity_valid CHECK ((NOT ((definition ->> 'revision'::text) IS DISTINCT FROM revision))),
    CONSTRAINT client_protocol_templates_definition_object CHECK ((jsonb_typeof(definition) = 'object'::text)),
    CONSTRAINT client_protocol_templates_protocol_valid CHECK ((protocol = 'CUSTOM_CLIENT'::text)),
    CONSTRAINT client_protocol_templates_revision_valid CHECK ((revision ~ '^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$'::text)),
    CONSTRAINT client_protocol_templates_status_time_valid CHECK ((((status = 'PUBLISHED'::text) AND (retired_at IS NULL)) OR ((status = 'RETIRED'::text) AND (retired_at IS NOT NULL)))),
    CONSTRAINT client_protocol_templates_status_valid CHECK ((status = ANY (ARRAY['PUBLISHED'::text, 'RETIRED'::text]))),
    CONSTRAINT client_protocol_templates_time_order CHECK (((published_at >= created_at) AND ((retired_at IS NULL) OR (retired_at >= published_at))))
);

CREATE TABLE finalization_repair_tasks (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    job_version bigint NOT NULL,
    attempt_version bigint NOT NULL,
    reason text NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    last_error_code text,
    last_error_message text,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT settlement_repair_tasks_attempt_nonnegative CHECK ((attempt_count >= 0)),
    CONSTRAINT settlement_repair_tasks_completed_consistent CHECK (((status = 'COMPLETED'::text) = (completed_at IS NOT NULL))),
    CONSTRAINT settlement_repair_tasks_error_consistent CHECK (((status = ANY (ARRAY['RETRY_WAIT'::text, 'REVIEW_REQUIRED'::text])) = (last_error_code IS NOT NULL))),
    CONSTRAINT settlement_repair_tasks_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT settlement_repair_tasks_lease_consistent CHECK (((lease_owner IS NULL) = (lease_expires_at IS NULL))),
    CONSTRAINT settlement_repair_tasks_next_after_creation CHECK ((next_attempt_at >= created_at)),
    CONSTRAINT settlement_repair_tasks_reason_valid CHECK ((((char_length(reason) >= 1) AND (char_length(reason) <= 128)) AND (reason = btrim(reason)))),
    CONSTRAINT settlement_repair_tasks_status_valid CHECK ((status = ANY (ARRAY['PENDING'::text, 'REPAIRING'::text, 'RETRY_WAIT'::text, 'COMPLETED'::text, 'REVIEW_REQUIRED'::text]))),
    CONSTRAINT settlement_repair_tasks_time_order CHECK (((updated_at >= created_at) AND ((completed_at IS NULL) OR (completed_at >= created_at)))),
    CONSTRAINT settlement_repair_tasks_versions_positive CHECK (((job_version >= 1) AND (attempt_version >= 1)))
);

CREATE TABLE input_artifact_preparations (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    artifact_id text NOT NULL,
    role text NOT NULL,
    "position" integer NOT NULL,
    source_url text NOT NULL,
    declared_media_type text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    last_error_code text,
    last_error_message text,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT input_artifact_preparations_artifact_kind_fk CHECK ((artifact_id <> ''::text)),
    CONSTRAINT input_artifact_preparations_attempt_nonnegative CHECK ((attempt_count >= 0)),
    CONSTRAINT input_artifact_preparations_completion_consistent CHECK (((status = 'COMPLETED'::text) = (completed_at IS NOT NULL))),
    CONSTRAINT input_artifact_preparations_error_consistent CHECK (((status = ANY (ARRAY['FAILED'::text, 'RETRY_WAIT'::text])) = (last_error_code IS NOT NULL))),
    CONSTRAINT input_artifact_preparations_lease_consistent CHECK (((lease_owner IS NULL) = (lease_expires_at IS NULL))),
    CONSTRAINT input_artifact_preparations_position_valid CHECK ((("position" >= 0) AND ((role <> 'MASK'::text) OR ("position" = 0)))),
    CONSTRAINT input_artifact_preparations_role_valid CHECK ((role = ANY (ARRAY['INPUT'::text, 'MASK'::text]))),
    CONSTRAINT input_artifact_preparations_status_valid CHECK ((status = ANY (ARRAY['PENDING'::text, 'FETCHING'::text, 'COMPLETED'::text, 'RETRY_WAIT'::text, 'FAILED'::text, 'CANCELED'::text]))),
    CONSTRAINT input_artifact_preparations_time_order CHECK (((updated_at >= created_at) AND (next_attempt_at >= created_at) AND ((completed_at IS NULL) OR (completed_at >= created_at)))),
    CONSTRAINT input_artifact_preparations_url_valid CHECK ((((char_length(source_url) >= 8) AND (char_length(source_url) <= 8192)) AND (source_url = btrim(source_url)) AND (source_url ~* '^https://[^[:space:]]+$'::text))),
    CONSTRAINT input_artifact_preparations_version_positive CHECK ((version >= 1))
);

CREATE TABLE job_events (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    job_version bigint NOT NULL,
    type text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    CONSTRAINT job_events_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT job_events_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT job_events_type_not_blank CHECK ((btrim(type) <> ''::text)),
    CONSTRAINT job_events_version_positive CHECK ((job_version >= 1))
);

CREATE TABLE job_input_artifacts (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    artifact_id text NOT NULL,
    role text NOT NULL,
    "position" integer NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT job_input_artifacts_mask_position CHECK (((role <> 'MASK'::text) OR ("position" = 0))),
    CONSTRAINT job_input_artifacts_position_nonnegative CHECK (("position" >= 0)),
    CONSTRAINT job_input_artifacts_role_valid CHECK ((role = ANY (ARRAY['INPUT'::text, 'MASK'::text])))
);

CREATE TABLE model_revisions (
    id text NOT NULL,
    tenant_id text NOT NULL,
    public_model_id text NOT NULL,
    revision integer NOT NULL,
    status text DEFAULT 'PUBLISHED'::text NOT NULL,
    scheduling_domain_id text NOT NULL,
    capabilities jsonb NOT NULL,
    partial_output_policy text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT model_revisions_capabilities_object CHECK ((jsonb_typeof(capabilities) = 'object'::text)),
    CONSTRAINT model_revisions_domain_not_blank CHECK ((btrim(scheduling_domain_id) <> ''::text)),
    CONSTRAINT model_revisions_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT model_revisions_partial_policy_valid CHECK ((partial_output_policy = ANY (ARRAY['REQUIRE_ALL'::text, 'ALLOW_AVAILABLE'::text]))),
    CONSTRAINT model_revisions_revision_positive CHECK ((revision >= 1)),
    CONSTRAINT model_revisions_status_valid CHECK ((status = ANY (ARRAY['PUBLISHED'::text, 'RETIRED'::text])))
);

CREATE TABLE object_store_profiles (
    id text NOT NULL,
    name text NOT NULL,
    provider text NOT NULL,
    endpoint text NOT NULL,
    public_endpoint text DEFAULT ''::text NOT NULL,
    bucket text NOT NULL,
    region text DEFAULT ''::text NOT NULL,
    secure boolean DEFAULT true NOT NULL,
    path_style boolean DEFAULT false NOT NULL,
    access_key_envelope bytea,
    access_key_version text,
    secret_key_envelope bytea,
    secret_key_version text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT object_store_profiles_access_key_version_pair CHECK ((((access_key_envelope IS NULL) AND (access_key_version IS NULL)) OR ((access_key_envelope IS NOT NULL) AND (btrim(access_key_version) <> ''::text)))),
    CONSTRAINT object_store_profiles_bucket_valid CHECK (btrim(bucket) <> ''),
    CONSTRAINT object_store_profiles_endpoint_valid CHECK (btrim(endpoint) <> ''),
    CONSTRAINT object_store_profiles_id_valid CHECK ((id ~ '^[A-Za-z0-9_-]{1,128}$'::text)),
    CONSTRAINT object_store_profiles_name_valid CHECK (((btrim(name) <> ''::text) AND (length(name) <= 120))),
    CONSTRAINT object_store_profiles_provider_valid CHECK ((provider = 'S3'::text)),
    CONSTRAINT object_store_profiles_secret_key_version_pair CHECK ((((secret_key_envelope IS NULL) AND (secret_key_version IS NULL)) OR ((secret_key_envelope IS NOT NULL) AND (btrim(secret_key_version) <> ''::text)))),
    CONSTRAINT object_store_profiles_time_order CHECK ((updated_at >= created_at))
);

CREATE TABLE operator_usage_http_exchanges (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    request_id text NOT NULL,
    method text NOT NULL,
    path text NOT NULL,
    response_status integer NOT NULL,
    response_content_type text DEFAULT ''::text NOT NULL,
    response_headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    response_body text DEFAULT ''::text NOT NULL,
    response_body_state text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    request_content_type text DEFAULT ''::text NOT NULL,
    request_headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    request_body text DEFAULT ''::text NOT NULL,
    request_body_state text DEFAULT 'not_recorded'::text NOT NULL,
    CONSTRAINT operator_usage_http_exchanges_body_bounded CHECK ((length(response_body) <= 16384)),
    CONSTRAINT operator_usage_http_exchanges_body_state_valid CHECK ((response_body_state = ANY (ARRAY['complete'::text, 'empty'::text, 'too_large'::text, 'invalid_json'::text, 'non_json'::text, 'interrupted'::text]))),
    CONSTRAINT operator_usage_http_exchanges_headers_object CHECK ((jsonb_typeof(response_headers) = 'object'::text)),
    CONSTRAINT operator_usage_http_exchanges_method_valid CHECK (((length(method) >= 1) AND (length(method) <= 16))),
    CONSTRAINT operator_usage_http_exchanges_path_bounded CHECK ((length(path) <= 2048)),
    CONSTRAINT operator_usage_http_exchanges_request_body_bounded CHECK ((length(request_body) <= 16384)),
    CONSTRAINT operator_usage_http_exchanges_request_body_state_valid CHECK ((request_body_state = ANY (ARRAY['complete'::text, 'empty'::text, 'too_large'::text, 'invalid_json'::text, 'non_json'::text, 'interrupted'::text, 'not_recorded'::text]))),
    CONSTRAINT operator_usage_http_exchanges_request_headers_object CHECK ((jsonb_typeof(request_headers) = 'object'::text)),
    CONSTRAINT operator_usage_http_exchanges_request_id_valid CHECK ((request_id ~ '^req_[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT operator_usage_http_exchanges_request_type_bounded CHECK ((length(request_content_type) <= 128)),
    CONSTRAINT operator_usage_http_exchanges_status_valid CHECK (((response_status >= 100) AND (response_status <= 599))),
    CONSTRAINT operator_usage_http_exchanges_type_bounded CHECK ((length(response_content_type) <= 128))
);

CREATE TABLE operator_usage_log_hidden (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    hidden_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL
);

CREATE TABLE operator_usage_provider_http_exchanges (
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    request_id text NOT NULL,
    operation text NOT NULL,
    method text NOT NULL,
    path text NOT NULL,
    request_content_type text DEFAULT ''::text NOT NULL,
    request_headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    request_body text DEFAULT ''::text NOT NULL,
    request_body_state text NOT NULL,
    response_status integer,
    response_content_type text DEFAULT ''::text NOT NULL,
    response_headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    response_body text DEFAULT ''::text NOT NULL,
    response_body_state text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    CONSTRAINT operator_usage_provider_exchanges_method_valid CHECK (((length(method) >= 1) AND (length(method) <= 16))),
    CONSTRAINT operator_usage_provider_exchanges_operation_valid CHECK ((operation = ANY (ARRAY['submit'::text, 'poll'::text, 'cancel'::text, 'reconcile'::text]))),
    CONSTRAINT operator_usage_provider_exchanges_path_bounded CHECK (((length(path) >= 1) AND (length(path) <= 2048))),
    CONSTRAINT operator_usage_provider_exchanges_request_body_bounded CHECK ((length(request_body) <= 16384)),
    CONSTRAINT operator_usage_provider_exchanges_request_headers_object CHECK ((jsonb_typeof(request_headers) = 'object'::text)),
    CONSTRAINT operator_usage_provider_exchanges_request_id_valid CHECK ((request_id ~ '^req_[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT operator_usage_provider_exchanges_request_state_valid CHECK ((request_body_state = ANY (ARRAY['complete'::text, 'empty'::text, 'too_large'::text, 'invalid_json'::text, 'non_json'::text, 'interrupted'::text]))),
    CONSTRAINT operator_usage_provider_exchanges_request_type_bounded CHECK ((length(request_content_type) <= 128)),
    CONSTRAINT operator_usage_provider_exchanges_response_body_bounded CHECK ((length(response_body) <= 16384)),
    CONSTRAINT operator_usage_provider_exchanges_response_headers_object CHECK ((jsonb_typeof(response_headers) = 'object'::text)),
    CONSTRAINT operator_usage_provider_exchanges_response_state_valid CHECK ((response_body_state = ANY (ARRAY['complete'::text, 'empty'::text, 'too_large'::text, 'invalid_json'::text, 'non_json'::text, 'interrupted'::text]))),
    CONSTRAINT operator_usage_provider_exchanges_response_status_valid CHECK (((response_status IS NULL) OR ((response_status >= 100) AND (response_status <= 599)))),
    CONSTRAINT operator_usage_provider_exchanges_response_type_bounded CHECK ((length(response_content_type) <= 128))
);

CREATE TABLE outbox_events (
    id text NOT NULL,
    tenant_id text NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id text NOT NULL,
    aggregate_version bigint NOT NULL,
    scheduling_domain_id text NOT NULL,
    action text NOT NULL,
    payload jsonb NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    available_at timestamp with time zone NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    delivered_at timestamp with time zone,
    last_error text,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT outbox_events_action_valid CHECK ((action = ANY (ARRAY['PREPARE_INPUTS'::text, 'EXECUTE'::text]))),
    CONSTRAINT outbox_events_aggregate_type_valid CHECK ((aggregate_type = 'JOB'::text)),
    CONSTRAINT outbox_events_attempts_nonnegative CHECK ((attempt_count >= 0)),
    CONSTRAINT outbox_events_domain_not_blank CHECK ((btrim(scheduling_domain_id) <> ''::text)),
    CONSTRAINT outbox_events_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT outbox_events_lease_consistent CHECK (((lease_owner IS NULL) = (lease_expires_at IS NULL))),
    CONSTRAINT outbox_events_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT outbox_events_status_valid CHECK ((status = ANY (ARRAY['PENDING'::text, 'DELIVERING'::text, 'DELIVERED'::text, 'FAILED'::text]))),
    CONSTRAINT outbox_events_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT outbox_events_version_positive CHECK ((aggregate_version >= 1))
);

CREATE TABLE plugin_runtime_nodes (
    id text NOT NULL,
    host text NOT NULL,
    roles text[] NOT NULL,
    build text NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    stopped_at timestamp with time zone,
    catalog jsonb NOT NULL,
    CONSTRAINT plugin_runtime_nodes_build_check CHECK ((octet_length(build) <= 512)),
    CONSTRAINT plugin_runtime_nodes_catalog_check CHECK (((jsonb_typeof(catalog) = 'array'::text) AND (jsonb_array_length(catalog) <= 4096) AND (octet_length((catalog)::text) <= 4194304))),
    CONSTRAINT plugin_runtime_nodes_host_check CHECK (((octet_length(host) >= 1) AND (octet_length(host) <= 256))),
    CONSTRAINT plugin_runtime_nodes_id_check CHECK ((id ~ '^[a-f0-9]{32}$'::text)),
    CONSTRAINT plugin_runtime_nodes_roles_check CHECK ((((cardinality(roles) >= 1) AND (cardinality(roles) <= 2)) AND (roles <@ ARRAY['api'::text, 'worker'::text])))
);

CREATE TABLE protocol_plugin_source_imports (
    source_id text NOT NULL,
    plugin_id text NOT NULL,
    version text NOT NULL,
    source_url text NOT NULL,
    sha256 text NOT NULL,
    imported_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT protocol_plugin_source_imports_sha256_check CHECK ((sha256 ~ '^[a-f0-9]{64}$'::text))
);

CREATE TABLE protocol_plugin_sources (
    id text NOT NULL,
    name text NOT NULL,
    source_url text NOT NULL,
    index_sha256 text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    entries jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT protocol_plugin_sources_entries_check CHECK (((jsonb_typeof(entries) = 'array'::text) AND (jsonb_array_length(entries) <= 100))),
    CONSTRAINT protocol_plugin_sources_id_check CHECK ((id ~ '^[a-f0-9]{64}$'::text)),
    CONSTRAINT protocol_plugin_sources_index_sha256_check CHECK ((index_sha256 ~ '^[a-f0-9]{64}$'::text)),
    CONSTRAINT protocol_plugin_sources_name_check CHECK (((octet_length(name) >= 1) AND (octet_length(name) <= 256))),
    CONSTRAINT protocol_plugin_sources_source_url_check CHECK (((octet_length(source_url) >= 1) AND (octet_length(source_url) <= 2048))),
    CONSTRAINT protocol_plugin_sources_version_check CHECK ((version > 0))
);

CREATE TABLE protocol_plugin_versions (
    plugin_id text NOT NULL,
    version text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    runtime_revision text NOT NULL,
    client_definition jsonb NOT NULL,
    provider_definition jsonb NOT NULL,
    status text DEFAULT 'DRAFT'::text NOT NULL,
    draft_version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone,
    retired_at timestamp with time zone,
    documentation jsonb,
    client_documentation jsonb,
    provider_documentation jsonb,
    CONSTRAINT protocol_plugin_versions_check CHECK ((((status = 'DRAFT'::text) AND (published_at IS NULL) AND (retired_at IS NULL)) OR ((status = 'PUBLISHED'::text) AND (published_at IS NOT NULL) AND (retired_at IS NULL)) OR ((status = 'RETIRED'::text) AND (published_at IS NOT NULL) AND (retired_at IS NOT NULL)))),
    CONSTRAINT protocol_plugin_versions_check1 CHECK (((updated_at >= created_at) AND ((retired_at IS NULL) OR (retired_at >= published_at)))),
    CONSTRAINT protocol_plugin_versions_client_definition_check CHECK ((jsonb_typeof(client_definition) = 'object'::text)),
    CONSTRAINT protocol_plugin_versions_client_documentation_check CHECK (((client_documentation IS NULL) OR (jsonb_typeof(client_documentation) = 'object'::text))),
    CONSTRAINT protocol_plugin_versions_documentation_check CHECK (((documentation IS NULL) OR (jsonb_typeof(documentation) = 'object'::text))),
    CONSTRAINT protocol_plugin_versions_draft_version_check CHECK ((draft_version > 0)),
    CONSTRAINT protocol_plugin_versions_provider_definition_check CHECK ((jsonb_typeof(provider_definition) = 'object'::text)),
    CONSTRAINT protocol_plugin_versions_provider_documentation_check CHECK (((provider_documentation IS NULL) OR (jsonb_typeof(provider_documentation) = 'object'::text))),
    CONSTRAINT protocol_plugin_versions_status_check CHECK ((status = ANY (ARRAY['DRAFT'::text, 'PUBLISHED'::text, 'RETIRED'::text]))),
    CONSTRAINT protocol_plugin_versions_version_check CHECK (((octet_length(version) >= 1) AND (octet_length(version) <= 64)))
);

CREATE TABLE protocol_plugins (
    id text NOT NULL,
    name text NOT NULL,
    author text NOT NULL,
    CONSTRAINT protocol_plugins_author_check CHECK (((btrim(author) = author) AND ((octet_length(author) >= 1) AND (octet_length(author) <= 256)))),
    CONSTRAINT protocol_plugins_id_check CHECK ((id ~ '^[a-z0-9][a-z0-9._-]{0,95}$'::text)),
    CONSTRAINT protocol_plugins_name_check CHECK (((btrim(name) = name) AND ((octet_length(name) >= 1) AND (octet_length(name) <= 256))))
);

CREATE TABLE protocol_template_drafts (
    revision text NOT NULL,
    protocol text DEFAULT 'CUSTOM'::text NOT NULL,
    adapter_revision text DEFAULT 'custom-json/v1'::text NOT NULL,
    definition jsonb NOT NULL,
    checksum_sha256 bytea NOT NULL,
    status text DEFAULT 'DRAFT'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone,
    CONSTRAINT protocol_template_drafts_adapter_revision_valid CHECK ((adapter_revision = 'custom-json/v1'::text)),
    CONSTRAINT protocol_template_drafts_checksum_length CHECK ((octet_length(checksum_sha256) = 32)),
    CONSTRAINT protocol_template_drafts_definition_identity_valid CHECK (((NOT ((definition ->> 'protocol'::text) IS DISTINCT FROM protocol)) AND (NOT ((definition ->> 'revision'::text) IS DISTINCT FROM revision)))),
    CONSTRAINT protocol_template_drafts_definition_object CHECK ((jsonb_typeof(definition) = 'object'::text)),
    CONSTRAINT protocol_template_drafts_protocol_valid CHECK ((protocol = 'CUSTOM'::text)),
    CONSTRAINT protocol_template_drafts_revision_valid CHECK (((btrim(revision) = revision) AND ((octet_length(revision) >= 1) AND (octet_length(revision) <= 128)) AND (revision !~ '[[:cntrl:]]'::text))),
    CONSTRAINT protocol_template_drafts_status_time_valid CHECK ((((status = 'DRAFT'::text) AND (published_at IS NULL)) OR ((status = 'PUBLISHED'::text) AND (published_at IS NOT NULL)))),
    CONSTRAINT protocol_template_drafts_status_valid CHECK ((status = ANY (ARRAY['DRAFT'::text, 'PUBLISHED'::text]))),
    CONSTRAINT protocol_template_drafts_time_order CHECK (((updated_at >= created_at) AND ((published_at IS NULL) OR (published_at >= created_at)))),
    CONSTRAINT protocol_template_drafts_version_positive CHECK ((version >= 1))
);

CREATE TABLE protocol_templates (
    revision text NOT NULL,
    protocol text DEFAULT 'CUSTOM'::text NOT NULL,
    adapter_revision text DEFAULT 'custom-json/v1'::text NOT NULL,
    definition jsonb NOT NULL,
    checksum_sha256 bytea NOT NULL,
    status text DEFAULT 'PUBLISHED'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone DEFAULT now() NOT NULL,
    retired_at timestamp with time zone,
    CONSTRAINT protocol_templates_adapter_revision_valid CHECK ((adapter_revision = 'custom-json/v1'::text)),
    CONSTRAINT protocol_templates_checksum_length CHECK ((octet_length(checksum_sha256) = 32)),
    CONSTRAINT protocol_templates_definition_identity_valid CHECK (((NOT ((definition ->> 'protocol'::text) IS DISTINCT FROM protocol)) AND (NOT ((definition ->> 'revision'::text) IS DISTINCT FROM revision)))),
    CONSTRAINT protocol_templates_definition_object CHECK ((jsonb_typeof(definition) = 'object'::text)),
    CONSTRAINT protocol_templates_protocol_valid CHECK ((protocol = 'CUSTOM'::text)),
    CONSTRAINT protocol_templates_revision_valid CHECK (((btrim(revision) = revision) AND ((octet_length(revision) >= 1) AND (octet_length(revision) <= 128)) AND (revision !~ '[[:cntrl:]]'::text))),
    CONSTRAINT protocol_templates_status_time_valid CHECK ((((status = 'PUBLISHED'::text) AND (retired_at IS NULL)) OR ((status = 'RETIRED'::text) AND (retired_at IS NOT NULL)))),
    CONSTRAINT protocol_templates_status_valid CHECK ((status = ANY (ARRAY['PUBLISHED'::text, 'RETIRED'::text]))),
    CONSTRAINT protocol_templates_time_order CHECK (((published_at >= created_at) AND ((retired_at IS NULL) OR (retired_at >= published_at))))
);

CREATE TABLE provider_credentials (
    id text NOT NULL,
    tenant_id text NOT NULL,
    channel_id text NOT NULL,
    name text NOT NULL,
    secret_envelope bytea,
    key_version text,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    weight integer DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    config_version bigint DEFAULT 1 NOT NULL,
    CONSTRAINT provider_credentials_config_version_positive CHECK ((config_version >= 1)),
    CONSTRAINT provider_credentials_envelope_consistent CHECK ((((secret_envelope IS NULL) = (key_version IS NULL)) AND ((key_version IS NULL) OR (btrim(key_version) <> ''::text)))),
    CONSTRAINT provider_credentials_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT provider_credentials_name_not_blank CHECK ((btrim(name) <> ''::text)),
    CONSTRAINT provider_credentials_priority_nonnegative CHECK ((priority >= 0)),
    CONSTRAINT provider_credentials_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT provider_credentials_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT provider_credentials_weight_positive CHECK ((weight >= 1))
);

CREATE TABLE provider_health_observations (
    sequence bigint NOT NULL,
    source_attempt_event_id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    channel_id text NOT NULL,
    credential_id text NOT NULL,
    scope text NOT NULL,
    signal text NOT NULL,
    retry_after_milliseconds bigint DEFAULT 0 NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    last_error text,
    delivered_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    upstream_status integer DEFAULT 0 NOT NULL,
    CONSTRAINT provider_health_observations_delivery_valid CHECK (((status = ANY (ARRAY['PENDING'::text, 'DELIVERING'::text, 'DELIVERED'::text, 'FAILED'::text])) AND (attempt_count >= 0) AND ((status = 'DELIVERING'::text) = ((lease_owner IS NOT NULL) AND (lease_expires_at IS NOT NULL))) AND ((lease_owner IS NULL) OR (btrim(lease_owner) <> ''::text)) AND ((last_error IS NULL) OR (btrim(last_error) <> ''::text)) AND ((status = 'DELIVERED'::text) = (delivered_at IS NOT NULL)))),
    CONSTRAINT provider_health_observations_mapping_valid CHECK ((((signal = 'RECOVERED'::text) AND (scope = 'ROUTE'::text) AND (retry_after_milliseconds = 0)) OR ((signal = ANY (ARRAY['RATE_LIMITED'::text, 'AUTHENTICATION'::text])) AND (scope = 'CREDENTIAL'::text)) OR ((signal = ANY (ARRAY['TRANSPORT'::text, 'PROVIDER'::text, 'INTERNAL'::text])) AND (scope = 'CHANNEL'::text)))),
    CONSTRAINT provider_health_observations_retry_nonnegative CHECK ((retry_after_milliseconds >= 0)),
    CONSTRAINT provider_health_observations_scope_valid CHECK ((scope = ANY (ARRAY['CHANNEL'::text, 'CREDENTIAL'::text, 'ROUTE'::text]))),
    CONSTRAINT provider_health_observations_signal_valid CHECK ((signal = ANY (ARRAY['RECOVERED'::text, 'RATE_LIMITED'::text, 'AUTHENTICATION'::text, 'TRANSPORT'::text, 'PROVIDER'::text, 'INTERNAL'::text]))),
    CONSTRAINT provider_health_observations_time_order CHECK (((updated_at >= occurred_at) AND ((lease_expires_at IS NULL) OR (lease_expires_at >= occurred_at)) AND ((delivered_at IS NULL) OR (delivered_at >= occurred_at)))),
    CONSTRAINT provider_health_observations_upstream_status_valid CHECK (((upstream_status = 0) OR ((upstream_status >= 100) AND (upstream_status <= 599))))
);

ALTER TABLE provider_health_observations ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME provider_health_observations_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public_models (
    id text NOT NULL,
    tenant_id text NOT NULL,
    public_id text NOT NULL,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    active_revision_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT public_models_deleted_disabled CHECK (((deleted_at IS NULL) OR (status = 'DISABLED'::text))),
    CONSTRAINT public_models_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT public_models_public_id_valid CHECK ((((octet_length(public_id) >= 1) AND (octet_length(public_id) <= 256)) AND (btrim(public_id) = public_id) AND (public_id !~ '[[:cntrl:]]'::text))),
    CONSTRAINT public_models_revision_id_ulid CHECK (((active_revision_id IS NULL) OR (active_revision_id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text))),
    CONSTRAINT public_models_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT public_models_time_order CHECK ((updated_at >= created_at))
);

CREATE TABLE system_settings (
    id smallint DEFAULT 1 NOT NULL,
    config_version bigint DEFAULT 1 NOT NULL,
    storage_mode text DEFAULT 'LOCAL'::text NOT NULL,
    images_endpoint_protocol text DEFAULT 'MEDIA2API'::text NOT NULL,
    response_delivery_policy text DEFAULT 'REQUEST'::text NOT NULL,
    upload_timeout_seconds integer DEFAULT 60 NOT NULL,
    upstream_timeout_seconds integer DEFAULT 300 NOT NULL,
    input_download_timeout_seconds integer DEFAULT 120 NOT NULL,
    sync_wait_timeout_seconds integer DEFAULT 360 NOT NULL,
    artifact_url_ttl_seconds integer DEFAULT 900 NOT NULL,
    output_save_mode text NOT NULL DEFAULT 'ON_DEMAND' CHECK (output_save_mode IN ('ON_DEMAND', 'MANAGED')),
    output_retention_hours integer NOT NULL DEFAULT 0 CHECK (output_retention_hours BETWEEN 0 AND 87600),
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    local_public_endpoint text DEFAULT 'http://localhost:8080'::text NOT NULL,
    default_output_format text DEFAULT 'NONE'::text NOT NULL,
    image_count_mode text DEFAULT 'NATIVE'::text NOT NULL,
    default_image_count integer DEFAULT 1 NOT NULL,
    max_image_count integer DEFAULT 100 NOT NULL,
    local_count_limit integer DEFAULT 10 NOT NULL,
    local_count_overflow_mode text DEFAULT 'TRUNCATE'::text NOT NULL,
    output_format_mode text DEFAULT 'NATIVE'::text NOT NULL,
    response_format_mode text DEFAULT 'NATIVE'::text NOT NULL,
    retry_enabled boolean DEFAULT true NOT NULL,
    retry_status_codes text DEFAULT '100-199,300-399,401-407,409-499,500-503,505-523,525-599'::text NOT NULL,
    retry_max_retries integer DEFAULT 2 NOT NULL,
    retry_route_preference text DEFAULT 'OTHER_CHANNELS_FIRST'::text NOT NULL,
    cooldown_enabled boolean DEFAULT true NOT NULL,
    cooldown_status_codes text DEFAULT '401-407,423,429,500-503,505-523,525-599'::text NOT NULL,
    cooldown_seconds integer DEFAULT 0 NOT NULL,
    outbound_proxy_url_envelope bytea,
    outbound_proxy_url_version text,
    default_storage_profile_id text,
    CONSTRAINT system_settings_cooldown_codes_valid CHECK ((length(cooldown_status_codes) <= 512)),
    CONSTRAINT system_settings_cooldown_seconds_valid CHECK (((cooldown_seconds >= 0) AND (cooldown_seconds <= 86400))),
    CONSTRAINT system_settings_delivery_policy_valid CHECK ((response_delivery_policy = ANY (ARRAY['REQUEST'::text, 'DEFAULT_URL'::text, 'DEFAULT_BASE64'::text, 'FORCE_URL'::text, 'FORCE_BASE64'::text]))),
    CONSTRAINT system_settings_outbound_proxy_version_pair CHECK ((((outbound_proxy_url_envelope IS NULL) AND (outbound_proxy_url_version IS NULL)) OR ((outbound_proxy_url_envelope IS NOT NULL) AND (outbound_proxy_url_version IS NOT NULL) AND (btrim(outbound_proxy_url_version) <> ''::text)))),
    CONSTRAINT system_settings_output_format_valid CHECK ((default_output_format = ANY (ARRAY['NONE'::text, 'PNG'::text, 'JPEG'::text, 'WEBP'::text]))),
    CONSTRAINT system_settings_image_count_mode_valid CHECK ((image_count_mode = ANY (ARRAY['NATIVE'::text, 'LOCAL'::text]))),
    CONSTRAINT system_settings_images_endpoint_protocol_valid CHECK ((images_endpoint_protocol = ANY (ARRAY['MEDIA2API'::text, 'OPENAI'::text]))),
    CONSTRAINT system_settings_default_image_count_valid CHECK (((default_image_count >= 1) AND (default_image_count <= 100))),
    CONSTRAINT system_settings_max_image_count_valid CHECK (((max_image_count >= default_image_count) AND (max_image_count <= 100))),
    CONSTRAINT system_settings_local_count_limit_valid CHECK (((local_count_limit >= 1) AND (local_count_limit <= 100))),
    CONSTRAINT system_settings_local_count_overflow_valid CHECK ((local_count_overflow_mode = ANY (ARRAY['TRUNCATE'::text, 'KEEP_ALL'::text]))),
    CONSTRAINT system_settings_output_format_mode_valid CHECK ((output_format_mode = ANY (ARRAY['NATIVE'::text, 'LOCAL'::text]))),
    CONSTRAINT system_settings_response_format_mode_valid CHECK ((response_format_mode = ANY (ARRAY['NATIVE'::text, 'LOCAL'::text]))),
    CONSTRAINT system_settings_profile_mode_check CHECK (((storage_mode = 'PROFILE'::text) = (default_storage_profile_id IS NOT NULL))),
    CONSTRAINT system_settings_retry_codes_valid CHECK ((length(retry_status_codes) <= 512)),
    CONSTRAINT system_settings_retry_max_valid CHECK (((retry_max_retries >= 0) AND (retry_max_retries <= 100))),
    CONSTRAINT system_settings_retry_route_valid CHECK ((retry_route_preference = ANY (ARRAY['ORIGINAL_CHANNEL_FIRST'::text, 'OTHER_CHANNELS_FIRST'::text, 'PRIORITY_WEIGHT'::text]))),
    CONSTRAINT system_settings_singleton CHECK ((id = 1)),
    CONSTRAINT system_settings_storage_mode_valid CHECK ((storage_mode = ANY (ARRAY['LOCAL'::text, 'PROFILE'::text]))),
    CONSTRAINT system_settings_time_order CHECK ((updated_at >= created_at)),
    CONSTRAINT system_settings_input_download_timeout_valid CHECK (((input_download_timeout_seconds >= 5) AND (input_download_timeout_seconds <= 600))),
    CONSTRAINT system_settings_sync_wait_timeout_valid CHECK (((sync_wait_timeout_seconds >= 5) AND (sync_wait_timeout_seconds <= 1800))),
    CONSTRAINT system_settings_upload_timeout_valid CHECK (((upload_timeout_seconds >= 1) AND (upload_timeout_seconds <= 600))),
    CONSTRAINT system_settings_upstream_timeout_valid CHECK (((upstream_timeout_seconds >= 5) AND (upstream_timeout_seconds <= 1800))),
    CONSTRAINT system_settings_url_ttl_valid CHECK (((artifact_url_ttl_seconds >= 1) AND (artifact_url_ttl_seconds <= 604800))),
    CONSTRAINT system_settings_version_positive CHECK ((config_version >= 1))
);

CREATE TABLE tenants (
    id text NOT NULL,
    name text NOT NULL,
    status text DEFAULT 'ACTIVE'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT tenants_id_ulid CHECK ((id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'::text)),
    CONSTRAINT tenants_name_not_blank CHECK ((btrim(name) <> ''::text)),
    CONSTRAINT tenants_status_valid CHECK ((status = ANY (ARRAY['ACTIVE'::text, 'DISABLED'::text]))),
    CONSTRAINT tenants_time_order CHECK ((updated_at >= created_at))
);

CREATE TABLE webhook_deliveries (
    id text NOT NULL,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    event_type text NOT NULL,
    target_url text NOT NULL,
    secret_ref text DEFAULT ''::text NOT NULL,
    payload jsonb NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    lease_owner text,
    lease_expires_at timestamp with time zone,
    last_error_code text,
    last_error_message text,
    last_http_status integer,
    delivered_at timestamp with time zone,
    dead_lettered_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT webhook_deliveries_attempts_nonnegative CHECK ((attempt_count >= 0)),
    CONSTRAINT webhook_deliveries_event_type_valid CHECK ((event_type = ANY (ARRAY['JOB_SUCCEEDED'::text, 'JOB_FAILED'::text, 'JOB_CANCELED'::text]))),
    CONSTRAINT webhook_deliveries_http_status_valid CHECK (((last_http_status IS NULL) OR ((last_http_status >= 100) AND (last_http_status <= 599)))),
    CONSTRAINT webhook_deliveries_lease_consistent CHECK (((lease_owner IS NULL) = (lease_expires_at IS NULL))),
    CONSTRAINT webhook_deliveries_lease_status_consistent CHECK (((status = 'DELIVERING'::text) = (lease_owner IS NOT NULL))),
    CONSTRAINT webhook_deliveries_payload_object CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT webhook_deliveries_secret_ref_valid CHECK (((char_length(secret_ref) <= 128) AND (secret_ref = btrim(secret_ref)) AND (secret_ref !~ '[\x00-\x1F\x7F]'::text))),
    CONSTRAINT webhook_deliveries_status_valid CHECK ((status = ANY (ARRAY['PENDING'::text, 'DELIVERING'::text, 'DELIVERED'::text, 'RETRY_WAIT'::text, 'DEAD_LETTER'::text]))),
    CONSTRAINT webhook_deliveries_target_url_valid CHECK (((btrim(target_url) = target_url) AND ((char_length(target_url) >= 1) AND (char_length(target_url) <= 2048)) AND (target_url ~* '^https?://[^[:space:]]+$'::text))),
    CONSTRAINT webhook_deliveries_terminal_fields_consistent CHECK ((((status = 'DELIVERED'::text) AND (delivered_at IS NOT NULL) AND (dead_lettered_at IS NULL)) OR ((status = 'DEAD_LETTER'::text) AND (dead_lettered_at IS NOT NULL) AND (delivered_at IS NULL)) OR ((status = ANY (ARRAY['PENDING'::text, 'DELIVERING'::text, 'RETRY_WAIT'::text])) AND (delivered_at IS NULL) AND (dead_lettered_at IS NULL)))),
    CONSTRAINT webhook_deliveries_time_order CHECK (((updated_at >= created_at) AND (next_attempt_at >= created_at) AND ((delivered_at IS NULL) OR (delivered_at >= created_at)) AND ((dead_lettered_at IS NULL) OR (dead_lettered_at >= created_at))))
);

ALTER TABLE ONLY artifact_cleanup_tasks
    ADD CONSTRAINT artifact_cleanup_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY artifact_completion_handoffs
    ADD CONSTRAINT artifact_completion_handoffs_pkey PRIMARY KEY (tenant_id, attempt_id);

ALTER TABLE ONLY artifact_completion_handoffs
    ADD CONSTRAINT artifact_completion_handoffs_tenant_id_job_id_attempt_id_key UNIQUE (tenant_id, job_id, attempt_id);

ALTER TABLE ONLY artifact_events
    ADD CONSTRAINT artifact_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY artifact_events
    ADD CONSTRAINT artifact_events_tenant_id_artifact_id_artifact_version_key UNIQUE (tenant_id, artifact_id, artifact_version);

ALTER TABLE ONLY artifact_ingress_events
    ADD CONSTRAINT artifact_ingress_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY artifact_ingress_events
    ADD CONSTRAINT artifact_ingress_events_tenant_id_session_id_session_versio_key UNIQUE (tenant_id, session_id, session_version);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_idempotency_key UNIQUE (tenant_id, client_key_id, idempotency_scope, idempotency_key);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_tenant_id_artifact_id_key UNIQUE (tenant_id, artifact_id);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_tenant_id_store_object_key_key UNIQUE (tenant_id, store, object_key);

ALTER TABLE ONLY attempt_events
    ADD CONSTRAINT attempt_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY attempt_events
    ADD CONSTRAINT attempt_events_tenant_id_attempt_id_attempt_version_type_key UNIQUE (tenant_id, attempt_id, attempt_version, type);

ALTER TABLE ONLY attempt_output_artifacts
    ADD CONSTRAINT attempt_output_artifacts_pkey PRIMARY KEY (tenant_id, attempt_id, "position");

ALTER TABLE ONLY attempt_output_artifacts
    ADD CONSTRAINT attempt_output_artifacts_tenant_id_artifact_id_key UNIQUE (tenant_id, artifact_id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_tenant_id_job_id_id_key UNIQUE (tenant_id, job_id, id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_tenant_id_job_id_sequence_key UNIQUE (tenant_id, job_id, sequence);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_tenant_id_provider_idempotency_key_key UNIQUE (tenant_id, provider_idempotency_key);

ALTER TABLE ONLY bootstrap_profiles
    ADD CONSTRAINT bootstrap_profiles_client_key_id_key UNIQUE (client_key_id);

ALTER TABLE ONLY bootstrap_profiles
    ADD CONSTRAINT bootstrap_profiles_pkey PRIMARY KEY (name);

ALTER TABLE ONLY bootstrap_profiles
    ADD CONSTRAINT bootstrap_profiles_tenant_id_key UNIQUE (tenant_id);

ALTER TABLE ONLY channel_image_rule_versions
    ADD CONSTRAINT channel_image_rule_versions_pkey PRIMARY KEY (tenant_id, channel_id, version);

ALTER TABLE ONLY channels
    ADD CONSTRAINT channels_pkey PRIMARY KEY (id);

ALTER TABLE ONLY channels
    ADD CONSTRAINT channels_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY client_key_model_grants
    ADD CONSTRAINT client_key_model_grants_pkey PRIMARY KEY (tenant_id, client_key_id, public_model_id);

ALTER TABLE ONLY client_keys
    ADD CONSTRAINT client_keys_key_prefix_key UNIQUE (key_prefix);

ALTER TABLE ONLY client_keys
    ADD CONSTRAINT client_keys_pkey PRIMARY KEY (id);

ALTER TABLE ONLY client_keys
    ADD CONSTRAINT client_keys_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY client_protocol_template_drafts
    ADD CONSTRAINT client_protocol_template_drafts_pkey PRIMARY KEY (revision);

ALTER TABLE ONLY client_protocol_templates
    ADD CONSTRAINT client_protocol_templates_pkey PRIMARY KEY (revision);

ALTER TABLE ONLY input_artifact_preparations
    ADD CONSTRAINT input_artifact_preparations_pkey PRIMARY KEY (tenant_id, job_id, role, "position");

ALTER TABLE ONLY input_artifact_preparations
    ADD CONSTRAINT input_artifact_preparations_tenant_id_artifact_id_key UNIQUE (tenant_id, artifact_id);

ALTER TABLE ONLY job_events
    ADD CONSTRAINT job_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY job_events
    ADD CONSTRAINT job_events_tenant_id_job_id_job_version_type_key UNIQUE (tenant_id, job_id, job_version, type);

ALTER TABLE ONLY job_input_artifacts
    ADD CONSTRAINT job_input_artifacts_pkey PRIMARY KEY (tenant_id, job_id, role, "position");

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_tenant_id_id_client_key_id_key UNIQUE (tenant_id, id, client_key_id);

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY model_revision_routes
    ADD CONSTRAINT model_revision_routes_v2_pkey PRIMARY KEY (tenant_id, model_revision_id, channel_id);

ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_tenant_id_public_model_id_id_key UNIQUE (tenant_id, public_model_id, id);

ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_tenant_id_public_model_id_revision_key UNIQUE (tenant_id, public_model_id, revision);

ALTER TABLE ONLY object_store_profiles
    ADD CONSTRAINT object_store_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY operator_usage_http_exchanges
    ADD CONSTRAINT operator_usage_http_exchanges_pkey PRIMARY KEY (tenant_id, request_id);

ALTER TABLE ONLY operator_usage_log_hidden
    ADD CONSTRAINT operator_usage_log_hidden_pkey PRIMARY KEY (tenant_id, job_id);

ALTER TABLE ONLY operator_usage_provider_http_exchanges
    ADD CONSTRAINT operator_usage_provider_http_exchanges_pkey PRIMARY KEY (tenant_id, request_id);

ALTER TABLE ONLY outbox_events
    ADD CONSTRAINT outbox_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY outbox_events
    ADD CONSTRAINT outbox_events_tenant_id_aggregate_type_aggregate_id_aggrega_key UNIQUE (tenant_id, aggregate_type, aggregate_id, aggregate_version, action);

ALTER TABLE ONLY plugin_runtime_nodes
    ADD CONSTRAINT plugin_runtime_nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY protocol_plugin_source_imports
    ADD CONSTRAINT protocol_plugin_source_imports_pkey PRIMARY KEY (plugin_id, version);

ALTER TABLE ONLY protocol_plugin_sources
    ADD CONSTRAINT protocol_plugin_sources_pkey PRIMARY KEY (id);

ALTER TABLE ONLY protocol_plugin_sources
    ADD CONSTRAINT protocol_plugin_sources_source_url_key UNIQUE (source_url);

ALTER TABLE ONLY protocol_plugin_versions
    ADD CONSTRAINT protocol_plugin_versions_pkey PRIMARY KEY (plugin_id, version);

ALTER TABLE ONLY protocol_plugin_versions
    ADD CONSTRAINT protocol_plugin_versions_runtime_revision_key UNIQUE (runtime_revision);

ALTER TABLE ONLY protocol_plugins
    ADD CONSTRAINT protocol_plugins_pkey PRIMARY KEY (id);

ALTER TABLE ONLY protocol_template_drafts
    ADD CONSTRAINT protocol_template_drafts_pkey PRIMARY KEY (revision);

ALTER TABLE ONLY protocol_templates
    ADD CONSTRAINT protocol_templates_pkey PRIMARY KEY (revision);

ALTER TABLE ONLY provider_credentials
    ADD CONSTRAINT provider_credentials_pkey PRIMARY KEY (id);

ALTER TABLE ONLY provider_credentials
    ADD CONSTRAINT provider_credentials_tenant_id_channel_id_id_key UNIQUE (tenant_id, channel_id, id);

ALTER TABLE ONLY provider_credentials
    ADD CONSTRAINT provider_credentials_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY provider_health_observations
    ADD CONSTRAINT provider_health_observations_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY provider_health_observations
    ADD CONSTRAINT provider_health_observations_source_attempt_event_id_key UNIQUE (source_attempt_event_id);

ALTER TABLE ONLY public_models
    ADD CONSTRAINT public_models_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public_models
    ADD CONSTRAINT public_models_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_tenant_id_job_id_key UNIQUE (tenant_id, job_id);

ALTER TABLE ONLY system_settings
    ADD CONSTRAINT system_settings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY tenants
    ADD CONSTRAINT tenants_id_status_key UNIQUE (id, status);

ALTER TABLE ONLY tenants
    ADD CONSTRAINT tenants_pkey PRIMARY KEY (id);

ALTER TABLE ONLY webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_tenant_id_job_id_event_type_key UNIQUE (tenant_id, job_id, event_type);

CREATE INDEX artifact_cleanup_tasks_artifact_idx ON artifact_cleanup_tasks USING btree (tenant_id, artifact_id) WHERE (artifact_id IS NOT NULL);

CREATE INDEX artifact_cleanup_tasks_claim_idx ON artifact_cleanup_tasks USING btree (status, next_attempt_at, created_at, id) WHERE (status = ANY (ARRAY['PENDING'::text, 'DELETE_FAILED'::text, 'DELETING'::text]));

CREATE UNIQUE INDEX artifact_cleanup_tasks_identity_idx ON artifact_cleanup_tasks USING btree (tenant_id, store, object_key, object_kind, COALESCE(upload_id, ''::text));

CREATE INDEX artifact_completion_handoffs_active_idx ON artifact_completion_handoffs USING btree (tenant_id, job_id, updated_at, attempt_id) WHERE (status = ANY (ARRAY['STAGING'::text, 'READY'::text]));

CREATE INDEX artifact_events_attempt_idx ON artifact_events USING btree (tenant_id, job_id, attempt_id, occurred_at, id);

CREATE INDEX artifact_ingress_events_artifact_idx ON artifact_ingress_events USING btree (tenant_id, artifact_id, occurred_at, id);

CREATE INDEX artifact_ingress_sessions_expiry_idx ON artifact_ingress_sessions USING btree (expires_at, id) WHERE (status = ANY (ARRAY['OPEN'::text, 'RECEIVING'::text, 'VERIFYING'::text]));

CREATE INDEX artifacts_expiry_idx ON artifacts USING btree (expires_at, id) WHERE ((retention_status = 'RETAINED'::text) AND (expires_at IS NOT NULL));

CREATE INDEX artifacts_job_kind_idx ON artifacts USING btree (tenant_id, job_id, kind, id);

CREATE INDEX artifacts_output_transfer_recovery_idx ON artifacts USING btree (tenant_id, job_id, updated_at, id) WHERE ((kind = 'OUTPUT'::text) AND (content_status = ANY (ARRAY['RESERVED'::text, 'TRANSFERRING'::text, 'VERIFYING'::text, 'FAILED'::text])));

CREATE INDEX artifacts_storage_profile_id_idx ON artifacts USING btree (storage_profile_id) WHERE (storage_profile_id IS NOT NULL);

CREATE INDEX attempt_output_artifacts_job_idx ON attempt_output_artifacts USING btree (tenant_id, job_id, attempt_id, "position");

CREATE INDEX attempts_active_remote_permit_rebuild_idx ON attempts USING btree (id) INCLUDE (tenant_id, job_id, channel_id, upstream_model_id, max_channel_remote_operations) WHERE ((terminal_at IS NULL) AND (status = ANY (ARRAY['SUBMITTING'::text, 'ACCEPTED'::text, 'COMPLETION_PENDING'::text, 'AMBIGUOUS'::text, 'CANCEL_REQUESTED'::text])));

CREATE INDEX attempts_channel_outcome_time_idx ON attempts USING btree (tenant_id, channel_id, terminal_at) INCLUDE (status, job_id) WHERE (status = ANY (ARRAY['SUCCEEDED'::text, 'REJECTED'::text, 'RETRYABLE_FAILED'::text, 'FAILED'::text]));

CREATE INDEX attempts_job_sequence_idx ON attempts USING btree (tenant_id, job_id, sequence DESC);

CREATE INDEX attempts_nonterminal_next_action_idx ON attempts USING btree (next_action_at, id) WHERE (terminal_at IS NULL);

CREATE INDEX attempts_reconciliation_review_idx ON attempts USING btree (tenant_id, updated_at, id) WHERE (status = 'REVIEW_REQUIRED'::text);

CREATE INDEX attempts_remote_operation_idx ON attempts USING btree (tenant_id, channel_id, remote_operation_id) WHERE (remote_operation_id IS NOT NULL);

CREATE INDEX attempts_remote_permit_release_due_idx ON attempts USING btree (COALESCE(remote_permit_release_next_attempt_at, terminal_at), id) INCLUDE (tenant_id, job_id, channel_id, upstream_model_id, max_channel_remote_operations) WHERE ((terminal_at IS NOT NULL) AND (remote_permits_released_at IS NULL));

CREATE INDEX attempts_storage_profile_id_idx ON attempts USING btree (storage_profile_id) WHERE (storage_profile_id IS NOT NULL);

CREATE INDEX attempts_successful_latency_time_idx ON attempts USING btree (tenant_id, terminal_at) INCLUDE (submitted_at, job_id) WHERE ((status = 'SUCCEEDED'::text) AND (submitted_at IS NOT NULL));

CREATE INDEX channels_live_tenant_id ON channels USING btree (tenant_id, id) WHERE (deleted_at IS NULL);

CREATE INDEX channels_plugin_binding_idx ON channels USING btree (tenant_id, adapter_revision, protocol, id) WHERE (adapter_revision <> ''::text);

CREATE INDEX client_protocol_template_drafts_status_idx ON client_protocol_template_drafts USING btree (status, updated_at, revision);

CREATE INDEX client_protocol_templates_published_idx ON client_protocol_templates USING btree (revision) WHERE (status = 'PUBLISHED'::text);

CREATE INDEX client_protocol_templates_retired_idx ON client_protocol_templates USING btree (revision) WHERE (status = 'RETIRED'::text);

CREATE INDEX finalization_repair_finalizing_idx ON jobs USING btree (updated_at, id) WHERE ((status = 'FINALIZING'::text) AND (terminal_at IS NULL));

CREATE INDEX finalization_repair_tasks_attempt_idx ON finalization_repair_tasks USING btree (tenant_id, attempt_id, status);

CREATE INDEX finalization_repair_tasks_claim_idx ON finalization_repair_tasks USING btree (status, next_attempt_at, created_at, id) WHERE (status = ANY (ARRAY['PENDING'::text, 'RETRY_WAIT'::text, 'REPAIRING'::text]));

CREATE INDEX input_artifact_preparations_claim_idx ON input_artifact_preparations USING btree (tenant_id, status, next_attempt_at, job_id, role, "position") WHERE (status = ANY (ARRAY['PENDING'::text, 'RETRY_WAIT'::text, 'FETCHING'::text]));

CREATE INDEX input_artifact_preparations_job_idx ON input_artifact_preparations USING btree (tenant_id, job_id, status, "position");

CREATE INDEX job_input_artifacts_artifact_idx ON job_input_artifacts USING btree (tenant_id, artifact_id, job_id);

CREATE INDEX jobs_client_created_idx ON jobs USING btree (tenant_id, client_key_id, created_at DESC, id DESC);

CREATE INDEX jobs_client_pending_idx ON jobs USING btree (tenant_id, client_key_id, id) WHERE (terminal_at IS NULL);

CREATE INDEX jobs_model_inflight_idx ON jobs USING btree (tenant_id, public_model_id) WHERE (terminal_at IS NULL);

CREATE INDEX jobs_model_outcome_time_idx ON jobs USING btree (tenant_id, public_model_id, terminal_at) INCLUDE (status) WHERE ((terminal_at IS NOT NULL) AND (status = ANY (ARRAY['SUCCEEDED'::text, 'FAILED'::text])));

CREATE INDEX jobs_nonterminal_next_action_idx ON jobs USING btree (scheduling_domain_id, next_action_at, id) WHERE (terminal_at IS NULL);

CREATE INDEX jobs_successful_completion_time_idx ON jobs USING btree (tenant_id, terminal_at) INCLUDE (created_at) WHERE ((status = 'SUCCEEDED'::text) AND (terminal_at IS NOT NULL));

CREATE INDEX jobs_tenant_outcome_time_idx ON jobs USING btree (tenant_id, terminal_at) INCLUDE (status) WHERE ((terminal_at IS NOT NULL) AND (status = ANY (ARRAY['SUCCEEDED'::text, 'FAILED'::text])));

CREATE INDEX model_revision_routes_active_idx ON model_revision_routes USING btree (tenant_id, model_revision_id, route_priority, channel_id) WHERE (status = 'ACTIVE'::text);

CREATE INDEX operator_usage_http_exchanges_job_time_idx ON operator_usage_http_exchanges USING btree (tenant_id, job_id, created_at DESC, request_id DESC);

CREATE INDEX operator_usage_log_hidden_tenant_job_idx ON operator_usage_log_hidden USING btree (tenant_id, job_id);

CREATE INDEX operator_usage_provider_exchanges_job_time_idx ON operator_usage_provider_http_exchanges USING btree (tenant_id, job_id, created_at, request_id);

CREATE INDEX outbox_events_expired_delivery_idx ON outbox_events USING btree (scheduling_domain_id, lease_expires_at, id) WHERE (status = 'DELIVERING'::text);

CREATE INDEX outbox_events_failed_recovery_idx ON outbox_events USING btree (scheduling_domain_id, updated_at, id) WHERE ((status = 'FAILED'::text) AND (last_error = ANY (ARRAY['redis_projection_retryable'::text, 'delivery_lease_exhausted'::text])));

CREATE INDEX outbox_events_pending_delivery_idx ON outbox_events USING btree (scheduling_domain_id, next_attempt_at, id) WHERE (status = 'PENDING'::text);

CREATE INDEX plugin_runtime_nodes_seen_idx ON plugin_runtime_nodes USING btree (last_seen_at);

CREATE INDEX protocol_plugin_source_imports_source ON protocol_plugin_source_imports USING btree (source_id);

CREATE INDEX protocol_template_drafts_status_idx ON protocol_template_drafts USING btree (status, updated_at, revision);

CREATE INDEX protocol_templates_published_idx ON protocol_templates USING btree (revision) WHERE (status = 'PUBLISHED'::text);

CREATE INDEX protocol_templates_retired_idx ON protocol_templates USING btree (revision) WHERE (status = 'RETIRED'::text);

CREATE INDEX provider_credentials_active_routing_idx ON provider_credentials USING btree (tenant_id, channel_id, priority, id) WHERE (status = 'ACTIVE'::text);

CREATE UNIQUE INDEX provider_credentials_one_active_per_channel ON provider_credentials USING btree (tenant_id, channel_id) WHERE (status = 'ACTIVE'::text);

CREATE INDEX provider_health_observations_expired_idx ON provider_health_observations USING btree (lease_expires_at, sequence) WHERE (status = 'DELIVERING'::text);

CREATE INDEX provider_health_observations_pending_idx ON provider_health_observations USING btree (next_attempt_at, sequence) WHERE (status = 'PENDING'::text);

CREATE INDEX provider_health_observations_rebuild_idx ON provider_health_observations USING btree (occurred_at, sequence);

CREATE UNIQUE INDEX public_models_live_name_idx ON public_models USING btree (tenant_id, public_id) WHERE (deleted_at IS NULL);

CREATE INDEX webhook_deliveries_expired_lease_idx ON webhook_deliveries USING btree (lease_expires_at, id) WHERE (status = 'DELIVERING'::text);

CREATE INDEX webhook_deliveries_job_idx ON webhook_deliveries USING btree (tenant_id, job_id, created_at DESC, id DESC);

CREATE INDEX webhook_deliveries_pending_idx ON webhook_deliveries USING btree (next_attempt_at, id) WHERE (status = ANY (ARRAY['PENDING'::text, 'RETRY_WAIT'::text]));

CREATE TRIGGER attempt_image_rule_snapshot_immutable BEFORE UPDATE ON attempts FOR EACH ROW EXECUTE FUNCTION protect_attempt_image_rule_snapshot();

CREATE TRIGGER attempt_processing_policy_immutable BEFORE UPDATE ON attempts FOR EACH ROW EXECUTE FUNCTION protect_attempt_processing_policy();

CREATE TRIGGER attempt_response_rule_snapshot_immutable BEFORE UPDATE ON attempts FOR EACH ROW EXECUTE FUNCTION protect_attempt_response_rule_snapshot();

CREATE TRIGGER channel_image_rule_version_immutable BEFORE DELETE OR UPDATE ON channel_image_rule_versions FOR EACH ROW EXECUTE FUNCTION protect_channel_image_rule_version();

CREATE TRIGGER client_protocol_template_drafts_transition_trigger BEFORE UPDATE ON client_protocol_template_drafts FOR EACH ROW EXECUTE FUNCTION client_protocol_template_drafts_transition();

CREATE TRIGGER client_protocol_templates_immutable_revision_trigger BEFORE UPDATE ON client_protocol_templates FOR EACH ROW EXECUTE FUNCTION client_protocol_templates_immutable_revision();

CREATE TRIGGER jobs_enqueue_webhook_after_terminal AFTER INSERT OR UPDATE OF status, terminal_at ON jobs FOR EACH ROW EXECUTE FUNCTION media2api_enqueue_job_webhook();

CREATE TRIGGER model_revision_routes_validate_channel_binding_trigger BEFORE INSERT OR UPDATE OF tenant_id, channel_id, adapter_revision ON model_revision_routes FOR EACH ROW EXECUTE FUNCTION model_revision_routes_validate_channel_binding();

CREATE TRIGGER model_revision_routes_validate_protocol_template_trigger BEFORE INSERT OR UPDATE OF tenant_id, channel_id, adapter_revision, template_revision, status ON model_revision_routes FOR EACH ROW EXECUTE FUNCTION model_revision_routes_validate_protocol_template();

CREATE TRIGGER protocol_plugin_versions_immutable_trigger BEFORE UPDATE ON protocol_plugin_versions FOR EACH ROW EXECUTE FUNCTION protocol_plugin_versions_immutable();

CREATE TRIGGER protocol_template_drafts_transition_trigger BEFORE UPDATE ON protocol_template_drafts FOR EACH ROW EXECUTE FUNCTION protocol_template_drafts_transition();

CREATE TRIGGER protocol_templates_immutable_revision_trigger BEFORE UPDATE ON protocol_templates FOR EACH ROW EXECUTE FUNCTION protocol_templates_immutable_revision();

ALTER TABLE ONLY artifact_completion_handoffs
    ADD CONSTRAINT artifact_completion_handoffs_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY artifact_events
    ADD CONSTRAINT artifact_events_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id);

ALTER TABLE ONLY artifact_events
    ADD CONSTRAINT artifact_events_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY artifact_ingress_events
    ADD CONSTRAINT artifact_ingress_events_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id);

ALTER TABLE ONLY artifact_ingress_events
    ADD CONSTRAINT artifact_ingress_events_session_fk FOREIGN KEY (tenant_id, session_id) REFERENCES artifact_ingress_sessions(tenant_id, id);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id);

ALTER TABLE ONLY artifact_ingress_sessions
    ADD CONSTRAINT artifact_ingress_sessions_client_fk FOREIGN KEY (tenant_id, client_key_id) REFERENCES client_keys(tenant_id, id);

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id);

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_storage_profile_fk FOREIGN KEY (storage_profile_id) REFERENCES object_store_profiles(id) ON DELETE RESTRICT;

ALTER TABLE ONLY artifacts
    ADD CONSTRAINT artifacts_tenant_fk FOREIGN KEY (tenant_id) REFERENCES tenants(id);

ALTER TABLE ONLY attempt_events
    ADD CONSTRAINT attempt_events_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY attempt_output_artifacts
    ADD CONSTRAINT attempt_output_artifacts_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id);

ALTER TABLE ONLY attempt_output_artifacts
    ADD CONSTRAINT attempt_output_artifacts_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_credential_fk FOREIGN KEY (tenant_id, channel_id, credential_id) REFERENCES provider_credentials(tenant_id, channel_id, id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id);

ALTER TABLE ONLY attempts
    ADD CONSTRAINT attempts_storage_profile_fk FOREIGN KEY (storage_profile_id) REFERENCES object_store_profiles(id) ON DELETE RESTRICT;

ALTER TABLE ONLY bootstrap_profiles
    ADD CONSTRAINT bootstrap_profiles_client_fk FOREIGN KEY (tenant_id, client_key_id) REFERENCES client_keys(tenant_id, id);

ALTER TABLE ONLY channel_image_rule_versions
    ADD CONSTRAINT channel_image_rule_versions_tenant_id_channel_id_fkey FOREIGN KEY (tenant_id, channel_id) REFERENCES channels(tenant_id, id);

ALTER TABLE ONLY channels
    ADD CONSTRAINT channels_plugin_package_fk FOREIGN KEY (plugin_id, plugin_version) REFERENCES protocol_plugin_versions(plugin_id, version);

ALTER TABLE ONLY channels
    ADD CONSTRAINT channels_tenant_fk FOREIGN KEY (tenant_id) REFERENCES tenants(id);

ALTER TABLE ONLY client_key_model_grants
    ADD CONSTRAINT client_key_model_grants_client_fk FOREIGN KEY (tenant_id, client_key_id) REFERENCES client_keys(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY client_key_model_grants
    ADD CONSTRAINT client_key_model_grants_model_fk FOREIGN KEY (tenant_id, public_model_id) REFERENCES public_models(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY client_keys
    ADD CONSTRAINT client_keys_tenant_fk FOREIGN KEY (tenant_id) REFERENCES tenants(id);

ALTER TABLE ONLY input_artifact_preparations
    ADD CONSTRAINT input_artifact_preparations_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY input_artifact_preparations
    ADD CONSTRAINT input_artifact_preparations_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY job_events
    ADD CONSTRAINT job_events_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id);

ALTER TABLE ONLY job_input_artifacts
    ADD CONSTRAINT job_input_artifacts_artifact_fk FOREIGN KEY (tenant_id, artifact_id) REFERENCES artifacts(tenant_id, id);

ALTER TABLE ONLY job_input_artifacts
    ADD CONSTRAINT job_input_artifacts_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_client_fk FOREIGN KEY (tenant_id, client_key_id) REFERENCES client_keys(tenant_id, id);

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_client_template_revision_fk FOREIGN KEY (client_template_revision) REFERENCES client_protocol_templates(revision);

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_model_revision_fk FOREIGN KEY (tenant_id, public_model_id, model_revision_id) REFERENCES model_revisions(tenant_id, public_model_id, id);

ALTER TABLE ONLY model_revision_routes
    ADD CONSTRAINT model_revision_routes_v2_channel_fk FOREIGN KEY (tenant_id, channel_id) REFERENCES channels(tenant_id, id);

ALTER TABLE ONLY model_revision_routes
    ADD CONSTRAINT model_revision_routes_v2_revision_fk FOREIGN KEY (tenant_id, model_revision_id) REFERENCES model_revisions(tenant_id, id);

ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_public_model_fk FOREIGN KEY (tenant_id, public_model_id) REFERENCES public_models(tenant_id, id);

ALTER TABLE ONLY operator_usage_http_exchanges
    ADD CONSTRAINT operator_usage_http_exchanges_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY operator_usage_log_hidden
    ADD CONSTRAINT operator_usage_log_hidden_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY operator_usage_provider_http_exchanges
    ADD CONSTRAINT operator_usage_provider_exchanges_attempt_fk FOREIGN KEY (attempt_id) REFERENCES attempts(id) ON DELETE CASCADE;

ALTER TABLE ONLY operator_usage_provider_http_exchanges
    ADD CONSTRAINT operator_usage_provider_exchanges_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY outbox_events
    ADD CONSTRAINT outbox_events_job_fk FOREIGN KEY (tenant_id, aggregate_id) REFERENCES jobs(tenant_id, id);

ALTER TABLE ONLY protocol_plugin_source_imports
    ADD CONSTRAINT protocol_plugin_source_imports_plugin_id_version_fkey FOREIGN KEY (plugin_id, version) REFERENCES protocol_plugin_versions(plugin_id, version);

ALTER TABLE ONLY protocol_plugin_source_imports
    ADD CONSTRAINT protocol_plugin_source_imports_source_id_fkey FOREIGN KEY (source_id) REFERENCES protocol_plugin_sources(id);

ALTER TABLE ONLY protocol_plugin_versions
    ADD CONSTRAINT protocol_plugin_versions_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES protocol_plugins(id);

ALTER TABLE ONLY provider_credentials
    ADD CONSTRAINT provider_credentials_channel_fk FOREIGN KEY (tenant_id, channel_id) REFERENCES channels(tenant_id, id);

ALTER TABLE ONLY provider_health_observations
    ADD CONSTRAINT provider_health_observations_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY provider_health_observations
    ADD CONSTRAINT provider_health_observations_credential_fk FOREIGN KEY (tenant_id, channel_id, credential_id) REFERENCES provider_credentials(tenant_id, channel_id, id);

ALTER TABLE ONLY provider_health_observations
    ADD CONSTRAINT provider_health_observations_source_event_fk FOREIGN KEY (source_attempt_event_id) REFERENCES attempt_events(id);

ALTER TABLE ONLY public_models
    ADD CONSTRAINT public_models_active_revision_fk FOREIGN KEY (tenant_id, id, active_revision_id) REFERENCES model_revisions(tenant_id, public_model_id, id) DEFERRABLE;

ALTER TABLE ONLY public_models
    ADD CONSTRAINT public_models_tenant_fk FOREIGN KEY (tenant_id) REFERENCES tenants(id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_attempt_fk FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id);

ALTER TABLE ONLY finalization_repair_tasks
    ADD CONSTRAINT settlement_repair_tasks_tenant_fk FOREIGN KEY (tenant_id) REFERENCES tenants(id);

ALTER TABLE ONLY system_settings
    ADD CONSTRAINT system_settings_default_profile_fk FOREIGN KEY (default_storage_profile_id) REFERENCES object_store_profiles(id) ON DELETE RESTRICT;

ALTER TABLE ONLY webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_job_fk FOREIGN KEY (tenant_id, job_id) REFERENCES jobs(tenant_id, id);

CREATE TABLE public_image_links (
    id text PRIMARY KEY,
    tenant_id text NOT NULL,
    job_id text NOT NULL,
    attempt_id text NOT NULL,
    position integer NOT NULL CHECK (position >= 0),
    url text NOT NULL,
    media_type text NOT NULL,
    created_at timestamptz NOT NULL,
    UNIQUE (tenant_id, attempt_id, position),
    FOREIGN KEY (tenant_id, job_id, attempt_id) REFERENCES attempts(tenant_id, job_id, id) ON DELETE CASCADE
);

ALTER TABLE channels ADD COLUMN output_storage_profile_id text GENERATED ALWAYS AS
    (CASE WHEN processing_policy->'media'->>'storage' = 'S3' THEN NULLIF(processing_policy->'media'->>'storage_profile_id', '') END) STORED
    REFERENCES object_store_profiles(id) ON DELETE RESTRICT;

INSERT INTO system_settings (id) VALUES (1);
