package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) DeleteClientKey(ctx context.Context, request generated.DeleteClientKeyRequestObject) (generated.DeleteClientKeyResponseObject, error) {
	if request.Body == nil {
		return generated.DeleteClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Key deletion body is required"))}, nil
	}
	manager, err := adapter.clientKeyConfigManager()
	if err != nil {
		return adapter.deleteClientKeyFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.DeleteClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	clientKeyID, err := controlplane.DecodeID(string(request.ClientKeyId), controlplane.IDClientKey)
	if err != nil {
		return generated.DeleteClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	err = manager.DeleteClientKey(ctx, controlplane.ClientKeyDelete{
		TenantID: tenantID, ClientKeyID: clientKeyID, ExpectedVersion: request.Body.ExpectedVersion,
		Actor: defaultOperatorActor,
	})
	if err != nil {
		return adapter.deleteClientKeyFailure(ctx, err), nil
	}
	return generated.DeleteClientKey204Response{}, nil
}

func (adapter *Adapter) deleteClientKeyFailure(ctx context.Context, err error) generated.DeleteClientKeyResponseObject {
	failure := classifyClientKeyConfigFailure(err)
	if failure.status == 500 && !errors.Is(err, controlplane.ErrClientKeyVersionConflict) {
		adapter.logger.Error("Client Key deletion failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.DeleteClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.DeleteClientKey404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.DeleteClientKey409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.DeleteClientKey503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.DeleteClientKey500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
