package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// ClientKeyConfigManager is the narrow Operator write seam for caller
// credentials. The manager generates and returns the plaintext token once;
// the HTTP adapter only projects it into the create response. Status changes
// use a configuration version and return metadata without credential material.
type ClientKeyConfigManager interface {
	CreateClientKey(context.Context, controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error)
	SetClientKeyStatus(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error)
	DeleteClientKey(context.Context, controlplane.ClientKeyDelete) error
}

var errClientKeyConfigManagerUnavailable = errors.New("Client Key configuration manager is unavailable")

func (adapter *Adapter) CreateClientKey(ctx context.Context, request generated.CreateClientKeyRequestObject) (generated.CreateClientKeyResponseObject, error) {
	if request.Body == nil {
		return generated.CreateClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Key request body is required"))}, nil
	}
	manager, err := adapter.clientKeyConfigManager()
	if err != nil {
		return adapter.createClientKeyFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.CreateClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	modelIDs := make([]string, 0, len(request.Body.AllowedPublicModelIds))
	for _, publicID := range request.Body.AllowedPublicModelIds {
		decoded, decodeErr := controlplane.DecodeID(string(publicID), controlplane.IDPublicModel)
		if decodeErr != nil {
			return generated.CreateClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", decodeErr.Error()))}, nil
		}
		modelIDs = append(modelIDs, decoded)
	}
	status := ""
	if request.Body.Status != nil {
		status = string(*request.Body.Status)
	}
	created, err := manager.CreateClientKey(ctx, controlplane.ClientKeyCreate{
		TenantID: tenantID,
		Status:   status,

		AllowedPublicModelIDs: modelIDs,
		ProtocolMode:          optionalProtocolMode(request.Body.ProtocolMode), AllowedProtocols: optionalProtocols(request.Body.AllowedProtocols),
	})
	if err != nil {
		return adapter.createClientKeyFailure(ctx, err), nil
	}
	metadata, err := toClientKeyRecord(created.Record)
	if err != nil {
		return adapter.createClientKeyFailure(ctx, err), nil
	}
	return generated.CreateClientKey201JSONResponse(generated.CreatedClientKey{ClientKey: created.Token, Metadata: metadata}), nil
}

func (adapter *Adapter) clientKeyConfigManager() (ClientKeyConfigManager, error) {
	if adapter == nil || adapter.clientKeyConfig == nil {
		return nil, errClientKeyConfigManagerUnavailable
	}
	return adapter.clientKeyConfig, nil
}

type clientKeyConfigFailure struct {
	status  int
	code    string
	message string
}

func classifyClientKeyConfigFailure(err error) clientKeyConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return clientKeyConfigFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrClientKeyNotFound):
		return clientKeyConfigFailure{status: 404, code: "client_key_not_found", message: "The requested Client Key was not found in this Tenant"}
	case errors.Is(err, controlplane.ErrClientKeyVersionConflict):
		return clientKeyConfigFailure{status: 409, code: "client_key_version_conflict", message: "The Client Key configuration version is stale"}
	case errors.Is(err, controlplane.ErrTenantNotFound), errors.Is(err, controlplane.ErrClientKeyModelNotFound):
		return clientKeyConfigFailure{status: 404, code: "parent_not_found", message: "The requested Tenant or Public Model was not found"}
	case errors.Is(err, controlplane.ErrClientKeyConflict):
		return clientKeyConfigFailure{status: 409, code: "configuration_conflict", message: "The Client Key conflicts with an existing record"}
	case errors.Is(err, controlplane.ErrClientKeySecretUnavailable):
		return clientKeyConfigFailure{status: 409, code: "client_key_secret_unavailable", message: "This Client Key was created before reversible secret storage was enabled; create a replacement Key"}
	case errors.Is(err, errClientKeyConfigManagerUnavailable), errors.Is(err, controlplane.ErrClientKeyConfigUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return clientKeyConfigFailure{status: 503, code: "operator_unavailable", message: "Client Key configuration management is temporarily unavailable"}
	default:
		return clientKeyConfigFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) createClientKeyFailure(ctx context.Context, err error) generated.CreateClientKeyResponseObject {
	failure := classifyClientKeyConfigFailure(err)
	if failure.status == 500 {
		adapter.logger.Error("Client Key configuration management failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.CreateClientKey400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.CreateClientKey404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateClientKey409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateClientKey503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateClientKey500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func toClientKeyRecord(source controlplane.ClientKeyRecord) (generated.ClientKey, error) {
	id, err := controlplane.EncodeID(source.ID, controlplane.IDClientKey)
	if err != nil {
		return generated.ClientKey{}, err
	}
	tenantID, err := controlplane.EncodeID(source.TenantID, controlplane.IDTenant)
	if err != nil {
		return generated.ClientKey{}, err
	}
	allowed := append([]string{}, source.AllowedModels...)
	return generated.ClientKey{
		Id: id, TenantId: tenantID, KeyPrefix: source.KeyPrefix,
		Status: generated.ClientKeyStatus(source.Status), ConfigVersion: source.ConfigVersion,
		ProtocolMode: clientKeyProtocolMode(source.ProtocolMode), AllowedProtocols: clientKeyProtocols(source.AllowedProtocols),
		AllowedModels: allowed, CreatedAt: source.CreatedAt, UpdatedAt: source.UpdatedAt, LastUsedAt: source.LastUsedAt,
	}, nil
}

var _ ClientKeyConfigManager = (*controlplane.ClientKeyConfigManagerImpl)(nil)

func optionalProtocolMode[T ~string](value *T) string {
	if value == nil {
		return "ALL"
	}
	return string(*value)
}
func optionalProtocols(value *[]string) []string {
	if value == nil {
		return nil
	}
	return append([]string{}, (*value)...)
}
func clientKeyProtocolMode(value string) *generated.ClientKeyProtocolMode {
	if value == "" {
		value = "ALL"
	}
	mode := generated.ClientKeyProtocolMode(value)
	return &mode
}
func clientKeyProtocols(value []string) *[]string { copy := append([]string{}, value...); return &copy }
