package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type modelStatisticsReader interface {
	GetModelStatistics(context.Context, string, []string, controlplane.StatisticsQuery) (controlplane.ModelStatistics, error)
}

type latencyStatisticsReader interface {
	GetLatencyStatistics(context.Context, string, controlplane.StatisticsQuery) (controlplane.LatencyStatistics, error)
}

func (adapter *Adapter) GetModelStatistics(ctx context.Context, r generated.GetModelStatisticsRequestObject) (generated.GetModelStatisticsResponseObject, error) {
	reader, ok := adapter.catalog.(modelStatisticsReader)
	if !ok {
		return generated.GetModelStatistics503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "模型统计暂不可用")}}, nil
	}
	stats, err := reader.GetModelStatistics(ctx, r.TenantId, r.Params.ModelIds, controlplane.StatisticsQuery{From: r.Params.From, To: r.Params.To})
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetModelStatistics400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read model statistics failed", "error", err)
		return generated.GetModelStatistics500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "模型统计读取失败"))}, nil
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		return nil, err
	}
	var result generated.GetModelStatistics200JSONResponse
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (adapter *Adapter) GetLatencyStatistics(ctx context.Context, r generated.GetLatencyStatisticsRequestObject) (generated.GetLatencyStatisticsResponseObject, error) {
	reader, ok := adapter.catalog.(latencyStatisticsReader)
	if !ok {
		return generated.GetLatencyStatistics503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "耗时统计暂不可用")}}, nil
	}
	stats, err := reader.GetLatencyStatistics(ctx, r.TenantId, controlplane.StatisticsQuery{From: r.Params.From, To: r.Params.To})
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetLatencyStatistics400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read latency statistics failed", "error", err)
		return generated.GetLatencyStatistics500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "耗时统计读取失败"))}, nil
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		return nil, err
	}
	var result generated.GetLatencyStatistics200JSONResponse
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}
