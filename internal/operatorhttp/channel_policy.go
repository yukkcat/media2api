package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type channelPolicyManager interface {
	GetChannelPolicy(context.Context, string, string) (controlplane.ChannelPolicy, error)
	SaveChannelPolicy(context.Context, controlplane.ChannelPolicyUpdate) (controlplane.ChannelPolicy, error)
}

func channelPolicyDTO(record controlplane.ChannelPolicy) (generated.ChannelPolicy, error) {
	raw, err := json.Marshal(record)
	if err != nil {
		return generated.ChannelPolicy{}, err
	}
	var dto generated.ChannelPolicy
	err = json.Unmarshal(raw, &dto)
	return dto, err
}

func (adapter *Adapter) GetChannelPolicy(ctx context.Context, request generated.GetChannelPolicyRequestObject) (generated.GetChannelPolicyResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelPolicyManager)
	if !ok {
		return generated.GetChannelPolicy503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel settings are unavailable")}}, nil
	}
	record, err := manager.GetChannelPolicy(ctx, request.TenantId, request.ChannelId)
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.GetChannelPolicy404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetChannelPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("read channel processing settings failed", "error", err)
		return generated.GetChannelPolicy500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot read channel settings"))}, nil
	}
	dto, err := channelPolicyDTO(record)
	if err != nil {
		return nil, err
	}
	return generated.GetChannelPolicy200JSONResponse(dto), nil
}

func (adapter *Adapter) SaveChannelPolicy(ctx context.Context, request generated.SaveChannelPolicyRequestObject) (generated.SaveChannelPolicyResponseObject, error) {
	manager, ok := adapter.providerConfig.(channelPolicyManager)
	if !ok {
		return generated.SaveChannelPolicy503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "unavailable", "Channel settings are unavailable")}}, nil
	}
	if request.Body == nil {
		return generated.SaveChannelPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Request body is required"))}, nil
	}
	raw, err := json.Marshal(request.Body)
	if err != nil {
		return nil, err
	}
	var update controlplane.ChannelPolicyUpdate
	if err = json.Unmarshal(raw, &update); err != nil {
		return nil, err
	}
	update.TenantID, update.ChannelID = request.TenantId, request.ChannelId
	record, err := manager.SaveChannelPolicy(ctx, update)
	if errors.Is(err, controlplane.ErrChannelNotFound) {
		return generated.SaveChannelPolicy404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Channel not found"))}, nil
	}
	if errors.Is(err, controlplane.ErrChannelVersionConflict) {
		return generated.SaveChannelPolicy409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "version_conflict", "渠道配置已被修改，请重新读取后编辑"))}, nil
	}
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.SaveChannelPolicy400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if err != nil {
		adapter.logger.Error("save channel processing settings failed", "error", err)
		return generated.SaveChannelPolicy500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "Cannot save channel settings"))}, nil
	}
	dto, err := channelPolicyDTO(record)
	if err != nil {
		return nil, err
	}
	return generated.SaveChannelPolicy200JSONResponse(dto), nil
}
