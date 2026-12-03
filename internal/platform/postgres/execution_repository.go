package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/scheduling"
)

type ExecutionRepositoryConfig struct {
	LockTimeout         time.Duration
	StatementTimeout    time.Duration
	RouteCandidateLimit int
	// Catalog is the exact revision catalog shared by routing and provider
	// execution. CapabilityPlanner remains as a compatibility seam for callers
	// that supply a standalone planner resolver.
	Catalog           providerbuiltin.RevisionCatalog
	CapabilityPlanner provider.CapabilityPlannerResolver
	ProviderHealth    providerhealth.Reader
	CapacityReader    routing.CapacityReader
	MediaDefaults     func(context.Context) (channelpolicy.Media, error)
}

type ExecutionRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
	routingModule    *routing.Module
	providerHealth   providerhealth.Reader
	capacityReader   routing.CapacityReader
}

func NewExecutionRepository(pool *pgxpool.Pool, config ExecutionRepositoryConfig) (*ExecutionRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = 2 * time.Second
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = 5 * time.Second
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Execution timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL lock timeout cannot exceed statement timeout")
	}
	if config.Catalog != nil {
		config.CapabilityPlanner = config.Catalog
	}
	if config.CapabilityPlanner == nil {
		config.CapabilityPlanner = providerbuiltin.DefaultCatalog()
	}
	routingModule, err := routing.NewModule(config.CapabilityPlanner, routing.ModuleConfig{
		ChannelCandidateLimit: config.RouteCandidateLimit,
		MediaDefaults:         config.MediaDefaults,
	})
	if err != nil {
		return nil, fmt.Errorf("build Routing Module: %w", err)
	}
	return &ExecutionRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
		routingModule:    routingModule,
		providerHealth:   config.ProviderHealth,
		capacityReader:   config.CapacityReader,
	}, nil
}

func (repository *ExecutionRepository) AuthorizeSubmit(ctx context.Context, authorization execution.SubmitAuthorization) (execution.Plan, error) {
	if err := authorization.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("invalid submit authorization: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.Plan{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(authorization.Plan)
	jobRow, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("lock Job before provider Submit", err)
	}
	if uint64(jobRow.Version) != plan.Job.Version || job.Status(jobRow.Status) != plan.Job.Status || jobRow.CancelRequested {
		return execution.Plan{}, execution.ErrStateConflict
	}
	attemptRow, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("load Attempt before provider Submit", err)
	}
	if uint64(attemptRow.Version) != plan.Attempt.Version || attempt.Status(attemptRow.Status) != plan.Attempt.Status ||
		attemptRow.ProviderIdempotencyKey != plan.Attempt.ProviderIdempotencyKey {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err := applyExecutionRetryBudget(&plan.Job, jobRow); err != nil {
		return execution.Plan{}, err
	}
	if !plan.Job.RetryPolicyFrozen {
		// A pre-upgrade worker may have prepared this Attempt after migration.
		policy, err := queries.GetExecutionRetryPolicy(ctx)
		if err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("load system retry and cooldown settings", err)
		}
		limit := int(policy.RetryMaxRetries)
		if err := freezeExecutionRetryPolicy(ctx, queries, &plan.Job, policy.RetryEnabled, &limit, policy.RetryStatusCodes, policy.RetryRoutePreference, policy.CooldownEnabled, policy.CooldownStatusCodes, int(policy.CooldownSeconds)); err != nil {
			return execution.Plan{}, err
		}
	}
	if plan.SubmitBudgetExhausted() {
		finished, err := finishExhaustedSubmitBudget(ctx, queries, plan, authorization)
		if err != nil {
			return execution.Plan{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("commit exhausted Submit budget", err)
		}
		return finished, nil
	}
	if err := plan.Attempt.Status.ValidateTransition(attempt.StatusSubmitting); err != nil {
		return execution.Plan{}, err
	}
	// The counter and SUBMITTING CAS commit together. A crash after this
	// authorization consumes the slot conservatively and requires reconciliation.
	count, err := queries.ConsumeExecutionSubmitBudget(ctx, postgresdb.ConsumeExecutionSubmitBudgetParams{
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, CompletedUnits: plan.CompletedLocalUnits(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("consume Submit retry budget", err)
	}
	plan.Job.SubmitCount = count
	transition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(attempt.StatusSubmitting),
		SubmittedAt:     timestamptz(authorization.Now),
		UpdatedAt:       timestamptz(authorization.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		AttemptID:       plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version),
		ExpectedStatus:  string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("authorize provider Submit", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             authorization.AttemptEventID,
		TenantID:       plan.Job.TenantID,
		JobID:          plan.Job.ID,
		AttemptID:      plan.Attempt.ID,
		AttemptVersion: transition.Version,
		Type:           "ATTEMPT_SUBMITTING",
		Payload:        emptyJSONObject,
		OccurredAt:     timestamptz(authorization.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert provider Submit authorization event", err)
	}
	if plan.Job.Status == job.StatusRetryWait {
		if err := plan.Job.Status.ValidateTransition(job.StatusRunning); err != nil {
			return execution.Plan{}, err
		}
		resumed, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
			NextStatus:      string(job.StatusRunning),
			UpdatedAt:       timestamptz(authorization.Now),
			TenantID:        plan.Job.TenantID,
			JobID:           plan.Job.ID,
			ExpectedVersion: int64(plan.Job.Version),
			ExpectedStatus:  string(plan.Job.Status),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return execution.Plan{}, execution.ErrStateConflict
		}
		if err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("resume Job for provider Submit retry", err)
		}
		if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
			ID:         authorization.JobEventID,
			TenantID:   plan.Job.TenantID,
			JobID:      plan.Job.ID,
			JobVersion: resumed.Version,
			Type:       "JOB_EXECUTION_RESUMED",
			OccurredAt: timestamptz(authorization.Now),
		}); err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("insert Job resumed event", err)
		}
		if err := insertExecutionOutbox(ctx, queries, executionOutbox{
			ID:                 authorization.OutboxID,
			TenantID:           plan.Job.TenantID,
			JobID:              plan.Job.ID,
			JobVersion:         uint64(resumed.Version),
			SchedulingDomainID: plan.Job.SchedulingDomainID,
			Priority:           plan.Priority,
			AvailableAt:        authorization.Now,
			CreatedAt:          authorization.Now,
		}); err != nil {
			return execution.Plan{}, err
		}
		plan.Job.Status = job.StatusRunning
		plan.Job.Version = uint64(resumed.Version)
		plan.Job.UpdatedAt = authorization.Now.UTC()
	}
	plan.Attempt.Status = attempt.StatusSubmitting
	plan.Attempt.Version = uint64(transition.Version)
	plan.Attempt.SubmittedAt = authorization.Now.UTC()
	plan.Attempt.NextActionAt = time.Time{}
	plan.Attempt.UpdatedAt = authorization.Now.UTC()
	if err := tx.Commit(ctx); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("commit provider Submit authorization", err)
	}
	return plan, nil
}

