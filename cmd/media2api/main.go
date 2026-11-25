package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/yukkcat/media2api/internal/app"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
)

var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	return runCommand(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr)
}

func runCommand(args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	if len(args) != 0 && args[0] == "health" {
		return runHealth(lookup, stderr)
	}
	command := "serve"
	if len(args) != 0 && (args[0] == "init-db" || args[0] == "bootstrap" || args[0] == "review" || args[0] == "route") {
		command = args[0]
		args = args[1:]
	}
	var bootstrapConfig postgresplatform.BootstrapConfig
	var reviewConfig reviewResumeConfig
	var routeConfig routeSimulateConfig
	var err error
	configArgs := args
	if command == "bootstrap" {
		bootstrapConfig, err = parseBootstrapConfig(args)
		configArgs = nil
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "Bootstrap configuration error: %v\n", err)
			return 2
		}
	}
	if command == "review" {
		if len(args) == 0 || args[0] != "resume" {
			_, _ = fmt.Fprintln(stderr, "Review configuration error: expected subcommand: review resume")
			return 2
		}
		reviewConfig, err = parseReviewResumeConfig(args[1:])
		configArgs = nil
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "Review configuration error: %v\n", err)
			return 2
		}
	}
	if command == "route" {
		if len(args) == 0 || args[0] != "simulate" {
			_, _ = fmt.Fprintln(stderr, "Route configuration error: expected subcommand: route simulate")
			return 2
		}
		routeConfig, err = parseRouteSimulateConfig(args[1:])
		configArgs = nil
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "Route configuration error: %v\n", err)
			return 2
		}
	}
	// Database and maintenance commands never start the HTTP application, so
	// they do not need the Operator credential required by the default all-in-
	// one server role. Keep their configuration validation independent from the
	// serving role selected by the deployment environment. Append the override
	// so an inherited --role value cannot switch these commands back to a
	// privileged or background-only role.
	if command != "serve" {
		configArgs = append(configArgs, "--role", "api")
	}
	cfg, err := app.LoadConfig(configArgs, lookup)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configuration error: %v\n", err)
		return 2
	}

	logger := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if command == "init-db" {
		if err := postgresplatform.InitializeSchema(ctx, cfg.DatabaseURL, cfg.DatabaseConnectTimeout); err != nil {
			logger.Error("database initialization failed", "error", err)
			return 1
		}
		logger.Info("database schema is ready")
		return 0
	}
	if command == "bootstrap" {
		if err := runBootstrap(ctx, cfg, bootstrapConfig, stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "Bootstrap failed: %v\n", err)
			return 1
		}
		return 0
	}
	if command == "review" {
		if err := runReviewResume(ctx, cfg, reviewConfig, stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "Provider Review resume failed: %v\n", err)
			return 1
		}
		return 0
	}
	if command == "route" {
		if err := runRouteSimulate(ctx, cfg, routeConfig, stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "Route simulation failed: %v\n", err)
			return 1
		}
		return 0
	}

	application := app.New(cfg, logger, version)
	if err := application.Run(ctx); err != nil {
		logger.Error("application stopped", "error", err)
		return 1
	}

	return 0
}
