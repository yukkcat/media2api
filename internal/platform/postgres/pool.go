package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PoolConfig struct {
	MaxConnections  int32
	MinConnections  int32
	ConnectTimeout  time.Duration
	ApplicationName string
}

func OpenPool(ctx context.Context, databaseURL string, config PoolConfig) (*pgxpool.Pool, error) {
	if databaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if config.MaxConnections < 1 {
		return nil, fmt.Errorf("database maximum connections must be positive")
	}
	if config.MinConnections < 0 || config.MinConnections > config.MaxConnections {
		return nil, fmt.Errorf("database minimum connections must be between zero and the maximum")
	}
	if config.ConnectTimeout <= 0 {
		return nil, fmt.Errorf("database connect timeout must be positive")
	}
	parsed, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	parsed.MaxConns = config.MaxConnections
	parsed.MinConns = config.MinConnections
	parsed.MaxConnLifetime = 30 * time.Minute
	parsed.MaxConnLifetimeJitter = 5 * time.Minute
	parsed.MaxConnIdleTime = 5 * time.Minute
	parsed.HealthCheckPeriod = 30 * time.Second
	parsed.ConnConfig.ConnectTimeout = config.ConnectTimeout
	if config.ApplicationName != "" {
		parsed.ConnConfig.RuntimeParams["application_name"] = config.ApplicationName
	}

	connectCtx, cancel := context.WithTimeout(ctx, config.ConnectTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(connectCtx, parsed)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL pool: %w", err)
	}
	if err := pool.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect PostgreSQL: %w", err)
	}
	return pool, nil
}

func CheckIntakeSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('jobs') IS NOT NULL
           AND NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('jobs')
               AND attname='billing_mode' AND NOT attisdropped)
		   AND to_regclass('outbox_events') IS NOT NULL
           AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = to_regclass('client_keys')
               AND attname = 'protocol_mode' AND atttypid = 'text'::regtype AND attnotnull AND NOT attisdropped)
           AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = to_regclass('client_keys')
               AND attname = 'allowed_protocols' AND atttypid = 'text[]'::regtype AND attnotnull AND NOT attisdropped)
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('jobs')
		         AND attname = 'client_protocol'
		         AND atttypid = 'text'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('jobs')
		         AND attname = 'client_adapter_revision'
		         AND atttypid = 'text'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('jobs')
		         AND attname = 'client_template_revision'
		         AND atttypid = 'text'::regtype
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Intake schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Intake schema is not initialized")
	}
	return checkChannelCapacitySchema(ctx, pool)
}

func CheckJobControlSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('jobs') IS NOT NULL
           AND NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('jobs')
               AND attname='billing_mode' AND NOT attisdropped)
		   AND to_regclass('job_events') IS NOT NULL
		   AND to_regclass('outbox_events') IS NOT NULL
		   AND to_regclass('attempts') IS NOT NULL
		   AND to_regclass('attempt_events') IS NOT NULL
		   AND to_regclass('artifacts') IS NOT NULL
		   AND to_regclass('attempt_output_artifacts') IS NOT NULL
		   AND to_regclass('attempts_job_sequence_idx') IS NOT NULL
		   AND to_regclass('attempt_output_artifacts_job_idx') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('jobs')
		         AND attname = 'client_protocol'
		         AND atttypid = 'text'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('jobs')
		         AND attname = 'client_adapter_revision'
		         AND atttypid = 'text'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_constraint
		       WHERE conrelid = to_regclass('jobs')
		         AND conname = 'jobs_client_template_revision_fk'
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('attempts')
		         AND attname = 'cancellation'
		         AND atttypid = 'jsonb'::regtype
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('attempts')
		         AND attname = 'reconciliation_attempt_count'
		         AND atttypid = 'integer'::regtype
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Job Control schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Job Control schema is not initialized")
	}
	return nil
}

func CheckBootstrapSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `SELECT to_regclass('bootstrap_profiles') IS NOT NULL
        AND NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('client_keys')
            AND attname='billing_mode' AND NOT attisdropped)`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Bootstrap schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Bootstrap schema is not initialized")
	}
	return nil
}

