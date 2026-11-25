package postgres

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// Client and Provider Template writers use different advisory-lock namespaces
// so an unrelated revision in the two catalogs cannot serialize accidentally.
const clientProtocolTemplateRevisionLockNamespace int64 = 0x4d3241434c544d

// ClientProtocolTemplateControlRepository is the PostgreSQL write-side
// adapter for caller-facing Client Protocol Template drafts and immutable
// runtime revisions. Each mutation commits its state transition atomically.
type ClientProtocolTemplateControlRepository struct {
	pool    *pgxpool.Pool
	queries *postgresdb.Queries
}

func NewClientProtocolTemplateControlRepository(pool *pgxpool.Pool) (*ClientProtocolTemplateControlRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &ClientProtocolTemplateControlRepository{pool: pool, queries: postgresdb.New(pool)}, nil
}

func (repository *ClientProtocolTemplateControlRepository) CreateClientProtocolTemplateDraft(
	ctx context.Context,
	validated controlplane.ClientProtocolTemplateValidation,
	actor string,
	reason string,
) (controlplane.ClientProtocolTemplateDraft, error) {
	canonical, err := canonicalClientProtocolTemplateValidation(validated)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, err
	}
	tx, queries, err := repository.beginClientProtocolTemplate(ctx)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockClientProtocolTemplateRevision(ctx, tx, canonical.Revision); err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template revision", err)
	}
	if _, err := queries.LockClientProtocolTemplateDraft(ctx, postgresdb.LockClientProtocolTemplateDraftParams{Revision: canonical.Revision}); err == nil {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("check Client Protocol Template draft", err)
	}
	if _, err := queries.LockClientProtocolTemplateRevision(ctx, postgresdb.LockClientProtocolTemplateRevisionParams{Revision: canonical.Revision}); err == nil {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("check Client Protocol Template revision", err)
	}

	now := templateTimestamp(time.Now().UTC())
	row, err := queries.InsertClientProtocolTemplateDraft(ctx, postgresdb.InsertClientProtocolTemplateDraftParams{
		Revision:        canonical.Revision,
		Protocol:        canonical.Protocol,
		AdapterRevision: canonical.AdapterRevision,
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("insert Client Protocol Template draft", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("commit Client Protocol Template draft", err)
	}
	return clientProtocolTemplateDraftFromRow(row)
}

func (repository *ClientProtocolTemplateControlRepository) UpdateClientProtocolTemplateDraft(
	ctx context.Context,
	revision string,
	validated controlplane.ClientProtocolTemplateValidation,
	expectedVersion int64,
	actor string,
	reason string,
) (controlplane.ClientProtocolTemplateDraft, error) {
	canonical, err := canonicalClientProtocolTemplateValidation(validated)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, err
	}
	if canonical.Revision != revision {
		return controlplane.ClientProtocolTemplateDraft{}, fmt.Errorf("%w: definition revision does not match draft revision", controlplane.ErrInvalidArgument)
	}
	if expectedVersion < 1 {
		return controlplane.ClientProtocolTemplateDraft{}, fmt.Errorf("%w: expected draft version must be positive", controlplane.ErrInvalidArgument)
	}
	tx, queries, err := repository.beginClientProtocolTemplate(ctx)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockClientProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template revision", err)
	}
	stored, err := queries.LockClientProtocolTemplateDraft(ctx, postgresdb.LockClientProtocolTemplateDraftParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateNotFound
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template draft", err)
	}
	if stored.Status != controlplane.ClientProtocolTemplateDraftStatus {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateStateConflict
	}
	if stored.Version != expectedVersion {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateVersionConflict
	}
	updatedAt := monotonicTemplateTimestamp(stored.UpdatedAt, time.Now().UTC())
	row, err := queries.UpdateClientProtocolTemplateDraft(ctx, postgresdb.UpdateClientProtocolTemplateDraftParams{
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		UpdatedAt:       updatedAt,
		Revision:        revision,
		ExpectedVersion: expectedVersion,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateDraft{}, controlplane.ErrClientProtocolTemplateVersionConflict
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("update Client Protocol Template draft", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, translateClientProtocolTemplateDatabaseError("commit Client Protocol Template draft update", err)
	}
	return clientProtocolTemplateDraftFromRow(row)
}

func (repository *ClientProtocolTemplateControlRepository) PublishClientProtocolTemplateDraft(
	ctx context.Context,
	revision string,
	actor string,
	reason string,
	expectedVersion int64,
) (controlplane.ClientProtocolTemplateRevision, error) {
	tx, queries, err := repository.beginClientProtocolTemplate(ctx)
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockClientProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template revision", err)
	}
	draft, err := queries.LockClientProtocolTemplateDraft(ctx, postgresdb.LockClientProtocolTemplateDraftParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateNotFound
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template draft", err)
	}
	if draft.Status != controlplane.ClientProtocolTemplateDraftStatus {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateStateConflict
	}
	if expectedVersion < 0 || (expectedVersion > 0 && draft.Version != expectedVersion) {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateVersionConflict
	}
	canonical, err := canonicalClientProtocolTemplateDraftValidation(draft)
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, err
	}
	if _, err := queries.LockClientProtocolTemplateRevision(ctx, postgresdb.LockClientProtocolTemplateRevisionParams{Revision: revision}); err == nil {
		// A retired revision is still immutable and cannot be republished under
		// the same identity.
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("check published Client Protocol Template revision", err)
	}

	now := templateTimestamp(time.Now().UTC())
	inserted, err := queries.InsertClientProtocolTemplateRevision(ctx, postgresdb.InsertClientProtocolTemplateRevisionParams{
		Revision:        canonical.Revision,
		Protocol:        canonical.Protocol,
		AdapterRevision: canonical.AdapterRevision,
		Definition:      append([]byte(nil), canonical.Definition...),
		ChecksumSha256:  append([]byte(nil), canonical.Checksum...),
		CreatedAt:       now,
		PublishedAt:     now,
	})
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("insert published Client Protocol Template revision", err)
	}
	publishedDraft, err := queries.PublishClientProtocolTemplateDraft(ctx, postgresdb.PublishClientProtocolTemplateDraftParams{
		PublishedAt: now, Revision: revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateStateConflict
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("mark Client Protocol Template draft published", err)
	}
	if publishedDraft.Version <= draft.Version || publishedDraft.Status != controlplane.ClientProtocolTemplatePublishedStatus {
		return controlplane.ClientProtocolTemplateRevision{}, fmt.Errorf("published Client Protocol Template draft returned an invalid version or status")
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("commit Client Protocol Template publication", err)
	}
	return clientProtocolTemplateRevisionFromRow(inserted)
}

