package postgres

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// The advisory lock serializes repository writers for one revision. It closes
// the cross-table uniqueness gap between a mutable draft and the immutable
// runtime catalog without introducing a hot global lock for unrelated
// revisions. Direct SQL writers still remain protected by the unique keys and
// the immutable/state triggers.
const protocolTemplateRevisionLockNamespace int64 = 0x4d32415f54504c52

// ProtocolTemplateControlRepository is the PostgreSQL write-side adapter for
// Protocol Template drafts and immutable runtime revisions. Every public
// mutation commits its state transition in one transaction.
type ProtocolTemplateControlRepository struct {
	pool    *pgxpool.Pool
	queries *postgresdb.Queries
}

// NewProtocolTemplateControlRepository creates the transactional control-plane
// adapter. Runtime workers should use NewProtocolTemplateRepository instead;
// this type is intentionally not used by the execution path.
func NewProtocolTemplateControlRepository(pool *pgxpool.Pool) (*ProtocolTemplateControlRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &ProtocolTemplateControlRepository{pool: pool, queries: postgresdb.New(pool)}, nil
}

func (repository *ProtocolTemplateControlRepository) CreateProtocolTemplateDraft(
	ctx context.Context,
	validated controlplane.ProtocolTemplateValidation,
	actor string,
	reason string,
) (controlplane.ProtocolTemplateDraft, error) {
	canonical, err := canonicalTemplateValidation(validated)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, err
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockProtocolTemplateRevision(ctx, tx, canonical.Revision); err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("lock Protocol Template revision", err)
	}
	if _, err := queries.LockProtocolTemplateDraft(ctx, postgresdb.LockProtocolTemplateDraftParams{Revision: canonical.Revision}); err == nil {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("check Protocol Template draft", err)
	}
	if _, err := queries.LockProtocolTemplateRevision(ctx, postgresdb.LockProtocolTemplateRevisionParams{Revision: canonical.Revision}); err == nil {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("check Protocol Template revision", err)
	}

	now := templateTimestamp(time.Now().UTC())
	row, err := queries.InsertProtocolTemplateDraft(ctx, postgresdb.InsertProtocolTemplateDraftParams{
		Revision:        canonical.Revision,
		Protocol:        canonical.Protocol,
		AdapterRevision: canonical.AdapterRevision,
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("insert Protocol Template draft", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("commit Protocol Template draft", err)
	}
	return protocolTemplateDraftFromRow(row)
}

func (repository *ProtocolTemplateControlRepository) UpdateProtocolTemplateDraft(
	ctx context.Context,
	revision string,
	validated controlplane.ProtocolTemplateValidation,
	expectedVersion int64,
	actor string,
	reason string,
) (controlplane.ProtocolTemplateDraft, error) {
	canonical, err := canonicalTemplateValidation(validated)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, err
	}
	if canonical.Revision != revision {
		return controlplane.ProtocolTemplateDraft{}, fmt.Errorf("%w: definition revision does not match draft revision", controlplane.ErrInvalidArgument)
	}
	if expectedVersion < 1 {
		return controlplane.ProtocolTemplateDraft{}, fmt.Errorf("%w: expected draft version must be positive", controlplane.ErrInvalidArgument)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("lock Protocol Template revision", err)
	}
	stored, err := queries.LockProtocolTemplateDraft(ctx, postgresdb.LockProtocolTemplateDraftParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateNotFound
	}
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("lock Protocol Template draft", err)
	}
	if stored.Status != controlplane.ProtocolTemplateDraftStatus {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateStateConflict
	}
	if stored.Version != expectedVersion {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateVersionConflict
	}
	updatedAt := monotonicTemplateTimestamp(stored.UpdatedAt, time.Now().UTC())
	row, err := queries.UpdateProtocolTemplateDraft(ctx, postgresdb.UpdateProtocolTemplateDraftParams{
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		UpdatedAt:       updatedAt,
		Revision:        revision,
		ExpectedVersion: expectedVersion,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateDraft{}, controlplane.ErrTemplateVersionConflict
	}
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("update Protocol Template draft", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ProtocolTemplateDraft{}, translateProtocolTemplateDatabaseError("commit Protocol Template draft update", err)
	}
	return protocolTemplateDraftFromRow(row)
}