func (repository *ExecutionRepository) CommitCapabilityRejection(
	ctx context.Context,
	commit execution.CapabilityRejectionCommit,
) (execution.SubmissionResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.SubmissionResult{}, fmt.Errorf("invalid capability rejection commit: %w", err)
	}
	if err := commit.Plan.Attempt.Status.ValidateTransition(attempt.StatusRejected); err != nil {
		return execution.SubmissionResult{}, err
	}
	if err := commit.Plan.Job.Status.ValidateTransition(job.StatusFinalizing); err != nil {
		return execution.SubmissionResult{}, err
	}
	failure, eventPayload, err := encodeCapabilityRejectionEvidence(commit.Issue, nil)
	if err != nil {
		return execution.SubmissionResult{}, err
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.SubmissionResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(commit.Plan)
	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("lock Job for capability rejection", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("load Attempt for capability rejection", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus: string(attempt.StatusRejected), Failure: failure,
		NextActionAt: timestamptz(commit.Now), TerminalAt: timestamptz(commit.Now), UpdatedAt: timestamptz(commit.Now),
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version), ExpectedStatus: string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("persist capability rejection", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus: string(job.StatusFinalizing), NextActionAt: timestamptz(commit.Now), UpdatedAt: timestamptz(commit.Now),
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version), ExpectedStatus: string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("transition Job after capability rejection", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: commit.AttemptEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version, Type: "ATTEMPT_REJECTED", Payload: eventPayload, OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("insert capability rejection Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: commit.JobEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		JobVersion: jobTransition.Version, Type: "JOB_FINALIZING", OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("insert capability rejection Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: commit.OutboxID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID, JobVersion: uint64(jobTransition.Version),
		SchedulingDomainID: plan.Job.SchedulingDomainID, Priority: plan.Priority,
		AvailableAt: commit.Now, CreatedAt: commit.Now,
	}); err != nil {
		return execution.SubmissionResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("commit capability rejection", err)
	}

	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = attempt.StatusRejected
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt = commit.Now.UTC()
	plan.Attempt.TerminalAt = commit.Now.UTC()
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	plan.Action = execution.PlanFinalize
	return execution.SubmissionResult{Plan: plan, NextActionAt: commit.Now.UTC()}, nil
}

// CommitCompletionTransferFailure closes an unrecoverable transfer.
// Retrying the same durable evidence cannot recover
// this state, so the Attempt is terminally failed and a normal FINALIZE work
// item is emitted in the same transaction. The caller releases remote permits
// only after this durable transition succeeds.
func (repository *ExecutionRepository) CommitCompletionTransferFailure(
	ctx context.Context,
	commit execution.CompletionTransferFailureCommit,
) (execution.CompletionTransferFailureResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.CompletionTransferFailureResult{}, fmt.Errorf("invalid completion transfer failure commit: %w", err)
	}
	if err := commit.Plan.Attempt.Status.ValidateTransition(attempt.StatusFailed); err != nil {
		return execution.CompletionTransferFailureResult{}, err
	}
	if err := commit.Plan.Job.Status.ValidateTransition(job.StatusFinalizing); err != nil {
		return execution.CompletionTransferFailureResult{}, err
	}
	code, message := execution.CompletionTransferFailureCode, execution.CompletionTransferFailureMessage
	if commit.OutputContractMismatch {
		code, message = execution.ImageOutputContractFailureCode, execution.ImageOutputContractFailureMessage
	} else if detail := strings.TrimSpace(commit.Diagnostic); detail != "" {
		message = execution.CompletionTransferFailureMessage + ": " + detail
		if len(message) > 1024 {
			message = message[:1024]
		}
	}
	failure, err := json.Marshal(failureDocument{
		Class: provider.FailureInternal, Code: code,
		Message: message, Retry: provider.RetryNone,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeResponseCompleted,
	})
	if err != nil {
		return execution.CompletionTransferFailureResult{}, fmt.Errorf("encode completion transfer failure: %w", err)
	}
	eventPayload, err := json.Marshal(map[string]string{
		"failure_code": code,
		"message":      message,
	})
	if err != nil {
		return execution.CompletionTransferFailureResult{}, fmt.Errorf("encode completion transfer failure event: %w", err)
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.CompletionTransferFailureResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(commit.Plan)
	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("lock Job for completion transfer failure", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("load Attempt for completion transfer failure", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus: string(attempt.StatusFailed), Failure: failure,
		NextActionAt: timestamptz(commit.Now), TerminalAt: timestamptz(commit.Now), UpdatedAt: timestamptz(commit.Now),
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version), ExpectedStatus: string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("persist completion transfer failure", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus: string(job.StatusFinalizing), NextActionAt: timestamptz(commit.Now),
		UpdatedAt: timestamptz(commit.Now), TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version), ExpectedStatus: string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionTransferFailureResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("transition Job after completion transfer failure", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: commit.AttemptEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version, Type: "ATTEMPT_FAILED", Payload: eventPayload, OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("insert completion transfer failure Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: commit.JobEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		JobVersion: jobTransition.Version, Type: "JOB_FINALIZING", OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("insert completion transfer failure Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: commit.OutboxID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		JobVersion: uint64(jobTransition.Version), SchedulingDomainID: plan.Job.SchedulingDomainID,
		Priority: plan.Priority, AvailableAt: commit.Now, CreatedAt: commit.Now,
	}); err != nil {
		return execution.CompletionTransferFailureResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.CompletionTransferFailureResult{}, translateExecutionDatabaseError("commit completion transfer failure", err)
	}

	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = attempt.StatusFailed
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt = commit.Now.UTC()
	plan.Attempt.TerminalAt = commit.Now.UTC()
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	plan.Action = execution.PlanFinalize
	return execution.CompletionTransferFailureResult{Plan: plan, ReleasePermits: true}, nil
}

func (repository *ExecutionRepository) begin(ctx context.Context) (pgx.Tx, *postgresdb.Queries, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateExecutionDatabaseError("begin Execution transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateExecutionDatabaseError("configure Execution transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

func decodeExecutionJob(row postgresdb.LockExecutionJobRow) (execution.JobSnapshot, error) {
	request, err := decodeCanonicalRequest(row.CanonicalRequest, row.RequestID)
	if err != nil {
		return execution.JobSnapshot{}, fmt.Errorf("decode execution Canonical Request: %w", err)
	}
	if row.Version < 1 || !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return execution.JobSnapshot{}, fmt.Errorf("stored execution Job scalar values are invalid")
	}
	snapshot := execution.JobSnapshot{
		ID:             row.ID,
		TenantID:       row.TenantID,
		ClientKeyID:    row.ClientKeyID,
		ClientProtocol: row.ClientProtocol,

		PublicModelID:      row.PublicModelID,
		ModelRevisionID:    row.ModelRevisionID,
		SchedulingDomainID: row.SchedulingDomainID,
		Request:            request,
		Delivery:           row.Delivery,
		Status:             job.Status(row.Status),
		Version:            uint64(row.Version),
		CancelRequested:    row.CancelRequested,

		PartialOutputPolicy: media.PartialOutputPolicy(row.PartialOutputPolicy),
		ExpectedOutputs:     int(row.ExpectedOutputs),
		CreatedAt:           row.CreatedAt.Time.UTC(),
		UpdatedAt:           row.UpdatedAt.Time.UTC(),
	}
	if err := applyExecutionRetryBudget(&snapshot, row); err != nil {
		return execution.JobSnapshot{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return execution.JobSnapshot{}, fmt.Errorf("stored execution Job is invalid: %w", err)
	}
	return snapshot, nil
}

// executionAttemptRow contains the fields shared by the full Attempt model
// and the narrow rows returned by the execution queries. Keeping the adapter
// here avoids coupling the decoder to sqlc's query-specific row types.
type executionAttemptRow struct {
	ID                         string
	JobID                      string
	Sequence                   int32
	Status                     string
	Version                    int64
	Protocol                   string
	ChannelID                  string
	CredentialID               string
	UpstreamModelID            string
	AdapterRevision            string
	TemplateRevision           string
	MaxChannelRemoteOperations int32
	ProviderIdempotencyKey     string
	RemoteOperationID          *string
	ProviderRequestID          *string
	Failure                    []byte
	NextActionAt               pgtype.Timestamptz
	SubmittedAt                pgtype.Timestamptz
	TerminalAt                 pgtype.Timestamptz
	CreatedAt                  pgtype.Timestamptz
	UpdatedAt                  pgtype.Timestamptz
	ReconciliationAttemptCount int32
	ImageRuleSnapshot          []byte
	ResponseRuleSnapshot       []byte
	ProcessingPolicySnapshot   []byte
}

func decodeExecutionAttempt(row any) (execution.AttemptSnapshot, error) {
	values, err := executionAttemptRowFrom(row)
	if err != nil {
		return execution.AttemptSnapshot{}, err
	}
	return decodeExecutionAttemptValues(values)
}

func executionAttemptRowFrom(row any) (executionAttemptRow, error) {
	switch value := row.(type) {
	case postgresdb.Attempt:
		return executionAttemptRow{
			ID: value.ID, JobID: value.JobID, Sequence: value.Sequence, Status: value.Status, Version: value.Version,
			Protocol: value.Protocol, ChannelID: value.ChannelID, CredentialID: value.CredentialID,
			UpstreamModelID: value.UpstreamModelID, AdapterRevision: value.AdapterRevision, TemplateRevision: value.TemplateRevision,
			MaxChannelRemoteOperations: value.MaxChannelRemoteOperations, ProviderIdempotencyKey: value.ProviderIdempotencyKey,
			RemoteOperationID: value.RemoteOperationID, ProviderRequestID: value.ProviderRequestID, Failure: value.Failure,
			NextActionAt: value.NextActionAt, SubmittedAt: value.SubmittedAt, TerminalAt: value.TerminalAt,
			CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt, ReconciliationAttemptCount: value.ReconciliationAttemptCount,
			ImageRuleSnapshot: value.ImageRuleSnapshot, ResponseRuleSnapshot: value.ResponseRuleSnapshot,
			ProcessingPolicySnapshot: value.ProcessingPolicySnapshot,
		}, nil
	case postgresdb.GetExecutionAttemptRow:
		return executionAttemptRow{
			ID: value.ID, JobID: value.JobID, Sequence: value.Sequence, Status: value.Status, Version: value.Version,
			Protocol: value.Protocol, ChannelID: value.ChannelID, CredentialID: value.CredentialID,
			UpstreamModelID: value.UpstreamModelID, AdapterRevision: value.AdapterRevision, TemplateRevision: value.TemplateRevision,
			MaxChannelRemoteOperations: value.MaxChannelRemoteOperations, ProviderIdempotencyKey: value.ProviderIdempotencyKey,
			RemoteOperationID: value.RemoteOperationID, ProviderRequestID: value.ProviderRequestID, Failure: value.Failure,
			NextActionAt: value.NextActionAt, SubmittedAt: value.SubmittedAt, TerminalAt: value.TerminalAt,
			CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt, ReconciliationAttemptCount: value.ReconciliationAttemptCount,
			ImageRuleSnapshot: value.ImageRuleSnapshot, ResponseRuleSnapshot: value.ResponseRuleSnapshot,
			ProcessingPolicySnapshot: value.ProcessingPolicySnapshot,
		}, nil
	case postgresdb.GetLatestExecutionAttemptRow:
		return executionAttemptRow{
			ID: value.ID, JobID: value.JobID, Sequence: value.Sequence, Status: value.Status, Version: value.Version,
			Protocol: value.Protocol, ChannelID: value.ChannelID, CredentialID: value.CredentialID,
			UpstreamModelID: value.UpstreamModelID, AdapterRevision: value.AdapterRevision, TemplateRevision: value.TemplateRevision,
			MaxChannelRemoteOperations: value.MaxChannelRemoteOperations, ProviderIdempotencyKey: value.ProviderIdempotencyKey,
			RemoteOperationID: value.RemoteOperationID, ProviderRequestID: value.ProviderRequestID, Failure: value.Failure,
			NextActionAt: value.NextActionAt, SubmittedAt: value.SubmittedAt, TerminalAt: value.TerminalAt,
			CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt, ReconciliationAttemptCount: value.ReconciliationAttemptCount,
			ImageRuleSnapshot: value.ImageRuleSnapshot, ResponseRuleSnapshot: value.ResponseRuleSnapshot,
			ProcessingPolicySnapshot: value.ProcessingPolicySnapshot,
		}, nil
	default:
		return executionAttemptRow{}, fmt.Errorf("unsupported execution Attempt row type %T", row)
	}
}

func decodeExecutionAttemptValues(row executionAttemptRow) (execution.AttemptSnapshot, error) {
	if row.Version < 1 || row.Sequence < 1 || !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return execution.AttemptSnapshot{}, fmt.Errorf("stored execution Attempt scalar values are invalid")
	}
	snapshot := execution.AttemptSnapshot{
		ID:                     row.ID,
		JobID:                  row.JobID,
		Sequence:               int(row.Sequence),
		Status:                 attempt.Status(row.Status),
		Version:                uint64(row.Version),
		ReconciliationAttempts: int(row.ReconciliationAttemptCount),
		Route: execution.RouteSnapshot{
			Protocol:         row.Protocol,
			ChannelID:        row.ChannelID,
			CredentialID:     row.CredentialID,
			UpstreamModelID:  row.UpstreamModelID,
			AdapterRevision:  row.AdapterRevision,
			TemplateRevision: row.TemplateRevision,

			MaxChannelRemoteOperations: int(row.MaxChannelRemoteOperations),
		},
		ProviderIdempotencyKey: row.ProviderIdempotencyKey,
		RemoteOperationID:      stringValue(row.RemoteOperationID),
		ProviderRequestID:      stringValue(row.ProviderRequestID),
		NextActionAt:           timeValue(row.NextActionAt),
		SubmittedAt:            timeValue(row.SubmittedAt),
		TerminalAt:             timeValue(row.TerminalAt),
		CreatedAt:              row.CreatedAt.Time.UTC(),
		UpdatedAt:              row.UpdatedAt.Time.UTC(),
	}
	if len(row.Failure) > 0 {
		var failure failureDocument
		if err := json.Unmarshal(row.Failure, &failure); err != nil {
			return execution.AttemptSnapshot{}, fmt.Errorf("decode stored execution Attempt failure: %w", err)
		}
		snapshot.Failure = failure.providerFailure()
		if failure.Retry != "" {
			switch failure.Retry {
			case provider.RetryNone, provider.RetrySameAttempt, provider.RetryNewAttemptRoute, provider.RetryNewAttemptAny, provider.RetryReconcile:
				snapshot.FailureRetry = failure.Retry
			default:
				return execution.AttemptSnapshot{}, fmt.Errorf("stored execution Attempt retry scope %q is invalid", failure.Retry)
			}
		}
	}
	if len(row.ResponseRuleSnapshot) > 0 {
		if err := json.Unmarshal(row.ResponseRuleSnapshot, &snapshot.Route.ResponseRules); err != nil {
			return execution.AttemptSnapshot{}, err
		}
	}
	if err := json.Unmarshal(row.ProcessingPolicySnapshot, &snapshot.Route.ProcessingPolicy); err != nil {
		return execution.AttemptSnapshot{}, err
	}
	if len(row.ImageRuleSnapshot) > 0 {
		if err := json.Unmarshal(row.ImageRuleSnapshot, &snapshot.Route.ImageRules); err != nil {
			return execution.AttemptSnapshot{}, err
		}
	}
	if err := snapshot.Validate(); err != nil {
		return execution.AttemptSnapshot{}, fmt.Errorf("stored execution Attempt is invalid: %w", err)
	}
	return snapshot, nil
}

type executionOutbox struct {
	ID                 string
	TenantID           string
	JobID              string
	JobVersion         uint64
	SchedulingDomainID string
	Priority           int
	AvailableAt        time.Time
	CreatedAt          time.Time
}

func insertExecutionOutbox(ctx context.Context, queries *postgresdb.Queries, outbox executionOutbox) error {
	payload, err := encodeExecutionOutboxPayload(outbox)
	if err != nil {
		return err
	}
	if err := queries.InsertOutboxEvent(ctx, postgresdb.InsertOutboxEventParams{
		ID:                 outbox.ID,
		TenantID:           outbox.TenantID,
		AggregateID:        outbox.JobID,
		AggregateVersion:   int64(outbox.JobVersion),
		SchedulingDomainID: outbox.SchedulingDomainID,
		Action:             string(scheduling.ActionExecute),
		Payload:            payload,
		AvailableAt:        timestamptz(outbox.AvailableAt),
		NextAttemptAt:      timestamptz(outbox.AvailableAt),
		CreatedAt:          timestamptz(outbox.CreatedAt),
		UpdatedAt:          timestamptz(outbox.CreatedAt),
	}); err != nil {
		return translateExecutionDatabaseError("insert execution Outbox event", err)
	}
	return nil
}

func encodeExecutionOutboxPayload(outbox executionOutbox) ([]byte, error) {
	payload, err := json.Marshal(scheduling.WorkItem{
		SchemaVersion: scheduling.WorkItemSchemaVersion,
		OutboxID:      outbox.ID,
		JobID:         outbox.JobID,
		JobVersion:    outbox.JobVersion,
		TenantID:      outbox.TenantID,
		Action:        scheduling.ActionExecute,
		Priority:      outbox.Priority,
		AvailableAt:   outbox.AvailableAt.UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("encode execution Outbox payload: %w", err)
	}
	return payload, nil
}

type failureDocument struct {
	UpstreamStatus   int                        `json:"upstream_status,omitempty"`
	PublicStatus     int                        `json:"public_status,omitempty"`
	PublicMessage    string                     `json:"public_message,omitempty"`
	RetrySuppressed  bool                       `json:"retry_suppressed,omitempty"`
	Class            provider.FailureClass      `json:"class"`
	Code             string                     `json:"code"`
	Param            string                     `json:"param,omitempty"`
	Message          string                     `json:"message,omitempty"`
	Retry            provider.RetryScope        `json:"retry"`
	RetryAfterMillis int64                      `json:"retry_after_ms"`
	Liability        provider.ProviderLiability `json:"liability"`
	Stage            provider.ExchangeStage     `json:"stage"`
	ExchangeID       string                     `json:"exchange_id,omitempty"`
}

type capabilityRejectionEventDocument struct {
	RoutingPolicyRevision string                             `json:"routing_policy_revision"`
	Code                  string                             `json:"failure_code"`
	Param                 string                             `json:"param"`
	Message               string                             `json:"message,omitempty"`
	CapabilityExclusions  []capabilityExclusionEventDocument `json:"capability_exclusions,omitempty"`
}

type attemptCreatedEventDocument struct {
	RoutingPolicyRevision string                             `json:"routing_policy_revision"`
	CapabilityExclusions  []capabilityExclusionEventDocument `json:"capability_exclusions,omitempty"`
}

type capabilityExclusionEventDocument struct {
	RoutePriority    int32                        `json:"route_priority"`
	RouteWeight      int32                        `json:"route_weight"`
	ChannelID        string                       `json:"channel_id"`
	Protocol         string                       `json:"protocol"`
	AdapterRevision  string                       `json:"adapter_revision"`
	TemplateRevision string                       `json:"template_revision,omitempty"`
	Issue            capabilityIssueEventDocument `json:"issue"`
}

type capabilityIssueEventDocument struct {
	Code    string `json:"code"`
	Param   string `json:"param"`
	Message string `json:"message"`
}

func encodeAttemptCreatedEvent(exclusions []routing.Exclusion) ([]byte, error) {
	document := attemptCreatedEventDocument{
		RoutingPolicyRevision: routing.PolicyRevision,
		CapabilityExclusions:  encodeCapabilityExclusionEvents(exclusions),
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode Attempt capability exclusions: %w", err)
	}
	return payload, nil
}

func encodeCapabilityRejectionEvidence(
	issue provider.CapabilityIssue,
	exclusions []routing.Exclusion,
) ([]byte, []byte, error) {
	failure, err := json.Marshal(failureDocument{
		Class: provider.FailureInvalidRequest, Code: issue.Code, Param: issue.Param,
		Message: issue.Message, Retry: provider.RetryNone, Liability: provider.LiabilityNone,
		Stage: provider.ExchangeBeforeRequestWrite,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("encode capability rejection evidence: %w", err)
	}
	eventPayload, err := json.Marshal(capabilityRejectionEventDocument{
		RoutingPolicyRevision: routing.PolicyRevision,
		Code:                  issue.Code,
		Param:                 issue.Param,
		Message:               issue.Message,
		CapabilityExclusions:  encodeCapabilityExclusionEvents(exclusions),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("encode capability rejection event: %w", err)
	}
	return failure, eventPayload, nil
}

func encodeCapabilityExclusionEvents(exclusions []routing.Exclusion) []capabilityExclusionEventDocument {
	if len(exclusions) == 0 {
		return nil
	}
	events := make([]capabilityExclusionEventDocument, 0, len(exclusions))
	for _, exclusion := range exclusions {
		events = append(events, capabilityExclusionEventDocument{
			RoutePriority:    int32(exclusion.Candidate.Priority),
			RouteWeight:      int32(exclusion.Candidate.Weight),
			ChannelID:        exclusion.Candidate.ChannelID,
			Protocol:         exclusion.Candidate.Protocol,
			AdapterRevision:  exclusion.Candidate.AdapterRevision,
			TemplateRevision: exclusion.Candidate.TemplateRevision,
			Issue: capabilityIssueEventDocument{
				Code:    exclusion.Issue.Code,
				Param:   exclusion.Issue.Param,
				Message: exclusion.Issue.Message,
			},
		})
	}
	return events
}

type submissionEventDocument struct {
	Disposition     provider.SubmissionDisposition `json:"disposition"`
	RemoteOperation string                         `json:"remote_operation_id,omitempty"`
	ProviderRequest string                         `json:"provider_request_id,omitempty"`
	FailureCode     string                         `json:"failure_code,omitempty"`
}

type pollEventDocument struct {
	Disposition provider.PollDisposition `json:"disposition"`
	FailureCode string                   `json:"failure_code,omitempty"`
}

type cancellationDocument struct {
	Disposition  provider.CancellationDisposition `json:"disposition"`
	Failure      *failureDocument                 `json:"failure,omitempty"`
	RetryAfterMs int64                            `json:"retry_after_ms,omitempty"`
	RecordedAt   time.Time                        `json:"recorded_at"`
}

type cancellationEventDocument struct {
	Disposition provider.CancellationDisposition `json:"disposition"`
	FailureCode string                           `json:"failure_code,omitempty"`
}

type reconciliationEventDocument struct {
	Disposition     provider.ReconciliationDisposition `json:"disposition"`
	RemoteOperation string                             `json:"remote_operation_id,omitempty"`
	ProviderRequest string                             `json:"provider_request_id,omitempty"`
	FailureCode     string                             `json:"failure_code,omitempty"`
	RetryAfterMs    int64                              `json:"retry_after_ms,omitempty"`
}

func documentFailure(f *provider.Failure) *failureDocument {
	if f == nil {
		return nil
	}
	return &failureDocument{Class: f.Class, Code: f.Code, Param: f.Param, Message: f.Message,
		Retry: f.Retry, RetryAfterMillis: f.RetryAfter.Milliseconds(), Liability: f.Liability,
		Stage: f.Stage, ExchangeID: f.ExchangeID, UpstreamStatus: f.UpstreamStatus,
		PublicStatus: f.PublicStatus, PublicMessage: f.PublicMessage, RetrySuppressed: f.RetrySuppressed}
}

func (f failureDocument) providerFailure() *provider.Failure {
	return &provider.Failure{Class: f.Class, Code: f.Code, Param: f.Param, Message: f.Message,
		Retry: f.Retry, RetryAfter: time.Duration(f.RetryAfterMillis) * time.Millisecond, Liability: f.Liability,
		Stage: f.Stage, ExchangeID: f.ExchangeID, UpstreamStatus: f.UpstreamStatus,
		PublicStatus: f.PublicStatus, PublicMessage: f.PublicMessage, RetrySuppressed: f.RetrySuppressed}
}

func encodeSubmissionEvidence(submission provider.Submission) ([]byte, []byte, *string, *string, error) {
	event := submissionEventDocument{Disposition: submission.Disposition}
	var remoteOperationID *string
	var providerRequestID *string
	if submission.Remote != nil {
		remote := submission.Remote.ID
		remoteOperationID = &remote
		event.RemoteOperation = remote
		if submission.Remote.ProviderRequestID != "" {
			requestID := submission.Remote.ProviderRequestID
			providerRequestID = &requestID
			event.ProviderRequest = requestID
		}
	}
	var failurePayload []byte
	if submission.Failure != nil {
		document := documentFailure(submission.Failure)
		var err error
		failurePayload, err = json.Marshal(document)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("encode provider failure evidence: %w", err)
		}
		event.FailureCode = submission.Failure.Code
	}
	eventPayload, err := json.Marshal(event)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode provider submission event: %w", err)
	}
	return failurePayload, eventPayload, remoteOperationID, providerRequestID, nil
}

func encodePollEvidence(result provider.PollResult) ([]byte, []byte, error) {
	event := pollEventDocument{Disposition: result.Disposition}
	var failurePayload []byte
	if result.Failure != nil {
		document := documentFailure(result.Failure)
		var err error
		failurePayload, err = json.Marshal(document)
		if err != nil {
			return nil, nil, fmt.Errorf("encode provider Poll failure evidence: %w", err)
		}
		event.FailureCode = result.Failure.Code
	}
	eventPayload, err := json.Marshal(event)
	if err != nil {
		return nil, nil, fmt.Errorf("encode provider Poll event: %w", err)
	}
	return failurePayload, eventPayload, nil
}

func encodeCancellationEvidence(result provider.Cancellation, now time.Time) ([]byte, []byte, error) {
	document := cancellationDocument{
		Disposition:  result.Disposition,
		RetryAfterMs: result.RetryAfter.Milliseconds(),
		RecordedAt:   now.UTC(),
	}
	event := cancellationEventDocument{Disposition: result.Disposition}
	if result.Failure != nil {
		document.Failure = documentFailure(result.Failure)
		event.FailureCode = result.Failure.Code
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return nil, nil, fmt.Errorf("encode provider cancellation evidence: %w", err)
	}
	eventPayload, err := json.Marshal(event)
	if err != nil {
		return nil, nil, fmt.Errorf("encode provider cancellation event: %w", err)
	}
	return payload, eventPayload, nil
}

func encodeReconciliationEvidence(result provider.Reconciliation) ([]byte, []byte, *string, *string, error) {
	event := reconciliationEventDocument{
		Disposition:  result.Disposition,
		RetryAfterMs: result.RetryAfter.Milliseconds(),
	}
	var remoteOperationID *string
	var providerRequestID *string
	if result.Remote != nil {
		remote := result.Remote.ID
		remoteOperationID = &remote
		event.RemoteOperation = remote
		if result.Remote.ProviderRequestID != "" {
			requestID := result.Remote.ProviderRequestID
			providerRequestID = &requestID
			event.ProviderRequest = requestID
		}
	}
	var failurePayload []byte
	if result.Failure != nil {
		document := documentFailure(result.Failure)
		var err error
		failurePayload, err = json.Marshal(document)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("encode provider reconciliation failure evidence: %w", err)
		}
		event.FailureCode = result.Failure.Code
	}
	eventPayload, err := json.Marshal(event)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode provider reconciliation event: %w", err)
	}
	return failurePayload, eventPayload, remoteOperationID, providerRequestID, nil
}

func pollAttemptEventType(result provider.PollResult) string {
	if result.Disposition == provider.PollPending {
		return "ATTEMPT_POLL_PENDING"
	}
	status, _, _, err := execution.PollTransition(result)
	if err != nil {
		return "ATTEMPT_POLL_INVALID"
	}
	return "ATTEMPT_" + string(status)
}

func translateExecutionDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		switch postgresError.Code {
		case "40001", "40P01", "53300", "55P03", "57014", "57P03":
			return fmt.Errorf("%s temporarily unavailable: %w", operation, err)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func timeValue(value pgtype.Timestamptz) time.Time {
	if !value.Valid {
		return time.Time{}
	}
	return value.Time.UTC()
}

var emptyJSONObject = []byte("{}")

var _ execution.Repository = (*ExecutionRepository)(nil)
var _ execution.ReconcileRepository = (*ExecutionRepository)(nil)