func (repository *ClientProtocolTemplateControlRepository) RetireClientProtocolTemplate(
	ctx context.Context,
	revision string,
	actor string,
	reason string,
) (controlplane.ClientProtocolTemplateRevision, error) {
	tx, queries, err := repository.beginClientProtocolTemplate(ctx)
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, err
	}
	defer rollbackTemplateTransaction(tx)
	if err := lockClientProtocolTemplateRevision(ctx, tx, revision); err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template revision", err)
	}
	if err := requireStandaloneTemplate(ctx, tx, revision); err != nil {
		if errors.Is(err, controlplane.ErrTemplateStateConflict) {
			err = controlplane.ErrClientProtocolTemplateStateConflict
		}
		return controlplane.ClientProtocolTemplateRevision{}, err
	}
	stored, err := queries.LockClientProtocolTemplateRevision(ctx, postgresdb.LockClientProtocolTemplateRevisionParams{Revision: revision})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateNotFound
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("lock Client Protocol Template revision", err)
	}
	if stored.Status != controlplane.ClientProtocolTemplatePublishedStatus {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateStateConflict
	}
	if err := validateClientProtocolTemplateRuntimeRow(stored); err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, err
	}
	now := monotonicTemplateTimestamp(stored.PublishedAt, time.Now().UTC())
	retired, err := queries.RetireClientProtocolTemplateRevision(ctx, postgresdb.RetireClientProtocolTemplateRevisionParams{
		RetiredAt: now, Revision: revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientProtocolTemplateRevision{}, controlplane.ErrClientProtocolTemplateStateConflict
	}
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("retire Client Protocol Template revision", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, translateClientProtocolTemplateDatabaseError("commit Client Protocol Template retirement", err)
	}
	return clientProtocolTemplateRevisionFromRow(retired)
}

