package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// RouteConfigManager is the narrow Operator write seam for Model Revision to
// upstream Channel bindings. HTTP only decodes public IDs and projects the
// result; PostgreSQL owns parent and protocol-template invariants.
type RouteConfigManager interface {
	CreateRoute(context.Context, controlplane.RouteCreate) (controlplane.RouteRecord, error)
}

var errRouteConfigManagerUnavailable = errors.New("Route configuration manager is unavailable")

func (adapter *Adapter) CreateRoute(ctx context.Context, request generated.CreateRouteRequestObject) (generated.CreateRouteResponseObject, error) {
	if request.Body == nil {
		return generated.CreateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Route request body is required"))}, nil
	}
	manager, err := adapter.routeConfigManager()
	if err != nil {
		return adapter.createRouteFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.CreateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	modelRevisionID, err := controlplane.DecodeID(string(request.ModelRevisionId), controlplane.IDModelRevision)
	if err != nil {
		return generated.CreateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	channelID, err := controlplane.DecodeID(string(request.Body.ChannelId), controlplane.IDChannel)
	if err != nil {
		return generated.CreateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	status := ""
	if request.Body.Status != nil {
		status = string(*request.Body.Status)
	}
	templateRevision := ""
	if request.Body.TemplateRevision != nil {
		templateRevision = *request.Body.TemplateRevision
	}
	record, err := manager.CreateRoute(ctx, controlplane.RouteCreate{
		TenantID: tenantID, ModelRevisionID: modelRevisionID, ChannelID: channelID,
		Priority: request.Body.Priority, Weight: request.Body.Weight, UpstreamModelID: request.Body.UpstreamModelId,
		AdapterRevision: request.Body.AdapterRevision, TemplateRevision: templateRevision,

		Status: status,
	})
	if err != nil {
		return adapter.createRouteFailure(ctx, err), nil
	}
	encoded, err := toRouteRecord(record)
	if err != nil {
		return adapter.createRouteFailure(ctx, err), nil
	}
	return generated.CreateRoute201JSONResponse(encoded), nil
}

func (adapter *Adapter) routeConfigManager() (RouteConfigManager, error) {
	if adapter == nil || adapter.routeConfig == nil {
		return nil, errRouteConfigManagerUnavailable
	}
	return adapter.routeConfig, nil
}

type routeConfigFailure struct {
	status  int
	code    string
	message string
}

func classifyRouteConfigFailure(err error) routeConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return routeConfigFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrTenantNotFound), errors.Is(err, controlplane.ErrModelRevisionNotFound), errors.Is(err, controlplane.ErrChannelNotFound):
		return routeConfigFailure{status: 404, code: "parent_not_found", message: "The requested Tenant, Model Revision, or Channel was not found"}
	case errors.Is(err, controlplane.ErrRouteConflict):
		return routeConfigFailure{status: 409, code: "configuration_conflict", message: "The Route Candidate conflicts with an existing record"}
	case errors.Is(err, errRouteConfigManagerUnavailable), errors.Is(err, controlplane.ErrRouteConfigUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return routeConfigFailure{status: 503, code: "operator_unavailable", message: "Route configuration management is temporarily unavailable"}
	default:
		return routeConfigFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) createRouteFailure(ctx context.Context, err error) generated.CreateRouteResponseObject {
	failure := classifyRouteConfigFailure(err)
	if failure.status == 500 {
		adapter.logger.Error("Route configuration management failed", "request_id", requestID(ctx), "error", err)
	}
	switch failure.status {
	case 400:
		return generated.CreateRoute400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.CreateRoute404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateRoute409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateRoute503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateRoute500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func toRouteRecord(source controlplane.RouteRecord) (generated.Route, error) {
	tenantID, err := controlplane.EncodeID(source.TenantID, controlplane.IDTenant)
	if err != nil {
		return generated.Route{}, err
	}
	modelRevisionID, err := controlplane.EncodeID(source.ModelRevisionID, controlplane.IDModelRevision)
	if err != nil {
		return generated.Route{}, err
	}
	channelID, err := controlplane.EncodeID(source.ChannelID, controlplane.IDChannel)
	if err != nil {
		return generated.Route{}, err
	}
	return generated.Route{
		TenantId: tenantID, ModelRevisionId: modelRevisionID, ChannelId: channelID,
		Priority: source.Priority, Weight: source.Weight, UpstreamModelId: source.UpstreamModelID,
		AdapterRevision: source.AdapterRevision, TemplateRevision: optionalStringValue(source.TemplateRevision),

		Status: generated.RouteStatus(source.Status), CreatedAt: source.CreatedAt,
	}, nil
}

func optionalStringValue(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

var _ RouteConfigManager = (*controlplane.RouteConfigManager)(nil)
