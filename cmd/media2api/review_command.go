package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/app"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
)

type reviewResumeConfig struct {
	TenantID       string
	JobID          string
	Actor          string
	Reason         string
	databaseTenant string
	databaseJob    string
}

type reviewResumeOutput struct {
	TenantID        string    `json:"tenant_id"`
	JobID           string    `json:"job_id"`
	JobStatus       string    `json:"job_status"`
	AttemptStatus   string    `json:"attempt_status"`
	JobVersion      uint64    `json:"job_version"`
	AttemptVersion  uint64    `json:"attempt_version"`
	CancelRequested bool      `json:"cancel_requested"`
	ResumedAt       time.Time `json:"resumed_at"`
}

func parseReviewResumeConfig(args []string) (reviewResumeConfig, error) {
	var config reviewResumeConfig
	set := flag.NewFlagSet("media2api review resume", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&config.TenantID, "tenant-id", "", "client-visible Tenant ID")
	set.StringVar(&config.JobID, "job-id", "", "client-visible Job ID")
	set.StringVar(&config.Actor, "actor", "", "operator identity recorded in audit events")
	set.StringVar(&config.Reason, "reason", "", "reason recorded in audit events")
	if err := set.Parse(args); err != nil {
		return reviewResumeConfig{}, err
	}
	if set.NArg() != 0 {
		return reviewResumeConfig{}, fmt.Errorf("unexpected arguments: %v", set.Args())
	}
	if strings.TrimSpace(config.Actor) != config.Actor || config.Actor == "" {
		return reviewResumeConfig{}, fmt.Errorf("--actor must be non-empty and trimmed")
	}
	if strings.TrimSpace(config.Reason) != config.Reason || config.Reason == "" {
		return reviewResumeConfig{}, fmt.Errorf("--reason must be non-empty and trimmed")
	}
	var err error
	config.databaseTenant, err = postgresplatform.DecodeTenantID(config.TenantID)
	if err != nil {
		return reviewResumeConfig{}, fmt.Errorf("--tenant-id: %w", err)
	}
	config.databaseJob, err = postgresplatform.DecodeJobID(config.JobID)
	if err != nil {
		return reviewResumeConfig{}, fmt.Errorf("--job-id: %w", err)
	}
	return config, nil
}

func runReviewResume(
	ctx context.Context,
	runtime app.Config,
	config reviewResumeConfig,
	output io.Writer,
) error {
	if runtime.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required for Provider Review recovery")
	}
	pool, err := postgresplatform.OpenPool(ctx, runtime.DatabaseURL, postgresplatform.PoolConfig{
		MaxConnections:  1,
		MinConnections:  1,
		ConnectTimeout:  runtime.DatabaseConnectTimeout,
		ApplicationName: "media2api-review-resume",
	})
	if err != nil {
		return err
	}
	defer func() { pool.Close() }()
	if err := postgresplatform.CheckExecutionSchema(ctx, pool); err != nil {
		return err
	}
	repository, err := postgresplatform.NewExecutionRepository(pool, postgresplatform.ExecutionRepositoryConfig{})
	if err != nil {
		return err
	}
	systemClock := clock.System{}
	module, err := execution.NewModule(
		repository,
		idgen.NewULIDGenerator(systemClock),
		systemClock,
		execution.DefaultModuleConfig(),
	)
	if err != nil {
		return err
	}
	result, err := module.ResumeProviderReview(
		ctx,
		config.databaseTenant,
		config.databaseJob,
		config.Actor,
		config.Reason,
	)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(reviewResumeOutput{
		TenantID:        config.TenantID,
		JobID:           config.JobID,
		JobStatus:       string(result.JobStatus),
		AttemptStatus:   string(result.AttemptStatus),
		JobVersion:      result.JobVersion,
		AttemptVersion:  result.AttemptVersion,
		CancelRequested: result.CancelRequested,
		ResumedAt:       result.ResumedAt,
	}); err != nil {
		return fmt.Errorf("write Provider Review recovery result: %w", err)
	}
	return nil
}
