package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// ActivateModelRevision serializes competing activations on the Public Model.
// Only its active pointer is changed; accepted Job and Attempt snapshots are
// deliberately outside this write path.
func (repository *OperatorRepository) ActivateModelRevision(ctx context.Context, request controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.PublicModelRecord{}, controlplane.ErrModelConfigUnavailable
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return controlplane.PublicModelRecord{}, translateDatabaseError("begin Model activation", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Channel adapter changes lock Channels before Models. Serialize with
	// those changes before taking the Model lock to avoid the inverse order
	// when activation checks its target route's Channel below.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 90217))`, request.TenantID); err != nil {
		return controlplane.PublicModelRecord{}, translateDatabaseError("lock Model activation changes", err)
	}
	queries := repository.queries.WithTx(tx)
	current, err := queries.LockOperatorPublicModel(ctx, postgresdb.LockOperatorPublicModelParams{
		TenantID: request.TenantID, ID: request.PublicModelID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.PublicModelRecord{}, controlplane.ErrPublicModelNotFound
	}
	if err != nil {
		return controlplane.PublicModelRecord{}, translateDatabaseError("lock Public Model activation", err)
	}
	if !sameOptionalRevision(current.ActiveRevisionID, request.ExpectedActiveRevisionID) {
		return controlplane.PublicModelRecord{}, controlplane.ErrModelActivationConflict
	}
	if current.Status != "ACTIVE" {
		return controlplane.PublicModelRecord{}, fmt.Errorf("%w: Public Model is disabled", controlplane.ErrModelRevisionNotReady)
	}
	status, err := queries.LockOperatorActivationRevision(ctx, postgresdb.LockOperatorActivationRevisionParams{
		TenantID: request.TenantID, PublicModelID: request.PublicModelID, RevisionID: request.ModelRevisionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.PublicModelRecord{}, controlplane.ErrModelRevisionNotFound
	}
	if err != nil {
		return controlplane.PublicModelRecord{}, translateDatabaseError("lock activation target", err)
	}
	if status != "PUBLISHED" {
		return controlplane.PublicModelRecord{}, fmt.Errorf("%w: target revision is not published", controlplane.ErrModelRevisionNotReady)
	}
	if _, err := queries.LockOperatorActivationRoute(ctx, postgresdb.LockOperatorActivationRouteParams{
		TenantID: request.TenantID, RevisionID: request.ModelRevisionID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.PublicModelRecord{}, fmt.Errorf("%w: target revision requires an active route through an active Channel", controlplane.ErrModelRevisionNotReady)
		}
		return controlplane.PublicModelRecord{}, translateDatabaseError("check activation route", err)
	}
	createdAt, updatedAt, err := requiredTimes(current.CreatedAt, current.UpdatedAt)
	if err != nil {
		return controlplane.PublicModelRecord{}, fmt.Errorf("decode Public Model activation: %w", err)
	}
	result := controlplane.PublicModelRecord{
		ID: current.ID, TenantID: current.TenantID, PublicID: current.PublicID,
		Status: current.Status, ActiveRevisionID: current.ActiveRevisionID, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
	if current.ActiveRevisionID == nil || *current.ActiveRevisionID != request.ModelRevisionID {
		updated, err := queries.SwitchOperatorActiveRevision(ctx, postgresdb.SwitchOperatorActiveRevisionParams{
			TenantID: request.TenantID, PublicModelID: request.PublicModelID,
			RevisionID: &request.ModelRevisionID, ExpectedActiveRevisionID: request.ExpectedActiveRevisionID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.PublicModelRecord{}, controlplane.ErrModelActivationConflict
		}
		if err != nil {
			return controlplane.PublicModelRecord{}, translateDatabaseError("switch active Model Revision", err)
		}
		result.ActiveRevisionID = updated.ActiveRevisionID
		result.UpdatedAt, err = requiredTimestamp(updated.UpdatedAt)
		if err != nil {
			return controlplane.PublicModelRecord{}, fmt.Errorf("decode activated Public Model: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.PublicModelRecord{}, translateDatabaseError("commit Model Revision activation", err)
	}
	return result, nil
}

func sameOptionalRevision(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

var _ controlplane.ModelActivationStore = (*OperatorRepository)(nil)
