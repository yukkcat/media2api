package controlplane

import (
	"context"
	"errors"
	"fmt"
)

var (
	ErrModelActivationConflict = errors.New("Public Model active revision has changed")
	ErrModelRevisionNotReady   = errors.New("Model Revision is not ready for activation")
)

// ModelRevisionActivation switches only the Public Model's current pointer.
// A nil expectation matches only an unset active revision. Historical Jobs and
// Attempts retain their own frozen revision and route identities.
type ModelRevisionActivation struct {
	TenantID                 string
	PublicModelID            string
	ModelRevisionID          string
	ExpectedActiveRevisionID *string
	Actor                    string
	Reason                   string
}

type ModelActivationStore interface {
	ActivateModelRevision(context.Context, ModelRevisionActivation) (PublicModelRecord, error)
}

type ModelActivationManager struct {
	store ModelActivationStore
}

func NewModelActivationManager(store ModelActivationStore) (*ModelActivationManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Model Activation Store is required")
	}
	return &ModelActivationManager{store: store}, nil
}

func (manager *ModelActivationManager) ActivateModelRevision(ctx context.Context, request ModelRevisionActivation) (PublicModelRecord, error) {
	if manager == nil || manager.store == nil {
		return PublicModelRecord{}, ErrModelConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return PublicModelRecord{}, err
	}
	for _, identity := range []struct {
		value *string
		kind  IDKind
	}{
		{&request.TenantID, IDTenant},
		{&request.PublicModelID, IDPublicModel},
		{&request.ModelRevisionID, IDModelRevision},
	} {
		normalized, err := normalizeRawID(*identity.value, identity.kind)
		if err != nil {
			return PublicModelRecord{}, fmt.Errorf("%w: %s identity is invalid", ErrInvalidArgument, identity.kind)
		}
		*identity.value = normalized
	}
	if request.ExpectedActiveRevisionID != nil {
		normalized, err := normalizeRawID(*request.ExpectedActiveRevisionID, IDModelRevision)
		if err != nil {
			return PublicModelRecord{}, fmt.Errorf("%w: expected_active_revision_id is invalid", ErrInvalidArgument)
		}
		request.ExpectedActiveRevisionID = &normalized
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return PublicModelRecord{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return PublicModelRecord{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return manager.store.ActivateModelRevision(ctx, request)
}
