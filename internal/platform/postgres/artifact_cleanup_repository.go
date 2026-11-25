package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/artifactcleanup"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

const (
	defaultArtifactCleanupLockTimeout      = 2 * time.Second
	defaultArtifactCleanupStatementTimeout = 10 * time.Second
	maxArtifactCleanupErrorMessage         = 2048
)

// ArtifactCleanupRepository persists the durable garbage-collection state.
// Object-store operations deliberately happen outside this repository; the
// Complete transaction only commits a deletion after the caller has removed
// the object and the database has revalidated every durable reference.
type ArtifactCleanupRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

type ArtifactCleanupRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

func NewArtifactCleanupRepository(
	pool *pgxpool.Pool,
	config ArtifactCleanupRepositoryConfig,
) (*ArtifactCleanupRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = defaultArtifactCleanupLockTimeout
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = defaultArtifactCleanupStatementTimeout
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Artifact Cleanup timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL Artifact Cleanup lock timeout cannot exceed statement timeout")
	}
	return &ArtifactCleanupRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *ArtifactCleanupRepository) Discover(
	ctx context.Context,
	request artifactcleanup.DiscoverRequest,
) ([]artifactcleanup.Candidate, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Artifact cleanup discovery request: %w", err)
	}
	params := postgresdb.DiscoverExpiredArtifactsParams{
		EligibleBefore: timestamptz(request.EligibleBefore),
		LimitCount:     int32(request.Limit),
	}
	artifacts, err := repository.queries.DiscoverExpiredArtifacts(ctx, params)
	if err != nil {
		return nil, translateArtifactCleanupDatabaseError("discover expired Artifacts", err)
	}
	ingress, err := repository.queries.DiscoverExpiredIngressStaging(ctx, postgresdb.DiscoverExpiredIngressStagingParams(params))
	if err != nil {
		return nil, translateArtifactCleanupDatabaseError("discover expired Artifact Ingress staging", err)
	}
	preparations, err := repository.queries.DiscoverExpiredInputPreparationStaging(ctx, postgresdb.DiscoverExpiredInputPreparationStagingParams(params))
	if err != nil {
		return nil, translateArtifactCleanupDatabaseError("discover expired Input Preparation staging", err)
	}
	completion, err := repository.queries.DiscoverTerminalCompletionStaging(ctx, postgresdb.DiscoverTerminalCompletionStagingParams{
		EligibleBefore: params.EligibleBefore,
		LimitCount:     params.LimitCount,
	})
	if err != nil {
		return nil, translateArtifactCleanupDatabaseError("discover terminal Provider Completion staging", err)
	}

	candidates := make([]artifactcleanup.Candidate, 0, len(artifacts)+len(ingress)+len(preparations)+len(completion))
	for _, row := range artifacts {
		candidates = append(candidates, artifactcleanup.Candidate{
			TenantID: row.TenantID, Store: row.Store, ObjectKey: row.ObjectKey,
			ObjectKind: row.ObjectKind, UploadID: row.UploadID, ArtifactID: row.ArtifactID,
			Reason: row.Reason,
		})
	}
	for _, row := range ingress {
		candidates = append(candidates, artifactcleanup.Candidate{
			TenantID: row.TenantID, Store: row.Store, ObjectKey: row.ObjectKey,
			ObjectKind: row.ObjectKind, UploadID: row.UploadID, ArtifactID: row.ArtifactID,
			Reason: row.Reason,
		})
	}
	for _, row := range preparations {
		candidates = append(candidates, artifactcleanup.Candidate{
			TenantID: row.TenantID, Store: row.Store, ObjectKey: row.ObjectKey,
			ObjectKind: row.ObjectKind, UploadID: row.UploadID, ArtifactID: row.ArtifactID,
			Reason: row.Reason,
		})
	}
	for _, row := range completion {
		candidates = append(candidates, artifactcleanup.Candidate{
			TenantID: row.TenantID, Store: row.Store, ObjectKey: row.ObjectKey,
			ObjectKind: row.ObjectKind, UploadID: row.UploadID, ArtifactID: row.ArtifactID,
			Reason: row.Reason,
		})
	}
	return candidates, nil
}

