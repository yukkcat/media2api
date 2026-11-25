package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/idgen"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

const bootstrapAdvisoryLock int64 = 0x4d32415f42535450

var bootstrapProfilePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

type BootstrapConfig struct {
	ProfileName string `json:"profile_name"`
	TenantName  string `json:"tenant_name"`
}

func DefaultBootstrapConfig() BootstrapConfig {
	return BootstrapConfig{
		ProfileName: "default",
		TenantName:  "Default Tenant",
	}
}

func ValidateBootstrapConfig(config BootstrapConfig) error {
	_, err := normalizeBootstrapConfig(config)
	return err
}

type BootstrapResult struct {
	Created     bool   `json:"created"`
	ProfileName string `json:"profile"`
	TenantID    string `json:"tenant_id"`
}

type Bootstrapper struct {
	pool *pgxpool.Pool
	ids  idgen.Generator
}

func NewBootstrapper(pool *pgxpool.Pool, ids idgen.Generator) (*Bootstrapper, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if ids == nil {
		return nil, fmt.Errorf("ID generator is required")
	}
	return &Bootstrapper{pool: pool, ids: ids}, nil
}

func (b *Bootstrapper) Run(ctx context.Context, config BootstrapConfig) (BootstrapResult, error) {
	normalized, err := normalizeBootstrapConfig(config)
	if err != nil {
		return BootstrapResult{}, err
	}

	tx, err := b.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("begin Bootstrap transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := postgresdb.New(tx)
	if err := queries.AcquireBootstrapLock(ctx, postgresdb.AcquireBootstrapLockParams{LockID: bootstrapAdvisoryLock}); err != nil {
		return BootstrapResult{}, fmt.Errorf("acquire Bootstrap lock: %w", err)
	}

	profile, err := queries.GetBootstrapProfile(ctx, postgresdb.GetBootstrapProfileParams{Name: normalized.ProfileName})
	if err == nil {
		result, err := bootstrapResult(profile)
		if err != nil {
			return BootstrapResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return BootstrapResult{}, fmt.Errorf("finish Bootstrap replay: %w", err)
		}
		return result, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return BootstrapResult{}, fmt.Errorf("read Bootstrap Profile: %w", err)
	}

	identity, err := b.newBootstrapIdentity(idPrefixTenant)
	if err != nil {
		return BootstrapResult{}, err
	}
	if err := queries.InsertBootstrapTenant(ctx, postgresdb.InsertBootstrapTenantParams{
		ID: identity.raw, Name: normalized.TenantName,
	}); err != nil {
		return BootstrapResult{}, fmt.Errorf("insert Tenant: %w", err)
	}
	if err := queries.InsertBootstrapProfile(ctx, postgresdb.InsertBootstrapProfileParams{
		Name:        normalized.ProfileName,
		TenantID:    identity.raw,
		ClientKeyID: nil,
	}); err != nil {
		return BootstrapResult{}, fmt.Errorf("insert Bootstrap Profile: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return BootstrapResult{}, fmt.Errorf("commit Bootstrap transaction: %w", err)
	}
	return BootstrapResult{
		Created:     true,
		ProfileName: normalized.ProfileName,
		TenantID:    identity.public,
	}, nil
}

type bootstrapIdentity struct {
	public string
	raw    string
}

func (b *Bootstrapper) newBootstrapIdentity(prefix string) (bootstrapIdentity, error) {
	publicValue, err := b.ids.New(prefix)
	if err != nil {
		return bootstrapIdentity{}, fmt.Errorf("generate %s ID: %w", prefix, err)
	}
	raw, err := databaseID(publicValue, prefix)
	if err != nil {
		return bootstrapIdentity{}, err
	}
	return bootstrapIdentity{public: publicValue, raw: raw}, nil
}

func normalizeBootstrapConfig(config BootstrapConfig) (BootstrapConfig, error) {
	config.ProfileName = strings.TrimSpace(config.ProfileName)
	config.TenantName = strings.TrimSpace(config.TenantName)
	if !bootstrapProfilePattern.MatchString(config.ProfileName) {
		return BootstrapConfig{}, fmt.Errorf("Bootstrap Profile must match %s", bootstrapProfilePattern)
	}
	if config.TenantName == "" || len(config.TenantName) > 256 {
		return BootstrapConfig{}, fmt.Errorf("Tenant name must contain between 1 and 256 bytes")
	}
	return config, nil
}

func bootstrapResult(profile postgresdb.BootstrapProfile) (BootstrapResult, error) {
	tenantID, err := publicID(profile.TenantID, idPrefixTenant)
	if err != nil {
		return BootstrapResult{}, err
	}
	return BootstrapResult{
		ProfileName: profile.Name,
		TenantID:    tenantID,
	}, nil
}
