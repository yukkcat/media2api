package controlplane

import (
	"context"
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
)

type ChannelImageRules struct {
	Version int64             `json:"version"`
	Rules   []media.ImageRule `json:"rules"`
}
type ChannelImageRulesUpdate struct {
	TenantID        string
	ChannelID       string
	ExpectedVersion int64
	Rules           []media.ImageRule
	Actor           string
	Reason          string
}
type ChannelImageRulesStore interface {
	GetChannelImageRules(context.Context, string, string) (ChannelImageRules, error)
	SaveChannelImageRules(context.Context, ChannelImageRulesUpdate) (ChannelImageRules, error)
}

func (manager *ProviderConfigManager) GetChannelImageRules(ctx context.Context, tenantID, channelID string) (ChannelImageRules, error) {
	tenantID, channelID, err := normalizeProviderStatusIDs(tenantID, channelID)
	if err != nil {
		return ChannelImageRules{}, err
	}
	if manager == nil {
		return ChannelImageRules{}, ErrProviderConfigUnavailable
	}
	store, ok := manager.store.(ChannelImageRulesStore)
	if !ok {
		return ChannelImageRules{}, ErrProviderConfigUnavailable
	}
	return store.GetChannelImageRules(ctx, tenantID, channelID)
}
func (manager *ProviderConfigManager) SaveChannelImageRules(ctx context.Context, request ChannelImageRulesUpdate) (ChannelImageRules, error) {
	var err error
	request.TenantID, request.ChannelID, err = normalizeProviderStatusIDs(request.TenantID, request.ChannelID)
	if err != nil {
		return ChannelImageRules{}, err
	}
	if request.ExpectedVersion < 0 {
		return ChannelImageRules{}, fmt.Errorf("%w: invalid rule version", ErrInvalidArgument)
	}
	if err = media.ValidateImageRules(request.Rules); err != nil {
		return ChannelImageRules{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if err = validateTemplateActor(request.Actor); err != nil {
		return ChannelImageRules{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if err = validateTemplateReason(request.Reason); err != nil {
		return ChannelImageRules{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	request.Actor, request.Reason = strings.TrimSpace(request.Actor), strings.TrimSpace(request.Reason)
	if request.Rules == nil {
		request.Rules = []media.ImageRule{}
	}
	if manager == nil {
		return ChannelImageRules{}, ErrProviderConfigUnavailable
	}
	store, ok := manager.store.(ChannelImageRulesStore)
	if !ok {
		return ChannelImageRules{}, ErrProviderConfigUnavailable
	}
	return store.SaveChannelImageRules(ctx, request)
}
