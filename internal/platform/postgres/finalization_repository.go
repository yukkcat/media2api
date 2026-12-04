package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

type durableCompletionDocument struct {
	Result *media.Result `json:"result"`
}

// Finalize commits the terminal Job and completion events in one transaction.
// A replay after a commit is a read; it cannot duplicate a terminal event.
func (repository *ExecutionRepository) Finalize(ctx context.Context, request execution.FinalizeRequest) (execution.FinalizeResult, error) {
	if err := request.Validate(); err != nil {
		return execution.FinalizeResult{}, fmt.Errorf("invalid finalization request: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.FinalizeResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var version int64
	var status, clientKeyID string
	var cancelRequested bool
	err = tx.QueryRow(ctx, `SELECT version, status, client_key_id, cancel_requested FROM jobs
        WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, request.Plan.Job.TenantID, request.Plan.Job.ID).
		Scan(&version, &status, &clientKeyID, &cancelRequested)
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("lock finalization Job", err)
	}
	if clientKeyID != request.Plan.Job.ClientKeyID {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}

	var attemptVersion int64
	var attemptStatus, protocol string
	var completion []byte
	var localImageTotal, localImageIndex int
	err = tx.QueryRow(ctx, `SELECT version, status, protocol, completion,
        COALESCE((processing_policy_snapshot->'media'->>'local_image_total')::integer, 0),
        COALESCE((processing_policy_snapshot->'media'->>'local_image_index')::integer, 0) FROM attempts
        WHERE tenant_id = $1 AND job_id = $2 AND id = $3 FOR UPDATE`, request.Plan.Job.TenantID, request.Plan.Job.ID, request.Plan.Attempt.ID).
		Scan(&attemptVersion, &attemptStatus, &protocol, &completion, &localImageTotal, &localImageIndex)
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("lock finalization Attempt", err)
	}
	if !attempt.Status(attemptStatus).IsTerminal() {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}
	finalStatus := finalJobStatusFor(attemptStatus)
	if cancelRequested && finalStatus == job.StatusSucceeded && localImageIndex > 0 && completionFinalImages(completion) < localImageTotal {
		finalStatus = job.StatusCanceled
	}
	if job.Status(status).IsTerminal() {
		if job.Status(status) != finalStatus {
			return execution.FinalizeResult{}, execution.ErrStateConflict
		}
		return execution.FinalizeResult{JobStatus: finalStatus}, nil
	}
	if version != int64(request.Plan.Job.Version) || status != string(request.Plan.Job.Status) ||
		attemptVersion != int64(request.Plan.Attempt.Version) || attemptStatus != string(request.Plan.Attempt.Status) {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}
	if finalStatus == job.StatusSucceeded {
		if err := validateDurableCompletion(completion, protocol); err != nil {
			return execution.FinalizeResult{}, err
		}
	}
	if err := job.Status(status).ValidateTransition(finalStatus); err != nil {
		return execution.FinalizeResult{}, err
	}
	if localImageTotal > 1 {
		if err := extendLocalImageOutputLifetime(ctx, tx, request.Plan.Job.TenantID, request.Plan.Job.ID, request.Now); err != nil {
			return execution.FinalizeResult{}, err
		}
	}
	transition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus: string(finalStatus), NextActionAt: pgtype.Timestamptz{},
		TerminalAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
		TenantID: request.Plan.Job.TenantID, JobID: request.Plan.Job.ID,
		ExpectedVersion: version, ExpectedStatus: status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.FinalizeResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("finalize Job", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: request.JobEventID, TenantID: request.Plan.Job.TenantID, JobID: request.Plan.Job.ID,
		JobVersion: transition.Version, Type: "JOB_" + string(finalStatus), OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("insert final Job event", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: request.AttemptEventID, TenantID: request.Plan.Job.TenantID, JobID: request.Plan.Job.ID,
		AttemptID: request.Plan.Attempt.ID, AttemptVersion: attemptVersion,
		Type: "ATTEMPT_FINALIZED", Payload: []byte(`{}`), OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("insert final Attempt event", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.FinalizeResult{}, translateExecutionDatabaseError("commit finalization", err)
	}
	return execution.FinalizeResult{JobStatus: finalStatus}, nil
}

func validateDurableCompletion(payload []byte, protocol string) error {
	var document durableCompletionDocument
	if len(payload) == 0 {
		return fmt.Errorf("successful Attempt has no durable Completion")
	}
	if err := json.Unmarshal(payload, &document); err != nil {
		return fmt.Errorf("decode durable Completion: %w", err)
	}
	if document.Result == nil {
		return fmt.Errorf("successful Attempt has no durable result")
	}
	delivered := len(document.Result.Artifacts)
	if native := document.Result.NativeResponse; native != nil {
		if err := native.Validate(delivered); err != nil {
			return fmt.Errorf("native completion: %w", err)
		}
		if native.Protocol != protocol {
			return fmt.Errorf("native completion protocol differs from frozen Attempt")
		}
		if native.VariableImageOutputs() {
			if _, err := native.FinalImageCount(delivered); err != nil {
				return fmt.Errorf("native final images: %w", err)
			}
			return nil
		}
	}
	if delivered == 0 {
		return fmt.Errorf("successful Attempt has no delivered Artifacts")
	}
	return nil
}

func finalJobStatusFor(status string) job.Status {
	switch attempt.Status(status) {
	case attempt.StatusSucceeded:
		return job.StatusSucceeded
	case attempt.StatusCanceled:
		return job.StatusCanceled
	default:
		return job.StatusFailed
	}
}
