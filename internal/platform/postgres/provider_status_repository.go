package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// UpdateChannel changes connection metadata and the current protocol binding.
// The manager has already validated values; this method
// serializes the expected-version check, update, and response projection in
// one transaction.
func (repository *OperatorRepository) UpdateChannel(ctx context.Context, request controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
	return repository.updateChannel(ctx, request, nil)
}

func (repository *OperatorRepository) UpdateChannelWithCredential(ctx context.Context, request controlplane.ChannelConfigUpdate, credential controlplane.SealedChannelCredential) (controlplane.ChannelRecord, error) {
	return repository.updateChannel(ctx, request, &credential)
}

func (repository *OperatorRepository) updateChannel(ctx context.Context, request controlplane.ChannelConfigUpdate, credential *controlplane.SealedChannelCredential) (controlplane.ChannelRecord, error) {
	if request.Credential != nil {
		return controlplane.ChannelRecord{}, controlplane.ErrInvalidArgument
	}
	return providerStatusTxTransaction(ctx, repository, func(ctx context.Context, tx pgx.Tx, queries *postgresdb.Queries) (controlplane.ChannelRecord, error) {
		// Model selection uses the same lock before locking a Channel. Adapter
		// changes also publish model revisions, so keep that ordering here.
		if request.AdapterRevision != nil || request.TemplateRevision != nil || request.Protocol != nil || request.Priority != nil || request.Weight != nil || request.ApplyRoutingToModels {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 90217))`, request.TenantID); err != nil {
				return controlplane.ChannelRecord{}, providerStatusWriteError("lock Channel model changes", err)
			}
		}
		current, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.ChannelRecord{}, controlplane.ErrChannelNotFound
		}
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("lock Channel configuration", err)
		}
		if current.ConfigVersion != request.ExpectedVersion {
			return controlplane.ChannelRecord{}, controlplane.ErrChannelVersionConflict
		}
		protocol := current.Protocol
		if request.Protocol != nil {
			protocol = *request.Protocol
		}
		if protocol != current.Protocol && request.AdapterRevision == nil {
			return controlplane.ChannelRecord{}, fmt.Errorf("%w: protocol migration requires adapter_revision", controlplane.ErrInvalidArgument)
		}
		if request.AdapterRevision != nil {
			if err := request.ValidateAdapterBinding(protocol); err != nil {
				return controlplane.ChannelRecord{}, err
			}
		}

		name := current.Name
		if request.Name != nil {
			name = *request.Name
		}
		baseURL := current.BaseUrl
		if request.BaseURL != nil {
			value := *request.BaseURL
			baseURL = &value
		}
		adapterRevision := current.AdapterRevision
		if request.AdapterRevision != nil {
			adapterRevision = *request.AdapterRevision
		}
		templateRevision := current.TemplateRevision
		if protocol != "CUSTOM" || adapterRevision != "custom-json/v1" {
			templateRevision = ""
		}
		if request.TemplateRevision != nil {
			templateRevision = *request.TemplateRevision
		}
		if protocol != current.Protocol || adapterRevision != current.AdapterRevision || templateRevision != current.TemplateRevision {
			if err := validateChannelProtocolPlugin(ctx, tx, protocol, adapterRevision, templateRevision); err != nil {
				return controlplane.ChannelRecord{}, err
			}
		}
		bindingChanged := protocol != current.Protocol || adapterRevision != current.AdapterRevision || templateRevision != current.TemplateRevision
		pluginID, pluginVersion := current.PluginID, current.PluginVersion
		if request.PluginID != nil {
			pluginID, pluginVersion = *request.PluginID, *request.PluginVersion
		} else if bindingChanged {
			// Legacy callers can still change executors without accidentally
			// retaining the previous package's display and version identity.
			pluginID, pluginVersion = "", ""
		}
		if request.PluginID != nil {
			if err := validateChannelPackageBinding(ctx, tx, pluginID, pluginVersion, protocol, adapterRevision, templateRevision, request); err != nil {
				return controlplane.ChannelRecord{}, err
			}
		}
		packageChanged := pluginID != current.PluginID || pluginVersion != current.PluginVersion
		protocolChanged := protocol != current.Protocol
		needsRouteRebind := false
		if request.AdapterRevision != nil || request.TemplateRevision != nil || protocolChanged {
			// Older saves changed only channels.adapter_revision. An explicit
			// re-save also repairs those current model routes without touching
			// historical revisions captured by accepted Jobs.
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public_models m
				 JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
				 WHERE m.tenant_id=$1 AND r.channel_id=$2 AND (r.adapter_revision<>$3 OR $4::boolean OR r.template_revision<>$5))`, request.TenantID, request.ChannelID, adapterRevision, protocolChanged, templateRevision).Scan(&needsRouteRebind); err != nil {
				return controlplane.ChannelRecord{}, providerStatusWriteError("check Channel model bindings", err)
			}
		}
		maxRemoteOperations := int(current.MaxRemoteOperations)
		if request.MaxRemoteOperations != nil {
			maxRemoteOperations = *request.MaxRemoteOperations
		}
		priority, weight := int(current.Priority), int(current.Weight)
		if request.Priority != nil {
			priority = *request.Priority
		}
		if request.Weight != nil {
			weight = *request.Weight
		}
		if credential != nil {
			if err := replaceChannelCredential(ctx, queries, request, *credential, maxRemoteOperations); err != nil {
				return controlplane.ChannelRecord{}, err
			}
		}
		if credential == nil && !packageChanged && !request.ApplyRoutingToModels && !needsRouteRebind && protocol == current.Protocol && name == current.Name && sameStringPtr(baseURL, current.BaseUrl) && adapterRevision == current.AdapterRevision && templateRevision == current.TemplateRevision && maxRemoteOperations == int(current.MaxRemoteOperations) && priority == int(current.Priority) && weight == int(current.Weight) {
			return decodeChannelConfigRow(current)
		}
		changed, err := queries.UpdateOperatorChannelConfig(ctx, postgresdb.UpdateOperatorChannelConfigParams{
			TenantID: request.TenantID, ID: request.ChannelID, ExpectedVersion: request.ExpectedVersion,
			Name: name, NameSet: request.Name != nil,
			BaseUrl: baseURL, BaseUrlSet: request.BaseURL != nil,
			Protocol: protocol, ProtocolSet: request.Protocol != nil,
			AdapterRevision: adapterRevision, AdapterRevisionSet: request.AdapterRevision != nil,
			TemplateRevision: templateRevision, TemplateRevisionSet: templateRevision != current.TemplateRevision,
			PluginID: pluginID, PluginVersion: pluginVersion, PluginPackageSet: packageChanged,
			MaxRemoteOperations: int32(maxRemoteOperations), MaxRemoteOperationsSet: request.MaxRemoteOperations != nil,
			Priority: int32(priority), PrioritySet: request.Priority != nil,
			Weight: int32(weight), WeightSet: request.Weight != nil,
		})
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("update Channel configuration", err)
		}
		if changed != 1 {
			return controlplane.ChannelRecord{}, controlplane.ErrChannelVersionConflict
		}
		if needsRouteRebind || request.ApplyRoutingToModels {
			if err := updateChannelModelRevisions(ctx, tx, request, adapterRevision, templateRevision, protocolChanged, priority, weight); err != nil {
				return controlplane.ChannelRecord{}, err
			}
		}
		row, err := queries.GetOperatorChannel(ctx, postgresdb.GetOperatorChannelParams{TenantID: request.TenantID, ID: request.ChannelID})
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("project Channel configuration", err)
		}
		return decodeChannelRecordRow(row)
	})
}

