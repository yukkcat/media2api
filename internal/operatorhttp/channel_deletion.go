package operatorhttp

import (
	"context"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type channelDeletionManager interface {
	DeleteManagedChannel(context.Context, controlplane.ChannelDeletion) error
}

func (adapter *Adapter) DeleteManagedChannel(ctx context.Context, request generated.DeleteManagedChannelRequestObject) (generated.DeleteManagedChannelResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelDeletionManager)
	if !ok {
		return adapter.deleteManagedChannelFailure(ctx, controlplane.ErrProviderConfigUnavailable), nil
	}
	if request.Body == nil {
		return adapter.deleteManagedChannelFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	err := manager.DeleteManagedChannel(ctx, controlplane.ChannelDeletion{TenantID: string(request.TenantId), ChannelID: string(request.ChannelId), ExpectedVersion: request.Body.ExpectedVersion})
	if err != nil {
		return adapter.deleteManagedChannelFailure(ctx, err), nil
	}
	return generated.DeleteManagedChannel200JSONResponse{Deleted: true}, nil
}

func (adapter *Adapter) deleteManagedChannelFailure(ctx context.Context, err error) generated.DeleteManagedChannelResponseObject {
	failure := classifyProviderConfigFailure(err)
	adapter.logProviderConfigFailure(ctx, "delete Channel", err, failure)
	switch failure.status {
	case 400:
		return generated.DeleteManagedChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.DeleteManagedChannel404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.DeleteManagedChannel409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		return generated.DeleteManagedChannel503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message)}}
	default:
		return generated.DeleteManagedChannel500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
