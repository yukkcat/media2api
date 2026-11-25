package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/finalizationrepair"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const (
	defaultFinalizationRepairLockTimeout      = 2 * time.Second
	defaultFinalizationRepairStatementTimeout = 10 * time.Second
	maxFinalizationRepairErrorMessage         = 2048
)

// FinalizationRepairRepository persists repair tasks and performs the recovery
// decision under one PostgreSQL transaction. Redis and providers are
// intentionally outside this boundary: the only durable side effect is a
// rebuildable EXECUTE Outbox projection for the already-terminal Attempt.
type FinalizationRepairRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

type FinalizationRepairRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

func NewFinalizationRepairRepository(
	pool *pgxpool.Pool,
	config FinalizationRepairRepositoryConfig,
) (*FinalizationRepairRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = defaultFinalizationRepairLockTimeout
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = defaultFinalizationRepairStatementTimeout
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Finalization Repair timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL Finalization Repair lock timeout cannot exceed statement timeout")
	}
	return &FinalizationRepairRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *FinalizationRepairRepository) Discover(
	ctx context.Context,
	request finalizationrepair.DiscoverRequest,
) ([]finalizationrepair.Candidate, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Finalization Repair discovery request: %w", err)
	}
	rows, err := repository.queries.DiscoverFinalizationRepairCandidates(ctx, postgresdb.DiscoverFinalizationRepairCandidatesParams{
		EligibleBefore: timestamptz(request.EligibleBefore),
		LimitCount:     int32(request.Limit),
	})
	if err != nil {
		return nil, translateFinalizationRepairDatabaseError("discover Finalization Repair candidates", err)
	}
	candidates := make([]finalizationrepair.Candidate, len(rows))
	for index, row := range rows {
		if row.JobVersion < 1 || row.AttemptVersion < 1 {
			return nil, fmt.Errorf("discovered Finalization Repair candidate %d has an invalid version", index)
		}
		candidate := finalizationrepair.Candidate{
			TenantID:       row.TenantID,
			JobID:          row.JobID,
			AttemptID:      row.AttemptID,
			JobVersion:     uint64(row.JobVersion),
			AttemptVersion: uint64(row.AttemptVersion),
			Reason:         row.Reason,
		}
		if err := candidate.Validate(); err != nil {
			return nil, fmt.Errorf("decode Finalization Repair candidate %d: %w", index, err)
		}
		candidates[index] = candidate
	}
	return candidates, nil
}

