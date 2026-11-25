package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

// ModelConfigManager is the narrow Operator write seam for Public Models and
// immutable Model Revisions. HTTP never allocates revision numbers or writes
// model configuration directly.
type ModelConfigManager interface {
	CreatePublicModel(context.Context, controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error)
	CreateModelRevision(context.Context, controlplane.ModelRevisionCreate) (controlplane.ModelRevisionRecord, error)
}

var errModelConfigManagerUnavailable = errors.New("Model configuration manager is unavailable")

func (adapter *Adapter) CreatePublicModel(ctx context.Context, request generated.CreatePublicModelRequestObject) (generated.CreatePublicModelResponseObject, error) {
	if request.Body == nil {
		return generated.CreatePublicModel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Public Model request body is required"))}, nil
	}
	manager, err := adapter.modelConfigManager()
	if err != nil {
		return adapter.createPublicModelFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.CreatePublicModel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	status := ""
	if request.Body.Status != nil {
		status = string(*request.Body.Status)
	}
	record, err := manager.CreatePublicModel(ctx, controlplane.PublicModelCreate{TenantID: tenantID, PublicID: request.Body.PublicId, Status: status})
	if err != nil {
		return adapter.createPublicModelFailure(ctx, err), nil
	}
	model, err := toPublicModelRecord(record)
	if err != nil {
		return adapter.createPublicModelFailure(ctx, err), nil
	}
	return generated.CreatePublicModel201JSONResponse(model), nil
}

func (adapter *Adapter) CreateModelRevision(ctx context.Context, request generated.CreateModelRevisionRequestObject) (generated.CreateModelRevisionResponseObject, error) {
	if request.Body == nil {
		return generated.CreateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Model Revision request body is required"))}, nil
	}
	manager, err := adapter.modelConfigManager()
	if err != nil {
		return adapter.createModelRevisionFailure(ctx, err), nil
	}
	tenantID, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return generated.CreateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	publicModelID, err := controlplane.DecodeID(string(request.PublicModelId), controlplane.IDPublicModel)
	if err != nil {
		return generated.CreateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	capabilities, err := fromGeneratedCapabilities(request.Body.Capabilities)
	if err != nil {
		return generated.CreateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	record, err := manager.CreateModelRevision(ctx, controlplane.ModelRevisionCreate{
		TenantID: tenantID, PublicModelID: publicModelID,
		SchedulingDomainID: request.Body.SchedulingDomainId, Capabilities: capabilities,
		PartialOutputPolicy: "REQUIRE_ALL",
	})
	if err != nil {
		return adapter.createModelRevisionFailure(ctx, err), nil
	}
	modelRevision, err := toModelRevisionRecord(record)
	if err != nil {
		return adapter.createModelRevisionFailure(ctx, err), nil
	}
	return generated.CreateModelRevision201JSONResponse(modelRevision), nil
}

func (adapter *Adapter) modelConfigManager() (ModelConfigManager, error) {
	if adapter == nil || adapter.modelConfig == nil {
		return nil, errModelConfigManagerUnavailable
	}
	return adapter.modelConfig, nil
}

type modelConfigFailure struct {
	status  int
	code    string
	message string
}

func classifyModelConfigFailure(err error) modelConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return modelConfigFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrTenantNotFound), errors.Is(err, controlplane.ErrPublicModelNotFound):
		return modelConfigFailure{status: 404, code: "parent_not_found", message: "The requested Tenant or Public Model was not found"}
	case errors.Is(err, controlplane.ErrPublicModelConflict), errors.Is(err, controlplane.ErrModelRevisionConflict):
		return modelConfigFailure{status: 409, code: "configuration_conflict", message: "The model configuration conflicts with an existing record"}
	case errors.Is(err, errModelConfigManagerUnavailable), errors.Is(err, controlplane.ErrModelConfigUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return modelConfigFailure{status: 503, code: "operator_unavailable", message: "Model configuration management is temporarily unavailable"}
	default:
		return modelConfigFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) createPublicModelFailure(ctx context.Context, err error) generated.CreatePublicModelResponseObject {
	failure := classifyModelConfigFailure(err)
	adapter.logModelConfigFailure(ctx, "create Public Model", err, failure)
	switch failure.status {
	case 400:
		return generated.CreatePublicModel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.CreatePublicModel404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreatePublicModel409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreatePublicModel503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreatePublicModel500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) createModelRevisionFailure(ctx context.Context, err error) generated.CreateModelRevisionResponseObject {
	failure := classifyModelConfigFailure(err)
	adapter.logModelConfigFailure(ctx, "create Model Revision", err, failure)
	switch failure.status {
	case 400:
		return generated.CreateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.CreateModelRevision404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateModelRevision409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateModelRevision503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateModelRevision500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) logModelConfigFailure(ctx context.Context, operation string, err error, failure modelConfigFailure) {
	if failure.status == 500 {
		adapter.logger.Error("Model configuration management failed", "operation", operation, "request_id", requestID(ctx), "error", err)
	}
}

func fromGeneratedCapabilities(source generated.Capabilities) (intake.Capabilities, error) {
	capabilities := intake.Capabilities{MediaKind: media.Kind(source.MediaKind), MaxOutputs: source.MaxOutputs, MaxInputs: source.MaxInputs, MaxWidth: source.MaxWidth, MaxHeight: source.MaxHeight, MaxDurationSeconds: source.MaxDurationSeconds, SupportsMask: source.SupportsMask, AllowedAspectRatios: append([]string(nil), source.AllowedAspectRatios...), AllowedQualities: append([]string(nil), source.AllowedQualities...), AllowedProviderOptions: append([]string(nil), source.AllowedProviderOptions...)}
	for _, operation := range source.Operations {
		capabilities.Operations = append(capabilities.Operations, media.Operation(operation))
	}
	return capabilities, nil
}

func toPublicModelRecord(source controlplane.PublicModelRecord) (generated.PublicModel, error) {
	id, err := controlplane.EncodeID(source.ID, controlplane.IDPublicModel)
	if err != nil {
		return generated.PublicModel{}, err
	}
	tenantID, err := controlplane.EncodeID(source.TenantID, controlplane.IDTenant)
	if err != nil {
		return generated.PublicModel{}, err
	}
	active, err := encodeOptionalModelID(source.ActiveRevisionID)
	if err != nil {
		return generated.PublicModel{}, err
	}
	return generated.PublicModel{Id: id, TenantId: tenantID, PublicId: source.PublicID, Status: generated.PublicModelStatus(source.Status), ActiveRevisionId: active, CreatedAt: source.CreatedAt, UpdatedAt: source.UpdatedAt}, nil
}

func encodeOptionalModelID(raw *string) (*string, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	encoded, err := controlplane.EncodeID(*raw, controlplane.IDModelRevision)
	if err != nil {
		return nil, err
	}
	return &encoded, nil
}

func toModelRevisionRecord(source controlplane.ModelRevisionRecord) (generated.ModelRevision, error) {
	id, err := controlplane.EncodeID(source.ID, controlplane.IDModelRevision)
	if err != nil {
		return generated.ModelRevision{}, err
	}
	tenantID, err := controlplane.EncodeID(source.TenantID, controlplane.IDTenant)
	if err != nil {
		return generated.ModelRevision{}, err
	}
	publicModelID, err := controlplane.EncodeID(source.PublicModelID, controlplane.IDPublicModel)
	if err != nil {
		return generated.ModelRevision{}, err
	}
	operations := make([]generated.CapabilitiesOperations, 0, len(source.Capabilities.Operations))
	for _, operation := range source.Capabilities.Operations {
		operations = append(operations, generated.CapabilitiesOperations(operation))
	}
	return generated.ModelRevision{Id: id, TenantId: tenantID, PublicModelId: publicModelID, Revision: source.Revision, Status: generated.ModelRevisionStatus(source.Status), SchedulingDomainId: source.SchedulingDomainID, Capabilities: generated.Capabilities{MediaKind: generated.CapabilitiesMediaKind(source.Capabilities.MediaKind), Operations: operations, MaxOutputs: source.Capabilities.MaxOutputs, MaxInputs: source.Capabilities.MaxInputs, MaxWidth: source.Capabilities.MaxWidth, MaxHeight: source.Capabilities.MaxHeight, MaxDurationSeconds: source.Capabilities.MaxDurationSeconds, SupportsMask: source.Capabilities.SupportsMask, AllowedAspectRatios: append([]string(nil), source.Capabilities.AllowedAspectRatios...), AllowedQualities: append([]string(nil), source.Capabilities.AllowedQualities...), AllowedProviderOptions: append([]string(nil), source.Capabilities.AllowedProviderOptions...)}, CreatedAt: source.CreatedAt}, nil
}

var _ ModelConfigManager = (*controlplane.ModelConfigManager)(nil)
