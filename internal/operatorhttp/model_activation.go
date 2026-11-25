package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ModelActivationManager interface {
	ActivateModelRevision(context.Context, controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error)
}

func (adapter *Adapter) ActivateModelRevision(ctx context.Context, request generated.ActivateModelRevisionRequestObject) (generated.ActivateModelRevisionResponseObject, error) {
	if request.Body == nil {
		return adapter.modelActivationFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.modelActivation == nil {
		return adapter.modelActivationFailure(ctx, controlplane.ErrModelConfigUnavailable), nil
	}
	command := controlplane.ModelRevisionActivation{Actor: defaultOperatorActor, Reason: ""}
	for _, identity := range []struct {
		value string
		kind  controlplane.IDKind
		raw   *string
	}{
		{string(request.TenantId), controlplane.IDTenant, &command.TenantID},
		{string(request.PublicModelId), controlplane.IDPublicModel, &command.PublicModelID},
		{string(request.ModelRevisionId), controlplane.IDModelRevision, &command.ModelRevisionID},
	} {
		raw, err := controlplane.DecodeID(identity.value, identity.kind)
		if err != nil {
			return adapter.modelActivationFailure(ctx, controlplane.ErrInvalidArgument), nil
		}
		*identity.raw = raw
	}
	if request.Body.ExpectedActiveRevisionId != nil {
		raw, err := controlplane.DecodeID(*request.Body.ExpectedActiveRevisionId, controlplane.IDModelRevision)
		if err != nil {
			return adapter.modelActivationFailure(ctx, controlplane.ErrInvalidArgument), nil
		}
		command.ExpectedActiveRevisionID = &raw
	}
	record, err := adapter.modelActivation.ActivateModelRevision(ctx, command)
	if err != nil {
		return adapter.modelActivationFailure(ctx, err), nil
	}
	model, err := toPublicModelRecord(record)
	if err != nil {
		return adapter.modelActivationFailure(ctx, err), nil
	}
	return generated.ActivateModelRevision200JSONResponse(model), nil
}

func (adapter *Adapter) modelActivationFailure(ctx context.Context, err error) generated.ActivateModelRevisionResponseObject {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return generated.ActivateModelRevision400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}
	case errors.Is(err, controlplane.ErrPublicModelNotFound), errors.Is(err, controlplane.ErrModelRevisionNotFound):
		return generated.ActivateModelRevision404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "model_not_found", "Public Model or Model Revision was not found"))}
	case errors.Is(err, controlplane.ErrModelActivationConflict):
		return generated.ActivateModelRevision409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "active_revision_conflict", err.Error()))}
	case errors.Is(err, controlplane.ErrModelRevisionNotReady):
		return generated.ActivateModelRevision409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "revision_not_ready", err.Error()))}
	case errors.Is(err, controlplane.ErrModelConfigUnavailable):
		retryAfter := 1
		return generated.ActivateModelRevision503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "Model activation is temporarily unavailable"), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		adapter.logger.Error("Model Revision activation failed", "request_id", requestID(ctx), "error", err)
		return generated.ActivateModelRevision500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}
	}
}