func (repository *ClientProtocolTemplateControlRepository) beginClientProtocolTemplate(ctx context.Context) (pgx.Tx, *postgresdb.Queries, error) {
	if repository == nil || repository.pool == nil {
		return nil, nil, fmt.Errorf("PostgreSQL Client Protocol Template Control Repository is not configured")
	}
	if ctx == nil {
		return nil, nil, fmt.Errorf("context is required")
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateClientProtocolTemplateDatabaseError("begin Client Protocol Template transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

func lockClientProtocolTemplateRevision(ctx context.Context, tx pgx.Tx, revision string) error {
	_, err := tx.Exec(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended($1, $2))
	`, revision, clientProtocolTemplateRevisionLockNamespace)
	return err
}

func canonicalClientProtocolTemplateValidation(value controlplane.ClientProtocolTemplateValidation) (controlplane.ClientProtocolTemplateValidation, error) {
	canonical, err := controlplane.ValidateClientProtocolTemplate(value.Definition)
	if err != nil {
		return controlplane.ClientProtocolTemplateValidation{}, err
	}
	if value.Revision != "" && value.Revision != canonical.Revision {
		return controlplane.ClientProtocolTemplateValidation{}, fmt.Errorf("%w: Client Protocol Template revision metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if value.Protocol != "" && value.Protocol != canonical.Protocol {
		return controlplane.ClientProtocolTemplateValidation{}, fmt.Errorf("%w: Client Protocol Template protocol metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if value.AdapterRevision != "" && value.AdapterRevision != canonical.AdapterRevision {
		return controlplane.ClientProtocolTemplateValidation{}, fmt.Errorf("%w: Client Protocol Template Adapter revision metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	if len(value.Checksum) != 0 && (len(value.Checksum) != len(canonical.Checksum) || subtle.ConstantTimeCompare(value.Checksum, canonical.Checksum) != 1) {
		return controlplane.ClientProtocolTemplateValidation{}, fmt.Errorf("%w: Client Protocol Template checksum metadata does not match definition", controlplane.ErrInvalidArgument)
	}
	return canonical, nil
}

func canonicalClientProtocolTemplateDraftValidation(row postgresdb.ClientProtocolTemplateDraft) (controlplane.ClientProtocolTemplateValidation, error) {
	canonical, err := canonicalClientProtocolTemplateValidation(controlplane.ClientProtocolTemplateValidation{
		Revision: row.Revision, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision,
		Definition: row.Definition, Checksum: row.ChecksumSha256,
	})
	if err != nil {
		return controlplane.ClientProtocolTemplateValidation{}, fmt.Errorf("stored Client Protocol Template draft is invalid: %w", err)
	}
	return canonical, nil
}

func validateClientProtocolTemplateRuntimeRow(row postgresdb.ClientProtocolTemplate) error {
	if _, err := canonicalClientProtocolTemplateValidation(controlplane.ClientProtocolTemplateValidation{
		Revision: row.Revision, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision,
		Definition: row.Definition, Checksum: row.ChecksumSha256,
	}); err != nil {
		return fmt.Errorf("stored Client Protocol Template revision is invalid: %w", err)
	}
	return nil
}

func clientProtocolTemplateDraftFromRow(row postgresdb.ClientProtocolTemplateDraft) (controlplane.ClientProtocolTemplateDraft, error) {
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, fmt.Errorf("decode Client Protocol Template draft created_at: %w", err)
	}
	updatedAt, err := requiredTimestamp(row.UpdatedAt)
	if err != nil {
		return controlplane.ClientProtocolTemplateDraft{}, fmt.Errorf("decode Client Protocol Template draft updated_at: %w", err)
	}
	return controlplane.ClientProtocolTemplateDraft{
		Revision: row.Revision, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision,
		Definition: append([]byte(nil), row.Definition...), Checksum: append([]byte(nil), row.ChecksumSha256...),
		Status: row.Status, Version: row.Version, CreatedAt: createdAt, UpdatedAt: updatedAt,
		PublishedAt: optionalTimestamp(row.PublishedAt),
	}, nil
}

func clientProtocolTemplateRevisionFromRow(row postgresdb.ClientProtocolTemplate) (controlplane.ClientProtocolTemplateRevision, error) {
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, fmt.Errorf("decode Client Protocol Template created_at: %w", err)
	}
	publishedAt, err := requiredTimestamp(row.PublishedAt)
	if err != nil {
		return controlplane.ClientProtocolTemplateRevision{}, fmt.Errorf("decode Client Protocol Template published_at: %w", err)
	}
	return controlplane.ClientProtocolTemplateRevision{
		Revision: row.Revision, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision,
		Definition: append([]byte(nil), row.Definition...), Checksum: append([]byte(nil), row.ChecksumSha256...),
		Status: row.Status, CreatedAt: createdAt, PublishedAt: publishedAt, RetiredAt: optionalTimestamp(row.RetiredAt),
	}, nil
}

func translateClientProtocolTemplateDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, controlplane.ErrClientProtocolTemplateConflict) ||
		errors.Is(err, controlplane.ErrClientProtocolTemplateNotFound) ||
		errors.Is(err, controlplane.ErrClientProtocolTemplateStateConflict) ||
		errors.Is(err, controlplane.ErrClientProtocolTemplateVersionConflict) ||
		errors.Is(err, controlplane.ErrInvalidArgument) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		if postgresError.Code == "23505" {
			return fmt.Errorf("%w: %s", controlplane.ErrClientProtocolTemplateConflict, operation)
		}
		if postgresError.Code == "40001" || postgresError.Code == "40P01" || postgresError.Code == "53300" || postgresError.Code == "55P03" || postgresError.Code == "57014" || postgresError.Code == "57P03" {
			return fmt.Errorf("%s temporarily unavailable: %w", operation, err)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ controlplane.ClientProtocolTemplateStore = (*ClientProtocolTemplateControlRepository)(nil)
