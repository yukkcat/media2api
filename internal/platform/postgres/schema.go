package postgres

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schemaAdvisoryLock int64 = 0x4d32415f5343484d
const schemaCommentPrefix = "media2api-schema:"

// previousRC7SchemaMarker identifies the v0.1.0-rc.1 .. v0.1.0-rc.7 schema so
// online updates pass read-only preflight and upgrade system_settings in place.
const previousRC7SchemaMarker = "media2api-schema:4946eedc68eba9e1813ef2edd2619f15b9d9c2f867d29c5b930f8bc591de9f75"
const previousDevSchemaMarker = "media2api-schema:9d3be65ea64f98344291c96b300b9e2eb5d15abb966b7f07ecea99754d843aeb"

func isMigratableSchemaMarker(comment string) bool {
	return comment == previousRC7SchemaMarker || comment == previousDevSchemaMarker
}

const migrateFromRC7SQL = `
ALTER TABLE system_settings
    ADD COLUMN IF NOT EXISTS images_endpoint_protocol text DEFAULT 'MEDIA2API'::text NOT NULL,
    ADD COLUMN IF NOT EXISTS local_count_overflow_mode text DEFAULT 'TRUNCATE'::text NOT NULL,
    ADD COLUMN IF NOT EXISTS upstream_timeout_seconds integer DEFAULT 300 NOT NULL,
    ADD COLUMN IF NOT EXISTS input_download_timeout_seconds integer DEFAULT 120 NOT NULL,
    ADD COLUMN IF NOT EXISTS sync_wait_timeout_seconds integer DEFAULT 360 NOT NULL;
ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_images_endpoint_protocol_valid;
ALTER TABLE system_settings ADD CONSTRAINT system_settings_images_endpoint_protocol_valid CHECK ((images_endpoint_protocol = ANY (ARRAY['MEDIA2API'::text, 'OPENAI'::text])));
ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_local_count_overflow_valid;
ALTER TABLE system_settings ADD CONSTRAINT system_settings_local_count_overflow_valid CHECK ((local_count_overflow_mode = ANY (ARRAY['TRUNCATE'::text, 'KEEP_ALL'::text])));
ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_input_download_timeout_valid;
ALTER TABLE system_settings ADD CONSTRAINT system_settings_input_download_timeout_valid CHECK (((input_download_timeout_seconds >= 5) AND (input_download_timeout_seconds <= 600)));
ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_sync_wait_timeout_valid;
ALTER TABLE system_settings ADD CONSTRAINT system_settings_sync_wait_timeout_valid CHECK (((sync_wait_timeout_seconds >= 5) AND (sync_wait_timeout_seconds <= 1800)));
ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_upstream_timeout_valid;
ALTER TABLE system_settings ADD CONSTRAINT system_settings_upstream_timeout_valid CHECK (((upstream_timeout_seconds >= 5) AND (upstream_timeout_seconds <= 1800)));
`

var ErrSchemaIncompatible = errors.New("database schema is incompatible with this build")

//go:embed schema.sql
var schemaSQL string

// InitializeSchema creates the current schema in an empty database. Repeated
// calls accept only the same schema and leave other versions untouched.
func InitializeSchema(ctx context.Context, databaseURL string, connectTimeout time.Duration) error {
	pool, err := OpenPool(ctx, databaseURL, PoolConfig{
		MaxConnections:  1,
		MinConnections:  1,
		ConnectTimeout:  connectTimeout,
		ApplicationName: "media2api-init-db",
	})
	if err != nil {
		return err
	}
	defer pool.Close()
	connection, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema connection: %w", err)
	}
	defer connection.Release()
	return initializeSchema(ctx, connection)
}

// ValidateSchema requires this build's initialized schema without creating or
// changing any database objects. Online updates cannot initialize an empty
// database, so they must reject it before stopping the current application.
func ValidateSchema(ctx context.Context, databaseURL string, connectTimeout time.Duration) error {
	pool, err := OpenPool(ctx, databaseURL, PoolConfig{
		MaxConnections:  1,
		MinConnections:  1,
		ConnectTimeout:  connectTimeout,
		ApplicationName: "media2api-schema-check",
	})
	if err != nil {
		return fmt.Errorf("open database for schema validation: %w", err)
	}
	defer pool.Close()
	connection, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema validation connection: %w", err)
	}
	defer connection.Release()
	var name, comment string
	if err := connection.QueryRow(ctx, `SELECT nspname, COALESCE(obj_description(oid, 'pg_namespace'), '') FROM pg_namespace WHERE nspname=current_schema()`).Scan(&name, &comment); err != nil {
		return fmt.Errorf("inspect database schema: %w", err)
	}
	expected := fmt.Sprintf("%s%x", schemaCommentPrefix, sha256.Sum256([]byte(schemaSQL)))
	if strings.HasPrefix(comment, schemaCommentPrefix) {
		if comment == expected {
			return nil
		}
		if isMigratableSchemaMarker(comment) {
			var hasSettings bool
			if err := connection.QueryRow(ctx, `SELECT to_regclass('system_settings') IS NOT NULL`).Scan(&hasSettings); err != nil {
				return fmt.Errorf("inspect system_settings for schema upgrade: %w", err)
			}
			if hasSettings {
				return nil
			}
		}
		return fmt.Errorf("%w: database schema differs from this build; initialize an empty database for this version", ErrSchemaIncompatible)
	}
	return fmt.Errorf("%w: database schema %s has no Media2API schema marker", ErrSchemaIncompatible, name)
}

