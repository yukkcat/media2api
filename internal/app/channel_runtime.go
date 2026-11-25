package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	"github.com/yukkcat/media2api/internal/scheduling"
)

type channelRuntimeCatalog interface {
	GetChannel(context.Context, string, string) (controlplane.ChannelRecord, error)
	GetChannels(context.Context, string, []string) ([]controlplane.ChannelRecord, error)
}

type modelRuntimeCatalog interface {
	ListPublicModelsByIDs(context.Context, string, []string) ([]controlplane.PublicModelRecord, error)
}

type channelPermitProjection interface {
	ReadPermitCount(context.Context, string, scheduling.PermitScope, string) (int, time.Time, error)
	ReadPermitCounts(context.Context, string, scheduling.PermitScope, []string) (map[string]int, time.Time, error)
}

// channelRuntimeReader joins durable Channel configuration with the
// short-lived Redis permit projection for the Operator runtime view.
type channelRuntimeReader struct {
	channels    channelRuntimeCatalog
	models      modelRuntimeCatalog
	projections channelPermitProjection
	domain      string
}

func (reader channelRuntimeReader) ReadChannelRuntime(ctx context.Context, tenantID, channelID string) (operatorhttp.ChannelRuntime, error) {
	if reader.channels == nil || reader.projections == nil {
		return operatorhttp.ChannelRuntime{}, operatorhttp.ErrChannelRuntimeUnavailable
	}
	rawTenantID, err := controlplane.DecodeID(tenantID, controlplane.IDTenant)
	if err != nil {
		return operatorhttp.ChannelRuntime{}, fmt.Errorf("%w: tenant_id: %w", controlplane.ErrInvalidArgument, err)
	}
	rawChannelID, err := controlplane.DecodeID(channelID, controlplane.IDChannel)
	if err != nil {
		return operatorhttp.ChannelRuntime{}, fmt.Errorf("%w: channel_id: %w", controlplane.ErrInvalidArgument, err)
	}
	channel, err := reader.channels.GetChannel(ctx, rawTenantID, rawChannelID)
	if err != nil {
		return operatorhttp.ChannelRuntime{}, err
	}
	if channel.TenantID != rawTenantID || channel.ID != rawChannelID {
		return operatorhttp.ChannelRuntime{}, controlplane.ErrChannelNotFound
	}
	inFlight, capturedAt, err := reader.projections.ReadPermitCount(ctx, reader.domain, scheduling.PermitScopeChannel, rawChannelID)
	if err != nil {
		if errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return operatorhttp.ChannelRuntime{}, operatorhttp.ErrChannelRuntimeUnavailable
		}
		return operatorhttp.ChannelRuntime{}, err
	}
	available := channel.MaxRemoteOperations - inFlight
	if available < 0 {
		available = 0
	}
	return operatorhttp.ChannelRuntime{InFlight: inFlight, Limit: channel.MaxRemoteOperations, Available: available, CapturedAt: capturedAt}, nil
}

func (reader channelRuntimeReader) ReadChannelRuntimes(ctx context.Context, tenantID string, channelIDs []string) (map[string]operatorhttp.ChannelRuntime, error) {
	if reader.channels == nil || reader.projections == nil {
		return nil, operatorhttp.ErrChannelRuntimeUnavailable
	}
	if len(channelIDs) == 0 || len(channelIDs) > operatorhttp.MaxChannelRuntimeBatch {
		return nil, fmt.Errorf("%w: channel_ids must contain 1 to %d IDs", controlplane.ErrInvalidArgument, operatorhttp.MaxChannelRuntimeBatch)
	}
	rawTenantID, err := controlplane.DecodeID(tenantID, controlplane.IDTenant)
	if err != nil {
		return nil, fmt.Errorf("%w: tenant_id: %w", controlplane.ErrInvalidArgument, err)
	}
	rawIDs := make([]string, len(channelIDs))
	publicIDs := make(map[string]string, len(channelIDs))
	for index, channelID := range channelIDs {
		rawID, err := controlplane.DecodeID(channelID, controlplane.IDChannel)
		if err != nil {
			return nil, fmt.Errorf("%w: channel_ids: %w", controlplane.ErrInvalidArgument, err)
		}
		if _, exists := publicIDs[rawID]; exists {
			return nil, fmt.Errorf("%w: channel_ids must be distinct", controlplane.ErrInvalidArgument)
		}
		rawIDs[index] = rawID
		publicIDs[rawID] = channelID
	}
	channels, err := reader.channels.GetChannels(ctx, rawTenantID, rawIDs)
	if err != nil {
		return nil, err
	}
	if len(channels) != len(rawIDs) {
		return nil, controlplane.ErrChannelNotFound
	}
	limits := make(map[string]int, len(channels))
	for _, channel := range channels {
		if _, requested := publicIDs[channel.ID]; !requested || channel.TenantID != rawTenantID {
			return nil, controlplane.ErrChannelNotFound
		}
		if _, duplicate := limits[channel.ID]; duplicate {
			return nil, controlplane.ErrChannelNotFound
		}
		limits[channel.ID] = channel.MaxRemoteOperations
	}
	counts, capturedAt, err := reader.projections.ReadPermitCounts(ctx, reader.domain, scheduling.PermitScopeChannel, rawIDs)
	if err != nil {
		if errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, operatorhttp.ErrChannelRuntimeUnavailable
		}
		return nil, err
	}
	result := make(map[string]operatorhttp.ChannelRuntime, len(channelIDs))
	for _, rawID := range rawIDs {
		inFlight, exists := counts[rawID]
		if !exists {
			return nil, operatorhttp.ErrChannelRuntimeUnavailable
		}
		limit := limits[rawID]
		result[publicIDs[rawID]] = operatorhttp.ChannelRuntime{InFlight: inFlight, Limit: limit, Available: max(limit-inFlight, 0), CapturedAt: capturedAt}
	}
	return result, nil
}
