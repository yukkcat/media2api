package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ChannelModelSelectionManager interface {
	SaveChannelModelSelection(context.Context, controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error)
}

func (adapter *Adapter) SaveChannelModelSelection(ctx context.Context, request generated.SaveChannelModelSelectionRequestObject) (generated.SaveChannelModelSelectionResponseObject, error) {
	if adapter.channelModelSelection == nil {
		return generated.SaveChannelModelSelection503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "模型批量保存服务暂不可用")}}, nil
	}
	if request.Body == nil {
		return generated.SaveChannelModelSelection400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Request body is required"))}, nil
	}
	mappings := []controlplane.ChannelModelMapping{}
	if request.Body.Mappings != nil {
		for _, mapping := range *request.Body.Mappings {
			mappings = append(mappings, controlplane.ChannelModelMapping{PublicID: mapping.PublicId, UpstreamModelID: mapping.UpstreamModelId, ExpectedRevisionID: stringValue(mapping.ExpectedRevisionId), Priority: mapping.Priority, Weight: mapping.Weight})
		}
	}
	record, err := adapter.channelModelSelection.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: request.TenantId, ChannelID: request.ChannelId, ExpectedVersion: request.Body.ExpectedVersion, Add: request.Body.Add, Mappings: mappings, RemoveRevisionIDs: request.Body.RemoveRevisionIds, TemplateRevision: stringValue(request.Body.TemplateRevision), Actor: defaultOperatorActor})
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return generated.SaveChannelModelSelection400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	case errors.Is(err, controlplane.ErrChannelNotFound):
		return generated.SaveChannelModelSelection404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "渠道不存在"))}, nil
	case errors.Is(err, controlplane.ErrChannelVersionConflict), errors.Is(err, controlplane.ErrRouteConflict), errors.Is(err, controlplane.ErrPublicModelConflict):
		return generated.SaveChannelModelSelection409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "selection_conflict", "渠道或模型映射已变化，请重新读取后再保存。"))}, nil
	case errors.Is(err, controlplane.ErrProviderConfigUnavailable), errors.Is(err, controlplane.ErrChannelModelsUnavailable):
		return generated.SaveChannelModelSelection503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "模型配置暂不可用")}}, nil
	}
	if err != nil {
		adapter.logger.Error("save channel model selection failed", "error", err)
		return generated.SaveChannelModelSelection500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "模型保存失败，请刷新核对结果"))}, nil
	}
	dto, err := toChannelRecord(record)
	if err != nil {
		return nil, err
	}
	return generated.SaveChannelModelSelection200JSONResponse(dto), nil
}
