package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// ProviderConfigManager is the narrow control-plane write seam. HTTP owns
// decoding and response projection; validation, ID allocation, encryption,
// and persistence remain behind this interface.
type ProviderConfigManager interface {
	CreateChannel(context.Context, controlplane.ChannelCreate) (controlplane.ChannelRecord, error)
	UpdateChannel(context.Context, controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error)
	UpdateChannelStatus(context.Context, controlplane.ChannelStatusUpdate) (controlplane.ChannelRecord, error)
}

func (adapter *Adapter) UpdateChannel(ctx context.Context, request generated.UpdateChannelRequestObject) (generated.UpdateChannelResponseObject, error) {
	if request.Body == nil {
		return generated.UpdateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Channel configuration request body is required"))}, nil
	}
	manager, err := adapter.providerConfigManager()
	if err != nil {
		return adapter.updateChannelFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.UpdateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	channelID, err := controlplane.DecodeID(string(request.ChannelId), controlplane.IDChannel)
	if err != nil {
		return generated.UpdateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	var credential *controlplane.ChannelCredentialChange
	if value := request.Body.Credential; value != nil {
		if value.Secret == nil {
			return adapter.updateChannelFailure(ctx, controlplane.ErrInvalidArgument), nil
		}
		credential = &controlplane.ChannelCredentialChange{Secret: []byte(*value.Secret)}
		value.Secret = nil
		defer clear(credential.Secret)
		if value.ReplacesCredentialId != nil {
			credential.ReplacesCredentialID = string(*value.ReplacesCredentialId)
		}
		if value.ExpectedVersion != nil {
			credential.ExpectedVersion = *value.ExpectedVersion
		}
	}
	var protocol *string
	if request.Body.Protocol != nil {
		value := string(*request.Body.Protocol)
		protocol = &value
	}
	applyRoutingToModels := request.Body.ApplyRoutingToModels != nil && *request.Body.ApplyRoutingToModels
	record, err := manager.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{
		Credential: credential,
		TenantID:   tenantID, ChannelID: channelID, Name: request.Body.Name,
		BaseURL: request.Body.BaseUrl, Protocol: protocol, AdapterRevision: request.Body.AdapterRevision, TemplateRevision: request.Body.TemplateRevision, PluginID: request.Body.PluginId, PluginVersion: request.Body.PluginVersion,
		Priority: request.Body.Priority, Weight: request.Body.Weight, ApplyRoutingToModels: applyRoutingToModels,
		MaxRemoteOperations: request.Body.MaxRemoteOperations, ExpectedVersion: request.Body.ExpectedVersion,
		Actor: defaultOperatorActor, Reason: "",
	})
	if err != nil {
		return adapter.updateChannelFailure(ctx, err), nil
	}
	metadata, err := toChannelRecord(record)
	if err != nil {
		return adapter.updateChannelFailure(ctx, err), nil
	}
	return generated.UpdateChannel200JSONResponse(metadata), nil
}

func (adapter *Adapter) updateChannelFailure(ctx context.Context, err error) generated.UpdateChannelResponseObject {
	failure := classifyProviderConfigFailure(err)
	adapter.logProviderConfigFailure(ctx, "update Channel", err, failure)
	switch failure.status {
	case 400:
		return generated.UpdateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.UpdateChannel404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.UpdateChannel409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.UpdateChannel503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.UpdateChannel500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

var errProviderConfigManagerUnavailable = errors.New("Provider configuration manager is unavailable")

func (adapter *Adapter) CreateChannel(ctx context.Context, request generated.CreateChannelRequestObject) (generated.CreateChannelResponseObject, error) {
	if request.Body == nil {
		return generated.CreateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Channel request body is required"))}, nil
	}
	manager, err := adapter.providerConfigManager()
	if err != nil {
		return adapter.createChannelFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.CreateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	status := ""
	if request.Body.Status != nil {
		status = string(*request.Body.Status)
	}
	adapterRevision := ""
	if request.Body.AdapterRevision != nil {
		adapterRevision = *request.Body.AdapterRevision
	}
	templateRevision := ""
	if request.Body.TemplateRevision != nil {
		templateRevision = *request.Body.TemplateRevision
	}
	pluginID, pluginVersion := "", ""
	if request.Body.PluginId != nil {
		pluginID = *request.Body.PluginId
	}
	if request.Body.PluginVersion != nil {
		pluginVersion = *request.Body.PluginVersion
	}
	priority, weight := 0, 1
	if request.Body.Priority != nil {
		priority = *request.Body.Priority
	}
	if request.Body.Weight != nil {
		weight = *request.Body.Weight
	}
	var initial *controlplane.InitialChannelCredential
	if source := request.Body.InitialCredential; source != nil {
		keyVersion, credentialStatus := "", ""
		if source.KeyVersion != nil {
			keyVersion = *source.KeyVersion
		}
		if source.Status != nil {
			credentialStatus = string(*source.Status)
		}
		initial = &controlplane.InitialChannelCredential{
			Config: controlplane.CredentialCreate{Name: source.Name, KeyVersion: keyVersion, Status: credentialStatus, Priority: 0, Weight: 1},
			Secret: []byte(*source.Secret),
		}
		*source.Secret = ""
		defer func() {
			for i := range initial.Secret {
				initial.Secret[i] = 0
			}
		}()
	}
	record, err := manager.CreateChannel(ctx, controlplane.ChannelCreate{
		TenantID: tenantID, Name: request.Body.Name, Protocol: string(request.Body.Protocol),
		AdapterRevision:  adapterRevision,
		TemplateRevision: templateRevision, PluginID: pluginID, PluginVersion: pluginVersion,
		BaseURL: request.Body.BaseUrl, Status: status, Priority: priority, Weight: weight, MaxRemoteOperations: request.Body.MaxRemoteOperations,
		InitialCredential: initial,
	})
	if err != nil {
		return adapter.createChannelFailure(ctx, err), nil
	}
	encoded, err := toChannelRecord(record)
	if err != nil {
		return adapter.createChannelFailure(ctx, err), nil
	}
	return generated.CreateChannel201JSONResponse(encoded), nil
}

func (adapter *Adapter) providerConfigManager() (ProviderConfigManager, error) {
	if adapter == nil || adapter.providerConfig == nil {
		return nil, errProviderConfigManagerUnavailable
	}
	return adapter.providerConfig, nil
}

type providerConfigFailure struct {
	status  int
	code    string
	message string
}

func classifyProviderConfigFailure(err error) providerConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return providerConfigFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrTenantNotFound), errors.Is(err, controlplane.ErrChannelNotFound):
		return providerConfigFailure{status: 404, code: "parent_not_found", message: "The requested Tenant or Channel was not found"}
	case errors.Is(err, controlplane.ErrCredentialNotFound):
		return providerConfigFailure{status: 404, code: "configuration_not_found", message: "The requested Credential was not found"}
	case errors.Is(err, controlplane.ErrChannelConflict), errors.Is(err, controlplane.ErrCredentialConflict):
		return providerConfigFailure{status: 409, code: "configuration_conflict", message: "The Provider configuration conflicts with an existing record"}
	case errors.Is(err, controlplane.ErrChannelVersionConflict), errors.Is(err, controlplane.ErrCredentialVersionConflict):
		return providerConfigFailure{status: 409, code: "configuration_version_conflict", message: "The Provider configuration version has changed"}
	case errors.Is(err, errProviderConfigManagerUnavailable), errors.Is(err, controlplane.ErrProviderConfigUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return providerConfigFailure{status: 503, code: "operator_unavailable", message: "Provider configuration management is temporarily unavailable"}
	default:
		return providerConfigFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) createChannelFailure(ctx context.Context, err error) generated.CreateChannelResponseObject {
	failure := classifyProviderConfigFailure(err)
	adapter.logProviderConfigFailure(ctx, "create Channel", err, failure)
	switch failure.status {
	case 400:
		return generated.CreateChannel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.CreateChannel404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateChannel409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateChannel503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateChannel500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) logProviderConfigFailure(ctx context.Context, operation string, err error, failure providerConfigFailure) {
	if failure.status == 500 {
		adapter.logger.Error("Provider configuration management failed", "operation", operation, "request_id", requestID(ctx), "error", err)
	}
}

func toChannelRecord(source controlplane.ChannelRecord) (generated.Channel, error) {
	id, err := controlplane.EncodeID(source.ID, controlplane.IDChannel)
	if err != nil {
		return generated.Channel{}, err
	}
	tenantID, err := controlplane.EncodeID(source.TenantID, controlplane.IDTenant)
	if err != nil {
		return generated.Channel{}, err
	}
	return generated.Channel{Id: id, TenantId: tenantID, Name: source.Name, Protocol: generated.ChannelProtocol(source.Protocol), AdapterRevision: optionalString(source.AdapterRevision), TemplateRevision: optionalString(source.TemplateRevision), PluginId: optionalString(source.PluginID), PluginVersion: optionalString(source.PluginVersion), BaseUrl: source.BaseURL, Status: generated.ChannelStatus(source.Status), ConfigVersion: source.ConfigVersion, Priority: source.Priority, Weight: source.Weight, MaxRemoteOperations: source.MaxRemoteOperations, CreatedAt: source.CreatedAt, UpdatedAt: source.UpdatedAt}, nil
}