// MigrateCompatibleSchema upgrades known compatible schema revisions in place
// before role startup checks run.
func MigrateCompatibleSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("PostgreSQL pool is required")
	}
	connection, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema migration connection: %w", err)
	}
	defer connection.Release()
	tx, err := connection.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaAdvisoryLock); err != nil {
		return fmt.Errorf("acquire schema migration lock: %w", err)
	}
	var name, comment string
	if err := tx.QueryRow(ctx, `SELECT nspname, COALESCE(obj_description(oid, 'pg_namespace'), '') FROM pg_namespace WHERE nspname=current_schema()`).Scan(&name, &comment); err != nil {
		return fmt.Errorf("inspect database schema: %w", err)
	}
	expected := fmt.Sprintf("%s%x", schemaCommentPrefix, sha256.Sum256([]byte(schemaSQL)))
	if !isMigratableSchemaMarker(comment) {
		return nil
	}
	if _, err := tx.Exec(ctx, migrateFromRC7SQL); err != nil {
		return fmt.Errorf("migrate database schema from v0.1.0-rc.7: %w", err)
	}
	if _, err := tx.Exec(ctx, "COMMENT ON SCHEMA "+pgx.Identifier{name}.Sanitize()+" IS '"+expected+"'"); err != nil {
		return fmt.Errorf("record migrated database schema identity: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit schema migration: %w", err)
	}
	return nil
}

func initializeSchema(ctx context.Context, connection *pgxpool.Conn) error {
	tx, err := connection.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin database initialization: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaAdvisoryLock); err != nil {
		return fmt.Errorf("acquire schema initialization lock: %w", err)
	}
	var name, comment string
	if err := tx.QueryRow(ctx, `SELECT nspname, COALESCE(obj_description(oid, 'pg_namespace'), '') FROM pg_namespace WHERE nspname=current_schema()`).Scan(&name, &comment); err != nil {
		return fmt.Errorf("inspect database schema: %w", err)
	}
	expected := fmt.Sprintf("%s%x", schemaCommentPrefix, sha256.Sum256([]byte(schemaSQL)))
	if strings.HasPrefix(comment, schemaCommentPrefix) {
		if isMigratableSchemaMarker(comment) {
			if _, err := tx.Exec(ctx, migrateFromRC7SQL); err != nil {
				return fmt.Errorf("migrate database schema from v0.1.0-rc.7: %w", err)
			}
			if _, err := tx.Exec(ctx, "COMMENT ON SCHEMA "+pgx.Identifier{name}.Sanitize()+" IS '"+expected+"'"); err != nil {
				return fmt.Errorf("record migrated database schema identity: %w", err)
			}
			return tx.Commit(ctx)
		}
		if comment != expected {
			return fmt.Errorf("database schema differs from this build; initialize an empty database for this version")
		}
		return tx.Commit(ctx)
	}
	var populated bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class WHERE relnamespace=(SELECT oid FROM pg_namespace WHERE nspname=$1)) OR EXISTS(SELECT 1 FROM pg_proc WHERE pronamespace=(SELECT oid FROM pg_namespace WHERE nspname=$1))`, name).Scan(&populated); err != nil {
		return fmt.Errorf("inspect database schema contents: %w", err)
	}
	if populated {
		return fmt.Errorf("database schema is not empty; recreate the local test database before initialization")
	}
	if _, err := tx.Exec(ctx, `SET LOCAL check_function_bodies = off`); err != nil {
		return fmt.Errorf("prepare database schema definitions: %w", err)
	}
	if _, err := tx.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("initialize database schema: %w", err)
	}
	if _, err := tx.Exec(ctx, "COMMENT ON SCHEMA "+pgx.Identifier{name}.Sanitize()+" IS '"+expected+"'"); err != nil {
		return fmt.Errorf("record database schema identity: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit database initialization: %w", err)
	}
	return nil
}
