package controlplane

import (
	"context"
	"fmt"
)

// UpdateChannel applies mutable connection metadata using the same optimistic
// locking boundary as status changes. The persistence adapter records an audit
// event and increments config_version atomically with the update.
func (manager *ProviderConfigManager) UpdateChannel(ctx context.Context, request ChannelConfigUpdate) (ChannelRecord, error) {
	if request.Credential != nil {
		defer clear(request.Credential.Secret)
	}
	if manager == nil || manager.store == nil {
		return ChannelRecord{}, ErrProviderConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return ChannelRecord{}, err
	}
	normalized, err := normalizeChannelConfigUpdate(request)
	if err != nil {
		return ChannelRecord{}, err
	}
	// The store validates the requested revision against the persisted protocol
	// while holding the Channel row lock, before any mutation or no-op return.
	normalized.plugins = manager.plugins
	if change := normalized.Credential; change != nil {
		store, ok := manager.store.(ChannelCredentialStore)
		if !ok || manager.sealer == nil {
			return ChannelRecord{}, ErrProviderConfigUnavailable
		}
		if (change.ReplacesCredentialID == "") != (change.ExpectedVersion == 0) || change.ExpectedVersion < 0 {
			return ChannelRecord{}, fmt.Errorf("%w: replacement requires Credential ID and version", ErrInvalidArgument)
		}
		previous := ""
		if change.ReplacesCredentialID != "" {
			previous, err = normalizeRawID(change.ReplacesCredentialID, IDCredential)
			if err != nil {
				return ChannelRecord{}, fmt.Errorf("%w: invalid replacement Credential ID", ErrInvalidArgument)
			}
		}
		config, id, envelope, err := manager.prepareCredential(CredentialCreate{TenantID: normalized.TenantID, ChannelID: normalized.ChannelID, Name: "渠道 Key", Weight: 1}, change.Secret)
		if err != nil {
			return ChannelRecord{}, err
		}
		normalized.Credential = nil
		return store.UpdateChannelWithCredential(ctx, normalized, SealedChannelCredential{ID: id, KeyVersion: config.KeyVersion, Envelope: envelope, ReplacesCredentialID: previous, ExpectedVersion: change.ExpectedVersion})
	}
	return manager.store.UpdateChannel(ctx, normalized)
}

// UpdateChannelStatus changes eligibility for new route selection and Submit.
// Poll, Cancel, and Reconcile may still resolve disabled configuration. Already
// resolved Executors and in-flight requests are not revoked by this operation.
func (manager *ProviderConfigManager) UpdateChannelStatus(ctx context.Context, request ChannelStatusUpdate) (ChannelRecord, error) {
	if manager == nil || manager.store == nil {
		return ChannelRecord{}, ErrProviderConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return ChannelRecord{}, err
	}
	var err error
	request.TenantID, request.ChannelID, err = normalizeProviderStatusIDs(request.TenantID, request.ChannelID)
	if err != nil {
		return ChannelRecord{}, err
	}
	if err := validateProviderStatusUpdate(request.Status, request.ExpectedVersion, request.Actor, request.Reason); err != nil {
		return ChannelRecord{}, err
	}
	return manager.store.UpdateChannelStatus(ctx, request)
}

// UpdateCredentialStatus never allocates an ID, reads/seals a secret, or rotates
// the encryption key version. Its lifecycle semantics match Channel status.
func (manager *ProviderConfigManager) UpdateCredentialStatus(ctx context.Context, request CredentialStatusUpdate) (CredentialRecord, error) {
	if manager == nil || manager.store == nil {
		return CredentialRecord{}, ErrProviderConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return CredentialRecord{}, err
	}
	var err error
	request.TenantID, request.ChannelID, err = normalizeProviderStatusIDs(request.TenantID, request.ChannelID)
	if err != nil {
		return CredentialRecord{}, err
	}
	request.CredentialID, err = normalizeRawID(request.CredentialID, IDCredential)
	if err != nil {
		return CredentialRecord{}, fmt.Errorf("%w: Credential ID is invalid", ErrInvalidArgument)
	}
	if err := validateProviderStatusUpdate(request.Status, request.ExpectedVersion, request.Actor, request.Reason); err != nil {
		return CredentialRecord{}, err
	}
	return manager.store.UpdateCredentialStatus(ctx, request)
}

func normalizeProviderStatusIDs(tenantID, channelID string) (string, string, error) {
	tenantID, err := normalizeRawID(tenantID, IDTenant)
	if err != nil {
		return "", "", fmt.Errorf("%w: Tenant ID is invalid", ErrInvalidArgument)
	}
	channelID, err = normalizeRawID(channelID, IDChannel)
	if err != nil {
		return "", "", fmt.Errorf("%w: Channel ID is invalid", ErrInvalidArgument)
	}
	return tenantID, channelID, nil
}

func validateProviderStatusUpdate(status string, expectedVersion int64, actor, reason string) error {
	if status != "ACTIVE" && status != "DISABLED" {
		return fmt.Errorf("%w: status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	if expectedVersion < 1 {
		return fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	if err := validateTemplateActor(actor); err != nil {
		return fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(reason); err != nil {
		return fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return nil
}
