package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/retrypolicy"
)

func applyExecutionRetryBudget(snapshot *execution.JobSnapshot, row postgresdb.LockExecutionJobRow) error {
	snapshot.RetryPolicyFrozen = row.RetryPolicyFrozen
	snapshot.RetryEnabled = row.RetryEnabled
	snapshot.RetryStatusCodes = ""
	if row.RetryStatusCodes != nil {
		snapshot.RetryStatusCodes = *row.RetryStatusCodes
	} else if row.RetryPolicyFrozen {
		return fmt.Errorf("stored frozen Job has no retry status codes")
	}
	snapshot.RetryRoutePreference = row.RetryRoutePreference
	snapshot.CooldownEnabled = row.CooldownEnabled
	snapshot.CooldownStatusCodes = row.CooldownStatusCodes
	snapshot.CooldownSeconds = int(row.CooldownSeconds)
	snapshot.SubmitCount = row.SubmitCount
	snapshot.RetryLimit = nil
	if row.RetryLimit != nil {
		limit := int(*row.RetryLimit)
		snapshot.RetryLimit = &limit
	}
	return nil
}

func retryFailureStatus(failure *provider.Failure) int {
	if failure == nil {
		return 0
	}
	return failure.UpstreamStatus
}

func freezeExecutionRetryPolicy(ctx context.Context, queries *postgresdb.Queries, snapshot *execution.JobSnapshot, enabled bool, limit *int, statusCodes, routePreference string, cooldownEnabled bool, cooldownStatusCodes string, cooldownSeconds int) error {
	var storedLimit *int32
	if limit != nil {
		if *limit < 0 || *limit > 100 {
			return fmt.Errorf("submission max_retries must be between 0 and 100")
		}
		value := int32(*limit)
		storedLimit = &value
	}
	statusCodes = strings.TrimSpace(statusCodes)
	if err := retrypolicy.ValidateStatusCodes(statusCodes); err != nil {
		return fmt.Errorf("submission retry status codes are invalid: %w", err)
	}
	if routePreference != "ORIGINAL_CHANNEL_FIRST" && routePreference != "OTHER_CHANNELS_FIRST" && routePreference != "PRIORITY_WEIGHT" {
		return fmt.Errorf("submission retry route preference is invalid")
	}
	cooldownStatusCodes = strings.TrimSpace(cooldownStatusCodes)
	if cooldownSeconds < 0 || cooldownSeconds > 86400 || len(cooldownStatusCodes) > 512 {
		return fmt.Errorf("submission cooldown policy is invalid")
	}
	if err := retrypolicy.ValidateStatusCodes(cooldownStatusCodes); err != nil {
		return fmt.Errorf("submission cooldown status codes are invalid: %w", err)
	}
	storedStatusCodes := &statusCodes
	changed, err := queries.FreezeExecutionRetryPolicy(ctx, postgresdb.FreezeExecutionRetryPolicyParams{
		TenantID: snapshot.TenantID, JobID: snapshot.ID, RetryEnabled: enabled, RetryLimit: storedLimit, RetryStatusCodes: storedStatusCodes,
		RetryRoutePreference: routePreference, CooldownEnabled: cooldownEnabled, CooldownStatusCodes: cooldownStatusCodes, CooldownSeconds: int32(cooldownSeconds),
	})
	if err != nil {
		return translateExecutionDatabaseError("freeze Job Submit retry policy", err)
	}
	if changed != 1 {
		return execution.ErrStateConflict
	}
	snapshot.RetryPolicyFrozen = true
	snapshot.RetryEnabled = enabled
	snapshot.RetryStatusCodes = statusCodes
	snapshot.RetryRoutePreference = routePreference
	snapshot.CooldownEnabled = cooldownEnabled
	snapshot.CooldownStatusCodes = cooldownStatusCodes
	snapshot.CooldownSeconds = cooldownSeconds
	if limit != nil {
		value := *limit
		snapshot.RetryLimit = &value
	}
	return nil
}

// This is a defensive authorization fence. Normally the last safe failure
// already finalizes in CommitSubmission/CommitReconciliation. It may only
// reject an Attempt whose state proves there is no outstanding Submit.
func finishExhaustedSubmitBudget(ctx context.Context, queries *postgresdb.Queries, plan execution.Plan, authorization execution.SubmitAuthorization) (execution.Plan, error) {
	if plan.Attempt.Status != attempt.StatusCreated && plan.Attempt.Status != attempt.StatusSubmitRetryWait {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err := plan.Attempt.Status.ValidateTransition(attempt.StatusRejected); err != nil {
		return execution.Plan{}, err
	}
	if err := plan.Job.Status.ValidateTransition(job.StatusFinalizing); err != nil {
		return execution.Plan{}, err
	}
	failure, err := json.Marshal(failureDocument{
		Class: provider.FailureInternal, Code: "submission_retry_limit_exhausted",
		Message: "The configured submission retry limit has been reached",
		Retry:   provider.RetryNone, RetrySuppressed: true,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	})
	if err != nil {
		return execution.Plan{}, err
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus: string(attempt.StatusRejected), Failure: failure,
		NextActionAt: timestamptz(authorization.Now), TerminalAt: timestamptz(authorization.Now), UpdatedAt: timestamptz(authorization.Now),
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version), ExpectedStatus: string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("reject exhausted Submit budget", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus: string(job.StatusFinalizing), NextActionAt: timestamptz(authorization.Now), UpdatedAt: timestamptz(authorization.Now),
		TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version), ExpectedStatus: string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("finalize exhausted Submit budget", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: authorization.AttemptEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version, Type: "ATTEMPT_SUBMIT_RETRY_LIMIT_EXHAUSTED", Payload: failure, OccurredAt: timestamptz(authorization.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("record exhausted Submit budget", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: authorization.JobEventID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID,
		JobVersion: jobTransition.Version, Type: "JOB_FINALIZING", OccurredAt: timestamptz(authorization.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("record exhausted Job retry budget", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: authorization.OutboxID, TenantID: plan.Job.TenantID, JobID: plan.Job.ID, JobVersion: uint64(jobTransition.Version),
		SchedulingDomainID: plan.Job.SchedulingDomainID, Priority: plan.Priority, AvailableAt: authorization.Now, CreatedAt: authorization.Now,
	}); err != nil {
		return execution.Plan{}, err
	}
	plan.Job.Status, plan.Job.Version, plan.Job.UpdatedAt = job.StatusFinalizing, uint64(jobTransition.Version), authorization.Now.UTC()
	plan.Attempt.Status, plan.Attempt.Version = attempt.StatusRejected, uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt, plan.Attempt.TerminalAt, plan.Attempt.UpdatedAt = authorization.Now.UTC(), authorization.Now.UTC(), authorization.Now.UTC()
	plan.Action = execution.PlanFinalize
	return plan, nil
}
