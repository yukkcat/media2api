package controlplane

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

var (
	ErrPublicModelConflict        = errors.New("Public Model conflicts with an existing record")
	ErrPublicModelVersionConflict = errors.New("Public Model configuration version has changed")
	ErrModelRevisionConflict      = errors.New("Model Revision conflicts with an existing record")
	ErrPublicModelNotFound        = errors.New("Public Model was not found")
	ErrModelConfigUnavailable     = errors.New("model configuration management is temporarily unavailable")
	publicModelIDPattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// ModelConfigStore is the durable write-side seam for Public Models and their
// immutable Model Revisions. The adapter owns the transaction and database
// row lock; callers cannot supply or calculate a revision number.
type ModelConfigStore interface {
	CreatePublicModel(context.Context, PublicModelCreate, string) (PublicModelRecord, error)
	CreateModelRevision(context.Context, ModelRevisionCreate, string) (ModelRevisionRecord, error)
}

type PublicModelCreate struct {
	TenantID string
	PublicID string
	Status   string
}

// ModelRevisionCreate uses raw internal Tenant and Public Model identities.
// The HTTP adapter validates and removes public ID prefixes at its boundary.
type ModelRevisionCreate struct {
	TenantID           string
	PublicModelID      string
	Status             string
	SchedulingDomainID string
	Capabilities       intake.Capabilities

	PartialOutputPolicy string
}

// ModelConfigManager validates and allocates model identities. It deliberately
// has no read path and is not used by request Intake; accepted Jobs continue
// to resolve immutable revisions through the normal Repository seam.
type ModelConfigManager struct {
	store ModelConfigStore
	ids   idgen.Generator
}

func NewModelConfigManager(store ModelConfigStore, ids idgen.Generator) (*ModelConfigManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Model Config Store is required")
	}
	if ids == nil {
		return nil, fmt.Errorf("Model Config ID generator is required")
	}
	return &ModelConfigManager{store: store, ids: ids}, nil
}

func (manager *ModelConfigManager) CreatePublicModel(ctx context.Context, request PublicModelCreate) (PublicModelRecord, error) {
	if manager == nil || manager.store == nil || manager.ids == nil {
		return PublicModelRecord{}, ErrModelConfigUnavailable
	}
	normalized, err := normalizePublicModelCreate(request)
	if err != nil {
		return PublicModelRecord{}, err
	}
	publicID, err := manager.ids.New(string(IDPublicModel))
	if err != nil {
		return PublicModelRecord{}, fmt.Errorf("generate Public Model ID: %w", err)
	}
	rawID, err := DecodeID(publicID, IDPublicModel)
	if err != nil {
		return PublicModelRecord{}, fmt.Errorf("decode generated Public Model ID: %w", err)
	}
	return manager.store.CreatePublicModel(ctx, normalized, rawID)
}

func (manager *ModelConfigManager) CreateModelRevision(ctx context.Context, request ModelRevisionCreate) (ModelRevisionRecord, error) {
	if manager == nil || manager.store == nil || manager.ids == nil {
		return ModelRevisionRecord{}, ErrModelConfigUnavailable
	}
	normalized, err := normalizeModelRevisionCreate(request)
	if err != nil {
		return ModelRevisionRecord{}, err
	}
	if _, err := EncodeID(normalized.PublicModelID, IDPublicModel); err != nil {
		return ModelRevisionRecord{}, fmt.Errorf("%w: public_model_id: %w", ErrInvalidArgument, err)
	}
	publicID, err := manager.ids.New(string(IDModelRevision))
	if err != nil {
		return ModelRevisionRecord{}, fmt.Errorf("generate Model Revision ID: %w", err)
	}
	rawID, err := DecodeID(publicID, IDModelRevision)
	if err != nil {
		return ModelRevisionRecord{}, fmt.Errorf("decode generated Model Revision ID: %w", err)
	}
	return manager.store.CreateModelRevision(ctx, normalized, rawID)
}

func normalizePublicModelCreate(request PublicModelCreate) (PublicModelCreate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.PublicID = strings.TrimSpace(request.PublicID)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	if request.Status == "" {
		request.Status = "ACTIVE"
	}
	if request.TenantID == "" {
		return PublicModelCreate{}, fmt.Errorf("%w: Tenant ID is required", ErrInvalidArgument)
	}
	if !publicModelIDPattern.MatchString(request.PublicID) {
		return PublicModelCreate{}, fmt.Errorf("%w: Public Model ID must be 1 to 128 ASCII characters starting with a letter or digit", ErrInvalidArgument)
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return PublicModelCreate{}, fmt.Errorf("%w: Public Model status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	return request, nil
}

func normalizeModelRevisionCreate(request ModelRevisionCreate) (ModelRevisionCreate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.PublicModelID = strings.TrimSpace(request.PublicModelID)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	request.SchedulingDomainID = strings.TrimSpace(request.SchedulingDomainID)
	request.PartialOutputPolicy = strings.ToUpper(strings.TrimSpace(request.PartialOutputPolicy))
	if request.Status == "" {
		request.Status = "PUBLISHED"
	}
	if request.TenantID == "" || request.PublicModelID == "" {
		return ModelRevisionCreate{}, fmt.Errorf("%w: Tenant ID and Public Model ID are required", ErrInvalidArgument)
	}
	if request.Status != "PUBLISHED" {
		return ModelRevisionCreate{}, fmt.Errorf("%w: Model Revision status must be PUBLISHED; retirement is a separate lifecycle operation", ErrInvalidArgument)
	}
	revision := intake.ModelRevision{
		PartialOutputPolicy: media.PartialOutputPolicy(request.PartialOutputPolicy),
		ID:                  request.PublicModelID, TenantID: request.TenantID, PublicModelID: request.PublicModelID,
		SchedulingDomainID: request.SchedulingDomainID, Capabilities: cloneCapabilities(request.Capabilities),
	}
	if err := intake.ValidateModelRevisionConfiguration(revision); err != nil {
		return ModelRevisionCreate{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	request.Capabilities = cloneCapabilities(request.Capabilities)
	return request, nil
}

func cloneCapabilities(value intake.Capabilities) intake.Capabilities {
	value.Operations = append([]media.Operation(nil), value.Operations...)
	value.AllowedAspectRatios = append([]string(nil), value.AllowedAspectRatios...)
	value.AllowedQualities = append([]string(nil), value.AllowedQualities...)
	value.AllowedProviderOptions = append([]string(nil), value.AllowedProviderOptions...)
	return value
}