func sameStringPtr(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func decodeChannelConfigRow(row postgresdb.LockOperatorChannelConfigRow) (controlplane.ChannelRecord, error) {
	createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return controlplane.ChannelRecord{}, providerStatusWriteError("decode Channel configuration", err)
	}
	return controlplane.ChannelRecord{ID: row.ID, TenantID: row.TenantID, Name: row.Name, Protocol: row.Protocol,
		AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion, BaseURL: row.BaseUrl, Status: row.Status,
		ConfigVersion: row.ConfigVersion, Priority: int(row.Priority), Weight: int(row.Weight), MaxRemoteOperations: int(row.MaxRemoteOperations),
		CreatedAt: createdAt, UpdatedAt: updatedAt}, nil
}

func decodeChannelRecordRow(row postgresdb.GetOperatorChannelRow) (controlplane.ChannelRecord, error) {
	createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return controlplane.ChannelRecord{}, providerStatusWriteError("decode Channel configuration", err)
	}
	return controlplane.ChannelRecord{ID: row.ID, TenantID: row.TenantID, Name: row.Name, Protocol: row.Protocol,
		AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion, BaseURL: row.BaseUrl, Status: row.Status,
		ConfigVersion: row.ConfigVersion, Priority: int(row.Priority), Weight: int(row.Weight), MaxRemoteOperations: int(row.MaxRemoteOperations),
		CreatedAt: createdAt, UpdatedAt: updatedAt}, nil
}

