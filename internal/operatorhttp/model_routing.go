package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ModelRoutingReader interface {
	ListModelRouting(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ModelRoutingRecord], error)
}

func (adapter *Adapter) ListModelRouting(ctx context.Context, request generated.ListModelRoutingRequestObject) (generated.ListModelRoutingResponseObject, error) {
	if adapter.modelRouting == nil {
		return generated.ListModelRouting503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "Model routing projection is temporarily unavailable")}}, nil
	}
	page, err := adapter.modelRouting.ListModelRouting(ctx, controlplane.ScopedPageRequest{TenantID: request.TenantId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrInvalidArgument):
			return generated.ListModelRouting400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		case errors.Is(err, controlplane.ErrModelRoutingUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return generated.ListModelRouting503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "Model routing projection is temporarily unavailable")}}, nil
		default:
			adapter.logger.Error("Operator model routing projection failed", "request_id", requestID(ctx), "error", err)
			return generated.ListModelRouting500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
		}
	}
	data := make([]generated.ModelRouting, 0, len(page.Data))
	for _, item := range page.Data {
		model, err := toPublicModelRecord(item.Model)
		if err != nil {
			return generated.ListModelRouting500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
		}
		entry := generated.ModelRouting{Model: model, Routes: make([]generated.Route, 0, len(item.Routes))}
		if item.Revision != nil {
			revision, err := toModelRevisionRecord(*item.Revision)
			if err != nil {
				return generated.ListModelRouting500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
			}
			entry.Revision = &revision
		}
		for _, route := range item.Routes {
			encoded, err := toRouteRecord(route)
			if err != nil {
				return generated.ListModelRouting500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
			}
			entry.Routes = append(entry.Routes, encoded)
		}
		data = append(data, entry)
	}
	var next *string
	if page.NextAfter != "" {
		value := page.NextAfter
		next = &value
	}
	return generated.ListModelRouting200JSONResponse{Object: generated.ModelRoutingPageObjectList, Data: data, NextAfter: next}, nil
}

var _ ModelRoutingReader = (*controlplane.ModelRoutingCatalog)(nil)
