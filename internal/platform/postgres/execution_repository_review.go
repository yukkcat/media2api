package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// ResumeProviderReview owns the durable transition out of a provider review.
// Keep the Job/Attempt locks, state transitions, audit events, and outbox insert
// in one transaction so a review can never be resumed halfway.
func (repository *ExecutionRepository) ResumeProviderReview(
	ctx context.Context,
	request execution.ProviderReviewResume,
) (execution.ProviderReviewResumeResult, error) {
	if err := request.Validate(); err != nil {
		return execution.ProviderReviewResumeResult{}, fmt.Errorf("invalid Provider Review resume: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.ProviderReviewResumeResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	locked, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: request.TenantID,
		JobID:    request.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ProviderReviewResumeResult{}, execution.ErrProviderReviewNotRequired
	}
	if err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("lock Job for Provider Review resume", err)
	}
	if job.Status(locked.Status) != job.StatusReviewRequired {
		return execution.ProviderReviewResumeResult{}, execution.ErrProviderReviewNotRequired
	}
	storedAttempt, err := queries.GetLatestExecutionAttempt(ctx, postgresdb.GetLatestExecutionAttemptParams{
		TenantID: request.TenantID,
		JobID:    request.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ProviderReviewResumeResult{}, execution.ErrProviderReviewNotRequired
	}
	if err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("load Attempt for Provider Review resume", err)
	}
	if attempt.Status(storedAttempt.Status) != attempt.StatusReviewRequired {
		return execution.ProviderReviewResumeResult{}, execution.ErrProviderReviewNotRequired
	}

	nextJobStatus := job.StatusReconciling
	nextAttemptStatus := attempt.StatusAmbiguous
	if locked.CancelRequested {
		nextJobStatus = job.StatusCancelRequested
		nextAttemptStatus = attempt.StatusCancelRequested
	}
	if err := job.Status(locked.Status).ValidateTransition(nextJobStatus); err != nil {
		return execution.ProviderReviewResumeResult{}, err
	}
	if err := attempt.Status(storedAttempt.Status).ValidateTransition(nextAttemptStatus); err != nil {
		return execution.ProviderReviewResumeResult{}, err
	}

	now := request.Now.UTC()
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(nextAttemptStatus),
		NextActionAt:    timestamptz(now),
		UpdatedAt:       timestamptz(now),
		TenantID:        request.TenantID,
		JobID:           request.JobID,
		AttemptID:       storedAttempt.ID,
		ExpectedVersion: storedAttempt.Version,
		ExpectedStatus:  storedAttempt.Status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ProviderReviewResumeResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("resume Provider Review Attempt", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    timestamptz(now),
		UpdatedAt:       timestamptz(now),
		TenantID:        request.TenantID,
		JobID:           request.JobID,
		ExpectedVersion: locked.Version,
		ExpectedStatus:  locked.Status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ProviderReviewResumeResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("resume Provider Review Job", err)
	}

	auditPayload, err := json.Marshal(map[string]string{
		"actor":  request.Actor,
		"reason": request.Reason,
	})
	if err != nil {
		return execution.ProviderReviewResumeResult{}, fmt.Errorf("encode Provider Review audit evidence: %w", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             request.AttemptEventID,
		TenantID:       request.TenantID,
		JobID:          request.JobID,
		AttemptID:      storedAttempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_PROVIDER_REVIEW_RESUMED",
		Payload:        auditPayload,
		OccurredAt:     timestamptz(now),
	}); err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("insert Provider Review Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         request.JobEventID,
		TenantID:   request.TenantID,
		JobID:      request.JobID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_PROVIDER_REVIEW_RESUMED",
		Payload:    auditPayload,
		OccurredAt: timestamptz(now),
	}); err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("insert Provider Review Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 request.OutboxID,
		TenantID:           request.TenantID,
		JobID:              request.JobID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: locked.SchedulingDomainID,
		Priority:           request.Priority,
		AvailableAt:        now,
		CreatedAt:          now,
	}); err != nil {
		return execution.ProviderReviewResumeResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.ProviderReviewResumeResult{}, translateExecutionDatabaseError("commit Provider Review resume", err)
	}
	return execution.ProviderReviewResumeResult{
		JobID:           request.JobID,
		AttemptID:       storedAttempt.ID,
		JobStatus:       nextJobStatus,
		AttemptStatus:   nextAttemptStatus,
		JobVersion:      uint64(jobTransition.Version),
		AttemptVersion:  uint64(attemptTransition.Version),
		CancelRequested: locked.CancelRequested,
		ResumedAt:       now,
	}, nil
}