func (repository *ProtocolTemplateControlRepository) PublishProtocolTemplateDraft(
	ctx context.Context,
	revision string,
	actor string,
	reason string,
	expectedVersion int64,
) (controlplane.ProtocolTemplateRevision, error) {
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("lock Protocol Template revision", err)
	}
	draft, err := queries.LockProtocolTemplateDraft(ctx, postgresdb.LockProtocolTemplateDraftParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateNotFound
	}
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("lock Protocol Template draft", err)
	}
	if draft.Status != controlplane.ProtocolTemplateDraftStatus {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateStateConflict
	}
	if expectedVersion < 0 || (expectedVersion > 0 && draft.Version != expectedVersion) {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateVersionConflict
	}
	canonical, err := canonicalDraftValidation(draft)
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, err
	}
	if _, err := queries.LockProtocolTemplateRevision(ctx, postgresdb.LockProtocolTemplateRevisionParams{Revision: revision}); err == nil {
		// This includes retired rows: a revision is immutable and can never be
		// republished under the same identity.
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("check published Protocol Template revision", err)
	}

	now := templateTimestamp(time.Now().UTC())
	inserted, err := queries.InsertProtocolTemplateRevision(ctx, postgresdb.InsertProtocolTemplateRevisionParams{
		Revision:        canonical.Revision,
		Protocol:        canonical.Protocol,
		AdapterRevision: canonical.AdapterRevision,
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		CreatedAt:       now,
		PublishedAt:     now,
	})
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("insert published Protocol Template revision", err)
	}
	publishedDraft, err := queries.PublishProtocolTemplateDraft(ctx, postgresdb.PublishProtocolTemplateDraftParams{
		PublishedAt: now,
		Revision:    revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateStateConflict
	}
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("mark Protocol Template draft published", err)
	}
	if publishedDraft.Version <= draft.Version || publishedDraft.Status != controlplane.ProtocolTemplatePublishedStatus {
		return controlplane.ProtocolTemplateRevision{}, fmt.Errorf("published Protocol Template draft returned an invalid version or status")
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("commit Protocol Template publication", err)
	}
	return protocolTemplateRevisionFromRow(inserted)
}

func (repository *ProtocolTemplateControlRepository) RetireProtocolTemplate(
	ctx context.Context,
	revision string,
	actor string,
	reason string,
) (controlplane.ProtocolTemplateRevision, error) {
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("lock Protocol Template revision", err)
	}
	if err := requireStandaloneTemplate(ctx, tx, revision); err != nil {
		return controlplane.ProtocolTemplateRevision{}, err
	}
	stored, err := queries.LockProtocolTemplateRevision(ctx, postgresdb.LockProtocolTemplateRevisionParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateNotFound
	}
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("lock Protocol Template revision", err)
	}
	if stored.Status != controlplane.ProtocolTemplatePublishedStatus {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateStateConflict
	}
	if err := validateRuntimeTemplateRow(stored); err != nil {
		return controlplane.ProtocolTemplateRevision{}, err
	}
	now := monotonicTemplateTimestamp(stored.PublishedAt, time.Now().UTC())
	retired, err := queries.RetireProtocolTemplateRevision(ctx, postgresdb.RetireProtocolTemplateRevisionParams{
		RetiredAt: now,
		Revision:  revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ProtocolTemplateRevision{}, controlplane.ErrTemplateStateConflict
	}
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("retire Protocol Template revision", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ProtocolTemplateRevision{}, translateProtocolTemplateDatabaseError("commit Protocol Template retirement", err)
	}
	return protocolTemplateRevisionFromRow(retired)
}