// CheckOperatorSchema verifies the catalog relations and additive columns read
// by the isolated Operator Control Plane. The role must fail during startup,
// rather than discovering a partially initialized catalog on its first request.
func CheckOperatorSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('tenants') IS NOT NULL
		   AND to_regclass('client_keys') IS NOT NULL
		   AND to_regclass('client_key_model_grants') IS NOT NULL
		   AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = to_regclass('client_keys')
               AND attname = 'protocol_mode' AND atttypid = 'text'::regtype AND attnotnull AND NOT attisdropped)
           AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = to_regclass('client_keys')
               AND attname = 'allowed_protocols' AND atttypid = 'text[]'::regtype AND attnotnull AND NOT attisdropped)
		   AND to_regclass('public_models') IS NOT NULL
		   AND to_regclass('model_revisions') IS NOT NULL
		   AND to_regclass('channels') IS NOT NULL
           AND to_regclass('channel_image_rule_versions') IS NOT NULL
           AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('attempts')
               AND attname='image_rule_snapshot' AND atttypid='jsonb'::regtype AND NOT attisdropped)
		   AND to_regclass('provider_credentials') IS NOT NULL
		   AND EXISTS (
		       SELECT 1 FROM pg_attribute
		       WHERE attrelid = to_regclass('channels') AND attname = 'config_version'
		         AND atttypid = 'int8'::regtype AND attnotnull AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1 FROM pg_attribute
		       WHERE attrelid = to_regclass('provider_credentials') AND attname = 'config_version'
		         AND atttypid = 'int8'::regtype AND attnotnull AND NOT attisdropped
		   )
		   AND to_regclass('model_revision_routes') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('client_keys')
		         AND attname = 'config_version'
		         AND atttypid = 'int8'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('model_revision_routes')
		         AND attname = 'route_weight'
		         AND atttypid = 'integer'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Operator schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Operator schema is not initialized")
	}
	if err := CheckSystemSettingsSchema(ctx, pool); err != nil {
		return err
	}
	if err := checkChannelSchedulingSchema(ctx, pool); err != nil {
		return err
	}
	return nil
}

// CheckSystemSettingsSchema verifies the singleton settings relation before a
// role constructs object storage or exposes the Settings control plane.
func CheckSystemSettingsSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `SELECT to_regclass('system_settings') IS NOT NULL
		AND EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'system_settings'
			AND column_name = 'default_output_format')
		AND (SELECT count(*) = 7 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'system_settings'
			AND column_name IN (
				'outbound_proxy_url_envelope',
				'outbound_proxy_url_version',
				'images_endpoint_protocol',
				'local_count_overflow_mode',
				'upstream_timeout_seconds',
				'input_download_timeout_seconds',
				'sync_wait_timeout_seconds'
			))`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL System Settings schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL System Settings schema is not initialized")
	}
	return nil
}

// New route selection must never start against an old schema that still
// permits active credential pools or lacks channel scheduling metadata.
func checkChannelSchedulingSchema(ctx context.Context, pool *pgxpool.Pool) error {
	var ready bool
	err := pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('channels')
		 AND attname='priority' AND atttypid='integer'::regtype AND attnotnull AND NOT attisdropped)
		AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('channels')
		 AND attname='weight' AND atttypid='integer'::regtype AND attnotnull AND NOT attisdropped)
		AND EXISTS (SELECT 1 FROM pg_index
		 WHERE indexrelid=to_regclass('provider_credentials_one_active_per_channel')
		 AND indisunique AND indisvalid)
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Channel scheduling schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Channel scheduling and single-Key schema is not initialized")
	}
	return checkChannelCapacitySchema(ctx, pool)
}

