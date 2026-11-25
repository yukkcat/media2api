package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ModelManagementManager interface {
	SaveModelConfiguration(context.Context, controlplane.ModelConfiguration) (controlplane.PublicModelRecord, error)
	ChangeModelStatus(context.Context, controlplane.ModelMutation) (controlplane.PublicModelRecord, error)
	DeleteManagedModel(context.Context, controlplane.ModelMutation) error
}

func (adapter *Adapter) SaveModelConfiguration(ctx context.Context, request generated.SaveModelConfigurationRequestObject) (generated.SaveModelConfigurationResponseObject, error) {
	if adapter.modelManagement == nil {
		return adapter.saveModelConfigurationFailure(ctx, controlplane.ErrModelConfigUnavailable), nil
	}
	if request.Body == nil {
		return adapter.saveModelConfigurationFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	body := request.Body
	command := controlplane.ModelConfiguration{TenantID: request.TenantId, ModelID: stringValue(body.ModelId), PublicID: body.PublicId, Status: string(body.Status)}
	if body.ExpectedUpdatedAt != nil {
		command.ExpectedUpdatedAt = *body.ExpectedUpdatedAt
	}
	for _, route := range body.Routes {
		command.Routes = append(command.Routes, controlplane.ModelChannelConfiguration{ChannelID: route.ChannelId, ExpectedChannelVersion: route.ExpectedChannelVersion, UpstreamModelID: route.UpstreamModelId, Priority: route.Priority, Weight: route.Weight, Status: string(route.Status), TemplateRevision: stringValue(route.TemplateRevision)})
	}
	record, err := adapter.modelManagement.SaveModelConfiguration(ctx, command)
	if err != nil {
		return adapter.saveModelConfigurationFailure(ctx, err), nil
	}
	dto, err := toPublicModelRecord(record)
	if err != nil {
		return adapter.saveModelConfigurationFailure(ctx, err), nil
	}
	return generated.SaveModelConfiguration200JSONResponse(dto), nil
}

func (adapter *Adapter) ChangeModelStatus(ctx context.Context, request generated.ChangeModelStatusRequestObject) (generated.ChangeModelStatusResponseObject, error) {
	if adapter.modelManagement == nil {
		return adapter.changeModelStatusFailure(ctx, controlplane.ErrModelConfigUnavailable), nil
	}
	if request.Body == nil {
		return adapter.changeModelStatusFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	record, err := adapter.modelManagement.ChangeModelStatus(ctx, controlplane.ModelMutation{TenantID: request.TenantId, ModelID: request.PublicModelId, Status: string(request.Body.Status), ExpectedUpdatedAt: request.Body.ExpectedUpdatedAt})
	if err != nil {
		return adapter.changeModelStatusFailure(ctx, err), nil
	}
	dto, err := toPublicModelRecord(record)
	if err != nil {
		return adapter.changeModelStatusFailure(ctx, err), nil
	}
	return generated.ChangeModelStatus200JSONResponse(dto), nil
}

func (adapter *Adapter) DeleteManagedModel(ctx context.Context, request generated.DeleteManagedModelRequestObject) (generated.DeleteManagedModelResponseObject, error) {
	if adapter.modelManagement == nil {
		return adapter.deleteManagedModelFailure(ctx, controlplane.ErrModelConfigUnavailable), nil
	}
	if request.Body == nil {
		return adapter.deleteManagedModelFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	err := adapter.modelManagement.DeleteManagedModel(ctx, controlplane.ModelMutation{TenantID: request.TenantId, ModelID: request.PublicModelId, ExpectedUpdatedAt: request.Body.ExpectedUpdatedAt})
	if err != nil {
		return adapter.deleteManagedModelFailure(ctx, err), nil
	}
	return generated.DeleteManagedModel200JSONResponse{Deleted: true}, nil
}

func classifyManagedModelFailure(err error) modelConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrChannelModelNotConfigured):
		return modelConfigFailure{status: 400, code: "channel_model_not_configured", message: "该渠道尚未配置此上游模型，请先在渠道模型中添加映射。"}
	case errors.Is(err, controlplane.ErrChannelVersionConflict):
		return modelConfigFailure{status: 409, code: "channel_version_conflict", message: "关联渠道配置已变化，请刷新模型配置后重试。"}
	case errors.Is(err, controlplane.ErrRouteConflict):
		return modelConfigFailure{status: 409, code: "model_route_conflict", message: "模型渠道关联已变化，请刷新后重试。"}
	case errors.Is(err, controlplane.ErrPublicModelVersionConflict):
		return modelConfigFailure{status: 409, code: "model_version_conflict", message: "模型配置已被其他操作修改，请刷新后重试。"}
	case errors.Is(err, controlplane.ErrChannelNotFound):
		return modelConfigFailure{status: 404, code: "not_found", message: "关联渠道不存在，请刷新后选择。"}
	case errors.Is(err, controlplane.ErrPublicModelConflict):
		return modelConfigFailure{status: 409, code: "model_name_conflict", message: "模型名称已存在，请更换模型名称。"}
	}
	return classifyModelConfigFailure(err)
}

func (adapter *Adapter) saveModelConfigurationFailure(ctx context.Context, err error) generated.SaveModelConfigurationResponseObject {
	failure := classifyManagedModelFailure(err)
	adapter.logModelConfigFailure(ctx, "SaveModelConfiguration", err, failure)
	switch failure.status {
	case 400:
		return generated.SaveModelConfiguration400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.SaveModelConfiguration404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.SaveModelConfiguration409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 500:
		return generated.SaveModelConfiguration500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	default:
		return generated.SaveModelConfiguration503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message)}}
	}
}

func (adapter *Adapter) changeModelStatusFailure(ctx context.Context, err error) generated.ChangeModelStatusResponseObject {
	failure := classifyManagedModelFailure(err)
	adapter.logModelConfigFailure(ctx, "ChangeModelStatus", err, failure)
	switch failure.status {
	case 400:
		return generated.ChangeModelStatus400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.ChangeModelStatus404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.ChangeModelStatus409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 500:
		return generated.ChangeModelStatus500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	default:
		return generated.ChangeModelStatus503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message)}}
	}
}

func (adapter *Adapter) deleteManagedModelFailure(ctx context.Context, err error) generated.DeleteManagedModelResponseObject {
	failure := classifyManagedModelFailure(err)
	adapter.logModelConfigFailure(ctx, "DeleteManagedModel", err, failure)
	switch failure.status {
	case 400:
		return generated.DeleteManagedModel400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.DeleteManagedModel404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.DeleteManagedModel409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 500:
		return generated.DeleteManagedModel500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	default:
		return generated.DeleteManagedModel503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message)}}
	}
}
