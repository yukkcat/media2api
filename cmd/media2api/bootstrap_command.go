package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/yukkcat/media2api/internal/app"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
)

func parseBootstrapConfig(args []string) (postgresplatform.BootstrapConfig, error) {
	config := postgresplatform.DefaultBootstrapConfig()
	set := flag.NewFlagSet("media2api bootstrap", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&config.ProfileName, "profile", config.ProfileName, "stable Bootstrap Profile name")
	set.StringVar(&config.TenantName, "tenant-name", config.TenantName, "Tenant display name")
	if err := set.Parse(args); err != nil {
		return postgresplatform.BootstrapConfig{}, err
	}
	if set.NArg() != 0 {
		return postgresplatform.BootstrapConfig{}, fmt.Errorf("unexpected arguments: %v", set.Args())
	}
	if err := postgresplatform.ValidateBootstrapConfig(config); err != nil {
		return postgresplatform.BootstrapConfig{}, err
	}
	return config, nil
}

func runBootstrap(ctx context.Context, runtime app.Config, config postgresplatform.BootstrapConfig, output io.Writer) error {
	if runtime.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required for Bootstrap")
	}
	pool, err := postgresplatform.OpenPool(ctx, runtime.DatabaseURL, postgresplatform.PoolConfig{
		MaxConnections:  1,
		MinConnections:  1,
		ConnectTimeout:  runtime.DatabaseConnectTimeout,
		ApplicationName: "media2api-bootstrap",
	})
	if err != nil {
		return err
	}
	defer func() { pool.Close() }()
	if err := postgresplatform.CheckBootstrapSchema(ctx, pool); err != nil {
		return err
	}
	bootstrapper, err := postgresplatform.NewBootstrapper(
		pool,
		idgen.NewULIDGenerator(clock.System{}),
	)
	if err != nil {
		return err
	}
	result, err := bootstrapper.Run(ctx, config)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		return fmt.Errorf("write Bootstrap result: %w", err)
	}
	return nil
}
