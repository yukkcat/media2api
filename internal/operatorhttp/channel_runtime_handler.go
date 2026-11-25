package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) GetChannelRuntime(ctx context.Context, request generated.GetChannelRuntimeRequestObject) (generated.GetChannelRuntimeResponseObject, error) {
	if adapter.channelRuntime == nil {
		return channelRuntimeUnavailable(ctx), nil
	}
	runtime, err := adapter.channelRuntime.ReadChannelRuntime(ctx, string(request.TenantId), string(request.ChannelId))
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrInvalidArgument):
			return generated.GetChannelRuntime400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		case errors.Is(err, controlplane.ErrChannelNotFound):
			return generated.GetChannelRuntime404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "parent_not_found", "The Channel was not found in this Tenant"))}, nil
		case errors.Is(err, ErrChannelRuntimeUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return channelRuntimeUnavailable(ctx), nil
		default:
			adapter.logger.Error("Channel runtime read failed", "request_id", requestID(ctx), "error", err)
			return generated.GetChannelRuntime500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
		}
	}
	if !validChannelRuntime(runtime) {
		adapter.logger.Error("Channel runtime read returned invalid snapshot", "request_id", requestID(ctx), "runtime", runtime)
		return generated.GetChannelRuntime500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "The Channel runtime snapshot is invalid"))}, nil
	}
	return generated.GetChannelRuntime200JSONResponse{
		InFlight: runtime.InFlight, Limit: runtime.Limit, Available: runtime.Available, CapturedAt: runtime.CapturedAt,
	}, nil
}

func (adapter *Adapter) GetChannelRuntimes(ctx context.Context, request generated.GetChannelRuntimesRequestObject) (generated.GetChannelRuntimesResponseObject, error) {
	if adapter.channelRuntime == nil {
		return generated.GetChannelRuntimes503JSONResponse(channelRuntimeUnavailable(ctx)), nil
	}
	channelIDs := make([]string, len(request.Params.ChannelIds))
	seen := make(map[string]struct{}, len(channelIDs))
	if len(channelIDs) == 0 || len(channelIDs) > MaxChannelRuntimeBatch {
		return generated.GetChannelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "channel_ids must contain 1 to 100 IDs"))}, nil
	}
	for index, id := range request.Params.ChannelIds {
		channelID := string(id)
		if _, duplicate := seen[channelID]; duplicate {
			return generated.GetChannelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "channel_ids must be distinct"))}, nil
		}
		seen[channelID] = struct{}{}
		channelIDs[index] = channelID
	}
	runtimes, err := adapter.channelRuntime.ReadChannelRuntimes(ctx, string(request.TenantId), channelIDs)
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrInvalidArgument):
			return generated.GetChannelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		case errors.Is(err, controlplane.ErrChannelNotFound):
			return generated.GetChannelRuntimes404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "parent_not_found", "A Channel was not found in this Tenant"))}, nil
		case errors.Is(err, ErrChannelRuntimeUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return generated.GetChannelRuntimes503JSONResponse(channelRuntimeUnavailable(ctx)), nil
		default:
			adapter.logger.Error("Channel runtime batch read failed", "request_id", requestID(ctx), "error", err)
			return generated.GetChannelRuntimes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
		}
	}
	data := make([]generated.ChannelRuntimeEntry, 0, len(channelIDs))
	for _, channelID := range channelIDs {
		runtime, exists := runtimes[channelID]
		if !exists || !validChannelRuntime(runtime) || len(runtimes) != len(channelIDs) {
			adapter.logger.Error("Channel runtime batch read returned invalid snapshot", "request_id", requestID(ctx))
			return generated.GetChannelRuntimes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "The Channel runtime snapshot is invalid"))}, nil
		}
		data = append(data, generated.ChannelRuntimeEntry{ChannelId: generated.ChannelID(channelID), InFlight: runtime.InFlight, Limit: runtime.Limit, Available: runtime.Available, CapturedAt: runtime.CapturedAt})
	}
	return generated.GetChannelRuntimes200JSONResponse{Data: data}, nil
}

func validChannelRuntime(runtime ChannelRuntime) bool {
	return runtime.Limit >= 0 && runtime.InFlight >= 0 && runtime.Available == max(runtime.Limit-runtime.InFlight, 0) && !runtime.CapturedAt.IsZero()
}

func channelRuntimeUnavailable(ctx context.Context) generated.GetChannelRuntime503JSONResponse {
	retryAfter := 1
	return generated.GetChannelRuntime503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{
		Body:    apiError(ctx, "operator_unavailable", "Channel runtime is temporarily unavailable"),
		Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter},
	}}
}