func (repository *ProtocolTemplateControlRepository) begin(ctx context.Context) (pgx.Tx, *postgresdb.Queries, error) {
	if repository == nil || repository.pool == nil {
		return nil, nil, fmt.Errorf("PostgreSQL Protocol Template Control Repository is not configured")
	}
	if ctx == nil {
		return nil, nil, fmt.Errorf("context is required")
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateProtocolTemplateDatabaseError("begin Protocol Template transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

func lockProtocolTemplateRevision(ctx context.Context, tx pgx.Tx, revision string) error {
	_, err := tx.Exec(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended($1, $2))
	`, revision, protocolTemplateRevisionLockNamespace)
	return err
}

func canonicalTemplateValidation(value controlplane.ProtocolTemplateValidation) (controlplane.ProtocolTemplateValidation, error) {
	canonical, err := controlplane.ValidateProtocolTemplate(value.Definition)
	if err != nil {
		return controlplane.ProtocolTemplateValidation{}, err
	}
	if value.Revision != "" && value.Revision != canonical.Revision {
		return controlplane.ProtocolTemplateValidation{}, fmt.Errorf("%w: template revision metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if value.Protocol != "" && value.Protocol != canonical.Protocol {
		return controlplane.ProtocolTemplateValidation{}, fmt.Errorf("%w: template protocol metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if value.AdapterRevision != "" && value.AdapterRevision != canonical.AdapterRevision {
		return controlplane.ProtocolTemplateValidation{}, fmt.Errorf("%w: template adapter revision metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if len(value.Checksum) != 0 && (len(value.Checksum) != len(canonical.Checksum) || subtle.ConstantTimeCompare(value.Checksum, canonical.Checksum) != 1) {
		return controlplane.ProtocolTemplateValidation{}, fmt.Errorf("%w: template checksum metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	return canonical, nil
}

func canonicalDraftValidation(row postgresdb.ProtocolTemplateDraft) (controlplane.ProtocolTemplateValidation, error) {
	value := controlplane.ProtocolTemplateValidation{
		Revision:        row.Revision,
		Protocol:        row.Protocol,
		AdapterRevision: row.AdapterRevision,
		Definition:      row.Definition,
		Checksum:        row.ChecksumSha256,
	}
	canonical, err := canonicalTemplateValidation(value)
	if err != nil {
		return controlplane.ProtocolTemplateValidation{}, fmt.Errorf("stored Protocol Template draft is invalid: %w", err)
	}
	return canonical, nil
}

func validateRuntimeTemplateRow(row postgresdb.ProtocolTemplate) error {
	value := controlplane.ProtocolTemplateValidation{
		Revision:        row.Revision,
		Protocol:        row.Protocol,
		AdapterRevision: row.AdapterRevision,
		Definition:      row.Definition,
		Checksum:        row.ChecksumSha256,
	}
	if _, err := canonicalTemplateValidation(value); err != nil {
		return fmt.Errorf("stored Protocol Template revision is invalid: %w", err)
	}
	return nil
}

func protocolTemplateDraftFromRow(row postgresdb.ProtocolTemplateDraft) (controlplane.ProtocolTemplateDraft, error) {
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, fmt.Errorf("decode Protocol Template draft created_at: %w", err)
	}
	updatedAt, err := requiredTimestamp(row.UpdatedAt)
	if err != nil {
		return controlplane.ProtocolTemplateDraft{}, fmt.Errorf("decode Protocol Template draft updated_at: %w", err)
	}
	return controlplane.ProtocolTemplateDraft{
		Revision:        row.Revision,
		Protocol:        row.Protocol,
		AdapterRevision: row.AdapterRevision,
		Definition:      append([]byte(nil), row.Definition...),
		Checksum:        append([]byte(nil), row.ChecksumSha256...),
		Status:          row.Status,
		Version:         row.Version,
		CreatedAt:       createdAt,
		UpdatedAt:       updatedAt,
		PublishedAt:     optionalTimestamp(row.PublishedAt),
	}, nil
}

func protocolTemplateRevisionFromRow(row postgresdb.ProtocolTemplate) (controlplane.ProtocolTemplateRevision, error) {
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, fmt.Errorf("decode Protocol Template created_at: %w", err)
	}
	publishedAt, err := requiredTimestamp(row.PublishedAt)
	if err != nil {
		return controlplane.ProtocolTemplateRevision{}, fmt.Errorf("decode Protocol Template published_at: %w", err)
	}
	return controlplane.ProtocolTemplateRevision{
		Revision:        row.Revision,
		Protocol:        row.Protocol,
		AdapterRevision: row.AdapterRevision,
		Definition:      append([]byte(nil), row.Definition...),
		Checksum:        append([]byte(nil), row.ChecksumSha256...),
		Status:          row.Status,
		CreatedAt:       createdAt,
		PublishedAt:     publishedAt,
		RetiredAt:       optionalTimestamp(row.RetiredAt),
	}, nil
}

func templateTimestamp(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}

func monotonicTemplateTimestamp(previous pgtype.Timestamptz, candidate time.Time) pgtype.Timestamptz {
	if previous.Valid && !candidate.After(previous.Time) {
		candidate = previous.Time.Add(time.Nanosecond)
	}
	return templateTimestamp(candidate)
}

func rollbackTemplateTransaction(tx pgx.Tx) {
	if tx != nil {
		_ = tx.Rollback(context.Background())
	}
}

func translateProtocolTemplateDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, controlplane.ErrTemplateConflict) ||
		errors.Is(err, controlplane.ErrTemplateNotFound) ||
		errors.Is(err, controlplane.ErrTemplateStateConflict) ||
		errors.Is(err, controlplane.ErrTemplateVersionConflict) ||
		errors.Is(err, controlplane.ErrInvalidArgument) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		if postgresError.Code == "23505" {
			return fmt.Errorf("%w: %s", controlplane.ErrTemplateConflict, operation)
		}
		if postgresError.Code == "40001" || postgresError.Code == "40P01" || postgresError.Code == "53300" || postgresError.Code == "55P03" || postgresError.Code == "57014" || postgresError.Code == "57P03" {
			return fmt.Errorf("%s temporarily unavailable: %w", operation, err)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ controlplane.ProtocolTemplateStore = (*ProtocolTemplateControlRepository)(nil)