// UpdateChannelStatus changes only configuration. Already resolved executors
// and in-flight upstream requests are outside this transaction's boundary.
func (repository *OperatorRepository) UpdateChannelStatus(ctx context.Context, request controlplane.ChannelStatusUpdate) (controlplane.ChannelRecord, error) {
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, queries *postgresdb.Queries) (controlplane.ChannelRecord, error) {
		current, err := queries.LockOperatorChannelStatus(ctx, postgresdb.LockOperatorChannelStatusParams{TenantID: request.TenantID, ID: request.ChannelID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.ChannelRecord{}, controlplane.ErrChannelNotFound
		}
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("lock Channel status", err)
		}
		if current.ConfigVersion != request.ExpectedVersion {
			return controlplane.ChannelRecord{}, controlplane.ErrChannelVersionConflict
		}
		if current.Status != request.Status {
			changed, err := queries.UpdateOperatorChannelStatus(ctx, postgresdb.UpdateOperatorChannelStatusParams{
				TenantID: request.TenantID, ID: request.ChannelID, Status: request.Status, ExpectedVersion: request.ExpectedVersion,
			})
			if err != nil {
				return controlplane.ChannelRecord{}, providerStatusWriteError("update Channel status", err)
			}
			if changed != 1 {
				return controlplane.ChannelRecord{}, controlplane.ErrChannelVersionConflict
			}
		}
		row, err := queries.GetOperatorChannel(ctx, postgresdb.GetOperatorChannelParams{TenantID: request.TenantID, ID: request.ChannelID})
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("project Channel status", err)
		}
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return controlplane.ChannelRecord{}, providerStatusWriteError("decode Channel status", err)
		}
		return controlplane.ChannelRecord{
			ID: row.ID, TenantID: row.TenantID, Name: row.Name, Protocol: row.Protocol,
			AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion,
			BaseURL: row.BaseUrl, Status: row.Status, ConfigVersion: row.ConfigVersion,
			Priority: int(row.Priority), Weight: int(row.Weight),
			MaxRemoteOperations: int(row.MaxRemoteOperations), CreatedAt: createdAt, UpdatedAt: updatedAt,
		}, nil
	})
}

