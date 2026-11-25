package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/media"
)

type channelImageRulesManager interface {
	GetChannelImageRules(context.Context, string, string) (controlplane.ChannelImageRules, error)
	SaveChannelImageRules(context.Context, controlplane.ChannelImageRulesUpdate) (controlplane.ChannelImageRules, error)
}

func rulesDTO(record controlplane.ChannelImageRules) generated.ChannelImageRules {
	raw, _ := json.Marshal(record)
	var dto generated.ChannelImageRules
	_ = json.Unmarshal(raw, &dto)
	return dto
}
func (adapter *Adapter) GetChannelImageRules(ctx context.Context, request generated.GetChannelImageRulesRequestObject) (generated.GetChannelImageRulesResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelImageRulesManager)
	if !ok {
		return generated.GetChannelImageRules503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel image rules are unavailable")}}, nil
	}
	record, err := manager.GetChannelImageRules(ctx, request.TenantId, request.ChannelId)
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.GetChannelImageRules404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetChannelImageRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read channel image rules failed", "error", err)
		return generated.GetChannelImageRules500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot read image rules"))}, nil
	}
	return generated.GetChannelImageRules200JSONResponse(rulesDTO(record)), nil
}
func (adapter *Adapter) SaveChannelImageRules(ctx context.Context, request generated.SaveChannelImageRulesRequestObject) (generated.SaveChannelImageRulesResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelImageRulesManager)
	if !ok {
		return generated.SaveChannelImageRules503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel image rules are unavailable")}}, nil
	}
	if request.Body == nil {
		return generated.SaveChannelImageRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Request body is required"))}, nil
	}
	raw, err := json.Marshal(request.Body.Rules)
	if err != nil {
		return nil, err
	}
	var rules []media.ImageRule
	if err = json.Unmarshal(raw, &rules); err != nil {
		return nil, err
	}
	record, err := manager.SaveChannelImageRules(ctx, controlplane.ChannelImageRulesUpdate{TenantID: request.TenantId, ChannelID: request.ChannelId, ExpectedVersion: request.Body.ExpectedVersion, Rules: rules, Actor: defaultOperatorActor, Reason: ""})
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.SaveChannelImageRules404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrChannelVersionConflict) {
		return generated.SaveChannelImageRules409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "version_conflict", "规则已被修改，请重新读取后编辑"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.SaveChannelImageRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("save channel image rules failed", "error", err)
		return generated.SaveChannelImageRules500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot save image rules"))}, nil
	}
	return generated.SaveChannelImageRules200JSONResponse(rulesDTO(record)), nil
}
