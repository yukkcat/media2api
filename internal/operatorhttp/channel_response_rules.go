package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/provider"
)

type channelResponseRulesManager interface {
	GetChannelResponseRules(context.Context, string, string) (controlplane.ChannelResponseRules, error)
	SaveChannelResponseRules(context.Context, controlplane.ChannelResponseRulesUpdate) (controlplane.ChannelResponseRules, error)
}

func responseRulesDTO(record controlplane.ChannelResponseRules) generated.ChannelResponseRules {
	raw, _ := json.Marshal(record)
	var dto generated.ChannelResponseRules
	_ = json.Unmarshal(raw, &dto)
	return dto
}
func (adapter *Adapter) GetChannelResponseRules(ctx context.Context, request generated.GetChannelResponseRulesRequestObject) (generated.GetChannelResponseRulesResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelResponseRulesManager)
	if !ok {
		return generated.GetChannelResponseRules503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel response rules are unavailable")}}, nil
	}
	record, err := manager.GetChannelResponseRules(ctx, request.TenantId, request.ChannelId)
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.GetChannelResponseRules404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetChannelResponseRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read channel response rules failed", "error", err)
		return generated.GetChannelResponseRules500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot read response rules"))}, nil
	}
	return generated.GetChannelResponseRules200JSONResponse(responseRulesDTO(record)), nil
}
func (adapter *Adapter) SaveChannelResponseRules(ctx context.Context, request generated.SaveChannelResponseRulesRequestObject) (generated.SaveChannelResponseRulesResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelResponseRulesManager)
	if !ok {
		return generated.SaveChannelResponseRules503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel response rules are unavailable")}}, nil
	}
	if request.Body == nil {
		return generated.SaveChannelResponseRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Request body is required"))}, nil
	}
	raw, err := json.Marshal(request.Body.Rules)
	if err != nil {
		return nil, err
	}
	var rules provider.ResponseRules
	if err = json.Unmarshal(raw, &rules); err != nil {
		return nil, err
	}
	record, err := manager.SaveChannelResponseRules(ctx, controlplane.ChannelResponseRulesUpdate{TenantID: request.TenantId, ChannelID: request.ChannelId, ExpectedVersion: request.Body.ExpectedVersion, Rules: rules})
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.SaveChannelResponseRules404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrChannelVersionConflict) {
		return generated.SaveChannelResponseRules409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "version_conflict", "规则已被修改，请重新读取后编辑"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.SaveChannelResponseRules400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("save channel response rules failed", "error", err)
		return generated.SaveChannelResponseRules500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot save response rules"))}, nil
	}
	return generated.SaveChannelResponseRules200JSONResponse(responseRulesDTO(record)), nil
}
