package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

// These provider outcome commands persist state transitions and their audit
// evidence atomically. Keep each Job/Attempt transition, event, and outbox
// insertion inside its existing transaction.
func (repository *ExecutionRepository) CommitSubmission(ctx context.Context, commit execution.SubmissionCommit) (execution.SubmissionResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.SubmissionResult{}, fmt.Errorf("invalid submission commit: %w", err)
	}
	nextAttemptStatus, nextJobStatus, releasePermits, err := execution.SubmissionTransition(commit.Submission)
	if err != nil {
		return execution.SubmissionResult{}, err
	}
	if err := commit.Plan.Attempt.Status.ValidateTransition(nextAttemptStatus); err != nil {
		return execution.SubmissionResult{}, err
	}
	if err := commit.Plan.Job.Status.ValidateTransition(nextJobStatus); err != nil {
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
		return execution.SubmissionResult{}, translateExecutionDatabaseError("lock Job for provider outcome", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("load Attempt for provider outcome", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err := applyExecutionRetryBudget(&plan.Job, locked); err != nil {
		return execution.SubmissionResult{}, err
	}
	if (!plan.Job.RetryAllowed(retryFailureStatus(commit.Submission.Failure)) || plan.SubmitBudgetExhausted()) && nextJobStatus == job.StatusRetryWait {
		failure := *commit.Submission.Failure
		failure.RetrySuppressed = true
		commit.Submission.Failure = &failure
		nextAttemptStatus, nextJobStatus = attempt.StatusRejected, job.StatusFinalizing
		commit.NextActionAt = commit.Now
	}
	failure, eventPayload, remoteOperationID, providerRequestID, err := encodeSubmissionEvidence(commit.Submission)
	if err != nil {
		return execution.SubmissionResult{}, err
	}
	terminalAt := pgtype.Timestamptz{}
	if nextAttemptStatus.IsTerminal() {
		terminalAt = timestamptz(commit.Now)
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:        string(nextAttemptStatus),
		RemoteOperationID: remoteOperationID,
		ProviderRequestID: providerRequestID,
		Failure:           failure,
		NextActionAt:      timestamptz(commit.NextActionAt),
		TerminalAt:        terminalAt,
		UpdatedAt:         timestamptz(commit.Now),
		TenantID:          plan.Job.TenantID,
		JobID:             plan.Job.ID,
		AttemptID:         plan.Attempt.ID,
		ExpectedVersion:   int64(plan.Attempt.Version),
		ExpectedStatus:    string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("persist provider outcome", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    timestamptz(commit.NextActionAt),
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version),
		ExpectedStatus:  string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.SubmissionResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("transition Job after provider outcome", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             commit.AttemptEventID,
		TenantID:       plan.Job.TenantID,
		JobID:          plan.Job.ID,
		AttemptID:      plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_" + string(nextAttemptStatus),
		Payload:        eventPayload,
		OccurredAt:     timestamptz(commit.Now),
	}); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("insert provider outcome Attempt event", err)
	}
	healthRecord, observed, err := providerhealth.RecordFromSubmission(
		commit.AttemptEventID,
		plan.Job.TenantID,
		plan.Job.ID,
		plan.Attempt.ID,
		plan.Attempt.Route.ChannelID,
		plan.Attempt.Route.CredentialID,
		plan.Job.CooldownEnabled,
		plan.Job.CooldownStatusCodes,
		plan.Job.CooldownSeconds,
		commit.Submission,
		commit.Now,
	)
	if err != nil {
		return execution.SubmissionResult{}, fmt.Errorf("derive Provider Health Observation: %w", err)
	}
	if observed {
		if err := insertProviderHealthObservation(ctx, queries, healthRecord); err != nil {
			return execution.SubmissionResult{}, err
		}
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         commit.JobEventID,
		TenantID:   plan.Job.TenantID,
		JobID:      plan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_" + string(nextJobStatus),
		OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("insert provider outcome Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 commit.OutboxID,
		TenantID:           plan.Job.TenantID,
		JobID:              plan.Job.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: plan.Job.SchedulingDomainID,
		Priority:           plan.Priority,
		AvailableAt:        commit.NextActionAt,
		CreatedAt:          commit.Now,
	}); err != nil {
		return execution.SubmissionResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.SubmissionResult{}, translateExecutionDatabaseError("commit provider outcome", err)
	}
	plan.Job.Status = nextJobStatus
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = nextAttemptStatus
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt = commit.NextActionAt.UTC()
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	if commit.Submission.Failure != nil {
		plan.Attempt.Failure = cloneExecutionFailure(commit.Submission.Failure)
		plan.Attempt.FailureRetry = commit.Submission.Failure.Retry
	}
	if remoteOperationID != nil {
		plan.Attempt.RemoteOperationID = *remoteOperationID
	}
	if providerRequestID != nil {
		plan.Attempt.ProviderRequestID = *providerRequestID
	}
	if nextAttemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now.UTC()
	}
	nextAction, err := execution.PlanActionFor(nextJobStatus, nextAttemptStatus)
	if err != nil {
		return execution.SubmissionResult{}, err
	}
	plan.Action = nextAction
	return execution.SubmissionResult{
		Plan:           plan,
		ReleasePermits: releasePermits,
		NextActionAt:   commit.NextActionAt.UTC(),
	}, nil
}

