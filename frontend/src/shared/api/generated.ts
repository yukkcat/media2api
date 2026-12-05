// Generated from docs/api/operator.yaml. Run pnpm generate; do not edit.
// int64: safe values are numbers; larger integers are exact decimal strings.
export interface paths {
    "/operator/v1/system-settings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read process-wide storage and media delivery settings
         * @description Secrets are never returned; only configured flags are exposed.
         */
        get: operations["getSystemSettings"];
        /**
         * Update process-wide storage and media delivery settings
         * @description Storage credentials are write-only. Omit a credential or leave it blank to keep its current value. Omit storage_profiles to preserve the saved list; submit an array to replace it. Saved profiles are editable and can be removed when they are not in use.
         */
        put: operations["updateSystemSettings"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/system-settings/storage-profiles/{profile_id}/test": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Test read and write access to a saved storage profile
         * @description Writes a small temporary probe object, reads it back, and deletes it using saved credentials. Does not check public URL access.
         */
        post: operations["testStorageProfile"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/system/update-status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Check the latest Media2API release
         * @description Reads the current build version and bounded GitHub Release metadata. It does not install or restart the running service.
         */
        get: operations["getSystemUpdateStatus"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/system/update": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read durable installation progress without checking GitHub */
        get: operations["getSystemUpdateTask"];
        put?: never;
        /** Download, verify, preflight and install the selected latest release */
        post: operations["startSystemUpdate"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-templates": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List persisted template drafts and immutable revisions */
        get: operations["listProtocolTemplates"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-templates/{kind}/{revision}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read the current draft or immutable template definition */
        get: operations["getProtocolTemplate"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/image-rules": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        /** Read the current immutable channel image rule version */
        get: operations["getChannelImageRules"];
        /** Publish a new immutable image rule version with an optimistic lock */
        put: operations["saveChannelImageRules"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/statistics": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read channel health and latency over a selected time window
         * @description Counts terminal attempts once. Pending, unknown and canceled attempts are excluded. Retries on another channel are attributed to that channel. Latency is measured from upstream submission to terminal completion for successful attempts; requests without a submission timestamp are excluded from latency samples.
         */
        get: operations["getChannelStatistics"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/overview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read the bounded tenant overview for one shared time window
         * @description Returns one-row-per-Job model performance, one-row-per-Attempt channel performance, completion latency, and an optional current channel runtime projection. All statistic panels use the same half-open window. The runtime projection is best effort and is explicitly marked unavailable when its short-lived scheduler snapshot cannot be read.
         */
        get: operations["getTenantOverview"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/models/statistics": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read public model health over a selected time window
         * @description Counts each user Job once by public model. SUCCEEDED and FAILED Jobs enter the selected time buckets; pending Jobs are reported separately as in_flight, and canceled Jobs are excluded from completion totals.
         */
        get: operations["getModelStatistics"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/latency-statistics": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read successful completion and upstream latency over a selected time window
         * @description Returns full-window mean and P50/P95 completion latency over successful Jobs from created_at to terminal_at, including queueing, retries and artifact storage. Each Job contributes once. The separate data series retains exact per-bucket upstream Attempt percentiles from submitted_at to terminal_at. Failed, canceled and unfinished Jobs are excluded from completion latency; failed attempts and incomplete timestamps are excluded from upstream latency. All samples use the half-open terminal time window [from, to).
         */
        get: operations["getLatencyStatistics"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/response-rules": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        /** Read the current immutable channel response rule version */
        get: operations["getChannelResponseRules"];
        /** Publish a new immutable response rule version with an optimistic lock */
        put: operations["saveChannelResponseRules"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/policy": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        /** Read channel processing settings and related rule versions atomically */
        get: operations["getChannelPolicy"];
        /** Update selected processing sections and related rules in one transaction */
        put: operations["saveChannelPolicy"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/image-conversions/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Preview image requests and responses through production protocol codecs
         * @description Bounded image request or completed JSON response conversion using only built-in sample assets,
         *     without network calls, Jobs, Credentials or persistence. Custom definitions are compiled ephemerally.
         *     Response previews evaluate non-streaming completed HTTP 200 payloads (including completed task
         *     result bodies); arbitrary URLs and image bytes are not fetched or accepted.
         *     A successful conversion verifies codecs only, not supplier execution.
         *     Conversion failures return 200 with a stage issue and any decoded IR.
         */
        post: operations["previewImageConversion"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugins": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List installed and operator-owned protocol plugins
         * @description Combines installed registrations and durable custom protocol versions.
         *     Client and Provider entries are internal implementations of one protocol
         *     family and exact version. Custom versions share an atomic lifecycle.
         *     Provider bindings include the exact immutable runtime revision.
         *     Cursors are opaque and bind the snapshot and kind filter. On 409,
         *     restart from the first page and discard the previous page sequence.
         */
        get: operations["listPlugins"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugins/runtime": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Observe the exact plugin version loaded by API or Worker nodes
         * @description Heartbeats describe serving process memory. They do not control request admission or automatically change channel bindings.
         */
        get: operations["getPluginRuntime"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugin-sources": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List persisted GitHub plugin indexes and import provenance */
        get: operations["listPluginSources"];
        put?: never;
        /** Validate and persist a public GitHub declaration index */
        post: operations["addPluginSource"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugin-sources/{source_id}/check": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Explicitly refresh one GitHub index snapshot without installing versions */
        post: operations["checkPluginSource"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugin-sources/{source_id}/imports": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Verify source bytes and atomically create a draft with persistent provenance */
        post: operations["importPluginSourceVersion"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/plugin-sources/{source_id}/install": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Verify and atomically install and publish one declarative plugin version */
        post: operations["installPluginSourceVersion"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-plugins": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List custom protocol plugin versions and their shared definitions */
        get: operations["listProtocolPlugins"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-plugins/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Read and validate a public GitHub declaration package without saving or publishing */
        post: operations["previewProtocolPluginRelease"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-plugins/{plugin_id}/versions/{version}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Create or update one shared protocol plugin draft */
        put: operations["saveProtocolPluginDraft"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-plugins/{plugin_id}/versions/{version}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Atomically publish both implementations of an exact protocol version */
        post: operations["publishProtocolPlugin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/protocol-plugins/{plugin_id}/versions/{version}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Retire a protocol version from new selection while retaining frozen jobs */
        post: operations["retireProtocolPlugin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List Tenants */
        get: operations["listTenants"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/client-keys": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List Client Keys without secret hashes */
        get: operations["listClientKeys"];
        put?: never;
        /** Create a Client Key and return its plaintext once */
        post: operations["createClientKey"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/client-keys/{client_key_id}/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        /**
         * Enable or disable a Client Key using its current configuration version
         * @description Checks the Tenant ownership and expected configuration version before
         *     changing status. A stale version returns 409 even when status already
         *     matches. A matching version with unchanged status returns existing
         *     metadata without changing the version.
         *     Disabling blocks subsequent Client Key authentication; accepted Jobs
         *     continue. Requests that already authenticated are not forcibly canceled.
         *     The response contains metadata only, never the plaintext Client Key.
         */
        patch: operations["setClientKeyStatus"];
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/client-keys/{client_key_id}/secret": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Reveal an existing Client Key on explicit operator request
         * @description Returns the encrypted-at-rest Client Key plaintext only for an authenticated operator action. Keys created before reversible secret storage was enabled return 409 and must be replaced.
         */
        get: operations["revealClientKey"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/client-keys/{client_key_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /**
         * Retire a Client Key while preserving historical Jobs
         * @description Checks Tenant ownership and the expected configuration version, then
         *     marks the key as deleted and disabled. The key row remains so accepted
         *     Jobs retain their historical foreign-key reference. Deleted keys no
         *     longer appear in the catalog and cannot authenticate new requests.
         */
        delete: operations["deleteClientKey"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/client-keys/{client_key_id}/policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        /**
         * Update Client Key formats and model grants
         * @description Changes format authorization independently of channel selection, with optimistic concurrency and an atomic update. ALL allows existing and future formats; SELECTED allows only the listed protocol identities. Accepted jobs continue to execute.
         */
        patch: operations["setClientKeyPolicy"];
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/public-models": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List Public Models */
        get: operations["listPublicModels"];
        put?: never;
        /** Create a Public Model identity */
        post: operations["createPublicModel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/model-configurations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** saveModelConfiguration */
        post: operations["saveModelConfiguration"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/public-models/{public_model_id}/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** changeModelStatus */
        post: operations["changeModelStatus"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/public-models/{public_model_id}/delete": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** deleteManagedModel */
        post: operations["deleteManagedModel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/model-routing": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List current model routing projections
         * @description Returns each Public Model with its active revision and all current route candidates in one bounded page. This is a persisted configuration projection, not an upstream model inventory or health check.
         */
        get: operations["listModelRouting"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/models/runtime": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read current concurrency for a bounded set of Models
         * @description Reads the short-lived public-model permit projection in one bounded
         *     batch. IDs must be distinct and belong to this Tenant. Results follow
         *     the requested ID order and are operator telemetry only; a projection
         *     that is disconnected or rebuilding makes the entire snapshot
         *     unavailable.
         */
        get: operations["getModelRuntimes"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/public-models/{public_model_id}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List immutable Model Revisions */
        get: operations["listModelRevisions"];
        put?: never;
        /** Create an immutable Model Revision */
        post: operations["createModelRevision"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/public-models/{public_model_id}/revisions/{model_revision_id}/activate": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Set a published Model Revision as current
         * @description Atomically switches the Public Model's active revision
         *     event. The supplied expected active revision must match the current value;
         *     use null when no revision is active. The target must belong to this model,
         *     be PUBLISHED, and have an ACTIVE route through an ACTIVE Channel. This is a
         *     configuration check, not an upstream availability probe. Existing Jobs and
         *     Attempts retain their frozen revisions and routes. Selecting the current
         *     revision with a matching expectation is a no-op.
         */
        post: operations["activateModelRevision"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/jobs": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List one aggregated usage row per media request
         * @description Newest accepted Jobs first. The opaque next_after cursor reads older Jobs; from is inclusive and to is exclusive. Retries remain inside each Job detail.
         */
        get: operations["listJobs"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/jobs/hide": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Hide usage log rows without deleting execution data
         * @description Marks up to 100 tenant-owned Jobs as hidden from the ordinary usage log. Jobs, attempts and artifacts remain available to the Media Center.
         */
        post: operations["hideUsageLogs"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/artifacts/delete": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Remove selected output images from the media list
         * @description Removes up to 100 exact tenant-owned images from the media list. Managed image files are marked for asynchronous cleanup; external image URL metadata is deleted, preventing further previews or reads through the platform without affecting the upstream image. Execution records and sibling artifacts remain intact.
         */
        post: operations["deleteUsageArtifacts"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/jobs/{job_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read one accepted Job with bounded attempt and output metadata
         * @description Contains prompt and operational diagnostics only; never returns native request bodies, credentials, Base64 image data or storage object keys.
         */
        get: operations["getUsageLog"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/jobs/{job_id}/artifacts/{artifact_id}/content": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Preview an output image
         * @description Returns authenticated raster image bytes. Managed images must still be retained. For external outputs of a successful job, the preview reads the upstream link on demand without archiving it. Neither object keys nor upstream URLs are returned.
         */
        get: operations["getUsageArtifactContent"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List Channels */
        get: operations["listChannels"];
        put?: never;
        /** Create an upstream Channel */
        post: operations["createChannel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/model-selections": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Save channel model selections and public-to-upstream mappings atomically
         * @description Adds selected upstream IDs using the same client-facing model name. Reuses
         *     existing model policies and automatically creates missing models.
         *     Optional mappings configure a public model name and its upstream ID. To
         *     update an existing mapping, provide expected_revision_id; a changed target
         *     publishes a copy of the current model revision and preserves other routes.
         *     Optional priority and weight configure that
         *     route in the copied revision. Omitted values preserve an existing route's
         *     setting; changing an existing route's policy requires expected_revision_id.
         *     New routes default to priority 0 and weight 1. Capacity is governed by the
         *     selected channel's shared max_remote_operations; routes do not define a
         *     separate concurrency limit. Zero means unlimited.
         *     Public model names are never renamed. Add and mappings must have distinct
         *     public names, with at most 500 total changes including removals.
         *     Adding a channel to an existing model, changing a mapping, removing a
         *     channel or restoring it publishes a copied revision and switches future
         *     jobs to it. Removal omits the named route from the new revision. Removing the final association deletes the public alias while retaining accepted jobs and history.
         *     Existing model policies, other channels and accepted Jobs are preserved.
         *     The channel configuration version is checked and incremented atomically.
         *     This operation never calls an upstream provider.
         */
        post: operations["saveChannelModelSelection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/runtime": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read current concurrency for a bounded set of Channels
         * @description Reads channel limits in one database query and permit counts in one
         *     Redis pipeline. IDs must be distinct and belong to this Tenant; a
         *     missing Channel makes the entire request return 404. Snapshots are
         *     unavailable while the scheduling projection is disconnected or rebuilding.
         *     Results follow the requested ID order and are operator telemetry only.
         */
        get: operations["getChannelRuntimes"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/runtime": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Read current Channel concurrency
         * @description Returns a read-only point-in-time view of this Channel's upstream
         *     operation permits. `in_flight` counts attempts currently holding the
         *     Channel permit; `limit` is the configured channel concurrency cap.
         *     The snapshot is unavailable while the scheduling projection is not
         *     connected or ready.
         */
        get: operations["getChannelRuntime"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/models": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List current model mappings supplied by one Channel
         * @description Returns persisted routes on each Public Model's current active PUBLISHED
         *     revision. This is not the remote upstream model inventory or a health
         *     check. Disabled Models and Routes remain visible with their status.
         *     Versions that are not current and models without a route on this Channel
         *     are excluded. Pages are ordered by Public Model ID ascending; after is
         *     a pm_ ID. A missing Channel in this Tenant returns 404.
         */
        get: operations["listChannelModels"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        /**
         * Enable or disable a Channel using its current configuration version
         * @description Checks the Tenant ownership and expected configuration version before
         *     changing status. A stale version returns 409 even when status already
         *     matches. A matching version with unchanged status returns existing
         *     metadata without changing the version.
         *     Disabling excludes this Channel from new route selection and Submit
         *     resolution. Existing remote operations may still Poll, Cancel, and Reconcile.
         *     A frozen Attempt not yet submitted waits or retries under the current
         *     runtime policy; it is not automatically rerouted. Already resolved Executors
         *     and in-flight upstream HTTP requests are not forcibly revoked.
         *     The response contains metadata only, never Credential secret material.
         */
        patch: operations["updateChannelStatus"];
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/delete": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Remove a Channel and its current model associations
         * @description Checks tenant ownership and the expected configuration version. Removes
         *     current channel routes atomically, deleting public aliases that have no
         *     remaining channels. Disables the channel and credentials, and hides the
         *     channel from configuration lists. Frozen revisions, credentials, accepted
         *     remote operations and usage history are retained. New submissions cannot
         *     use the deleted channel; existing remote operations may still Poll/Cancel.
         */
        post: operations["deleteManagedChannel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        /**
         * Update mutable Channel configuration using optimistic locking
         * @description Updates the connection configuration of an upstream Channel.
         *     A protocol migration supplies protocol and adapter_revision together;
         *     the server publishes copied model revisions for the new binding so
         *     existing routes and attempts keep their frozen provider identity. The expected
         *     configuration version is checked inside the same transaction as the
         *     update. A stale version returns 409, including when
         *     the requested values already match. Omitted fields retain their
         *     current values. An optional credential is stored atomically with the
         *     channel update. Changing the execution plugin publishes copied model
         *     revisions with the new channel binding; accepted jobs and attempts
         *     retain their original model revision and execution snapshots.
         */
        patch: operations["updateChannel"];
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/credentials": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read the one active Channel Key metadata */
        get: operations["getChannelCredential"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/channels/{channel_id}/model-discoveries": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Read model metadata from a saved upstream Channel
         * @description Explicit non-generating upstream metadata read using one saved ACTIVE
         *     Credential belonging to this ACTIVE Channel and Tenant. Supports the
         *     built-in OPENAI and GEMINI model-list contracts. Does not create Jobs,
         *     media, routes, or Public Models. Returned models are upstream inventory,
         *     not verified image capabilities. The result is bounded to 500 models,
         *     five pages, 2 MiB total response bytes, and ten seconds. Redirects and
         *     unsafe network targets are rejected. Private upstream networks require
         *     an explicit deployment-owned CIDR allowlist, not request parameters.
         *     No Credential material or upstream error response body is returned.
         */
        post: operations["discoverChannelModels"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/model-revisions/{model_revision_id}/routes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List Route Candidates for one Model Revision */
        get: operations["listRoutes"];
        put?: never;
        /** Create a Route Candidate for a Model Revision */
        post: operations["createRoute"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/tenants/{tenant_id}/model-revisions/{model_revision_id}/route-simulations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Simulate bounded routing with no side effects */
        post: operations["simulateRoute"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/client-protocol-templates/drafts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Create a Client Protocol Template draft */
        post: operations["createClientProtocolTemplateDraft"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/client-protocol-templates/{revision}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Update a Client Protocol Template draft with optimistic locking */
        put: operations["updateClientProtocolTemplateDraft"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/client-protocol-templates/{revision}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Publish a Client Protocol Template draft */
        post: operations["publishClientProtocolTemplateDraft"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/client-protocol-templates/{revision}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Retire a published Client Protocol Template revision */
        post: operations["retireClientProtocolTemplate"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/provider-protocol-templates/drafts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Create a Provider Protocol Template draft */
        post: operations["createProviderProtocolTemplateDraft"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/provider-protocol-templates/{revision}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Update a Provider Protocol Template draft with optimistic locking */
        put: operations["updateProviderProtocolTemplateDraft"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/provider-protocol-templates/{revision}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Publish a Provider Protocol Template draft */
        post: operations["publishProviderProtocolTemplateDraft"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator/v1/provider-protocol-templates/{revision}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Retire a published Provider Protocol Template revision */
        post: operations["retireProviderProtocolTemplate"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        SystemSettings: {
            /** Format: int64 */
            config_version: number | string;
            /** @enum {string} */
            storage_mode: "LOCAL" | "PROFILE";
            /**
             * @description Active client protocol owning the shared /v1/images/* endpoint.
             * @default MEDIA2API
             * @enum {string}
             */
            images_endpoint_protocol: "MEDIA2API" | "OPENAI";
            /** @enum {string} */
            response_delivery_policy: "REQUEST" | "DEFAULT_URL" | "DEFAULT_BASE64" | "FORCE_URL" | "FORCE_BASE64";
            /** @enum {string} */
            default_output_format: "NONE" | "PNG" | "JPEG" | "WEBP";
            /**
             * @description How Media2API handles final-image count semantics mapped by the downstream protocol
             * @enum {string}
             */
            image_count_mode: "NATIVE" | "LOCAL";
            default_image_count: number;
            max_image_count: number;
            /** @description Maximum final-image count generated through serial local execution units */
            local_count_limit: number;
            /**
             * @description How local count mode handles extra images returned by an upstream provider.
             * @default TRUNCATE
             * @enum {string}
             */
            local_count_overflow_mode: "TRUNCATE" | "KEEP_ALL";
            /**
             * @description Whether image encoding follows provider protocol mapping or platform transcoding within downstream-supported formats
             * @enum {string}
             */
            output_format_mode: "NATIVE" | "LOCAL";
            /**
             * @description Whether delivery follows the downstream protocol or platform URL/Base64 policy where selectable
             * @enum {string}
             */
            response_format_mode: "NATIVE" | "LOCAL";
            upload_timeout_seconds: number;
            /** @default 300 */
            upstream_timeout_seconds: number;
            /** @default 120 */
            input_download_timeout_seconds: number;
            /** @default 360 */
            sync_wait_timeout_seconds: number;
            artifact_url_ttl_seconds: number;
            /**
             * @description Whether to store images only when needed for delivery or retain every generated image.
             * @default ON_DEMAND
             * @enum {string}
             */
            output_save_mode: "ON_DEMAND" | "MANAGED";
            /** @description Saved image lifetime in hours; zero disables automatic expiry. */
            output_retention_hours: number;
            /** @description Base URL used for signed URLs served by the API process */
            local_public_endpoint: string;
            /** @description Whether a global outbound proxy is configured */
            readonly outbound_proxy_configured: boolean;
            /** @description Saved global outbound proxy endpoint without username or password */
            readonly outbound_proxy_display: string;
            /** @description Selected output storage profile when storage_mode is PROFILE */
            default_storage_profile_id: string | null;
            /** @description Saved S3-compatible storage profiles. */
            storage_profiles: components["schemas"]["StorageProfile"][];
            retry_enabled: boolean;
            /** @default 100-199,300-399,401-407,409-499,500-503,505-523,525-599 */
            retry_status_codes: string;
            /** @default 2 */
            retry_max_retries: number;
            /**
             * @default OTHER_CHANNELS_FIRST
             * @enum {string}
             */
            retry_route_preference: "ORIGINAL_CHANNEL_FIRST" | "OTHER_CHANNELS_FIRST" | "PRIORITY_WEIGHT";
            cooldown_enabled: boolean;
            /** @default 401-407,423,429,500-503,505-523,525-599 */
            cooldown_status_codes: string;
            /** @default 0 */
            cooldown_seconds: number;
            /** Format: date-time */
            created_at?: string;
            /** Format: date-time */
            updated_at: string;
        };
        SystemUpdateStatus: {
            current_version: string;
            latest_version: string;
            update_available: boolean;
            /** Format: uri */
            release_url: string;
            release_notes: string;
            /** Format: date-time */
            published_at?: string | null;
            /** Format: date-time */
            current_published_at?: string | null;
            /** @enum {string} */
            status: "CURRENT" | "UPDATE_AVAILABLE" | "DEVELOPMENT" | "CHECK_FAILED";
        };
        SystemUpdateTask: {
            supported: boolean;
            /** @enum {string} */
            phase: "IDLE" | "CHECKING" | "DOWNLOADING" | "VERIFYING" | "PREFLIGHT" | "RESTARTING" | "SUCCEEDED" | "FAILED";
            current_version: string;
            target_version: string;
            error_code: string;
            /** Format: date-time */
            updated_at: string;
        };
        UpdateSystemSettingsRequest: {
            /** Format: int64 */
            config_version: number | string;
            /** @enum {string} */
            storage_mode: "LOCAL" | "PROFILE";
            /** @enum {string} */
            images_endpoint_protocol?: "MEDIA2API" | "OPENAI";
            /** @enum {string} */
            response_delivery_policy: "REQUEST" | "DEFAULT_URL" | "DEFAULT_BASE64" | "FORCE_URL" | "FORCE_BASE64";
            /** @enum {string} */
            default_output_format: "NONE" | "PNG" | "JPEG" | "WEBP";
            /** @enum {string} */
            image_count_mode?: "NATIVE" | "LOCAL";
            default_image_count?: number;
            max_image_count?: number;
            local_count_limit?: number;
            /** @enum {string} */
            local_count_overflow_mode?: "TRUNCATE" | "KEEP_ALL";
            /** @enum {string} */
            output_format_mode?: "NATIVE" | "LOCAL";
            /** @enum {string} */
            response_format_mode?: "NATIVE" | "LOCAL";
            upload_timeout_seconds: number;
            upstream_timeout_seconds?: number;
            input_download_timeout_seconds?: number;
            sync_wait_timeout_seconds?: number;
            artifact_url_ttl_seconds: number;
            /** @enum {string} */
            output_save_mode: "ON_DEMAND" | "MANAGED";
            output_retention_hours?: number;
            /** @description Base URL used for signed URLs served by the API process */
            local_public_endpoint: string;
            /** @description Global outbound proxy URL; supports http, https, socks5, and socks5h. Omit to preserve the current value; an empty string clears it and restores environment proxy selection. New requests use saved changes within five seconds. */
            outbound_proxy_url?: string;
            /** @description Required; send null when storage_mode is not PROFILE */
            default_storage_profile_id: string | null;
            /** @description Optional full replacement of editable profiles; omitted preserves the current list, and an empty array removes all unused profiles. */
            storage_profiles?: components["schemas"]["UpdateStorageProfile"][];
            retry_enabled: boolean;
            retry_status_codes: string;
            retry_max_retries: number;
            /** @enum {string} */
            retry_route_preference: "ORIGINAL_CHANNEL_FIRST" | "OTHER_CHANNELS_FIRST" | "PRIORITY_WEIGHT";
            cooldown_enabled: boolean;
            cooldown_status_codes: string;
            cooldown_seconds: number;
        };
        StorageProfile: {
            id: string;
            name: string;
            /** @enum {string} */
            provider: "S3";
            endpoint: string;
            public_endpoint: string;
            bucket: string;
            region: string;
            secure: boolean;
            path_style: boolean;
            access_key_configured: boolean;
            secret_key_configured: boolean;
            /** @description At least one persisted Attempt or Artifact references this destination */
            readonly in_use: boolean;
        };
        UpdateStorageProfile: {
            /** @description Stable client-generated ID for both new and existing profiles */
            id: string;
            name: string;
            /** @enum {string} */
            provider: "S3";
            endpoint: string;
            public_endpoint: string;
            bucket: string;
            region: string;
            secure: boolean;
            path_style: boolean;
            /** @description Omit or leave blank to preserve the current value */
            access_key?: string;
            /** @description Omit or leave blank to preserve the current value */
            secret_key?: string;
        };
        ProtocolTemplateRecord: {
            /** @enum {string} */
            kind: "client" | "provider";
            revision: string;
            protocol: string;
            adapter_revision: string;
            /** @enum {string} */
            status: "DRAFT" | "PUBLISHED" | "RETIRED";
            /** Format: int64 */
            draft_version?: number | string;
            checksum_sha256: string;
            definition?: {
                [key: string]: unknown;
            };
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            published_at?: string;
            /** Format: date-time */
            retired_at?: string;
        };
        ProtocolTemplatePage: {
            data: components["schemas"]["ProtocolTemplateRecord"][];
            next_after?: string;
        };
        ImageConversionDocument: {
            [key: string]: unknown;
        };
        ImageParameterRule: {
            /** @enum {string} */
            action: "default" | "set" | "remove";
            /** @enum {string} */
            path: "generation.negative_prompt" | "generation.seed" | "generation.quality" | "output.geometry" | "output.media_type" | "output.background";
            /** @description Core IR value; omitted for remove, never null. */
            value?: unknown;
        };
        ChannelImageRules: {
            /** Format: int64 */
            version: number | string;
            rules: components["schemas"]["ImageParameterRule"][];
        };
        SaveChannelImageRules: {
            /** Format: int64 */
            expected_version: number | string;
            rules: components["schemas"]["ImageParameterRule"][];
        };
        ChannelResponseRules: {
            /** Format: int64 */
            version: number | string;
            rules: components["schemas"]["ResponseRules"];
        };
        SaveChannelResponseRules: {
            /** Format: int64 */
            expected_version: number | string;
            rules: components["schemas"]["ResponseRules"];
        };
        ResponseRules: {
            /** @enum {string} */
            mode: "plugin" | "custom";
            success_codes: string;
            failure_codes: string;
        };
        ChannelPolicy: {
            /** Format: int64 */
            version: number | string;
            policy: {
                media: components["schemas"]["ChannelMediaPolicy"];
                request: components["schemas"]["ChannelRequestPolicy"];
                errors: components["schemas"]["ChannelErrorPolicy"];
            };
            image_rules: components["schemas"]["ChannelImageRules"];
            response_rules: components["schemas"]["ChannelResponseRules"];
        };
        SaveChannelPolicy: {
            /** Format: int64 */
            expected_version: number | string;
            media?: components["schemas"]["ChannelMediaPolicy"];
            request?: components["schemas"]["ChannelRequestPolicy"];
            errors?: components["schemas"]["ChannelErrorPolicy"];
            image_rules?: components["schemas"]["ImageParameterRule"][];
            /** Format: int64 */
            expected_image_rules_version?: number | string;
            response_rules?: components["schemas"]["ResponseRules"];
            /** Format: int64 */
            expected_response_rules_version?: number | string;
        };
        ChannelMediaPolicy: {
            /**
             * @deprecated
             * @description Compatibility field. New execution plans always use AUTO and delegate reference encoding to the provider protocol. Frozen historical attempts retain their original behavior.
             * @enum {string}
             */
            reference_transport?: "AUTO" | "URL" | "BASE64";
            /**
             * @deprecated
             * @description Compatibility field ignored by new execution plans.
             */
            reference_conversion?: boolean;
            /**
             * @deprecated
             * @description Compatibility field ignored by new execution plans.
             * @enum {string}
             */
            reference_format?: "INHERIT" | "URL" | "BASE64";
            /** @enum {string} */
            delivery?: "INHERIT" | "REQUEST" | "DEFAULT_URL" | "DEFAULT_BASE64" | "FORCE_URL" | "FORCE_BASE64";
            /** @enum {string} */
            output_format?: "INHERIT" | "NONE" | "REQUEST" | "PNG" | "JPEG" | "WEBP";
            /**
             * @description Channel mode for final-image count semantics; INHERIT uses system settings
             * @enum {string}
             */
            count_mode?: "INHERIT" | "NATIVE" | "LOCAL";
            /** @description Optional channel default for local final-image count handling */
            default_image_count?: number;
            /** @description Optional channel maximum for local final-image count handling */
            max_image_count?: number;
            /** @description Optional channel-specific cap for serial local image execution */
            local_count_limit?: number;
            /** @enum {string} */
            output_format_mode?: "INHERIT" | "NATIVE" | "LOCAL";
            /** @enum {string} */
            output_save_mode?: "INHERIT" | "ON_DEMAND" | "MANAGED";
            /** @description Omit to inherit the system lifetime; zero disables automatic expiry. */
            output_retention_hours?: number;
            /** @enum {string} */
            response_format_mode?: "INHERIT" | "NATIVE" | "LOCAL";
            /** @enum {string} */
            storage?: "INHERIT" | "LOCAL" | "S3";
            /** @description Optional named cloud storage profile when storage is S3. */
            storage_profile_id?: string;
        };
        ChannelRequestPolicy: {
            /** @description Preserve extra fields only when caller and supplier use the same protocol identity. */
            passthrough?: boolean;
            body_enabled?: boolean;
            body_defaults?: components["schemas"]["ChannelBodyFields"];
            body_overrides?: components["schemas"]["ChannelBodyFields"];
            body_remove?: string[];
            headers_enabled?: boolean;
            headers?: {
                [key: string]: string;
            };
        };
        /** @description Recursive object merge after protocol encoding. Arrays replace, explicit null is preserved. Routing, count and task-lifecycle fields are reserved. */
        ChannelBodyFields: {
            [key: string]: unknown;
        };
        ChannelErrorPolicy: {
            rules?: components["schemas"]["ChannelErrorRule"][];
        };
        ChannelErrorRule: {
            enabled: boolean;
            name?: string;
            upstream_status?: string;
            message_contains?: string;
            public_status: number;
            public_message: string;
        };
        TenantOverview: {
            /**
             * Format: date-time
             * @description Time at which the aggregate was assembled.
             */
            generated_at: string;
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            summary: components["schemas"]["TenantOverviewSummary"];
            /** @description False when the short-lived channel scheduler projection could not be read. */
            runtime_available: boolean;
            /** Format: date-time */
            runtime_captured_at?: string;
            models: components["schemas"]["TenantOverviewModel"][];
            channels: components["schemas"]["TenantOverviewChannel"][];
            model_statistics: components["schemas"]["ModelStatistics"];
            channel_statistics: components["schemas"]["ChannelStatistics"];
        };
        TenantOverviewSummary: {
            /**
             * Format: int64
             * @description Completed successful Jobs in the window.
             */
            succeeded: number | string;
            /**
             * Format: int64
             * @description Completed failed Jobs in the window.
             */
            failed: number | string;
            /**
             * Format: int64
             * @description Current unfinished Jobs from the model statistics projection.
             */
            in_flight: number | string;
            /**
             * Format: double
             * @description Succeeded divided by succeeded plus failed; zero when there are no terminal Jobs.
             */
            success_rate: number;
            /** Format: int64 */
            completion_samples: number | string;
            /** Format: int64 */
            average_completion_ms: number | string;
            /** Format: int64 */
            completion_p50_ms: number | string;
            /** Format: int64 */
            completion_p95_ms: number | string;
        };
        TenantOverviewModel: {
            id: components["schemas"]["PublicModelID"];
            public_id: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            active_revision_id?: components["schemas"]["ModelRevisionID"];
            /** Format: int64 */
            succeeded: number | string;
            /** Format: int64 */
            failed: number | string;
            /** Format: int64 */
            in_flight: number | string;
            /** Format: int64 */
            latency_samples: number | string;
            /** Format: int64 */
            latency_p50_ms: number | string;
            /** Format: int64 */
            latency_p95_ms: number | string;
        };
        TenantOverviewChannel: {
            id: components["schemas"]["ChannelID"];
            name: string;
            /** @enum {string} */
            protocol: "FAKE" | "OPENAI" | "GEMINI" | "MEDIA2API" | "CUSTOM";
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: int64 */
            model_count: number | string;
            max_remote_operations: number;
            /** Format: int64 */
            in_flight?: number | string;
            limit?: number;
            available?: number;
            /** Format: date-time */
            captured_at?: string;
            /** Format: int64 */
            succeeded: number | string;
            /** Format: int64 */
            failed: number | string;
            /** Format: int64 */
            latency_samples: number | string;
            /** Format: int64 */
            latency_p50_ms: number | string;
            /** Format: int64 */
            latency_p95_ms: number | string;
        };
        ChannelStatistics: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            data: {
                channel_id: components["schemas"]["ChannelID"];
                /** Format: int64 */
                succeeded: number | string;
                /** Format: int64 */
                failed: number | string;
                /**
                 * Format: int64
                 * @description Successful attempts with both submitted_at and terminal_at.
                 */
                latency_samples: number | string;
                /**
                 * Format: int64
                 * @description Median upstream execution latency in milliseconds; zero when there are no samples.
                 */
                latency_p50_ms: number | string;
                /**
                 * Format: int64
                 * @description 95th percentile upstream execution latency in milliseconds; zero when there are no samples.
                 */
                latency_p95_ms: number | string;
                buckets: components["schemas"]["ChannelStatisticBucket"][];
            }[];
        };
        ChannelStatisticBucket: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            /** Format: int64 */
            succeeded: number | string;
            /** Format: int64 */
            failed: number | string;
        };
        ModelStatistics: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            data: {
                model_id: components["schemas"]["PublicModelID"];
                /** Format: int64 */
                succeeded: number | string;
                /** Format: int64 */
                failed: number | string;
                /**
                 * Format: int64
                 * @description Current Jobs without a terminal result; excluded from success rate.
                 */
                in_flight: number | string;
                /**
                 * Format: int64
                 * @description Successful upstream attempts with both submitted_at and terminal_at.
                 */
                latency_samples: number | string;
                /**
                 * Format: int64
                 * @description Median successful upstream execution latency in milliseconds; zero when there are no samples.
                 */
                latency_p50_ms: number | string;
                /**
                 * Format: int64
                 * @description 95th percentile successful upstream execution latency in milliseconds; zero when there are no samples.
                 */
                latency_p95_ms: number | string;
                buckets: components["schemas"]["ModelStatisticBucket"][];
            }[];
        };
        ModelStatisticBucket: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            /** Format: int64 */
            succeeded: number | string;
            /** Format: int64 */
            failed: number | string;
            /** Format: int64 */
            latency_samples: number | string;
            /** Format: int64 */
            latency_p50_ms: number | string;
            /** Format: int64 */
            latency_p95_ms: number | string;
        };
        LatencyStatistics: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            completion: components["schemas"]["CompletionLatencySummary"];
            data: components["schemas"]["LatencyStatisticBucket"][];
        };
        /** @description Full-window successful Job creation-to-completion arithmetic mean and exact percentiles, rounded to milliseconds; independent of hourly upstream Attempt samples. Zero samples means no latency observation. */
        CompletionLatencySummary: {
            /** Format: int64 */
            samples: number | string;
            /** Format: int64 */
            average_ms: number | string;
            /** Format: int64 */
            p50_ms: number | string;
            /** Format: int64 */
            p95_ms: number | string;
        };
        LatencyStatisticBucket: {
            /** Format: date-time */
            from: string;
            /** Format: date-time */
            to: string;
            /** Format: int64 */
            samples: number | string;
            /** Format: int64 */
            p50_ms: number | string;
            /** Format: int64 */
            p95_ms: number | string;
        };
        ImageRuleChange: {
            path: string;
            action: string;
            before?: unknown;
            after?: unknown;
        };
        ImageConversionPreviewInput: {
            /**
             * @description Request decoding and provider encoding, or provider response decoding and client response encoding.
             * @default request
             * @enum {string}
             */
            direction: "request" | "response";
            provider_response?: components["schemas"]["ImageConversionDocument"];
            image_rules?: components["schemas"]["ImageParameterRule"][];
            /** @description Stability endpoint suffix, e.g. edit/inpaint; separate from the official request body. */
            client_operation?: string;
            /** @enum {string} */
            client_protocol: "OPENAI" | "MEDIA2API" | "GEMINI" | "QWEN_IMAGES" | "QWEN_NATIVE_IMAGES" | "SEEDREAM_IMAGES" | "GROK_IMAGES" | "WAN_IMAGES" | "IMAGEN_IMAGES" | "IDEOGRAM_V4_IMAGES" | "JIMENG_IMAGES" | "FLUX_IMAGES" | "STABILITY_IMAGES" | "HUNYUAN_IMAGES" | "ZHIPU_IMAGES" | "MINIMAX_IMAGES" | "RECRAFT_IMAGES" | "FIREFLY_IMAGES" | "CUSTOM";
            /** @enum {string} */
            provider_protocol: "OPENAI" | "MEDIA2API" | "GEMINI" | "QWEN_IMAGES" | "QWEN_NATIVE_IMAGES" | "SEEDREAM_IMAGES" | "GROK_IMAGES" | "WAN_IMAGES" | "IMAGEN_IMAGES" | "IDEOGRAM_V4_IMAGES" | "JIMENG_IMAGES" | "FLUX_IMAGES" | "STABILITY_IMAGES" | "HUNYUAN_IMAGES" | "ZHIPU_IMAGES" | "MINIMAX_IMAGES" | "RECRAFT_IMAGES" | "FIREFLY_IMAGES" | "CUSTOM";
            public_model: string;
            upstream_model: string;
            request?: components["schemas"]["ImageConversionDocument"];
            client_template?: components["schemas"]["ImageConversionDocument"];
            provider_template?: components["schemas"]["ImageConversionDocument"];
        };
        ImageConversionPreviewOutput: {
            original_image_request?: components["schemas"]["ImageConversionDocument"];
            rule_changes?: components["schemas"]["ImageRuleChange"][];
            omitted_fields?: {
                path: string;
                reason: string;
            }[];
            /** @description Uses only built-in preview samples; never real Artifact storage. */
            simulated_assets?: boolean;
            codec_revision: string;
            compatible: boolean;
            image_request?: components["schemas"]["ImageConversionDocument"];
            provider_request?: components["schemas"]["ImageConversionDocument"];
            image_result?: components["schemas"]["ImageConversionDocument"];
            client_response?: components["schemas"]["ImageConversionDocument"];
            issue?: {
                /** @enum {string} */
                stage: "input" | "decode" | "rules" | "encode" | "response_decode" | "response_encode";
                message: string;
            };
        };
        /** @enum {string} */
        PluginKind: "client" | "provider";
        PluginKey: {
            kind: components["schemas"]["PluginKind"];
            id: string;
            version: string;
        };
        PluginManifest: {
            key: components["schemas"]["PluginKey"];
            api_version: string;
            schema_version: string;
            name: string;
            description?: string;
            /** @description Descriptive capability labels; actual request compatibility is checked by the runtime planner */
            capabilities: string[];
            /** @enum {string} */
            lifecycle: "draft" | "published" | "retired";
            documentation?: components["schemas"]["PluginDocumentation"];
            protocol_family?: components["schemas"]["PluginProtocolFamily"];
        };
        /** @description Optional explicit display grouping across exact plugin revisions and directions. Group by origin and family ID; metadata within that group must agree. Does not change plugin identity, trust, or provider binding. */
        PluginProtocolFamily: {
            /** @description Stable publisher-namespaced family identity, such as media2api/openai-images. Maximum 256 UTF-8 bytes. */
            id: string;
            /** @description Trimmed display name of at most 256 UTF-8 bytes without control characters. */
            name: string;
            /** @enum {string} */
            category: "official" | "platform" | "custom";
            /** @description Trimmed publisher name of at most 256 UTF-8 bytes without control characters. */
            author: string;
        };
        /** @description Versioned display-only plugin metadata; never grants execution permissions. */
        PluginDocumentation: {
            /** @enum {string} */
            schema_version: "v1";
            /** @description Explicit text-to-image submission example ID */
            generate_example?: string;
            summary: string;
            audience: string;
            /** @description Optional Markdown guide comparing model capabilities and constraints */
            guide_markdown?: string;
            overview: components["schemas"]["DocField"][];
            models: components["schemas"]["DocModel"][];
            operations: components["schemas"]["DocOperation"][];
            examples: components["schemas"]["DocExample"][];
            links?: components["schemas"]["DocLink"][];
        };
        DocField: {
            name: string;
            value: string;
            models?: string[];
        };
        DocLink: {
            label: string;
            url: string;
        };
        DocModel: {
            id: string;
            label: string;
            facts?: {
                [key: string]: string;
            };
            controls: components["schemas"]["DocControl"][];
            notes?: string[];
        };
        DocControl: {
            id: string;
            label: string;
            default: string;
            options: components["schemas"]["DocOption"][];
            disabled?: boolean;
            /** @description Pixel dimensions with optional model constraints */
            dimensions?: boolean;
            size_rules?: components["schemas"]["DocSizeRules"];
            help?: string;
            depends_on?: string;
            option_labels?: {
                [key: string]: {
                    [key: string]: string;
                };
            };
        };
        DocOption: {
            value: string;
            label: string;
            group?: string;
        };
        DocSizeRules: {
            multiple: number;
            max_edge: number;
            min_pixels: number;
            max_pixels: number;
            max_aspect_ratio: number;
            experimental_above_pixels?: number;
        };
        DocOperation: {
            id: string;
            label: string;
            models?: string[];
            fields: components["schemas"]["DocField"][];
            links?: components["schemas"]["DocLink"][];
        };
        DocExample: {
            id: string;
            label: string;
            description?: string;
            models?: string[];
            request: components["schemas"]["DocRequest"];
            bindings?: components["schemas"]["DocBinding"][];
            response: {
                [key: string]: unknown;
            };
            response_note: string;
            response_images?: components["schemas"]["DocResponseImages"];
        };
        DocRequest: {
            /**
             * @default POST
             * @enum {string}
             */
            method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE" | "HEAD" | "OPTIONS";
            endpoint: string;
            headers: {
                [key: string]: string;
            };
            body: components["schemas"]["DocNoBody"] | components["schemas"]["DocJSONBody"] | components["schemas"]["DocMultipartBody"];
        };
        DocNoBody: {
            /** @enum {string} */
            kind: "none";
        };
        DocJSONBody: {
            /** @enum {string} */
            kind: "json";
            payload: {
                [key: string]: unknown;
            };
            inlineImages?: components["schemas"]["DocInlineImage"][];
        };
        DocMultipartBody: {
            /** @enum {string} */
            kind: "multipart";
            fields: {
                [key: string]: string | number;
            };
            files: components["schemas"]["DocFile"][];
        };
        DocFile: {
            field: string;
            file: string;
            mimeType: string;
        };
        DocInlineImage: {
            file: string;
            path: (string | number)[];
        };
        DocBinding: {
            source: string;
            optional?: boolean;
            /** @enum {string} */
            target: "body" | "response";
            /** @enum {string} */
            transform?: "width" | "height" | "size_star" | "size_colon";
            path: string[];
            omit_values?: string[];
        };
        DocResponseImages: {
            path: string[];
            data_field: string;
            mime_field?: string;
            mime_type?: string;
            skip_field?: string;
        };
        PluginProviderBinding: {
            protocol: string;
            adapter_revision: string;
            /** @description Exact custom protocol version runtime revision */
            template_revision?: string;
        };
        PluginDescriptor: {
            /** @description Optional durable protocol package identity; its version is manifest.key.version. */
            package_id?: string;
            execution_key?: components["schemas"]["PluginKey"];
            manifest: components["schemas"]["PluginManifest"];
            /** @enum {string} */
            origin: "builtin" | "trusted" | "custom";
            /** @description Declared caller-facing route patterns; empty for Provider plugins */
            routes: string[];
            provider_binding?: components["schemas"]["PluginProviderBinding"];
            /** @description Exact Key permission identifier for this client protocol version */
            client_permission?: string;
            /** @description Exact compiled template revision */
            runtime_revision?: string;
            /** @description SHA-256 of the compiled template */
            checksum?: string;
        };
        PluginRuntimeStatus: {
            /** Format: date-time */
            observed_at: string;
            nodes: components["schemas"]["PluginRuntimeNode"][];
        };
        PluginRuntimeNode: {
            id: string;
            host: string;
            build: string;
            /** Format: date-time */
            started_at: string;
            /** Format: date-time */
            last_seen_at: string;
            /** @enum {string} */
            liveness: "online" | "stale" | "stopped";
            /** @enum {string} */
            state: "loaded" | "missing" | "mismatch";
            revision?: string;
            checksum?: string;
            accepts_new?: boolean;
        };
        PluginCatalogPage: {
            data: components["schemas"]["PluginDescriptor"][];
            next_after?: string;
            snapshot_id: string;
            /** @enum {string} */
            scope: "operator_process";
        };
        TenantID: string;
        ClientKeyID: string;
        PublicModelID: string;
        ModelRevisionID: string;
        ChannelID: string;
        CredentialID: string;
        ClientTemplateRevision: string;
        ProviderTemplateRevision: string;
        ErrorResponse: {
            error: {
                code: string;
                message: string;
                request_id: string;
            };
        };
        PluginSourceEntry: {
            id: string;
            name: string;
            version: string;
            url: string;
            sha256: string;
            description?: string;
        };
        PluginSourceImport: {
            plugin_id: string;
            version: string;
            sha256: string;
            source_url: string;
            /** Format: date-time */
            imported_at: string;
        };
        PluginSource: {
            id: string;
            name: string;
            url: string;
            sha256: string;
            /** Format: int64 */
            version: number | string;
            /** Format: date-time */
            checked_at: string;
            entries: components["schemas"]["PluginSourceEntry"][];
            imports: components["schemas"]["PluginSourceImport"][];
        };
        PluginExecutorReference: {
            revision?: string;
            executor: {
                id: string;
                version: string;
            };
        };
        /** @description Either a bounded declarative client definition or a reference to an exact executor already supplied by this Media2API build. Executor references cannot contain declarative fields. */
        ProtocolPluginClientDefinition: components["schemas"]["PluginExecutorReference"] | (components["schemas"]["ClientProtocolTemplateDefinition"] & unknown);
        /** @description Either a bounded declarative provider definition or a reference to an exact executor already supplied by this Media2API build. Executor references cannot contain declarative fields. */
        ProtocolPluginProviderDefinition: components["schemas"]["PluginExecutorReference"] | (components["schemas"]["ProviderProtocolTemplateDefinition"] & unknown);
        PluginReleasePreview: {
            source_url: string;
            sha256: string;
            plugin: {
                id: string;
                name: string;
                author: string;
                description: string;
                version: string;
                documentation?: components["schemas"]["PluginDocumentation"];
                client_documentation?: components["schemas"]["PluginDocumentation"];
                provider_documentation?: components["schemas"]["PluginDocumentation"];
                client_definition: components["schemas"]["ProtocolPluginClientDefinition"];
                provider_definition: components["schemas"]["ProtocolPluginProviderDefinition"];
            };
        };
        SaveProtocolPluginDraftRequest: {
            name: string;
            author: string;
            description: string;
            documentation?: components["schemas"]["PluginDocumentation"];
            client_documentation?: components["schemas"]["PluginDocumentation"];
            provider_documentation?: components["schemas"]["PluginDocumentation"];
            client_definition: components["schemas"]["ProtocolPluginClientDefinition"];
            provider_definition: components["schemas"]["ProtocolPluginProviderDefinition"];
            /** Format: int64 */
            expected_version: number | string;
        };
        ProtocolPluginTransitionRequest: {
            /** Format: int64 */
            expected_version: number | string;
        };
        ProtocolPlugin: {
            id: string;
            name: string;
            author: string;
            description: string;
            version: string;
            documentation?: components["schemas"]["PluginDocumentation"];
            client_documentation?: components["schemas"]["PluginDocumentation"];
            provider_documentation?: components["schemas"]["PluginDocumentation"];
            /** @description Whether both exact compiled executors required by this package are installed on this host. Only returned for executor reference packages in the version list; unavailable versions remain manageable but are omitted from the executable catalog. */
            readonly executor_available?: boolean;
            runtime_revision: string;
            /** @enum {string} */
            status: "DRAFT" | "PUBLISHED" | "RETIRED";
            /** Format: int64 */
            draft_version: number | string;
            client_definition: components["schemas"]["ProtocolPluginClientDefinition"];
            provider_definition: components["schemas"]["ProtocolPluginProviderDefinition"];
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            published_at?: string;
            /** Format: date-time */
            retired_at?: string;
        };
        CreateChannelRequest: {
            /** @description Optional exact published protocol package identity */
            plugin_id?: string;
            /** @description Optional exact published semantic version */
            plugin_version?: string;
            /** @description Optional first upstream credential. The channel and credential are committed atomically; plaintext is never returned. */
            initial_credential?: components["schemas"]["CreateCredentialRequest"];
            /** @description Required exact published protocol plugin revision for custom-json/v1 */
            template_revision?: string;
            name: string;
            /** @enum {string} */
            protocol: "FAKE" | "OPENAI" | "GEMINI" | "MEDIA2API" | "CUSTOM";
            /** @description Optional binding to a published registered Provider plugin matching protocol. Changing it migrates current selected model routes through new model revisions; accepted Jobs keep their snapshots. Omit for legacy unbound Channels. */
            adapter_revision?: string;
            base_url?: string | null;
            /**
             * @default ACTIVE
             * @enum {string}
             */
            status: "ACTIVE" | "DISABLED";
            /**
             * @description Default route priority for new model bindings.
             * @default 0
             */
            priority: number;
            /**
             * @description Default route weight for new model bindings within the same priority tier.
             * @default 1
             */
            weight: number;
            max_remote_operations: number;
        };
        CreatePublicModelRequest: {
            public_id: string;
            /**
             * @default ACTIVE
             * @enum {string}
             */
            status: "ACTIVE" | "DISABLED";
        };
        CreateModelRevisionRequest: {
            scheduling_domain_id: string;
            capabilities: components["schemas"]["Capabilities"];
        };
        /** @description Write-only fields for the optional Key supplied while creating a Channel. This is not a standalone Credential resource and does not create a Key pool. */
        CreateCredentialRequest: {
            name: string;
            /** @description Raw upstream API key or JSON credential material; accepted once and never returned */
            secret: string;
            key_version?: string;
            /**
             * @default ACTIVE
             * @enum {string}
             */
            status: "ACTIVE" | "DISABLED";
        };
        CreateClientKeyRequest: {
            /**
             * @default ALL
             * @enum {string}
             */
            protocol_mode: "ALL" | "SELECTED";
            allowed_protocols?: string[];
            /**
             * @default ACTIVE
             * @enum {string}
             */
            status: "ACTIVE" | "DISABLED";
            allowed_public_model_ids: components["schemas"]["PublicModelID"][];
        };
        DeleteManagedChannelRequest: {
            /** Format: int64 */
            expected_version: number | string;
        };
        UpdateChannelStatusRequest: {
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: int64 */
            expected_version: number | string;
        };
        UpdateChannelRequest: {
            /** @description Exact package ID paired with plugin_version. Omit both to retain the binding; send both empty to detach. */
            plugin_id?: string;
            /** @description Exact published semantic version paired with plugin_id. */
            plugin_version?: string;
            /** @description Exact published custom protocol version; cleared when switching to a built-in plugin */
            template_revision?: string;
            /** @description Channel-wide concurrency shared by all models and callers. Zero means unlimited. */
            max_remote_operations?: number;
            /** @description Default route priority for new model bindings. Lower values are attempted first. Existing model routes are unchanged unless apply_routing_to_models is true. */
            priority?: number;
            /** @description Default route weight for new model bindings within the same priority tier. Existing model routes are unchanged unless apply_routing_to_models is true. */
            weight?: number;
            /**
             * @description When true
             * @default false
             */
            apply_routing_to_models: boolean;
            credential?: components["schemas"]["ChannelCredentialChange"];
            name?: string;
            base_url?: string | null;
            /**
             * @description New upstream protocol. When changing protocol, adapter_revision must be supplied in the same request and match a published Provider plugin.
             * @enum {string}
             */
            protocol?: "FAKE" | "OPENAI" | "GEMINI" | "MEDIA2API" | "CUSTOM";
            /** @description Provider plugin revision. It must match protocol. Changing the plugin or protocol publishes copied model revisions with updated routes and preserves other channels and accepted Jobs. */
            adapter_revision?: string;
            /** Format: int64 */
            expected_version: number | string;
        };
        /** @description Creates or replaces the one current Channel Key atomically with connection changes. Supply the current Key ID and version when replacing it. The old Key is retained only as an internal identity for in-flight work; it is not returned, selectable, or scheduled. Key-pool scheduling is not part of Channel configuration. */
        ChannelCredentialChange: {
            secret: string;
            replaces_credential_id?: components["schemas"]["CredentialID"];
            /** Format: int64 */
            expected_version?: number | string;
        };
        SetClientKeyPolicyRequest: {
            /** @enum {string} */
            protocol_mode: "ALL" | "SELECTED";
            allowed_protocols: string[];
            allowed_public_model_ids: components["schemas"]["PublicModelID"][];
            /** Format: int64 */
            expected_version: number | string;
        };
        SetClientKeyStatusRequest: {
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: int64 */
            expected_version: number | string;
        };
        DeleteClientKeyRequest: {
            /** Format: int64 */
            expected_version: number | string;
        };
        CreateClientProtocolTemplateDraftRequest: {
            definition: components["schemas"]["ClientProtocolTemplateDefinition"];
        };
        UpdateClientProtocolTemplateDraftRequest: {
            definition: components["schemas"]["ClientProtocolTemplateDefinition"];
            /** Format: int64 */
            expected_version: number | string;
        };
        ClientProtocolTemplateTransitionRequest: {
            /**
             * Format: int64
             * @description Optional optimistic draft version for publication; ignored by retirement
             */
            expected_version?: number | string;
        };
        /** @description Bounded declarative JSON definition compiled by the custom Client Template runtime */
        ClientProtocolTemplateDefinition: {
            [key: string]: unknown;
        };
        ClientProtocolTemplateDraft: {
            revision: components["schemas"]["ClientTemplateRevision"];
            /** @enum {string} */
            protocol: "CUSTOM_CLIENT";
            /** @enum {string} */
            adapter_revision: "custom-client-json/v1";
            definition: components["schemas"]["ClientProtocolTemplateDefinition"];
            checksum_sha256: string;
            /** @enum {string} */
            status: "DRAFT" | "PUBLISHED";
            /** Format: int64 */
            version: number | string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            published_at?: string | null;
        };
        ClientProtocolTemplateRevision: {
            revision: components["schemas"]["ClientTemplateRevision"];
            /** @enum {string} */
            protocol: "CUSTOM_CLIENT";
            /** @enum {string} */
            adapter_revision: "custom-client-json/v1";
            definition: components["schemas"]["ClientProtocolTemplateDefinition"];
            checksum_sha256: string;
            /** @enum {string} */
            status: "PUBLISHED" | "RETIRED";
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            published_at: string;
            /** Format: date-time */
            retired_at?: string | null;
        };
        CreateProviderProtocolTemplateDraftRequest: {
            definition: components["schemas"]["ProviderProtocolTemplateDefinition"];
        };
        UpdateProviderProtocolTemplateDraftRequest: {
            definition: components["schemas"]["ProviderProtocolTemplateDefinition"];
            /** Format: int64 */
            expected_version: number | string;
        };
        ProviderProtocolTemplateTransitionRequest: {
            /**
             * Format: int64
             * @description Optional optimistic draft version for publication; ignored by retirement
             */
            expected_version?: number | string;
        };
        /** @description Bounded declarative JSON definition compiled by the custom Provider Template runtime */
        ProviderProtocolTemplateDefinition: {
            [key: string]: unknown;
        };
        ProviderProtocolTemplateDraft: {
            revision: components["schemas"]["ProviderTemplateRevision"];
            /** @enum {string} */
            protocol: "CUSTOM";
            /** @enum {string} */
            adapter_revision: "custom-json/v1";
            definition: components["schemas"]["ProviderProtocolTemplateDefinition"];
            checksum_sha256: string;
            /** @enum {string} */
            status: "DRAFT" | "PUBLISHED";
            /** Format: int64 */
            version: number | string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            published_at?: string | null;
        };
        ProviderProtocolTemplateRevision: {
            revision: components["schemas"]["ProviderTemplateRevision"];
            /** @enum {string} */
            protocol: "CUSTOM";
            /** @enum {string} */
            adapter_revision: "custom-json/v1";
            definition: components["schemas"]["ProviderProtocolTemplateDefinition"];
            checksum_sha256: string;
            /** @enum {string} */
            status: "PUBLISHED" | "RETIRED";
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            published_at: string;
            /** Format: date-time */
            retired_at?: string | null;
        };
        Tenant: {
            id: components["schemas"]["TenantID"];
            name: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
        };
        ClientKey: {
            /**
             * @default ALL
             * @enum {string}
             */
            protocol_mode: "ALL" | "SELECTED";
            allowed_protocols?: string[];
            id: components["schemas"]["ClientKeyID"];
            tenant_id: components["schemas"]["TenantID"];
            key_prefix: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /**
             * Format: int64
             * @description Version used for Client Key configuration changes; unaffected by task execution
             */
            config_version: number | string;
            allowed_models: string[];
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            last_used_at?: string;
        };
        CreatedClientKey: {
            /** @description Plaintext Client Key. Returned only in this create response. */
            client_key: string;
            metadata: components["schemas"]["ClientKey"];
        };
        RevealedClientKey: {
            /** @description Plaintext Client Key returned only after an explicit operator reveal action. */
            client_key: string;
        };
        ActivateModelRevisionRequest: {
            /** @description Current active revision observed by the caller, or null if none. */
            expected_active_revision_id: string | null;
        };
        SaveModelConfigurationRequest: {
            model_id?: string;
            /**
             * Format: date-time
             * @description Required when updating an existing model.
             */
            expected_updated_at?: string;
            public_id: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            routes: components["schemas"]["ModelChannelConfiguration"][];
        };
        ModelChannelConfiguration: {
            channel_id: string;
            /** Format: int64 */
            expected_channel_version: number | string;
            upstream_model_id: string;
            priority: number;
            weight: number;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            template_revision?: string;
        };
        ChangeModelStatusRequest: {
            /** Format: date-time */
            expected_updated_at: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
        };
        DeleteManagedModelRequest: {
            /** Format: date-time */
            expected_updated_at: string;
        };
        ModelDeleted: {
            deleted: boolean;
        };
        PublicModel: {
            id: components["schemas"]["PublicModelID"];
            tenant_id: components["schemas"]["TenantID"];
            public_id: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            active_revision_id?: components["schemas"]["ModelRevisionID"];
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
        };
        Capabilities: {
            /** @enum {string} */
            media_kind: "image" | "video";
            operations: ("generate" | "edit" | "variation" | "upscale")[];
            max_outputs: number;
            max_inputs: number;
            max_width: number;
            max_height: number;
            /** Format: double */
            max_duration_seconds: number;
            supports_mask: boolean;
            allowed_aspect_ratios: string[];
            allowed_qualities: string[];
            /** @description Optional Public Model allowlist. When empty, no Public Model-level provider-option restriction is applied; the selected Provider Route validates adapter support. */
            allowed_provider_options: string[];
        };
        ModelRevision: {
            id: components["schemas"]["ModelRevisionID"];
            tenant_id: components["schemas"]["TenantID"];
            public_model_id: components["schemas"]["PublicModelID"];
            revision: number;
            /** @enum {string} */
            status: "PUBLISHED" | "RETIRED";
            scheduling_domain_id: string;
            capabilities: components["schemas"]["Capabilities"];
            /** Format: date-time */
            created_at: string;
        };
        Channel: {
            /** @description Optional exact published protocol package identity */
            plugin_id?: string;
            /** @description Optional exact published semantic version */
            plugin_version?: string;
            /** @description Exact selected custom protocol version runtime revision */
            template_revision?: string;
            id: components["schemas"]["ChannelID"];
            tenant_id: components["schemas"]["TenantID"];
            name: string;
            /** @enum {string} */
            protocol: "FAKE" | "OPENAI" | "GEMINI" | "MEDIA2API" | "CUSTOM";
            /** @description Immutable Provider plugin binding. Absent on legacy unbound Channels. New routes must use this adapter revision. */
            adapter_revision?: string;
            base_url?: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: int64 */
            config_version: number | string;
            /** @description Default route priority used when a model is first bound to this channel. */
            priority: number;
            /** @description Default route weight used when a model is first bound to this channel. */
            weight: number;
            max_remote_operations: number;
            /**
             * Format: int64
             * @description Total configured public-model mappings for this Channel, including disabled mappings, excluding historical revisions and deleted models. Included in Channel list responses; independent of model pagination and upstream discovery.
             */
            readonly model_count?: number | string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
        };
        ChannelRuntime: {
            in_flight: number;
            limit: number;
            available: number;
            /** Format: date-time */
            captured_at: string;
        };
        ChannelRuntimeEntry: {
            channel_id: components["schemas"]["ChannelID"];
            in_flight: number;
            limit: number;
            available: number;
            /** Format: date-time */
            captured_at: string;
        };
        ChannelRuntimeBatch: {
            data: components["schemas"]["ChannelRuntimeEntry"][];
        };
        ModelRuntime: {
            model_id: components["schemas"]["PublicModelID"];
            current_concurrency: number;
            /** Format: date-time */
            captured_at: string;
        };
        ModelRuntimeBatch: {
            data: components["schemas"]["ModelRuntime"][];
        };
        /** @description Selects the saved current Key identity used for this bounded metadata read. It does not create, rotate, or schedule Keys. */
        DiscoverChannelModelsRequest: {
            credential_id: components["schemas"]["CredentialID"];
        };
        DiscoveredModel: {
            id: string;
            display_name?: string;
        };
        ModelDiscoveryResult: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["DiscoveredModel"][];
            /** @enum {string} */
            protocol: "OPENAI" | "GEMINI" | "MEDIA2API";
            /** @description Identity of the saved current Channel Key used for this bounded metadata read; not a selectable Key-pool member. */
            credential_id: components["schemas"]["CredentialID"];
            /** Format: date-time */
            fetched_at: string;
            truncated: boolean;
        };
        /** @description Read-only metadata for the Channel's current upstream Key. Historical credentials may exist only to resume accepted work and are not operator-managed resources. */
        Credential: {
            id: components["schemas"]["CredentialID"];
            tenant_id: components["schemas"]["TenantID"];
            channel_id: components["schemas"]["ChannelID"];
            name: string;
            secret_configured: boolean;
            key_version?: string;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: int64 */
            config_version: number | string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
        };
        Route: {
            tenant_id: components["schemas"]["TenantID"];
            model_revision_id: components["schemas"]["ModelRevisionID"];
            channel_id: components["schemas"]["ChannelID"];
            priority: number;
            weight: number;
            upstream_model_id: string;
            adapter_revision: string;
            template_revision?: string;
            current_concurrency?: number;
            /** @enum {string} */
            status: "ACTIVE" | "DISABLED";
            /** Format: date-time */
            created_at: string;
        };
        CreateRouteRequest: {
            channel_id: components["schemas"]["ChannelID"];
            priority: number;
            weight: number;
            upstream_model_id: string;
            /** @description Must match the Channel adapter_revision when the Channel has a Provider plugin binding. */
            adapter_revision: string;
            template_revision?: string;
            /**
             * @default ACTIVE
             * @enum {string}
             */
            status: "ACTIVE" | "DISABLED";
        };
        TenantPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["Tenant"][];
            next_after?: string;
        };
        ClientKeyPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["ClientKey"][];
            next_after?: string;
        };
        PublicModelPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["PublicModel"][];
            next_after?: string;
        };
        ChannelModel: {
            model: components["schemas"]["PublicModel"];
            revision: components["schemas"]["ModelRevision"];
            route: components["schemas"]["Route"];
        };
        ChannelModelPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["ChannelModel"][];
            next_after?: components["schemas"]["PublicModelID"];
        };
        ModelRevisionPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["ModelRevision"][];
            next_after?: string;
        };
        ModelRouting: {
            model: components["schemas"]["PublicModel"];
            revision?: components["schemas"]["ModelRevision"] | null;
            current_concurrency?: number;
            /** Format: date-time */
            runtime_captured_at?: string;
            routes: components["schemas"]["Route"][];
        };
        ModelRoutingPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["ModelRouting"][];
            next_after?: components["schemas"]["PublicModelID"];
        };
        ChannelPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["Channel"][];
            next_after?: string;
            /**
             * Format: int64
             * @description Total number of channels matching the request filters.
             */
            total_count: number | string;
        };
        RoutePage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["Route"][];
            next_after?: string;
        };
        UsageLog: {
            id: string;
            tenant_id: components["schemas"]["TenantID"];
            client_key_id: components["schemas"]["ClientKeyID"];
            client_key_prefix: string;
            public_model_id: string;
            request_id: string;
            client_protocol: string;
            media_kind: string;
            operation: string;
            /** @description Whether the downstream request used SSE or chunked streaming. */
            is_stream?: boolean;
            status: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            /** Format: date-time */
            terminal_at?: string | null;
            expected_outputs: number;
            /** @description Includes available managed outputs and external image links retained for the job. */
            artifact_count: number;
            /** @description Total outputs delivered by a succeeded Job */
            delivered_outputs?: number;
            /**
             * @description Actual downstream delivery and storage mode for a succeeded Job.
             * @enum {string}
             */
            delivery_mode?: "UPSTREAM_URL" | "LOCAL_URL" | "OBJECT_URL" | "BASE64_DIRECT" | "BASE64_STORED" | "ARTIFACT";
            /**
             * @description Actual image delivery format returned by the upstream provider for a succeeded Job.
             * @enum {string}
             */
            upstream_delivery_format?: "URL" | "BASE64";
            /** @description Display name of the cloud storage profile used for managed outputs when stored in an object store profile. */
            storage_profile_name?: string;
            /** @description HTTP status returned to the client on the latest recorded request for this Job. */
            client_status_code?: number | null;
            /** @description HTTP status returned by the latest recorded provider request for this Job. */
            upstream_status_code?: number | null;
            /** @description Sum of provider-reported input tokens across recorded attempts; omitted when providers did not report usage. */
            input_tokens?: string;
            /** @description Sum of provider-reported output tokens across recorded attempts; omitted when providers did not report usage. */
            output_tokens?: string;
            /** @description Resolved image delivery preference frozen for the latest attempt */
            response_format?: string;
            channel_id?: components["schemas"]["ChannelID"];
            channel_name?: string;
            provider_protocol?: string;
            upstream_model_id?: string;
            /** @description Optional bounded output image metadata. Present only when include_artifacts=true. */
            artifacts?: components["schemas"]["UsageArtifact"][];
            /** @description Sanitized public image URLs extracted from recorded exchanges when a succeeded Job delivered URLs directly without persisting artifacts. Present only when include_artifacts=true. */
            preview_urls?: string[];
        };
        UsageLogDetail: {
            job: components["schemas"]["UsageLog"];
            prompt: string;
            prompt_truncated: boolean;
            image_request?: components["schemas"]["UsageContractDocument"];
            image_result?: components["schemas"]["UsageContractDocument"];
            exchanges?: components["schemas"]["UsageHTTPExchange"][];
            provider_exchanges?: components["schemas"]["UsageProviderHTTPExchange"][];
            /** @description Input preparation failure before any channel call */
            error_code?: string;
            /** @description Redacted input preparation failure message */
            error_message?: string;
            attempts: components["schemas"]["UsageAttempt"][];
            artifacts: components["schemas"]["UsageArtifact"][];
            attempts_truncated: boolean;
            artifacts_truncated: boolean;
        };
        /** @description Bounded, redacted JSON projection of a persisted unified image contract. Native provider payloads and credentials are never included. */
        UsageContractDocument: {
            body: string;
            truncated: boolean;
        };
        /** @description Bounded, redacted server-written HTTP request and response captured for one authenticated job exchange. Credentials, image bytes, and non-JSON bodies are not stored. */
        UsageHTTPExchange: {
            request_id: string;
            method: string;
            path: string;
            request_content_type: string;
            request_headers: {
                [key: string]: string;
            };
            request_body: string;
            /** @enum {string} */
            request_body_state: "complete" | "empty" | "too_large" | "invalid_json" | "non_json" | "interrupted" | "not_recorded";
            status: number;
            content_type: string;
            headers: {
                [key: string]: string;
            };
            body: string;
            /** @enum {string} */
            body_state: "complete" | "empty" | "too_large" | "invalid_json" | "non_json" | "interrupted";
            /** Format: date-time */
            created_at: string;
        };
        /** @description Bounded, redacted provider HTTP exchange associated with one channel attempt. Non-JSON bodies are not stored. */
        UsageProviderHTTPExchange: {
            request_id: string;
            attempt_id: string;
            /** @enum {string} */
            operation: "submit" | "poll" | "cancel" | "reconcile";
            method: string;
            path: string;
            request_content_type: string;
            request_headers: {
                [key: string]: string;
            };
            request_body: string;
            /** @enum {string} */
            request_body_state: "complete" | "empty" | "too_large" | "invalid_json" | "non_json" | "interrupted";
            response_status?: number | null;
            response_content_type: string;
            response_headers: {
                [key: string]: string;
            };
            response_body: string;
            /** @enum {string} */
            response_body_state: "complete" | "empty" | "too_large" | "invalid_json" | "non_json" | "interrupted";
            /** Format: date-time */
            created_at: string;
        };
        UsageAttempt: {
            id: string;
            sequence: number;
            channel_id: components["schemas"]["ChannelID"];
            channel_name: string;
            protocol: string;
            upstream_model_id: string;
            status: string;
            provider_request_id?: string;
            error_code?: string;
            error_message?: string;
            /** @description HTTP status returned by the upstream provider */
            upstream_status?: number;
            /** @enum {string} */
            failure_class?: "canceled" | "transport" | "rate_limited" | "authentication" | "invalid_request" | "provider" | "internal";
            /** @enum {string} */
            retry_scope?: "none" | "same_attempt" | "new_attempt_same_route" | "new_attempt_any_route" | "reconcile";
            /** @enum {string} */
            provider_liability?: "none" | "possible" | "confirmed";
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            submitted_at?: string;
            /** Format: date-time */
            terminal_at?: string;
        };
        /** @description Output metadata only. EXTERNAL content with UNMANAGED retention identifies an upstream link; no image is kept by the platform for that output. storage_location is NONE for these links, otherwise LOCAL or OBJECT. */
        UsageArtifact: {
            id: string;
            content_status: string;
            retention_status: string;
            media_type: string;
            /** Format: int64 */
            size_bytes?: number | string;
            /** @enum {string} */
            storage_location?: "NONE" | "LOCAL" | "OBJECT";
            width?: number;
            height?: number;
            /** Format: date-time */
            created_at: string;
            /**
             * Format: date-time
             * @description Expiry of a temporary artifact; absent for retained outputs
             */
            expires_at?: string;
        };
        UsageLogPage: {
            /** @enum {string} */
            object: "list";
            data: components["schemas"]["UsageLog"][];
            next_after?: string;
        };
        HideUsageLogsRequest: {
            job_ids: string[];
        };
        HideUsageLogsResponse: {
            hidden: number;
        };
        DeleteUsageArtifactsRequest: {
            artifacts: components["schemas"]["UsageArtifactIdentity"][];
        };
        UsageArtifactIdentity: {
            job_id: string;
            artifact_id: string;
        };
        DeleteUsageArtifactsResponse: {
            removed: number;
        };
        RouteSimulationRequest: {
            selection_seed: string;
            request: components["schemas"]["CanonicalImageRequest"];
        };
        CanonicalImageRequest: {
            /** @enum {string} */
            kind: "image";
            /** @enum {string} */
            operation: "generate" | "edit" | "variation" | "upscale";
            public_model_id: string;
            prompt?: string;
            negative_prompt?: string;
            input_artifact_ids?: string[];
            mask_artifact_id?: string;
            output: components["schemas"]["OutputOptions"];
            provider_options?: {
                [key: string]: unknown;
            };
        };
        OutputOptions: {
            count: number;
            width?: number;
            height?: number;
            aspect_ratio?: string;
            quality?: string;
            /** Format: double */
            duration_seconds?: number;
        };
        RouteSimulation: {
            tenant_id: components["schemas"]["TenantID"];
            model_revision_id: components["schemas"]["ModelRevisionID"];
            policy_revision: string;
            selection_seed: string;
            /** @enum {string} */
            outcome: "SELECTED" | "REJECTED" | "UNAVAILABLE";
            route?: components["schemas"]["RouteSnapshot"];
            rejection_issue?: components["schemas"]["CapabilityIssue"];
            evaluations: components["schemas"]["RouteEvaluation"][];
            exclusions: components["schemas"]["RouteExclusion"][];
            channel_candidates_truncated: boolean;
            unavailable_reason?: string;
            health_applied: boolean;
            health_generation?: string;
            /** Format: date-time */
            health_captured_at?: string;
            /** Format: date-time */
            retry_at?: string;
        };
        /** @description Immutable execution snapshot. credential_id identifies the Key frozen for an accepted Attempt; it is not a routing control. max_channel_remote_operations captures the Channel-wide capacity at acceptance time. */
        RouteSnapshot: {
            protocol: string;
            channel_id: components["schemas"]["ChannelID"];
            credential_id: components["schemas"]["CredentialID"];
            upstream_model_id: string;
            adapter_revision: string;
            template_revision?: string;
            max_channel_remote_operations: number;
        };
        RouteChannelCandidate: {
            protocol: string;
            channel_id: components["schemas"]["ChannelID"];
            upstream_model_id: string;
            adapter_revision: string;
            template_revision?: string;
            priority: number;
            weight: number;
            max_channel_remote_operations: number;
        };
        /** @description Bounded read-only evidence from the current single Channel Key lookup. The array shape is retained for historical response compatibility; no Key pool is configured or scheduled. */
        RouteCredentialCandidate: {
            credential_id: components["schemas"]["CredentialID"];
        };
        CapabilityIssue: {
            code: string;
            param: string;
            message: string;
        };
        CapabilityDecision: {
            /** @enum {string} */
            disposition: "LOSSLESS" | "UNSUPPORTED";
            issue?: components["schemas"]["CapabilityIssue"];
        };
        /** @description Read-only routing simulation evidence. Credential candidates and cooldowns describe the current Key identity or historical health evidence; they do not expose Key management operations. */
        RouteEvaluation: {
            candidate: components["schemas"]["RouteChannelCandidate"];
            capability?: components["schemas"]["CapabilityDecision"];
            /** @enum {string} */
            outcome: "SELECTED" | "CAPABILITY_UNSUPPORTED" | "PROVIDER_TEMPLATE_UNAVAILABLE" | "CREDENTIAL_UNAVAILABLE" | "CAPACITY_EXHAUSTED" | "CHANNEL_COOLDOWN" | "CREDENTIAL_COOLDOWN";
            credential_candidates: components["schemas"]["RouteCredentialCandidate"][];
            channel_cooldown?: components["schemas"]["RouteCooldownEvidence"];
            credential_cooldowns: components["schemas"]["RouteCredentialCooldown"][];
        };
        RouteCooldownEvidence: {
            /** @enum {string} */
            signal: "RATE_LIMITED" | "AUTHENTICATION" | "TRANSPORT" | "PROVIDER" | "INTERNAL";
            /** Format: date-time */
            until: string;
            /** Format: int64 */
            last_sequence: number | string;
        };
        /** @description Read-only cooldown evidence for the current Key identity captured in a routing simulation; it is not a per-Key scheduling control. */
        RouteCredentialCooldown: {
            candidate: components["schemas"]["RouteCredentialCandidate"];
            cooldown: components["schemas"]["RouteCooldownEvidence"];
        };
        RouteExclusion: {
            candidate: components["schemas"]["RouteChannelCandidate"];
            issue: components["schemas"]["CapabilityIssue"];
        };
    };
    responses: {
        /** @description Invalid path, cursor, or request document */
        BadRequest: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Missing or invalid Operator token */
        Unauthorized: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Requested Client Protocol Template draft or revision was not found */
        NotFound: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Template lifecycle state or optimistic-version conflict */
        Conflict: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Request body exceeds the bounded Operator limit */
        RequestTooLarge: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Internal control-plane failure */
        InternalError: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
        /** @description Bounded Operator request capacity is exhausted */
        Unavailable: {
            headers: {
                "Retry-After"?: number;
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["ErrorResponse"];
            };
        };
    };
    parameters: {
        /** @description Inclusive window start. Supply with to; omitted means rolling 24 hours. Maximum range is 31 days. Buckets align to whole hours for ranges up to 48 hours, otherwise Asia/Shanghai calendar midnights. The first and last buckets are clipped to the exact requested window; totals are never rounded to calendar boundaries. A non-aligned 24-hour window has 25 buckets, and a non-aligned 48-hour window has 49 buckets. */
        StatisticsFrom: string;
        /** @description Exclusive window end. Supply with from. All statistics in a dashboard query should use the same exact window. */
        StatisticsTo: string;
        TenantID: components["schemas"]["TenantID"];
        ClientKeyID: components["schemas"]["ClientKeyID"];
        PublicModelID: components["schemas"]["PublicModelID"];
        ModelRevisionID: components["schemas"]["ModelRevisionID"];
        ChannelID: components["schemas"]["ChannelID"];
        ProtocolPluginID: string;
        ProtocolPluginVersion: string;
        ClientTemplateRevision: components["schemas"]["ClientTemplateRevision"];
        ProviderTemplateRevision: components["schemas"]["ProviderTemplateRevision"];
        /** @description Opaque resource ID returned as next_after by the previous page */
        After: string;
        Limit: number;
    };
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    getSystemSettings: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current system settings */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SystemSettings"];
                };
            };
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    updateSystemSettings: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateSystemSettingsRequest"];
            };
        };
        responses: {
            /** @description Updated system settings */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SystemSettings"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    testStorageProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                profile_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A temporary object was written, read back, and deleted */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        message: string;
                    };
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            /** @description The configured storage endpoint or bucket could not be accessed */
            502: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ErrorResponse"];
                };
            };
            503: components["responses"]["Unavailable"];
            /** @description The storage endpoint timed out */
            504: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ErrorResponse"];
                };
            };
        };
    };
    getSystemUpdateStatus: {
        parameters: {
            query?: {
                /** @description Bypass the short server-side cache */
                force?: boolean;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current and latest release status, including safe update guidance */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SystemUpdateStatus"];
                };
            };
            401: components["responses"]["Unauthorized"];
            503: components["responses"]["Unavailable"];
        };
    };
    getSystemUpdateTask: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Installation capability and latest task */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SystemUpdateTask"];
                };
            };
            401: components["responses"]["Unauthorized"];
            503: components["responses"]["Unavailable"];
        };
    };
    startSystemUpdate: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    target_version: string;
                };
            };
        };
        responses: {
            /** @description Update task accepted; poll GET for persisted progress */
            202: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SystemUpdateTask"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            503: components["responses"]["Unavailable"];
        };
    };
    listProtocolTemplates: {
        parameters: {
            query: {
                kind: "client" | "provider";
                status?: "DRAFT" | "PUBLISHED" | "RETIRED";
                after?: string;
                limit?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Persisted lifecycle state, excluding definitions; not runtime readiness */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolTemplatePage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getProtocolTemplate: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                kind: "client" | "provider";
                revision: components["schemas"]["ProviderTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Template with definition; published definitions are immutable */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolTemplateRecord"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelImageRules: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current version; version zero and empty rules before first publication */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelImageRules"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveChannelImageRules: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SaveChannelImageRules"];
            };
        };
        responses: {
            /** @description Published rules; unchanged documents retain their version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelImageRules"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelStatistics: {
        parameters: {
            query: {
                /** @description Inclusive window start. Supply with to; omitted means rolling 24 hours. Maximum range is 31 days. Buckets align to whole hours for ranges up to 48 hours, otherwise Asia/Shanghai calendar midnights. The first and last buckets are clipped to the exact requested window; totals are never rounded to calendar boundaries. A non-aligned 24-hour window has 25 buckets, and a non-aligned 48-hour window has 49 buckets. */
                from?: components["parameters"]["StatisticsFrom"];
                /** @description Exclusive window end. Supply with from. All statistics in a dashboard query should use the same exact window. */
                to?: components["parameters"]["StatisticsTo"];
                channel_ids: components["schemas"]["ChannelID"][];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Counts and the exact half-open statistics time window */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelStatistics"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getTenantOverview: {
        parameters: {
            query?: {
                /** @description Inclusive window start. Supply with to; omitted means rolling 24 hours. Maximum range is 31 days. Buckets align to whole hours for ranges up to 48 hours, otherwise Asia/Shanghai calendar midnights. The first and last buckets are clipped to the exact requested window; totals are never rounded to calendar boundaries. A non-aligned 24-hour window has 25 buckets, and a non-aligned 48-hour window has 49 buckets. */
                from?: components["parameters"]["StatisticsFrom"];
                /** @description Exclusive window end. Supply with from. All statistics in a dashboard query should use the same exact window. */
                to?: components["parameters"]["StatisticsTo"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Tenant overview with one shared statistics window */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TenantOverview"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getModelStatistics: {
        parameters: {
            query: {
                /** @description Inclusive window start. Supply with to; omitted means rolling 24 hours. Maximum range is 31 days. Buckets align to whole hours for ranges up to 48 hours, otherwise Asia/Shanghai calendar midnights. The first and last buckets are clipped to the exact requested window; totals are never rounded to calendar boundaries. A non-aligned 24-hour window has 25 buckets, and a non-aligned 48-hour window has 49 buckets. */
                from?: components["parameters"]["StatisticsFrom"];
                /** @description Exclusive window end. Supply with from. All statistics in a dashboard query should use the same exact window. */
                to?: components["parameters"]["StatisticsTo"];
                model_ids: components["schemas"]["PublicModelID"][];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Per-model completion counts, active work and complete time buckets */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelStatistics"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getLatencyStatistics: {
        parameters: {
            query?: {
                /** @description Inclusive window start. Supply with to; omitted means rolling 24 hours. Maximum range is 31 days. Buckets align to whole hours for ranges up to 48 hours, otherwise Asia/Shanghai calendar midnights. The first and last buckets are clipped to the exact requested window; totals are never rounded to calendar boundaries. A non-aligned 24-hour window has 25 buckets, and a non-aligned 48-hour window has 49 buckets. */
                from?: components["parameters"]["StatisticsFrom"];
                /** @description Exclusive window end. Supply with from. All statistics in a dashboard query should use the same exact window. */
                to?: components["parameters"]["StatisticsTo"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Exact half-open latency statistics time window with complete time buckets */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["LatencyStatistics"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelResponseRules: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current response rules and channel configuration version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelResponseRules"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveChannelResponseRules: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SaveChannelResponseRules"];
            };
        };
        responses: {
            /** @description Published rules; unchanged documents retain their version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelResponseRules"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current channel processing configuration */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelPolicy"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveChannelPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SaveChannelPolicy"];
            };
        };
        responses: {
            /** @description Saved configuration; accepted attempts retain their frozen settings */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelPolicy"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    previewImageConversion: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ImageConversionPreviewInput"];
            };
        };
        responses: {
            /** @description Conversion output or stage-specific incompatibility */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImageConversionPreviewOutput"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            503: components["responses"]["Unavailable"];
        };
    };
    listPlugins: {
        parameters: {
            query?: {
                /** @description Optional protocol direction filter */
                kind?: components["schemas"]["PluginKind"];
                /** @description Opaque next_after cursor returned by the previous plugin page */
                after?: string;
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded page from the Operator process plugin snapshot */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PluginCatalogPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            /** @description Plugin snapshot changed; restart from the first page */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ErrorResponse"];
                };
            };
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getPluginRuntime: {
        parameters: {
            query: {
                kind: components["schemas"]["PluginKind"];
                plugin_id: string;
                version: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Nodes observed in the last 24 hours for the requested direction */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PluginRuntimeStatus"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listPluginSources: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Persisted source snapshots without network requests */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        data: components["schemas"]["PluginSource"][];
                    };
                };
            };
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    addPluginSource: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    url: string;
                };
            };
        };
        responses: {
            /** @description Persisted source and validated catalog */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PluginSource"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            502: components["responses"]["Unavailable"];
            503: components["responses"]["Unavailable"];
        };
    };
    checkPluginSource: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                source_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProtocolPluginTransitionRequest"];
            };
        };
        responses: {
            /** @description Updated persisted index; channels and jobs remain unchanged */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PluginSource"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            502: components["responses"]["Unavailable"];
            503: components["responses"]["Unavailable"];
        };
    };
    importPluginSourceVersion: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                source_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    plugin_id: string;
                    version: string;
                    /** Format: int64 */
                    expected_source_version: number | string;
                };
            };
        };
        responses: {
            /** @description Imported draft or same previously imported version; no publication or rebinding */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolPlugin"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            502: components["responses"]["Unavailable"];
            503: components["responses"]["Unavailable"];
        };
    };
    installPluginSourceVersion: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                source_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    plugin_id: string;
                    version: string;
                    /** Format: int64 */
                    expected_source_version: number | string;
                };
            };
        };
        responses: {
            /** @description Installed and published exact version; existing versions and channel bindings are unchanged */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolPlugin"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            502: components["responses"]["Unavailable"];
            503: components["responses"]["Unavailable"];
        };
    };
    listProtocolPlugins: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description All durable custom plugin versions */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        data: components["schemas"]["ProtocolPlugin"][];
                    };
                };
            };
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    previewProtocolPluginRelease: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    url: string;
                    expected_sha256?: string;
                };
            };
        };
        responses: {
            /** @description Validated package with canonical source and digest; no state changes */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PluginReleasePreview"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            502: components["responses"]["Unavailable"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveProtocolPluginDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                plugin_id: components["parameters"]["ProtocolPluginID"];
                version: components["parameters"]["ProtocolPluginVersion"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SaveProtocolPluginDraftRequest"];
            };
        };
        responses: {
            /** @description Saved draft; expected_version zero creates a new version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolPlugin"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    publishProtocolPlugin: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                plugin_id: components["parameters"]["ProtocolPluginID"];
                version: components["parameters"]["ProtocolPluginVersion"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProtocolPluginTransitionRequest"];
            };
        };
        responses: {
            /** @description Immutable published version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolPlugin"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    retireProtocolPlugin: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                plugin_id: components["parameters"]["ProtocolPluginID"];
                version: components["parameters"]["ProtocolPluginVersion"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProtocolPluginTransitionRequest"];
            };
        };
        responses: {
            /** @description Retired version; immutable runtime definitions are retained */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProtocolPlugin"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listTenants: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Tenant page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TenantPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listClientKeys: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Client Key page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientKeyPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createClientKey: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateClientKeyRequest"];
            };
        };
        responses: {
            /** @description Created Client Key metadata and one-time plaintext token */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CreatedClientKey"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    setClientKeyStatus: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                client_key_id: components["parameters"]["ClientKeyID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetClientKeyStatusRequest"];
            };
        };
        responses: {
            /** @description Current Client Key metadata and configuration version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientKey"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    revealClientKey: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                client_key_id: components["parameters"]["ClientKeyID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current Client Key plaintext */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RevealedClientKey"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    deleteClientKey: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                client_key_id: components["parameters"]["ClientKeyID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DeleteClientKeyRequest"];
            };
        };
        responses: {
            /** @description Client Key retired */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    setClientKeyPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                client_key_id: components["parameters"]["ClientKeyID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetClientKeyPolicyRequest"];
            };
        };
        responses: {
            /** @description Current Client Key metadata and configuration version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientKey"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listPublicModels: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Public Model page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PublicModelPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createPublicModel: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreatePublicModelRequest"];
            };
        };
        responses: {
            /** @description Created Public Model metadata */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PublicModel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveModelConfiguration: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SaveModelConfigurationRequest"];
            };
        };
        responses: {
            /** @description Saved model configuration */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PublicModel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    changeModelStatus: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                public_model_id: components["parameters"]["PublicModelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ChangeModelStatusRequest"];
            };
        };
        responses: {
            /** @description Saved model configuration */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PublicModel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    deleteManagedModel: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                public_model_id: components["parameters"]["PublicModelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DeleteManagedModelRequest"];
            };
        };
        responses: {
            /** @description Saved model configuration */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelDeleted"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listModelRouting: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded current model routing page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelRoutingPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getModelRuntimes: {
        parameters: {
            query: {
                model_ids: components["schemas"]["PublicModelID"][];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current public-model concurrency snapshots */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelRuntimeBatch"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listModelRevisions: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                public_model_id: components["parameters"]["PublicModelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Model Revision page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelRevisionPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createModelRevision: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                public_model_id: components["parameters"]["PublicModelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateModelRevisionRequest"];
            };
        };
        responses: {
            /** @description Created immutable Model Revision metadata */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelRevision"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    activateModelRevision: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                public_model_id: components["parameters"]["PublicModelID"];
                model_revision_id: components["parameters"]["ModelRevisionID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ActivateModelRevisionRequest"];
            };
        };
        responses: {
            /** @description Public Model metadata with the selected active revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PublicModel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listJobs: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
                search?: string;
                status?: "all" | "active" | "CREATED" | "PREPARING_INPUTS" | "QUEUED" | "RUNNING" | "PROVIDER_PENDING" | "STORING_ARTIFACTS" | "FINALIZING" | "RETRY_WAIT" | "RECONCILING" | "REVIEW_REQUIRED" | "CANCEL_REQUESTED" | "SUCCEEDED" | "FAILED" | "CANCELED";
                model?: string;
                channel_id?: components["schemas"]["ChannelID"];
                /** @description Filter matching channel attempts by terminal outcome; from/to then apply to attempt completion time. */
                channel_outcome?: "success" | "failure";
                client_key_id?: components["schemas"]["ClientKeyID"];
                /** @description Filter succeeded Jobs by resolved downstream delivery mode. */
                delivery_mode?: "UPSTREAM_URL" | "LOCAL_URL" | "OBJECT_URL" | "BASE64_DIRECT" | "BASE64_STORED" | "ARTIFACT";
                /** @description Timestamp column matched by from/to when channel_outcome is unset. */
                time_field?: "created_at" | "terminal_at";
                from?: string;
                to?: string;
                /** @description Include bounded output image metadata for each Job. Used by the Media Center to avoid one detail request per card. */
                include_artifacts?: boolean;
                /** @description Include rows hidden from the ordinary usage log. Used by the Media Center so hiding a log never removes retained media. */
                include_hidden?: boolean;
                /** @description Filter before pagination to successful Jobs with available, retained, unexpired managed images. When include_artifacts is enabled, only those images are included. */
                managed_images_only?: boolean;
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded usage log page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UsageLogPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    hideUsageLogs: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["HideUsageLogsRequest"];
            };
        };
        responses: {
            /** @description Number of rows newly hidden */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HideUsageLogsResponse"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    deleteUsageArtifacts: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DeleteUsageArtifactsRequest"];
            };
        };
        responses: {
            /** @description Number of selected images removed from the media list */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["DeleteUsageArtifactsResponse"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getUsageLog: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                job_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded usage detail */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UsageLogDetail"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getUsageArtifactContent: {
        parameters: {
            query?: {
                download?: boolean;
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                job_id: string;
                artifact_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Verified raster image bytes, with Content-Type set to the verified media type and Content-Disposition set to inline or attachment */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "image/png": string;
                    "image/jpeg": string;
                    "image/gif": string;
                    "image/webp": string;
                    "image/svg+xml": string;
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listChannels: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
                /** @description Return only Channels explicitly bound to this Provider adapter revision. Legacy unbound Channels are excluded. */
                adapter_revision?: string;
                /** @description Optional exact Channel protocol filter, used with adapter_revision to identify a Provider plugin binding. */
                protocol?: string;
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Channel page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createChannel: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateChannelRequest"];
            };
        };
        responses: {
            /** @description Created Channel metadata */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Channel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    saveChannelModelSelection: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    /** Format: int64 */
                    expected_version: number | string;
                    add: string[];
                    mappings?: {
                        public_id: string;
                        upstream_model_id: string;
                        expected_revision_id?: string;
                        priority?: number;
                        weight?: number;
                    }[];
                    remove_revision_ids: string[];
                    template_revision?: string;
                };
            };
        };
        responses: {
            /** @description Updated Channel metadata after the complete selection was saved */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Channel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelRuntimes: {
        parameters: {
            query: {
                channel_ids: components["schemas"]["ChannelID"][];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current concurrency snapshots */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelRuntimeBatch"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelRuntime: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current Channel concurrency snapshot */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelRuntime"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    listChannelModels: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded current model mapping page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ChannelModelPage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    updateChannelStatus: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateChannelStatusRequest"];
            };
        };
        responses: {
            /** @description Current Channel metadata and configuration version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Channel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    deleteManagedChannel: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DeleteManagedChannelRequest"];
            };
        };
        responses: {
            /** @description Channel removed */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        deleted: boolean;
                    };
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    updateChannel: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateChannelRequest"];
            };
        };
        responses: {
            /** @description Updated Channel metadata and configuration version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Channel"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    getChannelCredential: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Current Channel Key metadata, when configured. This is a single read-only identity; historical keys retained for accepted work are not listed and are not selectable. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Credential"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    discoverChannelModels: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                channel_id: components["parameters"]["ChannelID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DiscoverChannelModelsRequest"];
            };
        };
        responses: {
            /** @description Upstream model inventory without persistent configuration changes */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModelDiscoveryResult"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            /** @description Upstream rejected the request or returned an invalid model catalog */
            502: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ErrorResponse"];
                };
            };
            503: components["responses"]["Unavailable"];
        };
    };
    listRoutes: {
        parameters: {
            query?: {
                /** @description Opaque resource ID returned as next_after by the previous page */
                after?: components["parameters"]["After"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                model_revision_id: components["parameters"]["ModelRevisionID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Bounded Route Candidate page */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RoutePage"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createRoute: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                model_revision_id: components["parameters"]["ModelRevisionID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateRouteRequest"];
            };
        };
        responses: {
            /** @description Created Route Candidate metadata */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Route"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    simulateRoute: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantID"];
                model_revision_id: components["parameters"]["ModelRevisionID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["RouteSimulationRequest"];
            };
        };
        responses: {
            /** @description Routing decision evidence; this is not a reservation */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RouteSimulation"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            /** @description Request body is larger than the bounded simulation limit */
            413: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ErrorResponse"];
                };
            };
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createClientProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateClientProtocolTemplateDraftRequest"];
            };
        };
        responses: {
            /** @description Newly created immutable-identity draft */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientProtocolTemplateDraft"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    updateClientProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ClientTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateClientProtocolTemplateDraftRequest"];
            };
        };
        responses: {
            /** @description Updated draft with the next version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientProtocolTemplateDraft"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    publishClientProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ClientTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ClientProtocolTemplateTransitionRequest"];
            };
        };
        responses: {
            /** @description Published immutable Client Protocol Template revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientProtocolTemplateRevision"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    retireClientProtocolTemplate: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ClientTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ClientProtocolTemplateTransitionRequest"];
            };
        };
        responses: {
            /** @description Retired immutable Client Protocol Template revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientProtocolTemplateRevision"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    createProviderProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateProviderProtocolTemplateDraftRequest"];
            };
        };
        responses: {
            /** @description Newly created immutable-identity draft */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProviderProtocolTemplateDraft"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    updateProviderProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ProviderTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateProviderProtocolTemplateDraftRequest"];
            };
        };
        responses: {
            /** @description Updated draft with the next version */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProviderProtocolTemplateDraft"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    publishProviderProtocolTemplateDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ProviderTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProviderProtocolTemplateTransitionRequest"];
            };
        };
        responses: {
            /** @description Published immutable Provider Protocol Template revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProviderProtocolTemplateRevision"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
    retireProviderProtocolTemplate: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revision: components["parameters"]["ProviderTemplateRevision"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProviderProtocolTemplateTransitionRequest"];
            };
        };
        responses: {
            /** @description Retired immutable Provider Protocol Template revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProviderProtocolTemplateRevision"];
                };
            };
            400: components["responses"]["BadRequest"];
            401: components["responses"]["Unauthorized"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["Conflict"];
            413: components["responses"]["RequestTooLarge"];
            500: components["responses"]["InternalError"];
            503: components["responses"]["Unavailable"];
        };
    };
}
