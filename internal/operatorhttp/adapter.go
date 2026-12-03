package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

func (adapter *Adapter) ListTenants(ctx context.Context, request generated.ListTenantsRequestObject) (generated.ListTenantsResponseObject, error) {
	page, err := adapter.catalog.ListTenants(ctx, controlplane.PageRequest{After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListTenants400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Tenant catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListTenants500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListTenants200JSONResponse(toTenantPage(page)), nil
}

func (adapter *Adapter) ListClientKeys(ctx context.Context, request generated.ListClientKeysRequestObject) (generated.ListClientKeysResponseObject, error) {
	page, err := adapter.catalog.ListClientKeys(ctx, controlplane.ScopedPageRequest{TenantID: request.TenantId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListClientKeys400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Client Key catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListClientKeys500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListClientKeys200JSONResponse(toClientKeyPage(page)), nil
}

func (adapter *Adapter) ListPublicModels(ctx context.Context, request generated.ListPublicModelsRequestObject) (generated.ListPublicModelsResponseObject, error) {
	page, err := adapter.catalog.ListPublicModels(ctx, controlplane.ScopedPageRequest{TenantID: request.TenantId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListPublicModels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Public Model catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListPublicModels500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListPublicModels200JSONResponse(toPublicModelPage(page)), nil
}

func (adapter *Adapter) ListModelRevisions(ctx context.Context, request generated.ListModelRevisionsRequestObject) (generated.ListModelRevisionsResponseObject, error) {
	page, err := adapter.catalog.ListModelRevisions(ctx, controlplane.ChildPageRequest{TenantID: request.TenantId, ParentID: request.PublicModelId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListModelRevisions400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Model Revision catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListModelRevisions500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListModelRevisions200JSONResponse(toModelRevisionPage(page)), nil
}

func (adapter *Adapter) ListChannels(ctx context.Context, request generated.ListChannelsRequestObject) (generated.ListChannelsResponseObject, error) {
	page, err := adapter.catalog.ListChannels(ctx, controlplane.ScopedPageRequest{
		TenantID: request.TenantId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit),
		AdapterRevision: stringValue(request.Params.AdapterRevision), Protocol: stringValue(request.Params.Protocol),
	})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListChannels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Channel catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListChannels500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListChannels200JSONResponse(toChannelPage(page)), nil
}

func (adapter *Adapter) GetChannelCredential(ctx context.Context, request generated.GetChannelCredentialRequestObject) (generated.GetChannelCredentialResponseObject, error) {
	page, err := adapter.catalog.ListCredentials(ctx, controlplane.ChildPageRequest{TenantID: request.TenantId, ParentID: request.ChannelId, Limit: 1})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.GetChannelCredential400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		if errors.Is(err, controlplane.ErrCredentialNotFound) {
			return generated.GetChannelCredential404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "configuration_not_found", "No active upstream Key is configured for this Channel"))}, nil
		}
		adapter.logger.Error("Operator Credential catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.GetChannelCredential500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	if len(page.Data) == 0 {
		return generated.GetChannelCredential404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "configuration_not_found", "No active upstream Key is configured for this Channel"))}, nil
	}
	return generated.GetChannelCredential200JSONResponse(toCredential(page.Data[0])), nil
}

func (adapter *Adapter) ListRoutes(ctx context.Context, request generated.ListRoutesRequestObject) (generated.ListRoutesResponseObject, error) {
	page, err := adapter.catalog.ListRoutes(ctx, controlplane.ChildPageRequest{TenantID: request.TenantId, ParentID: request.ModelRevisionId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListRoutes400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Route catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListRoutes500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListRoutes200JSONResponse(toRoutePage(page)), nil
}

func (adapter *Adapter) ListJobs(ctx context.Context, request generated.ListJobsRequestObject) (generated.ListJobsResponseObject, error) {
	if adapter.usageLogs == nil {
		return generated.ListJobs503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_logs_unavailable", "Usage logs are temporarily unavailable")}}, nil
	}
	status := ""
	if request.Params.Status != nil {
		status = string(*request.Params.Status)
	}
	outcome := ""
	if request.Params.ChannelOutcome != nil {
		outcome = string(*request.Params.ChannelOutcome)
	}
	deliveryMode := ""
	if request.Params.DeliveryMode != nil {
		deliveryMode = string(*request.Params.DeliveryMode)
	}
	timeField := ""
	if request.Params.TimeField != nil {
		timeField = string(*request.Params.TimeField)
	}
	page, err := adapter.usageLogs.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{
		ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: request.TenantId, After: stringValue(request.Params.After), Limit: intValue(request.Params.Limit)},
		Search:            stringValue(request.Params.Search), Status: status, Model: stringValue(request.Params.Model), ChannelID: stringValue(request.Params.ChannelId), ClientKeyID: stringValue(request.Params.ClientKeyId), From: request.Params.From, To: request.Params.To,
		DeliveryMode:      deliveryMode,
		TimeField:         timeField,
		ChannelOutcome:    outcome,
		IncludeArtifacts:  request.Params.IncludeArtifacts != nil && *request.Params.IncludeArtifacts,
		IncludeHidden:     request.Params.IncludeHidden != nil && *request.Params.IncludeHidden,
		ManagedImagesOnly: request.Params.ManagedImagesOnly != nil && *request.Params.ManagedImagesOnly,
	})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.ListJobs400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Usage Log catalog failed", "request_id", requestID(ctx), "error", err)
		return generated.ListJobs500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.ListJobs200JSONResponse(toUsageLogPage(page)), nil
}

func (adapter *Adapter) SimulateRoute(ctx context.Context, request generated.SimulateRouteRequestObject) (generated.SimulateRouteResponseObject, error) {
	if request.Body == nil {
		return generated.SimulateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Route simulation request body is required"))}, nil
	}
	canonical, err := toCanonicalRequest(request.Body.Request)
	if err != nil {
		return generated.SimulateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	result, err := adapter.simulator.Simulate(ctx, controlplane.SimulationRequest{
		TenantID: request.TenantId, ModelRevisionID: request.ModelRevisionId,
		SelectionSeed: request.Body.SelectionSeed, Request: canonical,
	})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.SimulateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		if errors.Is(err, providerhealth.ErrProjectionNotReady) || errors.Is(err, providerhealth.ErrProjectionCorrupt) || errors.Is(err, providerhealth.ErrSnapshotStale) {
			retryAfter := 1
			return generated.SimulateRoute503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{
				Body:    apiError(ctx, "provider_health_unavailable", "Provider Health Projection is temporarily unavailable"),
				Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter},
			}}, nil
		}
		adapter.logger.Error("Operator Route simulation failed", "request_id", requestID(ctx), "error", err)
		return generated.SimulateRoute500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.SimulateRoute200JSONResponse(toRouteSimulation(result)), nil
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
