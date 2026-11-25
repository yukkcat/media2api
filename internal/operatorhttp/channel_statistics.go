package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type channelStatisticsReader interface {
	GetChannelStatistics(context.Context, string, []string, controlplane.StatisticsQuery) (controlplane.ChannelStatistics, error)
}

func (adapter *Adapter) GetChannelStatistics(ctx context.Context, r generated.GetChannelStatisticsRequestObject) (generated.GetChannelStatisticsResponseObject, error) {
	reader, ok := adapter.catalog.(channelStatisticsReader)
	if !ok {
		return generated.GetChannelStatistics503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "渠道统计暂不可用")}}, nil
	}
	stats, err := reader.GetChannelStatistics(ctx, r.TenantId, r.Params.ChannelIds, controlplane.StatisticsQuery{From: r.Params.From, To: r.Params.To})
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetChannelStatistics400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read channel statistics failed", "error", err)
		return generated.GetChannelStatistics500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "渠道统计读取失败"))}, nil
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		return nil, err
	}
	var result generated.GetChannelStatistics200JSONResponse
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}
