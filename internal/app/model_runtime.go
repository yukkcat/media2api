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

// Input is the already tenant-authorized, bounded model-routing page of raw
// database records. Public ID prefixes are added only at the HTTP boundary.
// Counts are batched independently of aliases pointing to one resource.
func (reader channelRuntimeReader) ReadModelRuntimes(ctx context.Context, entries []controlplane.ModelRoutingRecord) (operatorhttp.ModelRuntimeCounts, error) {
	result := operatorhttp.ModelRuntimeCounts{Models: map[string]int{}, ChannelModels: map[string]int{}}
	if reader.projections == nil {
		return result, operatorhttp.ErrChannelRuntimeUnavailable
	}
	models, resources := map[string]string{}, map[string]string{}
	for _, entry := range entries {
		if _, err := controlplane.EncodeID(entry.Model.ID, controlplane.IDPublicModel); err != nil {
			return result, err
		}
		models[entry.Model.ID] = entry.Model.ID
		for _, route := range entry.Routes {
			if _, err := controlplane.EncodeID(route.ChannelID, controlplane.IDChannel); err != nil {
				return result, err
			}
			resources[operatorhttp.ChannelModelRuntimeKey(route.ChannelID, route.UpstreamModelID)] = scheduling.ChannelModelScopeID(route.ChannelID, route.UpstreamModelID)
		}
	}
	read := func(scope scheduling.PermitScope, identities map[string]string, destination map[string]int) error {
		ids := []string{}
		seen := map[string]bool{}
		counts := map[string]int{}
		for _, id := range identities {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		for offset := 0; offset < len(ids); offset += 100 {
			batch, at, err := reader.projections.ReadPermitCounts(ctx, reader.domain, scope, ids[offset:min(offset+100, len(ids))])
			if err != nil {
				return err
			}
			for id, count := range batch {
				counts[id] = count
			}
			result.CapturedAt = at
		}
		for public, id := range identities {
			count, ok := counts[id]
			if !ok || count < 0 {
				return operatorhttp.ErrChannelRuntimeUnavailable
			}
			destination[public] = count
		}
		return nil
	}
	if err := read(scheduling.PermitScopePublicModel, models, result.Models); err != nil {
		return result, err
	}
	if err := read(scheduling.PermitScopeChannelModel, resources, result.ChannelModels); err != nil {
		return result, err
	}
	if result.CapturedAt.IsZero() {
		result.CapturedAt = time.Now().UTC()
	}
	return result, nil
}

// ReadModelRuntimesByIDs reads only public-model permit counts. The tenant ID
// is validated at this seam so callers cannot accidentally use an unscoped
// identifier; ownership is established by the tenant-scoped model catalog
// that supplied the IDs.
func (reader channelRuntimeReader) ReadModelRuntimesByIDs(ctx context.Context, tenantID string, modelIDs []string) (map[string]int, time.Time, error) {
	if reader.projections == nil {
		return nil, time.Time{}, operatorhttp.ErrChannelRuntimeUnavailable
	}
	if len(modelIDs) == 0 || len(modelIDs) > operatorhttp.MaxModelRuntimeBatch {
		return nil, time.Time{}, fmt.Errorf("%w: model_ids must contain 1 to %d IDs", controlplane.ErrInvalidArgument, operatorhttp.MaxModelRuntimeBatch)
	}
	rawTenantID, err := controlplane.DecodeID(tenantID, controlplane.IDTenant)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: tenant_id: %w", controlplane.ErrInvalidArgument, err)
	}
	rawIDs := make([]string, len(modelIDs))
	seen := make(map[string]struct{}, len(modelIDs))
	for index, modelID := range modelIDs {
		rawID, err := controlplane.DecodeID(modelID, controlplane.IDPublicModel)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("%w: model_ids: %w", controlplane.ErrInvalidArgument, err)
		}
		if _, duplicate := seen[rawID]; duplicate {
			return nil, time.Time{}, fmt.Errorf("%w: model_ids must be distinct", controlplane.ErrInvalidArgument)
		}
		seen[rawID] = struct{}{}
		rawIDs[index] = rawID
	}
	if reader.models == nil {
		return nil, time.Time{}, operatorhttp.ErrChannelRuntimeUnavailable
	}
	models, err := reader.models.ListPublicModelsByIDs(ctx, rawTenantID, rawIDs)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(models) != len(rawIDs) {
		return nil, time.Time{}, controlplane.ErrPublicModelNotFound
	}
	owned := make(map[string]struct{}, len(models))
	for _, model := range models {
		if model.TenantID != rawTenantID {
			return nil, time.Time{}, controlplane.ErrPublicModelNotFound
		}
		if _, requested := seen[model.ID]; !requested {
			return nil, time.Time{}, controlplane.ErrPublicModelNotFound
		}
		if _, duplicate := owned[model.ID]; duplicate {
			return nil, time.Time{}, controlplane.ErrPublicModelNotFound
		}
		owned[model.ID] = struct{}{}
	}
	if len(owned) != len(rawIDs) {
		return nil, time.Time{}, controlplane.ErrPublicModelNotFound
	}
	counts, capturedAt, err := reader.projections.ReadPermitCounts(ctx, reader.domain, scheduling.PermitScopePublicModel, rawIDs)
	if err != nil {
		if errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, time.Time{}, operatorhttp.ErrChannelRuntimeUnavailable
		}
		return nil, time.Time{}, err
	}
	result := make(map[string]int, len(modelIDs))
	for index, rawID := range rawIDs {
		count, ok := counts[rawID]
		if !ok || count < 0 {
			return nil, time.Time{}, operatorhttp.ErrChannelRuntimeUnavailable
		}
		result[modelIDs[index]] = count
	}
	if capturedAt.IsZero() {
		return nil, time.Time{}, operatorhttp.ErrChannelRuntimeUnavailable
	}
	return result, capturedAt, nil
}