func (repository *ExecutionRepository) CommitPoll(ctx context.Context, commit execution.PollCommit) (execution.PollCommitResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.PollCommitResult{}, fmt.Errorf("invalid Poll commit: %w", err)
	}
	nextAttemptStatus, nextJobStatus, releasePermits, err := execution.PollTransition(commit.Poll)
	if err != nil {
		return execution.PollCommitResult{}, err
	}
	if nextAttemptStatus != commit.Plan.Attempt.Status {
		if err := commit.Plan.Attempt.Status.ValidateTransition(nextAttemptStatus); err != nil {
			return execution.PollCommitResult{}, err
		}
	}
	if nextJobStatus != commit.Plan.Job.Status {
		if err := commit.Plan.Job.Status.ValidateTransition(nextJobStatus); err != nil {
			return execution.PollCommitResult{}, err
		}
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.PollCommitResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(commit.Plan)
	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("lock Job for provider Poll outcome", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("load Attempt for provider Poll outcome", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}

	failure, eventPayload, err := encodePollEvidence(commit.Poll)
	if err != nil {
		return execution.PollCommitResult{}, err
	}
	terminalAt := pgtype.Timestamptz{}
	if nextAttemptStatus.IsTerminal() {
		terminalAt = timestamptz(commit.Now)
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(nextAttemptStatus),
		Failure:         failure,
		NextActionAt:    timestamptz(commit.NextActionAt),
		TerminalAt:      terminalAt,
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		AttemptID:       plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version),
		ExpectedStatus:  string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("persist provider Poll outcome", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    timestamptz(commit.NextActionAt),
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version),
		ExpectedStatus:  string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.PollCommitResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("transition Job after provider Poll outcome", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             commit.AttemptEventID,
		TenantID:       plan.Job.TenantID,
		JobID:          plan.Job.ID,
		AttemptID:      plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           pollAttemptEventType(commit.Poll),
		Payload:        eventPayload,
		OccurredAt:     timestamptz(commit.Now),
	}); err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("insert provider Poll Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         commit.JobEventID,
		TenantID:   plan.Job.TenantID,
		JobID:      plan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_" + string(nextJobStatus),
		OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("insert provider Poll Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 commit.OutboxID,
		TenantID:           plan.Job.TenantID,
		JobID:              plan.Job.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: plan.Job.SchedulingDomainID,
		Priority:           plan.Priority,
		AvailableAt:        commit.NextActionAt,
		CreatedAt:          commit.Now,
	}); err != nil {
		return execution.PollCommitResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.PollCommitResult{}, translateExecutionDatabaseError("commit provider Poll outcome", err)
	}

	plan.Job.Status = nextJobStatus
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = nextAttemptStatus
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt = commit.NextActionAt.UTC()
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	if commit.Poll.Failure != nil {
		plan.Attempt.Failure = cloneExecutionFailure(commit.Poll.Failure)
		plan.Attempt.FailureRetry = commit.Poll.Failure.Retry
	}
	if nextAttemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now.UTC()
	}
	nextAction, err := execution.PlanActionFor(nextJobStatus, nextAttemptStatus)
	if err != nil {
		return execution.PollCommitResult{}, err
	}
	plan.Action = nextAction
	return execution.PollCommitResult{
		Plan:           plan,
		ReleasePermits: releasePermits,
		NextActionAt:   commit.NextActionAt.UTC(),
	}, nil
}

