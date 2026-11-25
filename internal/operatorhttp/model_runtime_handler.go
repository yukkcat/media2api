package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// GetModelRuntimes returns only the short-lived public-model permit counts.
// Configuration and route candidates remain on ListModelRouting, so polling
// this endpoint does not reread the model catalog.
func (adapter *Adapter) GetModelRuntimes(ctx context.Context, request generated.GetModelRuntimesRequestObject) (generated.GetModelRuntimesResponseObject, error) {
	if adapter.modelRuntime == nil {
		return modelRuntimeUnavailable(ctx), nil
	}
	modelIDs := make([]string, len(request.Params.ModelIds))
	seen := make(map[string]struct{}, len(modelIDs))
	if len(modelIDs) == 0 || len(modelIDs) > MaxModelRuntimeBatch {
		return generated.GetModelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "model_ids must contain 1 to 100 IDs"))}, nil
	}
	for index, id := range request.Params.ModelIds {
		modelID := string(id)
		if _, duplicate := seen[modelID]; duplicate {
			return generated.GetModelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "model_ids must be distinct"))}, nil
		}
		seen[modelID] = struct{}{}
		modelIDs[index] = modelID
	}
	counts, capturedAt, err := adapter.modelRuntime.ReadModelRuntimesByIDs(ctx, string(request.TenantId), modelIDs)
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrPublicModelNotFound):
			return generated.GetModelRuntimes404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "parent_not_found", "A Model was not found in this Tenant"))}, nil
		case errors.Is(err, controlplane.ErrInvalidArgument):
			return generated.GetModelRuntimes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		case errors.Is(err, controlplane.ErrModelRoutingUnavailable), errors.Is(err, controlplane.ErrModelConfigUnavailable), errors.Is(err, ErrChannelRuntimeUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return modelRuntimeUnavailable(ctx), nil
		default:
			adapter.logger.Error("Model runtime batch read failed", "request_id", requestID(ctx), "error", err)
			return generated.GetModelRuntimes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
		}
	}
	if capturedAt.IsZero() || len(counts) != len(modelIDs) {
		adapter.logger.Error("Model runtime batch read returned an invalid snapshot", "request_id", requestID(ctx))
		return generated.GetModelRuntimes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "The Model runtime snapshot is invalid"))}, nil
	}
	data := make([]generated.ModelRuntime, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		count, exists := counts[modelID]
		if !exists || count < 0 {
			adapter.logger.Error("Model runtime batch read returned an incomplete snapshot", "request_id", requestID(ctx))
			return generated.GetModelRuntimes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "The Model runtime snapshot is invalid"))}, nil
		}
		data = append(data, generated.ModelRuntime{ModelId: generated.PublicModelID(modelID), CurrentConcurrency: count, CapturedAt: capturedAt})
	}
	return generated.GetModelRuntimes200JSONResponse{Data: data}, nil
}

func modelRuntimeUnavailable(ctx context.Context) generated.GetModelRuntimes503JSONResponse {
	retryAfter := 1
	return generated.GetModelRuntimes503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{
		Body:    apiError(ctx, "operator_unavailable", "Model runtime is temporarily unavailable"),
		Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter},
	}}
}
