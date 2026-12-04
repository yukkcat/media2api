package postgres

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
)

func emptySchemaPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(testDatabaseEnvironment)
	if dsn == "" {
		t.Skipf("%s is not configured", testDatabaseEnvironment)
	}
	base, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "schema_init_" + ulid.Make().String()
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := base.Exec(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		base.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = quoted
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := base.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
		base.Close()
	})
	return pool
}

func initializeTestSchema(t *testing.T, pool *pgxpool.Pool) error {
	t.Helper()
	connection, err := pool.Acquire(t.Context())
	if err != nil {
		return err
	}
	defer connection.Release()
	return initializeSchema(t.Context(), connection)
}

func TestPostgresInitializeSchemaStartsWithCurrentStorage(t *testing.T) {
	pool := emptySchemaPool(t)
	if err := initializeTestSchema(t, pool); err != nil {
		t.Fatal(err)
	}
	var clean bool
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*)=1 FROM system_settings WHERE storage_mode='LOCAL' AND default_storage_profile_id IS NULL AND output_save_mode='ON_DEMAND' AND output_retention_hours=0)
		AND (SELECT count(*)=0 FROM object_store_profiles)
		AND to_regclass('artifact_archives') IS NULL AND to_regclass('schema_migrations') IS NULL
		AND NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='system_settings' AND (column_name LIKE 'r2_%' OR column_name IN ('retain_outputs','retain_local_copy','upstream_proxy_url','storage_failure_policy')))`).Scan(&clean); err != nil || !clean {
		t.Fatalf("fresh schema has obsolete storage state: clean=%t err=%v", clean, err)
	}
	for _, check := range []func(context.Context, *pgxpool.Pool) error{CheckIntakeSchema, CheckExecutionSchema, CheckOperatorSchema, CheckJobControlSchema} {
		if err := check(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO object_store_profiles(id,name,provider,endpoint,bucket) VALUES ('incomplete','Incomplete','S3','','')`); err == nil {
		t.Fatal("current schema accepted an incomplete storage destination")
	}
}

func TestPostgresInitializeSchemaIsConcurrentAndPreservesSettings(t *testing.T) {
	pool := emptySchemaPool(t)
	const calls = 8
	var group sync.WaitGroup
	errors := make(chan error, calls)
	for range calls {
		group.Go(func() { errors <- initializeTestSchema(t, pool) })
	}
	group.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE system_settings SET config_version=2, artifact_url_ttl_seconds=123 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := initializeTestSchema(t, pool); err != nil {
		t.Fatal(err)
	}
	var version, ttl int
	if err := pool.QueryRow(t.Context(), `SELECT config_version,artifact_url_ttl_seconds FROM system_settings WHERE id=1`).Scan(&version, &ttl); err != nil || version != 2 || ttl != 123 {
		t.Fatalf("repeat initialization changed settings: version=%d ttl=%d err=%v", version, ttl, err)
	}
}

func TestPostgresInitializeSchemaRejectsUnknownContents(t *testing.T) {
	pool := emptySchemaPool(t)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE unrelated (id integer)`); err != nil {
		t.Fatal(err)
	}
	if err := initializeTestSchema(t, pool); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("unknown schema accepted: %v", err)
	}
	var intact bool
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass('unrelated') IS NOT NULL AND to_regclass('system_settings') IS NULL`).Scan(&intact); err != nil || !intact {
		t.Fatalf("rejected schema was modified: intact=%t err=%v", intact, err)
	}
}

func TestPostgresInitializeSchemaRejectsDifferentBuild(t *testing.T) {
	pool := emptySchemaPool(t)
	if err := initializeTestSchema(t, pool); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := pool.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	const previous = "media2api-schema:4a90468b55592afc7e6aecfeb6999aa54db2ec70e279dfa0844cad60168cf273"
	if _, err := pool.Exec(t.Context(), "COMMENT ON SCHEMA "+pgx.Identifier{name}.Sanitize()+" IS '"+previous+"'"); err != nil {
		t.Fatal(err)
	}
	if err := initializeTestSchema(t, pool); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("different schema accepted: %v", err)
	}
	var marker string
	if err := pool.QueryRow(t.Context(), "SELECT obj_description(oid,'pg_namespace') FROM pg_namespace WHERE nspname=current_schema()").Scan(&marker); err != nil || marker != previous {
		t.Fatalf("rejected schema marker changed: marker=%q err=%v", marker, err)
	}
}