func (repository *FinalizationRepairRepository) Enqueue(
	ctx context.Context,
	tasks []finalizationrepair.Task,
) error {
	if len(tasks) == 0 {
		return nil
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	seenIDs := make(map[string]struct{}, len(tasks))
	seenJobs := make(map[string]struct{}, len(tasks))
	for index, task := range tasks {
		if err := task.Validate(); err != nil {
			return fmt.Errorf("invalid Finalization Repair task %d: %w", index, err)
		}
		if task.Status != finalizationrepair.TaskStatusPending || task.AttemptCount != 0 ||
			task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() {
			return fmt.Errorf("Finalization Repair task %s is not a new pending task", task.ID)
		}
		if _, exists := seenIDs[task.ID]; exists {
			return fmt.Errorf("duplicate Finalization Repair task ID %q", task.ID)
		}
		jobKey := task.TenantID + "\x00" + task.JobID
		if _, exists := seenJobs[jobKey]; exists {
			return fmt.Errorf("duplicate Finalization Repair task Job %q", task.JobID)
		}
		seenIDs[task.ID] = struct{}{}
		seenJobs[jobKey] = struct{}{}
		if _, err := queries.InsertFinalizationRepairTask(ctx, postgresdb.InsertFinalizationRepairTaskParams{
			ID:             task.ID,
			TenantID:       task.TenantID,
			JobID:          task.JobID,
			AttemptID:      task.AttemptID,
			JobVersion:     int64(task.JobVersion),
			AttemptVersion: int64(task.AttemptVersion),
			Reason:         task.Reason,
			NextAttemptAt:  timestamptz(task.NextAttemptAt),
			CreatedAt:      timestamptz(task.CreatedAt),
			UpdatedAt:      timestamptz(task.UpdatedAt),
		}); err != nil {
			return translateFinalizationRepairDatabaseError("enqueue Finalization Repair task", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return translateFinalizationRepairDatabaseError("commit Finalization Repair enqueue", err)
	}
	return nil
}

func (repository *FinalizationRepairRepository) Claim(
	ctx context.Context,
	request finalizationrepair.ClaimRequest,
) ([]finalizationrepair.Task, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Finalization Repair claim request: %w", err)
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimFinalizationRepairTasks(ctx, postgresdb.ClaimFinalizationRepairTasksParams{
		LeaseOwner:        &owner,
		LeaseMilliseconds: request.Lease.Milliseconds(),
		BatchSize:         int32(request.BatchSize),
	})
	if err != nil {
		return nil, translateFinalizationRepairDatabaseError("claim Finalization Repair tasks", err)
	}
	tasks := make([]finalizationrepair.Task, len(rows))
	for index, row := range rows {
		task, err := decodeFinalizationRepairTask(row)
		if err != nil {
			return nil, fmt.Errorf("decode claimed Finalization Repair task %d: %w", index, err)
		}
		if task.Status != finalizationrepair.TaskStatusRepairing || task.LeaseOwner != request.Owner || task.LeaseExpiresAt.IsZero() {
			return nil, fmt.Errorf("claimed Finalization Repair task %s has an invalid lease", task.ID)
		}
		tasks[index] = task
	}
	return tasks, nil
}

func (repository *FinalizationRepairRepository) Repair(
	ctx context.Context,
	request finalizationrepair.RepairRequest,
) (finalizationrepair.RepairOutcome, error) {
	if err := request.Validate(); err != nil {
		return "", fmt.Errorf("invalid Finalization Repair request: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	stored, err := repository.lockOwnedTask(ctx, queries, request.Task.TenantID, request.Task.ID, request.Owner)
	if err != nil {
		return "", err
	}
	if !sameFinalizationRepairClaim(stored, request.Task) {
		return "", finalizationrepair.ErrLeaseLost
	}
	now := request.Now.UTC()
	if now.Before(stored.CreatedAt) {
		now = stored.CreatedAt
	}

	jobRow, err := queries.LockFinalizationRepairJob(ctx, postgresdb.LockFinalizationRepairJobParams{
		TenantID: stored.TenantID,
		JobID:    stored.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "job_missing", "the referenced Job no longer exists")
	}
	if err != nil {
		return "", translateFinalizationRepairDatabaseError("lock Finalization Repair Job", err)
	}
	jobStatus := job.Status(jobRow.Status)
	if jobStatus.IsTerminal() {
		if !jobRow.TerminalAt.Valid {
			return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "job_terminal_time_missing", "the Job is terminal but has no terminal timestamp")
		}
		return repository.finishCompleted(ctx, tx, queries, stored, request.Owner, now)
	}
	if jobStatus != job.StatusFinalizing || jobRow.TerminalAt.Valid {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "job_state_changed", fmt.Sprintf("Job is %s instead of FINALIZING", jobRow.Status))
	}
	if jobRow.Version < 1 || uint64(jobRow.Version) != stored.JobVersion {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "job_version_changed", fmt.Sprintf("frozen Job version %d does not match current version %d", stored.JobVersion, jobRow.Version))
	}
	if _, err := scheduling.ParseDomain(jobRow.SchedulingDomainID); err != nil {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "scheduling_domain_invalid", "the Job scheduling domain is invalid")
	}

	attemptRow, err := queries.LockFinalizationRepairAttempt(ctx, postgresdb.LockFinalizationRepairAttemptParams{
		TenantID:  stored.TenantID,
		JobID:     stored.JobID,
		AttemptID: stored.AttemptID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "attempt_missing", "the referenced Attempt no longer exists")
	}
	if err != nil {
		return "", translateFinalizationRepairDatabaseError("lock Finalization Repair Attempt", err)
	}
	if attemptRow.Version < 1 || uint64(attemptRow.Version) != stored.AttemptVersion {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "attempt_version_changed", fmt.Sprintf("frozen Attempt version %d does not match current version %d", stored.AttemptVersion, attemptRow.Version))
	}
	if !attempt.Status(attemptRow.Status).IsTerminal() || !attemptRow.TerminalAt.Valid {
		return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "attempt_not_terminal", fmt.Sprintf("Attempt is %s without terminal evidence", attemptRow.Status))
	}

	rows, err := queries.ListFinalizationRepairExecuteOutboxes(ctx, postgresdb.ListFinalizationRepairExecuteOutboxesParams{
		TenantID: stored.TenantID,
		JobID:    stored.JobID,
	})
	if err != nil {
		return "", translateFinalizationRepairDatabaseError("lock Finalization Repair EXECUTE Outboxes", err)
	}
	var current *postgresdb.ListFinalizationRepairExecuteOutboxesRow
	for index := range rows {
		row := &rows[index]
		if row.AggregateVersion < 1 {
			return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "outbox_version_invalid", "an EXECUTE Outbox has an invalid aggregate version")
		}
		if row.AggregateVersion > int64(stored.JobVersion) {
			return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "outbox_version_ahead", "an EXECUTE Outbox belongs to a later Job version")
		}
		if row.AggregateVersion == int64(stored.JobVersion) {
			if current != nil {
				return repository.finishReview(ctx, tx, queries, stored, request.Owner, now, "duplicate_execute_outbox", "multiple EXECUTE Outboxes exist for the current Job version")
			}
			current = row
		}
	}

	priority := finalizationRepairPriority(rows, stored.TenantID, stored.JobID)
	if current != nil && current.Status == "DELIVERING" {
		active, err := queries.FinalizationRepairOutboxLeaseActive(ctx, postgresdb.FinalizationRepairOutboxLeaseActiveParams{
			TenantID:         stored.TenantID,
			ID:               current.ID,
			JobID:            stored.JobID,
			AggregateVersion: current.AggregateVersion,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", translateFinalizationRepairDatabaseError("check Finalization Repair Outbox lease", err)
		}
		if err == nil && active != nil && *active {
			return finalizationrepair.RepairOutcomeDeferred, nil
		}
	}

	if current != nil {
		outbox := executionOutbox{
			ID:                 current.ID,
			TenantID:           stored.TenantID,
			JobID:              stored.JobID,
			JobVersion:         stored.JobVersion,
			SchedulingDomainID: jobRow.SchedulingDomainID,
			Priority:           priority,
			AvailableAt:        now,
			CreatedAt:          now,
		}
		payload, err := encodeExecutionOutboxPayload(outbox)
		if err != nil {
			return "", err
		}
		affected, err := queries.ResetFinalizationRepairOutbox(ctx, postgresdb.ResetFinalizationRepairOutboxParams{
			SchedulingDomainID: outbox.SchedulingDomainID,
			Payload:            payload,
			Now:                timestamptz(now),
			TenantID:           stored.TenantID,
			ID:                 current.ID,
			JobID:              stored.JobID,
			AggregateVersion:   current.AggregateVersion,
		})
		if err != nil {
			return "", translateFinalizationRepairDatabaseError("reset Finalization Repair EXECUTE Outbox", err)
		}
		if affected != 1 {
			return "", finalizationrepair.ErrLeaseLost
		}
	} else {
		outbox := executionOutbox{
			ID:                 request.OutboxID,
			TenantID:           stored.TenantID,
			JobID:              stored.JobID,
			JobVersion:         stored.JobVersion,
			SchedulingDomainID: jobRow.SchedulingDomainID,
			Priority:           priority,
			AvailableAt:        now,
			CreatedAt:          now,
		}
		payload, err := encodeExecutionOutboxPayload(outbox)
		if err != nil {
			return "", err
		}
		affected, err := queries.InsertFinalizationRepairOutbox(ctx, postgresdb.InsertFinalizationRepairOutboxParams{
			ID:                 outbox.ID,
			TenantID:           outbox.TenantID,
			JobID:              outbox.JobID,
			AggregateVersion:   int64(outbox.JobVersion),
			SchedulingDomainID: outbox.SchedulingDomainID,
			Payload:            payload,
			AvailableAt:        timestamptz(outbox.AvailableAt),
			NextAttemptAt:      timestamptz(outbox.AvailableAt),
			CreatedAt:          timestamptz(outbox.CreatedAt),
			UpdatedAt:          timestamptz(outbox.CreatedAt),
		})
		if err != nil {
			return "", translateFinalizationRepairDatabaseError("insert Finalization Repair EXECUTE Outbox", err)
		}
		if affected == 0 {
			// A concurrent producer won the unique version key. Re-read on the
			// next cycle instead of guessing whether its payload is safe.
			return finalizationrepair.RepairOutcomeDeferred, nil
		}
		if affected != 1 {
			return "", fmt.Errorf("insert Finalization Repair EXECUTE Outbox affected %d rows", affected)
		}
	}

	return repository.finishCompleted(ctx, tx, queries, stored, request.Owner, now)
}

