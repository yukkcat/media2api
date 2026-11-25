package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrRouteConflict          = errors.New("Route Candidate conflicts with an existing record")
	ErrModelRevisionNotFound  = errors.New("Model Revision was not found")
	ErrRouteConfigUnavailable = errors.New("route configuration management is temporarily unavailable")
)

// RouteConfigStore is the durable write-side seam for Model Revision to
// upstream Channel bindings. The database adapter remains authoritative for
// tenant ownership, parent existence, uniqueness, and custom-template rules.
type RouteConfigStore interface {
	CreateRoute(context.Context, RouteCreate) (RouteRecord, error)
}

// RouteCreate describes one immutable-identity Route Candidate binding. A
// Route has no generated identifier: its Tenant, Model Revision, and Channel
// tuple is the durable identity and uniqueness key.
type RouteCreate struct {
	TenantID         string
	ModelRevisionID  string
	ChannelID        string
	Priority         int
	Weight           int
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string

	Status string
}

// RouteConfigManager owns request normalization and leaves cross-record
// invariants to PostgreSQL. It is intentionally outside the request hot path.
type RouteConfigManager struct {
	store RouteConfigStore
}

func NewRouteConfigManager(store RouteConfigStore) (*RouteConfigManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Route Config Store is required")
	}
	return &RouteConfigManager{store: store}, nil
}

func (manager *RouteConfigManager) CreateRoute(ctx context.Context, request RouteCreate) (RouteRecord, error) {
	if manager == nil || manager.store == nil {
		return RouteRecord{}, ErrRouteConfigUnavailable
	}
	normalized, err := normalizeRouteCreate(request)
	if err != nil {
		return RouteRecord{}, err
	}
	return manager.store.CreateRoute(ctx, normalized)
}

func normalizeRouteCreate(request RouteCreate) (RouteCreate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.ModelRevisionID = strings.TrimSpace(request.ModelRevisionID)
	request.ChannelID = strings.TrimSpace(request.ChannelID)
	request.UpstreamModelID = strings.TrimSpace(request.UpstreamModelID)
	request.AdapterRevision = strings.TrimSpace(request.AdapterRevision)
	request.TemplateRevision = strings.TrimSpace(request.TemplateRevision)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	if request.Status == "" {
		request.Status = "ACTIVE"
	}
	if request.TenantID == "" || request.ModelRevisionID == "" || request.ChannelID == "" {
		return RouteCreate{}, fmt.Errorf("%w: Tenant, Model Revision, and Channel identities are required", ErrInvalidArgument)
	}
	if request.Priority < 0 || request.Priority > 1_000_000 {
		return RouteCreate{}, fmt.Errorf("%w: priority must be between 0 and 1000000", ErrInvalidArgument)
	}
	if request.Weight < 1 || request.Weight > 1_000_000 {
		return RouteCreate{}, fmt.Errorf("%w: weight must be between 1 and 1000000", ErrInvalidArgument)
	}
	if request.UpstreamModelID == "" || len(request.UpstreamModelID) > 256 {
		return RouteCreate{}, fmt.Errorf("%w: upstream_model_id must contain 1 to 256 characters", ErrInvalidArgument)
	}
	if !validPluginCatalogText(request.AdapterRevision, 256) {
		return RouteCreate{}, fmt.Errorf("%w: adapter_revision must contain 1 to 256 bytes without control characters", ErrInvalidArgument)
	}
	if len(request.TemplateRevision) > 128 {
		return RouteCreate{}, fmt.Errorf("%w: template_revision must contain at most 128 characters", ErrInvalidArgument)
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return RouteCreate{}, fmt.Errorf("%w: Route status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	return request, nil
}