// Every role that reads or restores remote permits needs the same capacity
// dimension. Reject a partial upgrade before accepting management or work.
func checkChannelCapacitySchema(ctx context.Context, pool *pgxpool.Pool) error {
	var ready bool
	err := pool.QueryRow(ctx, `SELECT
		NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('jobs')
		 AND attname='billing_mode' AND NOT attisdropped)
		AND to_regclass('finalization_repair_tasks') IS NOT NULL
		AND to_regclass('channel_model_limits') IS NULL
		AND to_regclass('attempts_active_remote_permit_rebuild_idx') IS NOT NULL
		AND to_regclass('attempts_remote_permit_release_due_idx') IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema=current_schema() AND
		 (column_name IN ('max_pending_jobs','max_tenant_remote_operations',
		 'max_client_key_remote_operations','max_model_remote_operations',
		 'max_channel_model_remote_operations','max_credential_remote_operations')
		 OR (table_name IN ('public_models','provider_credentials') AND column_name='max_remote_operations')))
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Channel capacity schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL capacity/finalization schema is not initialized")
	}
	return nil
}

// CheckProtocolTemplateSchema verifies the immutable Provider Protocol
// Template catalog relation before a Worker or Operator starts. Keeping this
// check separate lets API-only deployments run without a template catalog
// while still making execution and diagnostics fail closed when it is absent.
func CheckProtocolTemplateSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('protocol_templates') IS NOT NULL
		   AND to_regclass('protocol_template_drafts') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('protocol_templates')
		         AND attname = 'definition'
		         AND atttypid = 'jsonb'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('protocol_templates')
		         AND attname = 'checksum_sha256'
		         AND atttypid = 'bytea'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_trigger
		       WHERE tgrelid = to_regclass('protocol_template_drafts')
		         AND tgname = 'protocol_template_drafts_transition_trigger'
		         AND NOT tgisinternal
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_trigger
		       WHERE tgrelid = to_regclass('model_revision_routes')
		         AND tgname = 'model_revision_routes_validate_protocol_template_trigger'
		         AND NOT tgisinternal
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Protocol Template schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Protocol Template schema is not initialized")
	}
	return nil
}

// CheckClientProtocolTemplateSchema verifies the independent caller-facing
// Client Template catalog. It is intentionally separate from the Provider
// Template check: the two catalogs have different definitions, trust
// relationships, and runtime seams.
func CheckClientProtocolTemplateSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('client_protocol_templates') IS NOT NULL
		   AND to_regclass('client_protocol_template_drafts') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('client_protocol_templates')
		         AND attname = 'definition'
		         AND atttypid = 'jsonb'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('client_protocol_templates')
		         AND attname = 'checksum_sha256'
		         AND atttypid = 'bytea'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_trigger
		       WHERE tgrelid = to_regclass('client_protocol_templates')
		         AND tgname = 'client_protocol_templates_immutable_revision_trigger'
		         AND NOT tgisinternal
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_trigger
		       WHERE tgrelid = to_regclass('client_protocol_template_drafts')
		         AND tgname = 'client_protocol_template_drafts_transition_trigger'
		         AND NOT tgisinternal
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Client Protocol Template schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Client Protocol Template schema is not initialized")
	}
	return nil
}

func CheckSchedulingSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('outbox_events') IS NOT NULL
		   AND to_regclass('outbox_events_pending_delivery_idx') IS NOT NULL
		   AND to_regclass('outbox_events_expired_delivery_idx') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Scheduling schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Scheduling schema is not initialized")
	}
	return checkChannelCapacitySchema(ctx, pool)
}

// CheckProviderHealthSchema verifies the append-only observations required by
// Workers and the Scheduler's rebuildable Provider Health Projection.
func CheckProviderHealthSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('provider_health_observations') IS NOT NULL
		   AND to_regclass('provider_health_observations_pending_idx') IS NOT NULL
		   AND to_regclass('provider_health_observations_expired_idx') IS NOT NULL
		   AND to_regclass('provider_health_observations_rebuild_idx') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Provider Health schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Provider Health schema is not initialized")
	}
	return nil
}

func CheckExecutionSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('attempts') IS NOT NULL
		   AND to_regclass('channels') IS NOT NULL
           AND to_regclass('channel_image_rule_versions') IS NOT NULL
           AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('attempts')
               AND attname='image_rule_snapshot' AND atttypid='jsonb'::regtype AND NOT attisdropped)
		   AND to_regclass('provider_credentials') IS NOT NULL
		   AND to_regclass('model_revision_routes') IS NOT NULL
		   AND to_regclass('attempt_events') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('attempts')
		         AND attname = 'cancellation'
		         AND atttypid = 'jsonb'::regtype
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('attempts')
		         AND attname = 'reconciliation_attempt_count'
		         AND atttypid = 'integer'::regtype
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('model_revision_routes')
		         AND attname = 'route_weight'
		         AND atttypid = 'integer'::regtype
		         AND attnotnull
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Execution schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Execution schema is not initialized")
	}
	return checkChannelSchedulingSchema(ctx, pool)
}

func CheckReconciliationSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('attempts_remote_permit_release_due_idx') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('attempts')
		         AND attname = 'remote_permits_released_at'
		         AND atttypid = 'timestamptz'::regtype
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Reconciliation schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Reconciliation schema is not initialized")
	}
	return checkChannelCapacitySchema(ctx, pool)
}

// CheckFinalizationRepairSchema verifies the durable recovery task state and
// the indexes used by concurrent Reconciler instances. Version columns are
// checked explicitly because the repository converts them to/from uint64 and
// must only ever see PostgreSQL bigint values.
func CheckFinalizationRepairSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('finalization_repair_tasks') IS NOT NULL
		   AND to_regclass('finalization_repair_tasks_claim_idx') IS NOT NULL
		   AND to_regclass('finalization_repair_tasks_attempt_idx') IS NOT NULL
		   AND to_regclass('finalization_repair_finalizing_idx') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('finalization_repair_tasks')
		         AND attname = 'job_version'
		         AND atttypid = 'int8'::regtype
		         AND NOT attisdropped
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('finalization_repair_tasks')
		         AND attname = 'attempt_version'
		         AND atttypid = 'int8'::regtype
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Finalization Repair schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Finalization Repair schema is not initialized")
	}
	return nil
}

func CheckArtifactSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('artifacts') IS NOT NULL
		   AND to_regclass('artifact_events') IS NOT NULL
		   AND to_regclass('attempt_output_artifacts') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Artifact schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Artifact schema is not initialized")
	}
	return nil
}

// CheckArtifactIngressSchema verifies the additive schema required by the
// caller-facing Input Artifact upload path.
func CheckArtifactIngressSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('artifact_ingress_sessions') IS NOT NULL
		   AND to_regclass('artifact_ingress_events') IS NOT NULL
		   AND to_regclass('artifact_ingress_sessions_expiry_idx') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Artifact Ingress schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Artifact Ingress schema is not initialized")
	}
	return nil
}

// CheckArtifactCleanupSchema verifies the durable garbage-collection state and
// the tables whose references are rechecked immediately before deletion.
// Cleanup must fail closed when any required schema relation is missing.
func CheckArtifactCleanupSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('artifact_cleanup_tasks') IS NOT NULL
		   AND to_regclass('artifact_cleanup_tasks_claim_idx') IS NOT NULL
		   AND to_regclass('artifact_cleanup_tasks_identity_idx') IS NOT NULL
		   AND to_regclass('artifact_cleanup_tasks_artifact_idx') IS NOT NULL
		   AND to_regclass('artifacts') IS NOT NULL
		   AND to_regclass('artifact_ingress_sessions') IS NOT NULL
		   AND to_regclass('input_artifact_preparations') IS NOT NULL
		   AND to_regclass('attempts') IS NOT NULL
		   AND to_regclass('jobs') IS NOT NULL
		   AND to_regclass('job_input_artifacts') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Artifact Cleanup schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Artifact Cleanup schema is not initialized")
	}
	return nil
}

// CheckWebhookSchema verifies the durable callback queue and its indexes. The
// Webhook role has no Redis dependency, but it must never start against a
// database that cannot atomically claim and fence deliveries.
func CheckWebhookSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('webhook_deliveries') IS NOT NULL
		   AND to_regclass('webhook_deliveries_pending_idx') IS NOT NULL
		   AND to_regclass('webhook_deliveries_expired_lease_idx') IS NOT NULL
		   AND to_regclass('webhook_deliveries_job_idx') IS NOT NULL
		   AND EXISTS (
		       SELECT 1
		       FROM pg_trigger
		       WHERE tgname = 'jobs_enqueue_webhook_after_terminal'
		         AND NOT tgenabled = 'D'
		   )
		   AND EXISTS (
		       SELECT 1
		       FROM pg_attribute
		       WHERE attrelid = to_regclass('webhook_deliveries')
		         AND attname = 'payload'
		         AND atttypid = 'jsonb'::regtype
		         AND NOT attisdropped
		   )
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Webhook schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Webhook schema is not initialized")
	}
	return nil
}

// CheckInputPreparationSchema verifies the durable URL-input state machine
// used by API intake and PREPARE_INPUTS Workers.
func CheckInputPreparationSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	var ready bool
	err := pool.QueryRow(ctx, `
		SELECT to_regclass('input_artifact_preparations') IS NOT NULL
		   AND to_regclass('input_artifact_preparations_claim_idx') IS NOT NULL
		   AND to_regclass('input_artifact_preparations_job_idx') IS NOT NULL
	`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL Input Preparation schema: %w", err)
	}
	if !ready {
		return fmt.Errorf("PostgreSQL Input Preparation schema is not initialized")
	}
	return nil
}