// UpdateCredentialStatus does not require decryption or modify key_version.
func (repository *OperatorRepository) UpdateCredentialStatus(ctx context.Context, request controlplane.CredentialStatusUpdate) (controlplane.CredentialRecord, error) {
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, queries *postgresdb.Queries) (controlplane.CredentialRecord, error) {
		// Only activation can add an unseen active Key during replacement.
		// Disabling already serializes on the credential row and need not block
		// unrelated Keys or Channel status changes.
		if request.Status == "ACTIVE" {
			if _, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID}); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return controlplane.CredentialRecord{}, controlplane.ErrCredentialNotFound
				}
				return controlplane.CredentialRecord{}, providerStatusWriteError("lock Credential channel", err)
			}
		}
		current, err := queries.LockOperatorCredentialStatus(ctx, postgresdb.LockOperatorCredentialStatusParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ID: request.CredentialID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.CredentialRecord{}, controlplane.ErrCredentialNotFound
		}
		if err != nil {
			return controlplane.CredentialRecord{}, providerStatusWriteError("lock Credential status", err)
		}
		if current.ConfigVersion != request.ExpectedVersion {
			return controlplane.CredentialRecord{}, controlplane.ErrCredentialVersionConflict
		}
		if request.Status == "ACTIVE" && current.Status != "ACTIVE" {
			active, err := queries.LockOperatorActiveChannelCredentials(ctx, postgresdb.LockOperatorActiveChannelCredentialsParams{TenantID: request.TenantID, ChannelID: request.ChannelID})
			if err != nil {
				return controlplane.CredentialRecord{}, providerStatusWriteError("read current channel Key", err)
			}
			if len(active) != 0 {
				return controlplane.CredentialRecord{}, controlplane.ErrCredentialConflict
			}
		}
		if current.Status != request.Status {
			changed, err := queries.UpdateOperatorCredentialStatus(ctx, postgresdb.UpdateOperatorCredentialStatusParams{
				TenantID: request.TenantID, ChannelID: request.ChannelID, ID: request.CredentialID,
				Status: request.Status, ExpectedVersion: request.ExpectedVersion,
			})
			if err != nil {
				return controlplane.CredentialRecord{}, providerStatusWriteError("update Credential status", err)
			}
			if changed != 1 {
				return controlplane.CredentialRecord{}, controlplane.ErrCredentialVersionConflict
			}
		}
		row, err := queries.GetOperatorCredential(ctx, postgresdb.GetOperatorCredentialParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ID: request.CredentialID})
		if err != nil {
			return controlplane.CredentialRecord{}, providerStatusWriteError("project Credential status", err)
		}
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return controlplane.CredentialRecord{}, providerStatusWriteError("decode Credential status", err)
		}
		return controlplane.CredentialRecord{
			ID: row.ID, TenantID: row.TenantID, ChannelID: row.ChannelID, Name: row.Name,
			SecretConfigured: row.SecretConfigured, KeyVersion: row.KeyVersion, Status: row.Status, ConfigVersion: row.ConfigVersion,
			Priority: int(row.Priority), Weight: int(row.Weight),
			CreatedAt: createdAt, UpdatedAt: updatedAt,
		}, nil
	})
}

// Keep pool acquisition, row locking, mutation, and metadata projection
// inside one bounded transaction. There is no application-wide configuration lock.
func providerStatusTransaction[T any](ctx context.Context, repository *OperatorRepository, apply func(context.Context, *postgresdb.Queries) (T, error)) (T, error) {
	return providerStatusTxTransaction(ctx, repository, func(ctx context.Context, _ pgx.Tx, queries *postgresdb.Queries) (T, error) {
		return apply(ctx, queries)
	})
}

func providerStatusTxTransaction[T any](ctx context.Context, repository *OperatorRepository, apply func(context.Context, pgx.Tx, *postgresdb.Queries) (T, error)) (T, error) {
	var empty T
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return empty, controlplane.ErrProviderConfigUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return empty, providerStatusWriteError("begin Provider status transaction", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer rollbackCancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '2s', true), set_config('statement_timeout', '5s', true)`); err != nil {
		return empty, providerStatusWriteError("bound Provider status transaction", err)
	}
	record, err := apply(ctx, tx, repository.queries.WithTx(tx))
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return empty, providerStatusWriteError("commit Provider status transaction", err)
	}
	return record, nil
}

func providerStatusWriteError(operation string, err error) error {
	return fmt.Errorf("%w: %s: %w", controlplane.ErrProviderConfigUnavailable, operation, err)
}
