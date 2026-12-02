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
		if comment != expected {
			return fmt.Errorf("%w: database schema differs from this build; initialize an empty database for this version", ErrSchemaIncompatible)
		}
		return nil
	}
	return fmt.Errorf("%w: database schema %s has no Media2API schema marker", ErrSchemaIncompatible, name)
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
