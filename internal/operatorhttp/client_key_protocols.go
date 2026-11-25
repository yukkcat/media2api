package operatorhttp

import (
	"context"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) SetClientKeyPolicy(ctx context.Context, request generated.SetClientKeyPolicyRequestObject) (generated.SetClientKeyPolicyResponseObject, error) {
	if request.Body == nil {
		return generated.SetClientKeyPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Key protocol request body is required"))}, nil
	}
	manager, err := adapter.clientKeyConfigManager()
	if err != nil {
		return adapter.setClientKeyPolicyFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.SetClientKeyPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	clientKeyID, err := controlplane.DecodeID(string(request.ClientKeyId), controlplane.IDClientKey)
	if err != nil {
		return generated.SetClientKeyPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	protocolManager, ok := manager.(controlplane.ClientKeyPolicyStore)
	if !ok {
		return adapter.setClientKeyPolicyFailure(ctx, controlplane.ErrClientKeyConfigUnavailable), nil
	}
	record, err := protocolManager.SetClientKeyPolicy(ctx, controlplane.ClientKeyPolicyUpdate{
		TenantID: tenantID, ClientKeyID: clientKeyID, ProtocolMode: string(request.Body.ProtocolMode), AllowedProtocols: request.Body.AllowedProtocols,
		ExpectedVersion: request.Body.ExpectedVersion, Actor: defaultOperatorActor,
		Reason: "", AllowedPublicModelIDs: request.Body.AllowedPublicModelIds,
	})
	if err != nil {
		return adapter.setClientKeyPolicyFailure(ctx, err), nil
	}
	metadata, err := toClientKeyRecord(record)
	if err != nil {
		return adapter.setClientKeyPolicyFailure(ctx, err), nil
	}
	return generated.SetClientKeyPolicy200JSONResponse(metadata), nil
}

func (adapter *Adapter) setClientKeyPolicyFailure(ctx context.Context, err error) generated.SetClientKeyPolicyResponseObject {
	failure := classifyClientKeyConfigFailure(err)
	if failure.status == 500 {
		adapter.logger.Error("Client Key protocol management failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.SetClientKeyPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.SetClientKeyPolicy404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.SetClientKeyPolicy409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.SetClientKeyPolicy503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.SetClientKeyPolicy500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}