func TestPostgresValidateSchemaIsReadOnly(t *testing.T) {
	pool := emptySchemaPool(t)
	var before int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_class WHERE relnamespace=(SELECT oid FROM pg_namespace WHERE nspname=current_schema())`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv(testDatabaseEnvironment)
	var schema string
	if err := pool.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	// ConnConfig.ConnString returns the original DSN, not mutated RuntimeParams.
	// Keep this real connection pointed at the isolated schema throughout.
	connectionURL := dsn
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := parsed.Query()
		query.Set("search_path", pgx.Identifier{schema}.Sanitize())
		parsed.RawQuery = query.Encode()
		connectionURL = parsed.String()
	} else {
		connectionURL += " search_path='" + pgx.Identifier{schema}.Sanitize() + "'"
	}
	if err := ValidateSchema(t.Context(), connectionURL, 5*time.Second); !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("online upgrade must reject an uninitialized schema: %v", err)
	}
	var after int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_class WHERE relnamespace=(SELECT oid FROM pg_namespace WHERE nspname=current_schema())`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("schema validation modified empty schema: before=%d after=%d", before, after)
	}
	if err := initializeTestSchema(t, pool); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSchema(t.Context(), connectionURL, 5*time.Second); err != nil {
		t.Fatalf("current schema was rejected: %v", err)
	}
	const previous = "media2api-schema:4a90468b55592afc7e6aecfeb6999aa54db2ec70e279dfa0844cad60168cf273"
	if _, err := pool.Exec(t.Context(), "COMMENT ON SCHEMA "+pgx.Identifier{schema}.Sanitize()+" IS '"+previous+"'"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSchema(t.Context(), connectionURL, 5*time.Second); !errors.Is(err, ErrSchemaIncompatible) || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("different schema was accepted: %v", err)
	}
	var marker string
	if err := pool.QueryRow(t.Context(), `SELECT obj_description(oid,'pg_namespace') FROM pg_namespace WHERE nspname=current_schema()`).Scan(&marker); err != nil || marker != previous {
		t.Fatalf("validation changed schema marker: marker=%q err=%v", marker, err)
	}
}

func TestPostgresMigratesRC7SchemaOnlineWithoutBreakingPreflight(t *testing.T) {
	pool := emptySchemaPool(t)
	if err := initializeTestSchema(t, pool); err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := pool.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing v0.1.0-rc.7 database before the new timeout columns exist.
	if _, err := pool.Exec(t.Context(), `
		ALTER TABLE system_settings
			DROP COLUMN upstream_timeout_seconds,
			DROP COLUMN input_download_timeout_seconds,
			DROP COLUMN sync_wait_timeout_seconds;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "COMMENT ON SCHEMA "+pgx.Identifier{schema}.Sanitize()+" IS '"+previousRC7SchemaMarker+"'"); err != nil {
		t.Fatal(err)
	}

	dsn := os.Getenv(testDatabaseEnvironment)
	connectionURL := dsn
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := parsed.Query()
		query.Set("search_path", pgx.Identifier{schema}.Sanitize())
		parsed.RawQuery = query.Encode()
		connectionURL = parsed.String()
	} else {
		connectionURL += " search_path='" + pgx.Identifier{schema}.Sanitize() + "'"
	}

	if err := ValidateSchema(t.Context(), connectionURL, 5*time.Second); err != nil {
		t.Fatalf("read-only preflight rejected migratable rc.7 schema: %v", err)
	}
	if err := MigrateCompatibleSchema(t.Context(), pool); err != nil {
		t.Fatalf("MigrateCompatibleSchema failed: %v", err)
	}
	if err := CheckSystemSettingsSchema(t.Context(), pool); err != nil {
		t.Fatalf("CheckSystemSettingsSchema after migration failed: %v", err)
	}
	if err := ValidateSchema(t.Context(), connectionURL, 5*time.Second); err != nil {
		t.Fatalf("ValidateSchema after migration failed: %v", err)
	}
}