func (repository *ArtifactCleanupRepository) Enqueue(
	ctx context.Context,
	tasks []artifactcleanup.Task,
) error {
	if len(tasks) == 0 {
		return nil
	}
	tx, queries, err := repository.begin(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	seenIDs := make(map[string]struct{}, len(tasks))
	for index, task := range tasks {
		if err := task.Validate(); err != nil {
			return fmt.Errorf("invalid Artifact cleanup task %d: %w", index, err)
		}
		if _, exists := seenIDs[task.ID]; exists {
			return fmt.Errorf("duplicate Artifact cleanup task ID %q", task.ID)
		}
		seenIDs[task.ID] = struct{}{}
		if task.Status != artifactcleanup.TaskStatusPending || task.AttemptCount != 0 ||
			task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() {
			return fmt.Errorf("Artifact cleanup task %s is not a new pending task", task.ID)
		}
		if err := queries.InsertArtifactCleanupTask(ctx, postgresdb.InsertArtifactCleanupTaskParams{
			ID:            task.ID,
			TenantID:      task.TenantID,
			Store:         task.Store,
			ObjectKey:     task.ObjectKey,
			ObjectKind:    task.ObjectKind,
			UploadID:      cleanupStringPointer(task.UploadID),
			ArtifactID:    cleanupStringPointer(task.ArtifactID),
			Reason:        task.Reason,
			NextAttemptAt: timestamptz(task.NextAttemptAt),
			CreatedAt:     timestamptz(task.CreatedAt),
			UpdatedAt:     timestamptz(task.UpdatedAt),
		}); err != nil {
			return translateArtifactCleanupDatabaseError("enqueue Artifact cleanup task", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return translateArtifactCleanupDatabaseError("commit Artifact cleanup enqueue", err)
	}
	return nil
}

func (repository *ArtifactCleanupRepository) Claim(
	ctx context.Context,
	request artifactcleanup.ClaimRequest,
) ([]artifactcleanup.Task, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Artifact cleanup claim request: %w", err)
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimArtifactCleanupTasks(ctx, postgresdb.ClaimArtifactCleanupTasksParams{
		Store:             request.Store,
		BatchSize:         int32(request.BatchSize),
		LeaseOwner:        &owner,
		LeaseMilliseconds: request.Lease.Milliseconds(),
	})
	if err != nil {
		return nil, translateArtifactCleanupDatabaseError("claim Artifact cleanup tasks", err)
	}
	tasks := make([]artifactcleanup.Task, len(rows))
	for index, row := range rows {
		task, err := decodeArtifactCleanupTaskClaim(row)
		if err != nil {
			return nil, fmt.Errorf("decode claimed Artifact cleanup task %d: %w", index, err)
		}
		if task.Store != request.Store || task.Status != artifactcleanup.TaskStatusDeleting ||
			task.LeaseOwner != request.Owner || task.LeaseExpiresAt.IsZero() {
			return nil, fmt.Errorf("claimed Artifact cleanup task %s has an invalid lease", task.ID)
		}
		tasks[index] = task
	}
	return tasks, nil
}

func (repository *ArtifactCleanupRepository) Prepare(
	ctx context.Context,
	task artifactcleanup.Task,
) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact cleanup preparation task: %w", err)
	}
	if task.Status != artifactcleanup.TaskStatusDeleting || task.LeaseOwner == "" || task.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("Artifact cleanup preparation requires a deleting leased task")
	}

	tx, queries, err := repository.begin(ctx, true)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	stored, err := repository.lockOwnedTask(ctx, queries, task.ID, task.LeaseOwner)
	if err != nil {
		return err
	}
	if !sameArtifactCleanupIdentity(stored, task) {
		return artifactcleanup.ErrNotEligible
	}
	if stored.ObjectKind == artifactcleanup.ObjectKindArtifact {
		if err := repository.prepareArtifact(ctx, queries, stored); err != nil {
			return err
		}
	} else {
		eligible, err := queries.ArtifactCleanupStagingEligible(ctx, postgresdb.ArtifactCleanupStagingEligibleParams{
			TenantID: stored.TenantID, ObjectKey: stored.ObjectKey,
		})
		if err != nil {
			return translateArtifactCleanupDatabaseError("recheck staging Artifact cleanup eligibility", err)
		}
		if eligible == nil || !*eligible {
			return artifactcleanup.ErrNotEligible
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return translateArtifactCleanupDatabaseError("commit Artifact cleanup preparation", err)
	}
	return nil
}

func (repository *ArtifactCleanupRepository) Complete(
	ctx context.Context,
	task artifactcleanup.Task,
) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact cleanup completion task: %w", err)
	}
	if task.Status != artifactcleanup.TaskStatusDeleting || task.LeaseOwner == "" || task.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("Artifact cleanup completion requires a deleting leased task")
	}

	tx, queries, err := repository.begin(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	stored, err := repository.lockOwnedTask(ctx, queries, task.ID, task.LeaseOwner)
	if err != nil {
		return err
	}
	if !sameArtifactCleanupIdentity(stored, task) {
		return artifactcleanup.ErrNotEligible
	}
	if stored.ObjectKind == artifactcleanup.ObjectKindArtifact {
		if err := repository.completeArtifact(ctx, queries, stored); err != nil {
			return err
		}
	} else {
		eligible, err := queries.ArtifactCleanupStagingEligible(ctx, postgresdb.ArtifactCleanupStagingEligibleParams{
			TenantID: stored.TenantID, ObjectKey: stored.ObjectKey,
		})
		if err != nil {
			return translateArtifactCleanupDatabaseError("recheck staging Artifact cleanup completion eligibility", err)
		}
		if eligible == nil || !*eligible {
			return artifactcleanup.ErrNotEligible
		}
	}

	owner := stored.LeaseOwner
	affected, err := queries.CompleteArtifactCleanupTask(ctx, postgresdb.CompleteArtifactCleanupTaskParams{
		ID: stored.ID, LeaseOwner: &owner,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("mark Artifact cleanup task deleted", err)
	}
	if affected != 1 {
		return artifactcleanup.ErrLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return translateArtifactCleanupDatabaseError("commit Artifact cleanup completion", err)
	}
	return nil
}

func (repository *ArtifactCleanupRepository) prepareArtifact(
	ctx context.Context,
	queries *postgresdb.Queries,
	task artifactcleanup.Task,
) error {
	if task.ArtifactID == "" {
		return artifactcleanup.ErrNotEligible
	}
	row, err := queries.LockArtifactForCleanup(ctx, postgresdb.LockArtifactForCleanupParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, ObjectKey: task.ObjectKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The durable Artifact may have been removed by an operator or an
		// older deployment. The cleanup task still owns an exact object key;
		// with no row at either the Artifact ID or key, it is an orphan and can
		// be finalized after the object-store delete.
		return nil
	}
	if err != nil {
		return translateArtifactCleanupDatabaseError("lock Artifact for cleanup", err)
	}
	if row.ID != task.ArtifactID || row.TenantID != task.TenantID || row.Store != task.Store ||
		row.ObjectKey != task.ObjectKey || row.Kind == "" {
		return artifactcleanup.ErrNotEligible
	}
	if row.RetentionStatus == "DELETED" {
		return nil
	}
	if !row.ExpiresAt.Valid {
		return artifactcleanup.ErrNotEligible
	}
	eligible, err := queries.ArtifactCleanupEligible(ctx, postgresdb.ArtifactCleanupEligibleParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, Store: task.Store, ObjectKey: task.ObjectKey,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("recheck Artifact cleanup eligibility", err)
	}
	if !eligible {
		return artifactcleanup.ErrNotEligible
	}
	if row.RetentionStatus == "DELETING" {
		return nil
	}
	affected, err := queries.MarkArtifactCleanupArtifactDeleting(ctx, postgresdb.MarkArtifactCleanupArtifactDeletingParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, Store: task.Store, ObjectKey: task.ObjectKey,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("authorize Artifact cleanup deletion", err)
	}
	if affected != 1 {
		return artifactcleanup.ErrNotEligible
	}
	return nil
}

func (repository *ArtifactCleanupRepository) completeArtifact(
	ctx context.Context,
	queries *postgresdb.Queries,
	task artifactcleanup.Task,
) error {
	if task.ArtifactID == "" {
		return artifactcleanup.ErrNotEligible
	}
	row, err := queries.LockArtifactForCleanup(ctx, postgresdb.LockArtifactForCleanupParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, ObjectKey: task.ObjectKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The object has no remaining durable owner. Completing the cleanup
		// task records that the orphaned object was handled.
		return nil
	}
	if err != nil {
		return translateArtifactCleanupDatabaseError("lock prepared Artifact for cleanup completion", err)
	}
	if row.ID != task.ArtifactID || row.TenantID != task.TenantID || row.Store != task.Store ||
		row.ObjectKey != task.ObjectKey {
		return artifactcleanup.ErrNotEligible
	}
	if row.RetentionStatus == "DELETED" {
		return nil
	}
	if row.RetentionStatus != "DELETING" {
		return artifactcleanup.ErrNotEligible
	}
	eligible, err := queries.ArtifactCleanupEligible(ctx, postgresdb.ArtifactCleanupEligibleParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, Store: task.Store, ObjectKey: task.ObjectKey,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("recheck Artifact cleanup completion eligibility", err)
	}
	if !eligible {
		return artifactcleanup.ErrNotEligible
	}
	affected, err := queries.MarkArtifactCleanupArtifactDeleted(ctx, postgresdb.MarkArtifactCleanupArtifactDeletedParams{
		TenantID: task.TenantID, ArtifactID: task.ArtifactID, Store: task.Store, ObjectKey: task.ObjectKey,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("mark Artifact retention deleted", err)
	}
	if affected != 1 {
		return artifactcleanup.ErrNotEligible
	}
	return nil
}

func (repository *ArtifactCleanupRepository) Retry(
	ctx context.Context,
	request artifactcleanup.RetryRequest,
) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact cleanup retry request: %w", err)
	}
	if len(request.ErrorMessage) > maxArtifactCleanupErrorMessage {
		return fmt.Errorf("cleanup error message exceeds %d bytes", maxArtifactCleanupErrorMessage)
	}
	tx, queries, err := repository.begin(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	stored, err := repository.lockOwnedTask(ctx, queries, request.ID, request.Owner)
	if err != nil {
		return err
	}
	if stored.ObjectKind == artifactcleanup.ObjectKindArtifact {
		row, lockErr := queries.LockArtifactForCleanup(ctx, postgresdb.LockArtifactForCleanupParams{
			TenantID: stored.TenantID, ArtifactID: stored.ArtifactID, ObjectKey: stored.ObjectKey,
		})
		if lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
			return translateArtifactCleanupDatabaseError("lock Artifact for cleanup retry", lockErr)
		}
		if lockErr == nil && row.TenantID == stored.TenantID && row.ID == stored.ArtifactID &&
			row.Store == stored.Store && row.ObjectKey == stored.ObjectKey &&
			row.RetentionStatus == "DELETING" {
			affected, markErr := queries.MarkArtifactCleanupArtifactDeleteFailed(ctx, postgresdb.MarkArtifactCleanupArtifactDeleteFailedParams{
				TenantID: stored.TenantID, ArtifactID: stored.ArtifactID, Store: stored.Store, ObjectKey: stored.ObjectKey,
			})
			if markErr != nil {
				return translateArtifactCleanupDatabaseError("mark Artifact cleanup deletion failed", markErr)
			}
			if affected != 1 {
				return artifactcleanup.ErrNotEligible
			}
		}
	}

	owner := request.Owner
	code := request.ErrorCode
	message := request.ErrorMessage
	affected, err := queries.RetryArtifactCleanupTask(ctx, postgresdb.RetryArtifactCleanupTaskParams{
		RetryMilliseconds: request.RetryAfter.Milliseconds(), LastErrorCode: &code,
		LastErrorMessage: cleanupNullableString(message), ID: request.ID, LeaseOwner: &owner,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("schedule Artifact cleanup retry", err)
	}
	if affected != 1 {
		return artifactcleanup.ErrLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return translateArtifactCleanupDatabaseError("commit Artifact cleanup retry", err)
	}
	return nil
}

func (repository *ArtifactCleanupRepository) Defer(
	ctx context.Context,
	request artifactcleanup.DeferRequest,
) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact cleanup defer request: %w", err)
	}
	tx, queries, err := repository.begin(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	stored, err := repository.lockOwnedTask(ctx, queries, request.ID, request.Owner)
	if err != nil {
		return err
	}
	owner := stored.LeaseOwner
	affected, err := queries.DeferArtifactCleanupTask(ctx, postgresdb.DeferArtifactCleanupTaskParams{
		RetryMilliseconds: request.RetryAfter.Milliseconds(), ID: request.ID, LeaseOwner: &owner,
	})
	if err != nil {
		return translateArtifactCleanupDatabaseError("defer Artifact cleanup task", err)
	}
	if affected != 1 {
		return artifactcleanup.ErrLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return translateArtifactCleanupDatabaseError("commit Artifact cleanup defer", err)
	}
	return nil
}