func (repository *FinalizationRepairRepository) Retry(
	ctx context.Context,
	request finalizationrepair.RetryRequest,
) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Finalization Repair retry request: %w", err)
	}
	owner := request.Owner
	code := request.ErrorCode
	message := request.ErrorMessage
	affected, err := repository.queries.RetryFinalizationRepairTask(ctx, postgresdb.RetryFinalizationRepairTaskParams{
		RetryMilliseconds: request.RetryAfter.Milliseconds(),
		ErrorCode:         &code,
		ErrorMessage:      finalizationRepairStringPointer(message),
		TenantID:          request.TenantID,
		ID:                request.TaskID,
		LeaseOwner:        &owner,
	})
	if err != nil {
		return translateFinalizationRepairDatabaseError("schedule Finalization Repair retry", err)
	}
	if affected != 1 {
		return finalizationrepair.ErrLeaseLost
	}
	return nil
}

func (repository *FinalizationRepairRepository) lockOwnedTask(
	ctx context.Context,
	queries *postgresdb.Queries,
	tenantID string,
	taskID string,
	owner string,
) (finalizationrepair.Task, error) {
	row, err := queries.LockFinalizationRepairTask(ctx, postgresdb.LockFinalizationRepairTaskParams{
		TenantID: tenantID,
		ID:       taskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return finalizationrepair.Task{}, finalizationrepair.ErrLeaseLost
	}
	if err != nil {
		return finalizationrepair.Task{}, translateFinalizationRepairDatabaseError("lock Finalization Repair task", err)
	}
	stored, err := decodeFinalizationRepairTask(row)
	if err != nil {
		return finalizationrepair.Task{}, fmt.Errorf("decode locked Finalization Repair task: %w", err)
	}
	if stored.Status != finalizationrepair.TaskStatusRepairing || stored.LeaseOwner != owner {
		return finalizationrepair.Task{}, finalizationrepair.ErrLeaseLost
	}
	active, err := queries.FinalizationRepairTaskLeaseActive(ctx, postgresdb.FinalizationRepairTaskLeaseActiveParams{
		TenantID: tenantID,
		ID:       taskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return finalizationrepair.Task{}, finalizationrepair.ErrLeaseLost
	}
	if err != nil {
		return finalizationrepair.Task{}, translateFinalizationRepairDatabaseError("check Finalization Repair task lease", err)
	}
	if active == nil || !*active {
		return finalizationrepair.Task{}, finalizationrepair.ErrLeaseLost
	}
	return stored, nil
}

func (repository *FinalizationRepairRepository) finishCompleted(
	ctx context.Context, tx pgx.Tx,
	queries *postgresdb.Queries,
	task finalizationrepair.Task,
	owner string,
	now time.Time,
) (finalizationrepair.RepairOutcome, error) {
	ownerValue := owner
	affected, err := queries.CompleteFinalizationRepairTask(ctx, postgresdb.CompleteFinalizationRepairTaskParams{
		CompletedAt: timestamptz(now),
		UpdatedAt:   timestamptz(now),
		TenantID:    task.TenantID,
		ID:          task.ID,
		LeaseOwner:  &ownerValue,
	})
	if err != nil {
		return "", translateFinalizationRepairDatabaseError("complete Finalization Repair task", err)
	}
	if affected != 1 {
		return "", finalizationrepair.ErrLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return "", translateFinalizationRepairDatabaseError("commit Finalization Repair completion", err)
	}
	return finalizationrepair.RepairOutcomeCompleted, nil
}

func (repository *FinalizationRepairRepository) finishReview(
	ctx context.Context, tx pgx.Tx, queries *postgresdb.Queries,
	task finalizationrepair.Task,
	owner string,
	now time.Time,
	code string,
	message string,
) (finalizationrepair.RepairOutcome, error) {
	if len(code) > 128 {
		code = code[:128]
	}
	if len(message) > maxFinalizationRepairErrorMessage {
		message = message[:maxFinalizationRepairErrorMessage]
	}
	ownerValue := owner
	codeValue := code
	messageValue := message
	affected, err := queries.MarkFinalizationRepairReview(ctx, postgresdb.MarkFinalizationRepairReviewParams{
		ErrorCode:    &codeValue,
		ErrorMessage: &messageValue,
		UpdatedAt:    timestamptz(now),
		TenantID:     task.TenantID,
		ID:           task.ID,
		LeaseOwner:   &ownerValue,
	})
	if err != nil {
		return "", translateFinalizationRepairDatabaseError("mark Finalization Repair task for review", err)
	}
	if affected != 1 {
		return "", finalizationrepair.ErrLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return "", translateFinalizationRepairDatabaseError("commit Finalization Repair review", err)
	}
	return finalizationrepair.RepairOutcomeReviewRequired, nil
}

func (repository *FinalizationRepairRepository) begin(ctx context.Context) (pgx.Tx, *postgresdb.Queries, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateFinalizationRepairDatabaseError("begin Finalization Repair transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateFinalizationRepairDatabaseError("configure Finalization Repair transaction", err)
	}
	return tx, postgresdb.New(tx), nil
}

func decodeFinalizationRepairTask(row postgresdb.FinalizationRepairTask) (finalizationrepair.Task, error) {
	task := finalizationrepair.Task{
		ID:               row.ID,
		TenantID:         row.TenantID,
		JobID:            row.JobID,
		AttemptID:        row.AttemptID,
		JobVersion:       uint64(row.JobVersion),
		AttemptVersion:   uint64(row.AttemptVersion),
		Reason:           row.Reason,
		Status:           row.Status,
		AttemptCount:     int(row.AttemptCount),
		NextAttemptAt:    optionalTimestamptz(row.NextAttemptAt),
		LeaseOwner:       finalizationRepairStringValue(row.LeaseOwner),
		LeaseExpiresAt:   optionalTimestamptz(row.LeaseExpiresAt),
		LastErrorCode:    finalizationRepairStringValue(row.LastErrorCode),
		LastErrorMessage: finalizationRepairStringValue(row.LastErrorMessage),
		CreatedAt:        optionalTimestamptz(row.CreatedAt),
		UpdatedAt:        optionalTimestamptz(row.UpdatedAt),
		CompletedAt:      optionalTimestamptz(row.CompletedAt),
	}
	if row.JobVersion < 1 || row.AttemptVersion < 1 {
		return finalizationrepair.Task{}, fmt.Errorf("Finalization Repair task has a non-positive frozen version")
	}
	if err := task.Validate(); err != nil {
		return finalizationrepair.Task{}, err
	}
	return task, nil
}

func sameFinalizationRepairClaim(left, right finalizationrepair.Task) bool {
	return left.ID == right.ID && left.TenantID == right.TenantID && left.JobID == right.JobID &&
		left.AttemptID == right.AttemptID && left.JobVersion == right.JobVersion &&
		left.AttemptVersion == right.AttemptVersion && left.Reason == right.Reason &&
		left.AttemptCount == right.AttemptCount
}

func finalizationRepairPriority(rows []postgresdb.ListFinalizationRepairExecuteOutboxesRow, tenantID, jobID string) int {
	for index := len(rows) - 1; index >= 0; index-- {
		row := rows[index]
		if row.AggregateVersion < 1 {
			continue
		}
		envelope := scheduling.OutboxEnvelope{
			OutboxID:         row.ID,
			TenantID:         tenantID,
			JobID:            jobID,
			JobVersion:       uint64(row.AggregateVersion),
			SchedulingDomain: row.SchedulingDomainID,
			Action:           scheduling.Action(row.Action),
			Payload:          row.Payload,
			AttemptCount:     int(row.AttemptCount),
		}
		item, err := envelope.WorkItem()
		if err == nil && item.Action == scheduling.ActionExecute {
			return item.Priority
		}
	}
	return scheduling.MinimumPriority
}

func finalizationRepairStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func finalizationRepairStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func translateFinalizationRepairDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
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

var _ finalizationrepair.Repository = (*FinalizationRepairRepository)(nil)