func (repository *ExecutionRepository) CommitCancellation(
	ctx context.Context,
	commit execution.CancellationCommit,
) (execution.CancellationResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.CancellationResult{}, fmt.Errorf("invalid cancellation commit: %w", err)
	}
	nextAttemptStatus, nextJobStatus, releasePermits, err := execution.CancellationTransition(commit.Cancellation)
	if err != nil {
		return execution.CancellationResult{}, err
	}
	if nextAttemptStatus != commit.Plan.Attempt.Status {
		if err := commit.Plan.Attempt.Status.ValidateTransition(nextAttemptStatus); err != nil {
			return execution.CancellationResult{}, err
		}
	}
	if nextJobStatus != commit.Plan.Job.Status {
		if err := commit.Plan.Job.Status.ValidateTransition(nextJobStatus); err != nil {
			return execution.CancellationResult{}, err
		}
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.CancellationResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(commit.Plan)
	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("lock Job for provider cancellation outcome", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status || !locked.CancelRequested {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("load Attempt for provider cancellation outcome", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status ||
		stringValue(storedAttempt.RemoteOperationID) != plan.Attempt.RemoteOperationID {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}

	cancellation, eventPayload, err := encodeCancellationEvidence(commit.Cancellation, commit.Now)
	if err != nil {
		return execution.CancellationResult{}, err
	}
	terminalAt := pgtype.Timestamptz{}
	if nextAttemptStatus.IsTerminal() {
		terminalAt = timestamptz(commit.Now)
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(nextAttemptStatus),
		Cancellation:    cancellation,
		NextActionAt:    timestamptz(commit.NextActionAt),
		TerminalAt:      terminalAt,
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		AttemptID:       plan.Attempt.ID,
		ExpectedVersion: int64(plan.Attempt.Version),
		ExpectedStatus:  string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("persist provider cancellation outcome", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    timestamptz(commit.NextActionAt),
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version),
		ExpectedStatus:  string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CancellationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("transition Job after provider cancellation outcome", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             commit.AttemptEventID,
		TenantID:       plan.Job.TenantID,
		JobID:          plan.Job.ID,
		AttemptID:      plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_CANCEL_" + strings.ToUpper(string(commit.Cancellation.Disposition)),
		Payload:        eventPayload,
		OccurredAt:     timestamptz(commit.Now),
	}); err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("insert provider cancellation Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         commit.JobEventID,
		TenantID:   plan.Job.TenantID,
		JobID:      plan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_" + string(nextJobStatus),
		OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("insert provider cancellation Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 commit.OutboxID,
		TenantID:           plan.Job.TenantID,
		JobID:              plan.Job.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: plan.Job.SchedulingDomainID,
		Priority:           plan.Priority,
		AvailableAt:        commit.NextActionAt,
		CreatedAt:          commit.Now,
	}); err != nil {
		return execution.CancellationResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.CancellationResult{}, translateExecutionDatabaseError("commit provider cancellation outcome", err)
	}

	plan.Job.Status = nextJobStatus
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = nextAttemptStatus
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.NextActionAt = commit.NextActionAt.UTC()
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	if nextAttemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now.UTC()
	}
	plan.Action, err = execution.PlanActionFor(nextJobStatus, nextAttemptStatus)
	if err != nil {
		return execution.CancellationResult{}, err
	}
	return execution.CancellationResult{
		Plan:           plan,
		ReleasePermits: releasePermits,
		NextActionAt:   commit.NextActionAt.UTC(),
	}, nil
}

func (repository *ExecutionRepository) CommitReconciliation(
	ctx context.Context,
	commit execution.ReconciliationCommit,
) (execution.ReconciliationResult, error) {
	if err := commit.Validate(); err != nil {
		return execution.ReconciliationResult{}, fmt.Errorf("invalid reconciliation commit: %w", err)
	}
	nextAttemptStatus, nextJobStatus, releasePermits, err := execution.ReconciliationTransition(commit.Plan, commit.Reconciliation)
	if err != nil {
		return execution.ReconciliationResult{}, err
	}
	if nextAttemptStatus != commit.Plan.Attempt.Status {
		if err := commit.Plan.Attempt.Status.ValidateTransition(nextAttemptStatus); err != nil {
			return execution.ReconciliationResult{}, err
		}
	}
	if nextJobStatus != commit.Plan.Job.Status {
		if err := commit.Plan.Job.Status.ValidateTransition(nextJobStatus); err != nil {
			return execution.ReconciliationResult{}, err
		}
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.ReconciliationResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	plan := cloneExecutionPlan(commit.Plan)
	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: plan.Job.TenantID,
		JobID:    plan.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("lock Job for provider reconciliation", err)
	}
	if uint64(locked.Version) != plan.Job.Version || job.Status(locked.Status) != plan.Job.Status ||
		locked.CancelRequested != plan.Job.CancelRequested {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}
	storedAttempt, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("load Attempt for provider reconciliation", err)
	}
	if uint64(storedAttempt.Version) != plan.Attempt.Version || attempt.Status(storedAttempt.Status) != plan.Attempt.Status ||
		stringValue(storedAttempt.RemoteOperationID) != plan.Attempt.RemoteOperationID ||
		stringValue(storedAttempt.ProviderRequestID) != plan.Attempt.ProviderRequestID {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}

	if err := applyExecutionRetryBudget(&plan.Job, locked); err != nil {
		return execution.ReconciliationResult{}, err
	}
	if commit.Reconciliation.Disposition == provider.ReconciliationNotAccepted &&
		(!plan.Job.RetryAllowed(retryFailureStatus(commit.Reconciliation.Failure)) || plan.SubmitBudgetExhausted()) {
		if commit.Reconciliation.Failure != nil {
			failure := *commit.Reconciliation.Failure
			failure.RetrySuppressed = true
			commit.Reconciliation.Failure = &failure
		}
		nextAttemptStatus, nextJobStatus, releasePermits, err = execution.ReconciliationTransition(plan, commit.Reconciliation)
		if err != nil {
			return execution.ReconciliationResult{}, err
		}
		commit.NextActionAt = commit.Now
	}
	failure, eventPayload, remoteOperationID, providerRequestID, err := encodeReconciliationEvidence(commit.Reconciliation)
	if err != nil {
		return execution.ReconciliationResult{}, err
	}
	terminalAt := pgtype.Timestamptz{}
	if nextAttemptStatus.IsTerminal() {
		terminalAt = timestamptz(commit.Now)
	}
	nextActionAt := pgtype.Timestamptz{}
	if !commit.NextActionAt.IsZero() {
		nextActionAt = timestamptz(commit.NextActionAt)
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:                     string(nextAttemptStatus),
		RemoteOperationID:              remoteOperationID,
		ProviderRequestID:              providerRequestID,
		Failure:                        failure,
		ReconciliationAttemptIncrement: 1,
		NextActionAt:                   nextActionAt,
		TerminalAt:                     terminalAt,
		UpdatedAt:                      timestamptz(commit.Now),
		TenantID:                       plan.Job.TenantID,
		JobID:                          plan.Job.ID,
		AttemptID:                      plan.Attempt.ID,
		ExpectedVersion:                int64(plan.Attempt.Version),
		ExpectedStatus:                 string(plan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("persist provider reconciliation", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    nextActionAt,
		UpdatedAt:       timestamptz(commit.Now),
		TenantID:        plan.Job.TenantID,
		JobID:           plan.Job.ID,
		ExpectedVersion: int64(plan.Job.Version),
		ExpectedStatus:  string(plan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ReconciliationResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("transition Job after provider reconciliation", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             commit.AttemptEventID,
		TenantID:       plan.Job.TenantID,
		JobID:          plan.Job.ID,
		AttemptID:      plan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_RECONCILIATION_" + strings.ToUpper(string(commit.Reconciliation.Disposition)),
		Payload:        eventPayload,
		OccurredAt:     timestamptz(commit.Now),
	}); err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("insert provider reconciliation Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         commit.JobEventID,
		TenantID:   plan.Job.TenantID,
		JobID:      plan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_" + string(nextJobStatus),
		OccurredAt: timestamptz(commit.Now),
	}); err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("insert provider reconciliation Job event", err)
	}
	if commit.Reconciliation.Disposition != provider.ReconciliationReviewRequired {
		if err := insertExecutionOutbox(ctx, queries, executionOutbox{
			ID:                 commit.OutboxID,
			TenantID:           plan.Job.TenantID,
			JobID:              plan.Job.ID,
			JobVersion:         uint64(jobTransition.Version),
			SchedulingDomainID: plan.Job.SchedulingDomainID,
			Priority:           plan.Priority,
			AvailableAt:        commit.NextActionAt,
			CreatedAt:          commit.Now,
		}); err != nil {
			return execution.ReconciliationResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.ReconciliationResult{}, translateExecutionDatabaseError("commit provider reconciliation", err)
	}

	plan.Job.Status = nextJobStatus
	plan.Job.Version = uint64(jobTransition.Version)
	plan.Job.UpdatedAt = commit.Now.UTC()
	plan.Attempt.Status = nextAttemptStatus
	plan.Attempt.Version = uint64(attemptTransition.Version)
	plan.Attempt.ReconciliationAttempts = int(attemptTransition.ReconciliationAttemptCount)
	plan.Attempt.RemoteOperationID = stringValue(attemptTransition.RemoteOperationID)
	plan.Attempt.ProviderRequestID = stringValue(attemptTransition.ProviderRequestID)
	plan.Attempt.NextActionAt = timeValue(attemptTransition.NextActionAt)
	plan.Attempt.UpdatedAt = commit.Now.UTC()
	if commit.Reconciliation.Failure != nil {
		plan.Attempt.Failure = cloneExecutionFailure(commit.Reconciliation.Failure)
		plan.Attempt.FailureRetry = commit.Reconciliation.Failure.Retry
	}
	if nextAttemptStatus.IsTerminal() {
		plan.Attempt.TerminalAt = commit.Now.UTC()
	}
	plan.Action, err = execution.PlanActionFor(nextJobStatus, nextAttemptStatus)
	if err != nil {
		return execution.ReconciliationResult{}, err
	}
	return execution.ReconciliationResult{
		Plan:           plan,
		ReleasePermits: releasePermits,
		NextActionAt:   timeValue(attemptTransition.NextActionAt),
	}, nil
}