func (repository *ArtifactCleanupRepository) lockOwnedTask(
	ctx context.Context,
	queries *postgresdb.Queries,
	taskID string,
	owner string,
) (artifactcleanup.Task, error) {
	row, err := queries.LockArtifactCleanupTask(ctx, postgresdb.LockArtifactCleanupTaskParams{ID: taskID})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactcleanup.Task{}, artifactcleanup.ErrNotEligible
	}
	if err != nil {
		return artifactcleanup.Task{}, translateArtifactCleanupDatabaseError("lock Artifact cleanup task", err)
	}
	stored, err := decodeArtifactCleanupTask(row)
	if err != nil {
		return artifactcleanup.Task{}, fmt.Errorf("decode locked Artifact cleanup task: %w", err)
	}
	if stored.LeaseOwner != owner {
		return artifactcleanup.Task{}, artifactcleanup.ErrLeaseLost
	}
	if stored.Status != artifactcleanup.TaskStatusDeleting {
		return artifactcleanup.Task{}, artifactcleanup.ErrNotEligible
	}
	active, err := queries.ArtifactCleanupTaskLeaseActive(ctx, postgresdb.ArtifactCleanupTaskLeaseActiveParams{ID: taskID})
	if err != nil {
		return artifactcleanup.Task{}, translateArtifactCleanupDatabaseError("check Artifact cleanup lease", err)
	}
	if !active {
		return artifactcleanup.Task{}, artifactcleanup.ErrLeaseLost
	}
	return stored, nil
}

