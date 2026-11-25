package postgres

import (
	"context"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// The caller holds the channel lock. Every credential create/activation also
// locks that parent, so an unseen Key cannot appear during the comparison.
func replaceChannelCredential(ctx context.Context, q *postgresdb.Queries, request controlplane.ChannelConfigUpdate, change controlplane.SealedChannelCredential, limit int) error {
	current, err := q.LockOperatorActiveChannelCredentials(ctx, postgresdb.LockOperatorActiveChannelCredentialsParams{TenantID: request.TenantID, ChannelID: request.ChannelID})
	if err != nil {
		return providerStatusWriteError("read channel Key", err)
	}
	config := controlplane.CredentialCreate{TenantID: request.TenantID, ChannelID: request.ChannelID, Name: "渠道 Key", KeyVersion: change.KeyVersion, Status: "ACTIVE", Weight: 1}
	if change.ReplacesCredentialID == "" {
		if len(current) != 0 {
			return controlplane.ErrCredentialVersionConflict
		}
	} else {
		if len(current) != 1 || current[0].ID != change.ReplacesCredentialID || current[0].ConfigVersion != change.ExpectedVersion {
			return controlplane.ErrCredentialVersionConflict
		}
		old := current[0]
		config.Name = old.Name
		changed, err := q.UpdateOperatorCredentialStatus(ctx, postgresdb.UpdateOperatorCredentialStatusParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ID: old.ID, Status: "DISABLED", ExpectedVersion: old.ConfigVersion})
		if err != nil {
			return providerStatusWriteError("retire channel Key", err)
		}
		if changed != 1 {
			return controlplane.ErrCredentialVersionConflict
		}
		// Replacing the single channel Key only changes active configuration;
		// it does not create a separate operator-audit record.
	}
	_, err = (&OperatorRepository{queries: q}).CreateCredential(ctx, config, change.ID, change.Envelope)
	return err
}
