package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ChannelModelsReader interface {
	ListChannelModels(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.ChannelModelRecord], error)
}

func (adapter *Adapter) ListChannelModels(ctx context.Context, request generated.ListChannelModelsRequestObject) (generated.ListChannelModelsResponseObject, error) {
	if adapter.channelModels == nil {
		return channelModelsFailure(ctx, controlplane.ErrChannelModelsUnavailable), nil
	}
	page, err := adapter.channelModels.ListChannelModels(ctx, controlplane.ChildPageRequest{TenantID: request.TenantId, ParentID: request.ChannelId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		return channelModelsFailure(ctx, err), nil
	}
	result := generated.ChannelModelPage{Object: "list", Data: make([]generated.ChannelModel, 0, len(page.Data)), NextAfter: optionalStringValue(page.NextAfter)}
	for _, row := range page.Data {
		model, err := toPublicModelRecord(row.Model)
		if err != nil {
			return channelModelsFailure(ctx, err), nil
		}
		revision, err := toModelRevisionRecord(row.Revision)
		if err != nil {
			return channelModelsFailure(ctx, err), nil
		}
		route, err := toRouteRecord(row.Route)
		if err != nil {
			return channelModelsFailure(ctx, err), nil
		}
		result.Data = append(result.Data, generated.ChannelModel{Model: model, Revision: revision, Route: route})
	}
	return generated.ListChannelModels200JSONResponse(result), nil
}

func channelModelsFailure(ctx context.Context, err error) generated.ListChannelModelsResponseObject {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return generated.ListChannelModels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}
	case errors.Is(err, controlplane.ErrChannelNotFound):
		return generated.ListChannelModels404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "parent_not_found", "The Channel was not found in this Tenant"))}
	case errors.Is(err, controlplane.ErrChannelModelsUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return generated.ListChannelModels503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "Channel model mappings are temporarily unavailable")}}
	default:
		return generated.ListChannelModels500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}
	}
}

var _ ChannelModelsReader = (*controlplane.ChannelModelsCatalog)(nil)
