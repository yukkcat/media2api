package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) RevealClientKey(ctx context.Context, request generated.RevealClientKeyRequestObject) (generated.RevealClientKeyResponseObject, error) {
	manager, ok := adapter.clientKeyConfig.(controlplane.ClientKeySecretManager)
	if !ok || manager == nil {
		return revealClientKeyFailure(ctx, adapter, controlplane.ErrClientKeyConfigUnavailable), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.RevealClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	clientKeyID, err := controlplane.DecodeID(string(request.ClientKeyId), controlplane.IDClientKey)
	if err != nil {
		return generated.RevealClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	secret, err := manager.RevealClientKey(ctx, controlplane.ClientKeySecretRequest{TenantID: tenantID, ClientKeyID: clientKeyID})
	if err != nil {
		return revealClientKeyFailure(ctx, adapter, err), nil
	}
	return generated.RevealClientKey200JSONResponse{ClientKey: secret}, nil
}

func revealClientKeyFailure(ctx context.Context, adapter *Adapter, err error) generated.RevealClientKeyResponseObject {
	failure := classifyClientKeyConfigFailure(err)
	if failure.status == 500 && !errors.Is(err, controlplane.ErrClientKeySecretUnavailable) && adapter != nil {
		adapter.logger.Error("Client Key reveal failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.RevealClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.RevealClientKey404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.RevealClientKey409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.RevealClientKey503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.RevealClientKey500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
