package operatorhttp

import (
	"context"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) SetClientKeyStatus(ctx context.Context, request generated.SetClientKeyStatusRequestObject) (generated.SetClientKeyStatusResponseObject, error) {
	if request.Body == nil {
		return generated.SetClientKeyStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Key status request body is required"))}, nil
	}
	manager, err := adapter.clientKeyConfigManager()
	if err != nil {
		return adapter.setClientKeyStatusFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.SetClientKeyStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	clientKeyID, err := controlplane.DecodeID(string(request.ClientKeyId), controlplane.IDClientKey)
	if err != nil {
		return generated.SetClientKeyStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	record, err := manager.SetClientKeyStatus(ctx, controlplane.ClientKeyStatusUpdate{
		TenantID: tenantID, ClientKeyID: clientKeyID, Status: string(request.Body.Status),
		ExpectedVersion: request.Body.ExpectedVersion, Actor: defaultOperatorActor,
		Reason: "",
	})
	if err != nil {
		return adapter.setClientKeyStatusFailure(ctx, err), nil
	}
	metadata, err := toClientKeyRecord(record)
	if err != nil {
		return adapter.setClientKeyStatusFailure(ctx, err), nil
	}
	return generated.SetClientKeyStatus200JSONResponse(metadata), nil
}

func (adapter *Adapter) setClientKeyStatusFailure(ctx context.Context, err error) generated.SetClientKeyStatusResponseObject {
	failure := classifyClientKeyConfigFailure(err)
	if failure.status == 500 {
		adapter.logger.Error("Client Key status management failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.SetClientKeyStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.SetClientKeyStatus404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.SetClientKeyStatus409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.SetClientKeyStatus503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.SetClientKeyStatus500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
