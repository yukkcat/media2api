package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// Retain identities and frozen revisions for accepted work and usage history.
// Only the current configuration is removed, in the same transaction as routing.
func (repository *OperatorRepository) DeleteManagedChannel(ctx context.Context, request controlplane.ChannelDeletion) error {
	if repository == nil || repository.pool == nil {
		return controlplane.ErrProviderConfigUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := repository.modelManagementTx(ctx, request.TenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	channel, err := repository.queries.WithTx(tx).LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrChannelNotFound
	}
	if err != nil {
		return err
	}
	if channel.ConfigVersion != request.ExpectedVersion {
		return controlplane.ErrChannelVersionConflict
	}
	rows, err := tx.Query(ctx, `SELECT m.id,m.active_revision_id FROM public_models m
	 JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
	 WHERE m.tenant_id=$1 AND m.deleted_at IS NULL AND r.channel_id=$2 ORDER BY m.id FOR UPDATE OF m`, request.TenantID, request.ChannelID)
	if err != nil {
		return err
	}
	type revision struct{ model, id string }
	var revisions []revision
	for rows.Next() {
		var current revision
		if err = rows.Scan(&current.model, &current.id); err != nil {
			rows.Close()
			return err
		}
		revisions = append(revisions, current)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, current := range revisions {
		if err = removeChannelModelRoute(ctx, tx, request.TenantID, current.model, current.id, request.ChannelID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE channels SET status='DISABLED',deleted_at=clock_timestamp(),config_version=config_version+1,updated_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2`, request.TenantID, request.ChannelID); err != nil {
		return err
	}
	// Existing remote tasks can still use their frozen credential for Poll/Cancel.
	if _, err = tx.Exec(ctx, `UPDATE provider_credentials SET status='DISABLED',config_version=config_version+1,updated_at=clock_timestamp() WHERE tenant_id=$1 AND channel_id=$2 AND status='ACTIVE'`, request.TenantID, request.ChannelID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
