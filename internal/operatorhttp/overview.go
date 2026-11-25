package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// overviewReader is intentionally a read-only composition of the existing
// Catalog statistics seams. It keeps the aggregate endpoint from introducing
// a second persistence model before the dashboard needs one.
type overviewReader interface {
	GetChannelStatistics(context.Context, string, []string, controlplane.StatisticsQuery) (controlplane.ChannelStatistics, error)
	GetModelStatistics(context.Context, string, []string, controlplane.StatisticsQuery) (controlplane.ModelStatistics, error)
	GetLatencyStatistics(context.Context, string, controlplane.StatisticsQuery) (controlplane.LatencyStatistics, error)
}

func (adapter *Adapter) GetTenantOverview(ctx context.Context, request generated.GetTenantOverviewRequestObject) (generated.GetTenantOverviewResponseObject, error) {
	reader, ok := adapter.catalog.(overviewReader)
	if !ok {
		return tenantOverviewUnavailable(ctx, "Overview statistics are temporarily unavailable"), nil
	}

	from, to, err := controlplane.ResolveStatisticsWindow(controlplane.StatisticsQuery{From: request.Params.From, To: request.Params.To}, time.Now().UTC())
	if err != nil {
		return generated.GetTenantOverview400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	query := controlplane.StatisticsQuery{From: &from, To: &to}
	tenantID := string(request.TenantId)
	var modelsPage controlplane.Page[controlplane.PublicModel]
	var channelsPage controlplane.Page[controlplane.Channel]
	var modelsErr, channelsErr error
	var reads sync.WaitGroup
	reads.Add(2)
	go func() {
		defer reads.Done()
		modelsPage, modelsErr = adapter.catalog.ListPublicModels(ctx, controlplane.ScopedPageRequest{TenantID: tenantID, Limit: controlplane.MaxPageLimit})
	}()
	go func() {
		defer reads.Done()
		channelsPage, channelsErr = adapter.catalog.ListChannels(ctx, controlplane.ScopedPageRequest{TenantID: tenantID, Limit: controlplane.MaxPageLimit})
	}()
	reads.Wait()
	if modelsErr != nil {
		return overviewCatalogError(ctx, adapter.logger, "list overview models", modelsErr)
	}
	if channelsErr != nil {
		return overviewCatalogError(ctx, adapter.logger, "list overview channels", channelsErr)
	}

	modelIDs := make([]string, 0, len(modelsPage.Data))
	for _, model := range modelsPage.Data {
		modelIDs = append(modelIDs, model.ID)
	}
	channelIDs := make([]string, 0, len(channelsPage.Data))
	for _, channel := range channelsPage.Data {
		channelIDs = append(channelIDs, channel.ID)
	}

	modelStats := controlplane.ModelStatistics{From: from, To: to, Data: []controlplane.ModelStatistic{}}
	channelStats := controlplane.ChannelStatistics{From: from, To: to, Data: []controlplane.ChannelStatistic{}}
	latencyStats := controlplane.LatencyStatistics{From: from, To: to}
	var modelStatsErr, channelStatsErr, latencyStatsErr error
	var runtimes map[string]ChannelRuntime
	var runtimeErr error
	readCount := 1 // Latency statistics are required for the overview summary.
	if len(modelIDs) > 0 {
		readCount++
	}
	if len(channelIDs) > 0 {
		readCount++
	}
	if len(channelIDs) > 0 && adapter.channelRuntime != nil {
		readCount++
	}
	reads.Add(readCount)
	if len(modelIDs) > 0 {
		go func() {
			defer reads.Done()
			modelStats, modelStatsErr = reader.GetModelStatistics(ctx, tenantID, modelIDs, query)
		}()
	}
	if len(channelIDs) > 0 {
		go func() {
			defer reads.Done()
			channelStats, channelStatsErr = reader.GetChannelStatistics(ctx, tenantID, channelIDs, query)
		}()
	}
	go func() {
		defer reads.Done()
		latencyStats, latencyStatsErr = reader.GetLatencyStatistics(ctx, tenantID, query)
	}()
	if len(channelIDs) > 0 && adapter.channelRuntime != nil {
		go func() {
			defer reads.Done()
			runtimes, runtimeErr = adapter.channelRuntime.ReadChannelRuntimes(ctx, tenantID, channelIDs)
		}()
	}
	reads.Wait()
	if modelStatsErr != nil {
		return overviewStatisticsError(ctx, adapter.logger, "read overview model statistics", modelStatsErr)
	}
	if channelStatsErr != nil {
		return overviewStatisticsError(ctx, adapter.logger, "read overview channel statistics", channelStatsErr)
	}
	if latencyStatsErr != nil {
		return overviewStatisticsError(ctx, adapter.logger, "read overview latency statistics", latencyStatsErr)
	}
	modelStatistics, err := overviewModelStatistics(modelStats)
	if err != nil {
		return nil, err
	}
	channelStatistics, err := overviewChannelStatistics(channelStats)
	if err != nil {
		return nil, err
	}

	modelByID := make(map[string]controlplane.ModelStatistic, len(modelStats.Data))
	for _, stat := range modelStats.Data {
		modelByID[stat.ModelID] = stat
	}
	channelByID := make(map[string]controlplane.ChannelStatistic, len(channelStats.Data))
	for _, stat := range channelStats.Data {
		channelByID[stat.ChannelID] = stat
	}

	result := generated.TenantOverview{
		GeneratedAt:       time.Now().UTC(),
		From:              from,
		To:                to,
		RuntimeAvailable:  len(channelIDs) == 0,
		Models:            make([]generated.TenantOverviewModel, 0, len(modelsPage.Data)),
		Channels:          make([]generated.TenantOverviewChannel, 0, len(channelsPage.Data)),
		ModelStatistics:   modelStatistics,
		ChannelStatistics: channelStatistics,
		Summary: generated.TenantOverviewSummary{
			CompletionSamples:   latencyStats.Completion.Samples,
			AverageCompletionMs: latencyStats.Completion.AverageMs,
			CompletionP50Ms:     latencyStats.Completion.P50Ms,
			CompletionP95Ms:     latencyStats.Completion.P95Ms,
		},
	}
	for _, stat := range modelStats.Data {
		result.Summary.Succeeded += stat.Succeeded
		result.Summary.Failed += stat.Failed
		result.Summary.InFlight += stat.InFlight
	}
	terminal := result.Summary.Succeeded + result.Summary.Failed
	if terminal > 0 {
		result.Summary.SuccessRate = float64(result.Summary.Succeeded) / float64(terminal)
	}

	for _, model := range modelsPage.Data {
		stat := modelByID[model.ID]
		result.Models = append(result.Models, generated.TenantOverviewModel{
			Id: model.ID, PublicId: model.PublicID, Status: generated.TenantOverviewModelStatus(model.Status), ActiveRevisionId: model.ActiveRevisionID,
			Succeeded: stat.Succeeded, Failed: stat.Failed, InFlight: stat.InFlight,
			LatencySamples: stat.LatencySamples, LatencyP50Ms: stat.LatencyP50Ms, LatencyP95Ms: stat.LatencyP95Ms,
		})
	}

	if len(channelIDs) > 0 && adapter.channelRuntime != nil {
		if runtimeErr == nil && len(runtimes) == len(channelIDs) {
			result.RuntimeAvailable = true
			for _, channelID := range channelIDs {
				if runtime, exists := runtimes[channelID]; !exists || !validChannelRuntime(runtime) {
					result.RuntimeAvailable = false
					break
				}
			}
		}
		if runtimeErr != nil && !errors.Is(runtimeErr, ErrChannelRuntimeUnavailable) && !errors.Is(runtimeErr, context.Canceled) && !errors.Is(runtimeErr, context.DeadlineExceeded) {
			adapter.logger.Warn("overview channel runtime unavailable", "request_id", requestID(ctx), "error", runtimeErr)
		}
	}
	for _, channel := range channelsPage.Data {
		stat := channelByID[channel.ID]
		item := generated.TenantOverviewChannel{
			Id: channel.ID, Name: channel.Name, Protocol: generated.TenantOverviewChannelProtocol(channel.Protocol), Status: generated.TenantOverviewChannelStatus(channel.Status),
			ModelCount: valueOrZero(channel.ModelCount), MaxRemoteOperations: channel.MaxRemoteOperations, Succeeded: stat.Succeeded, Failed: stat.Failed,
			LatencySamples: stat.LatencySamples, LatencyP50Ms: stat.LatencyP50Ms, LatencyP95Ms: stat.LatencyP95Ms,
		}
		if runtime, exists := runtimes[channel.ID]; exists && validChannelRuntime(runtime) {
			inFlight, limit, available := int64(runtime.InFlight), runtime.Limit, runtime.Available
			item.InFlight, item.Limit, item.Available, item.CapturedAt = &inFlight, &limit, &available, timePointer(runtime.CapturedAt)
			if result.RuntimeCapturedAt == nil || runtime.CapturedAt.After(*result.RuntimeCapturedAt) {
				result.RuntimeCapturedAt = timePointer(runtime.CapturedAt)
			}
		}
		result.Channels = append(result.Channels, item)
	}
	return generated.GetTenantOverview200JSONResponse(result), nil
}

func overviewModelStatistics(stats controlplane.ModelStatistics) (generated.ModelStatistics, error) {
	raw, err := json.Marshal(stats)
	if err != nil {
		return generated.ModelStatistics{}, err
	}
	var result generated.ModelStatistics
	if err = json.Unmarshal(raw, &result); err != nil {
		return generated.ModelStatistics{}, err
	}
	return result, nil
}

func overviewChannelStatistics(stats controlplane.ChannelStatistics) (generated.ChannelStatistics, error) {
	raw, err := json.Marshal(stats)
	if err != nil {
		return generated.ChannelStatistics{}, err
	}
	var result generated.ChannelStatistics
	if err = json.Unmarshal(raw, &result); err != nil {
		return generated.ChannelStatistics{}, err
	}
	return result, nil
}

func overviewCatalogError(ctx context.Context, logger *slog.Logger, operation string, err error) (generated.GetTenantOverviewResponseObject, error) {
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetTenantOverview400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	logger.Error(operation, "request_id", requestID(ctx), "error", err)
	return generated.GetTenantOverview500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
}

func overviewStatisticsError(ctx context.Context, logger *slog.Logger, operation string, err error) (generated.GetTenantOverviewResponseObject, error) {
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetTenantOverview400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if errors.Is(err, controlplane.ErrProviderConfigUnavailable) {
		return tenantOverviewUnavailable(ctx, "Overview statistics are temporarily unavailable"), nil
	}
	logger.Error(operation, "request_id", requestID(ctx), "error", err)
	return generated.GetTenantOverview500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
}

func tenantOverviewUnavailable(ctx context.Context, message string) generated.GetTenantOverview503JSONResponse {
	retryAfter := 1
	return generated.GetTenantOverview503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
}

func valueOrZero(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}