func (repository *ArtifactCleanupRepository) begin(ctx context.Context, serializable bool) (pgx.Tx, *postgresdb.Queries, error) {
	options := pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite}
	if serializable {
		options.IsoLevel = pgx.Serializable
	}
	tx, err := repository.pool.BeginTx(ctx, options)
	if err != nil {
		return nil, nil, translateArtifactCleanupDatabaseError("begin Artifact Cleanup transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateArtifactCleanupDatabaseError("configure Artifact Cleanup transaction", err)
	}
	return tx, postgresdb.New(tx), nil
}

func decodeArtifactCleanupTask(row postgresdb.ArtifactCleanupTask) (artifactcleanup.Task, error) {
	task := artifactcleanup.Task{
		ID: row.ID, TenantID: row.TenantID, Store: row.Store, ObjectKey: row.ObjectKey,
		ObjectKind: row.ObjectKind, UploadID: cleanupStringValue(row.UploadID),
		ArtifactID: cleanupStringValue(row.ArtifactID), Reason: row.Reason, Status: row.Status,
		AttemptCount: int(row.AttemptCount), NextAttemptAt: optionalTimestamptz(row.NextAttemptAt),
		LeaseOwner: cleanupStringValue(row.LeaseOwner), LeaseExpiresAt: optionalTimestamptz(row.LeaseExpiresAt),
		LastErrorCode: cleanupStringValue(row.LastErrorCode), LastErrorMessage: cleanupStringValue(row.LastErrorMessage),
		CreatedAt: optionalTimestamptz(row.CreatedAt), UpdatedAt: optionalTimestamptz(row.UpdatedAt),
		DeletedAt: optionalTimestamptz(row.DeletedAt),
	}
	if err := task.Validate(); err != nil {
		return artifactcleanup.Task{}, err
	}
	return task, nil
}

func decodeArtifactCleanupTaskClaim(row postgresdb.ClaimArtifactCleanupTasksRow) (artifactcleanup.Task, error) {
	return decodeArtifactCleanupTask(postgresdb.ArtifactCleanupTask(row))
}

func sameArtifactCleanupIdentity(left, right artifactcleanup.Task) bool {
	return left.ID == right.ID && left.TenantID == right.TenantID && left.Store == right.Store &&
		left.ObjectKey == right.ObjectKey && left.ObjectKind == right.ObjectKind && left.UploadID == right.UploadID &&
		left.ArtifactID == right.ArtifactID && left.Reason == right.Reason
}

func cleanupStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func cleanupNullableString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func cleanupStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func translateArtifactCleanupDatabaseError(operation string, err error) error {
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

var _ artifactcleanup.Repository = (*ArtifactCleanupRepository)(nil)
