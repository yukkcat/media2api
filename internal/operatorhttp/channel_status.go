package operatorhttp

import (
	"context"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) UpdateChannelStatus(ctx context.Context, request generated.UpdateChannelStatusRequestObject) (generated.UpdateChannelStatusResponseObject, error) {
	if request.Body == nil {
		return generated.UpdateChannelStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Channel status request body is required"))}, nil
	}
	manager, err := adapter.providerConfigManager()
	if err != nil {
		return adapter.updateChannelStatusFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.UpdateChannelStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	channelID, err := controlplane.DecodeID(string(request.ChannelId), controlplane.IDChannel)
	if err != nil {
		return generated.UpdateChannelStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	record, err := manager.UpdateChannelStatus(ctx, controlplane.ChannelStatusUpdate{
		TenantID: tenantID, ChannelID: channelID, Status: string(request.Body.Status),
		ExpectedVersion: request.Body.ExpectedVersion, Actor: defaultOperatorActor,
		Reason: "",
	})
	if err != nil {
		return adapter.updateChannelStatusFailure(ctx, err), nil
	}
	metadata, err := toChannelRecord(record)
	if err != nil {
		return adapter.updateChannelStatusFailure(ctx, err), nil
	}
	return generated.UpdateChannelStatus200JSONResponse(metadata), nil
}

func (adapter *Adapter) updateChannelStatusFailure(ctx context.Context, err error) generated.UpdateChannelStatusResponseObject {
	failure := classifyProviderStatusFailure(err)
	if failure.status == 500 {
		adapter.logger.Error("Channel status management failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.UpdateChannelStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.UpdateChannelStatus404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.UpdateChannelStatus409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.UpdateChannelStatus503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.UpdateChannelStatus500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
