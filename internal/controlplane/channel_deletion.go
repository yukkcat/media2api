package controlplane

import (
	"context"
	"fmt"
)

type ChannelDeletion struct {
	TenantID, ChannelID string
	ExpectedVersion     int64
}

type ChannelDeletionStore interface {
	DeleteManagedChannel(context.Context, ChannelDeletion) error
}

func (manager *ProviderConfigManager) DeleteManagedChannel(ctx context.Context, request ChannelDeletion) error {
	if manager == nil {
		return ErrProviderConfigUnavailable
	}
	store, ok := manager.store.(ChannelDeletionStore)
	if !ok {
		return ErrProviderConfigUnavailable
	}
	var err error
	request.TenantID, err = DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return fmt.Errorf("%w: invalid tenant", ErrInvalidArgument)
	}
	request.ChannelID, err = DecodeID(request.ChannelID, IDChannel)
	if err != nil || request.ExpectedVersion < 1 {
		return fmt.Errorf("%w: current channel version is required", ErrInvalidArgument)
	}
	return store.DeleteManagedChannel(ctx, request)
}
