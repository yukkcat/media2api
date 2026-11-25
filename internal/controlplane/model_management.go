package controlplane

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/routing"
)

var ErrChannelModelNotConfigured = fmt.Errorf("%w: 该渠道尚未配置此上游模型，请先在渠道模型中添加映射", ErrInvalidArgument)

// ModelConfiguration is one atomic edit of a public name and its channel routes.
// Internal revisions are allocated by the store; callers never publish versions.
type ModelConfiguration struct {
	TenantID, ModelID, PublicID, Status string
	ExpectedUpdatedAt                   time.Time

	Routes    []ModelChannelConfiguration
	Selection ChannelModelSelection
}

type ModelChannelConfiguration struct {
	ChannelID, UpstreamModelID, Status, TemplateRevision string
	ExpectedChannelVersion                               int64
	Priority, Weight                                     int
}

type ModelMutation struct {
	TenantID, ModelID, Status string
	ExpectedUpdatedAt         time.Time
}

type ModelManagementStore interface {
	SaveModelConfiguration(context.Context, ModelConfiguration) (PublicModelRecord, error)
	ChangeModelStatus(context.Context, ModelMutation) (PublicModelRecord, error)
	DeleteManagedModel(context.Context, ModelMutation) error
}

func (manager *ChannelModelSelectionManager) SaveModelConfiguration(ctx context.Context, request ModelConfiguration) (PublicModelRecord, error) {
	store, ok := manager.store.(ModelManagementStore)
	if !ok {
		return PublicModelRecord{}, ErrModelConfigUnavailable
	}
	var err error
	request.TenantID, err = DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return PublicModelRecord{}, fmt.Errorf("%w: invalid tenant", ErrInvalidArgument)
	}
	if request.ModelID != "" {
		request.ModelID, err = DecodeID(request.ModelID, IDPublicModel)
		if err != nil || request.ExpectedUpdatedAt.IsZero() {
			return PublicModelRecord{}, fmt.Errorf("%w: current model configuration is required", ErrInvalidArgument)
		}
	}
	request.PublicID = strings.TrimSpace(request.PublicID)
	if !validPluginCatalogText(request.PublicID, 256) || (request.Status != "ACTIVE" && request.Status != "DISABLED") || len(request.Routes) > routing.MaxCandidates {
		return PublicModelRecord{}, fmt.Errorf("%w: provide a model name, status and at most %d channels", ErrInvalidArgument, routing.MaxCandidates)
	}
	request.Routes = append([]ModelChannelConfiguration(nil), request.Routes...)
	seen := map[string]bool{}
	for i, route := range request.Routes {
		route.ChannelID, err = DecodeID(route.ChannelID, IDChannel)
		route.UpstreamModelID = strings.TrimSpace(route.UpstreamModelID)
		route.TemplateRevision = strings.TrimSpace(route.TemplateRevision)
		if err != nil || seen[route.ChannelID] || route.ExpectedChannelVersion < 1 || !validPluginCatalogText(route.UpstreamModelID, 256) || route.Priority < 0 || route.Priority > 1000000 || route.Weight < 1 || route.Weight > 1000000 || (route.Status != "ACTIVE" && route.Status != "DISABLED") || (route.TemplateRevision != "" && !validPluginCatalogText(route.TemplateRevision, 128)) {
			return PublicModelRecord{}, fmt.Errorf("%w: invalid or duplicate channel configuration", ErrInvalidArgument)
		}
		seen[route.ChannelID] = true
		request.Routes[i] = route
	}
	sort.Slice(request.Routes, func(i, j int) bool { return request.Routes[i].ChannelID < request.Routes[j].ChannelID })
	request.Selection = manager.selectionDefaults(request.TenantID)
	return store.SaveModelConfiguration(ctx, request)
}

func normalizeModelMutation(request ModelMutation) (ModelMutation, error) {
	var err error
	request.TenantID, err = DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return request, fmt.Errorf("%w: invalid tenant", ErrInvalidArgument)
	}
	request.ModelID, err = DecodeID(request.ModelID, IDPublicModel)
	if err != nil || request.ExpectedUpdatedAt.IsZero() {
		return request, fmt.Errorf("%w: current model configuration is required", ErrInvalidArgument)
	}
	return request, nil
}

func (manager *ChannelModelSelectionManager) ChangeModelStatus(ctx context.Context, request ModelMutation) (PublicModelRecord, error) {
	store, ok := manager.store.(ModelManagementStore)
	if !ok {
		return PublicModelRecord{}, ErrModelConfigUnavailable
	}
	request, err := normalizeModelMutation(request)
	if err != nil {
		return PublicModelRecord{}, err
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return PublicModelRecord{}, fmt.Errorf("%w: invalid status", ErrInvalidArgument)
	}
	return store.ChangeModelStatus(ctx, request)
}

func (manager *ChannelModelSelectionManager) DeleteManagedModel(ctx context.Context, request ModelMutation) error {
	store, ok := manager.store.(ModelManagementStore)
	if !ok {
		return ErrModelConfigUnavailable
	}
	request, err := normalizeModelMutation(request)
	if err != nil {
		return err
	}
	return store.DeleteManagedModel(ctx, request)
}
