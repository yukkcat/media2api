package operatorhttp

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// ClientProtocolTemplateManager is the small control-plane seam required by
// the HTTP adapter. The concrete implementation owns validation and
// transactional persistence; keeping the interface here makes the adapter
// straightforward to exercise without a database.
type ClientProtocolTemplateManager interface {
	CreateDraft(context.Context, controlplane.CreateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error)
	UpdateDraft(context.Context, controlplane.UpdateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error)
	Publish(context.Context, controlplane.PublishClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error)
	Retire(context.Context, controlplane.RetireClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error)
}

var errClientTemplateManagerUnavailable = errors.New("Client Protocol Template Manager is unavailable")

func (adapter *Adapter) CreateClientProtocolTemplateDraft(ctx context.Context, request generated.CreateClientProtocolTemplateDraftRequestObject) (generated.CreateClientProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.CreateClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Protocol Template draft body is required"))}, nil
	}
	manager, err := adapter.clientTemplateManager()
	if err != nil {
		return adapter.createClientTemplateFailure(ctx, err), nil
	}
	draft, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{
		Definition: append([]byte(nil), request.Body.Definition...),
		Actor:      defaultOperatorActor,
		Reason:     "",
	})
	if err != nil {
		return adapter.createClientTemplateFailure(ctx, err), nil
	}
	return generated.CreateClientProtocolTemplateDraft201JSONResponse(toClientProtocolTemplateDraft(draft)), nil
}

func (adapter *Adapter) UpdateClientProtocolTemplateDraft(ctx context.Context, request generated.UpdateClientProtocolTemplateDraftRequestObject) (generated.UpdateClientProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.UpdateClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Protocol Template draft body is required"))}, nil
	}
	manager, err := adapter.clientTemplateManager()
	if err != nil {
		return adapter.updateClientTemplateFailure(ctx, err), nil
	}
	draft, err := manager.UpdateDraft(ctx, controlplane.UpdateClientProtocolTemplateDraftRequest{
		Revision:        request.Revision,
		Definition:      append([]byte(nil), request.Body.Definition...),
		ExpectedVersion: request.Body.ExpectedVersion,
		Actor:           defaultOperatorActor,
		Reason:          "",
	})
	if err != nil {
		return adapter.updateClientTemplateFailure(ctx, err), nil
	}
	return generated.UpdateClientProtocolTemplateDraft200JSONResponse(toClientProtocolTemplateDraft(draft)), nil
}

func (adapter *Adapter) PublishClientProtocolTemplateDraft(ctx context.Context, request generated.PublishClientProtocolTemplateDraftRequestObject) (generated.PublishClientProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.PublishClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Protocol Template transition body is required"))}, nil
	}
	manager, err := adapter.clientTemplateManager()
	if err != nil {
		return adapter.publishClientTemplateFailure(ctx, err), nil
	}
	revision, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{
		ExpectedVersion: optionalTemplateVersion(request.Body.ExpectedVersion),
		Revision:        request.Revision,
		Actor:           defaultOperatorActor,
		Reason:          "",
	})
	if err != nil {
		return adapter.publishClientTemplateFailure(ctx, err), nil
	}
	return generated.PublishClientProtocolTemplateDraft200JSONResponse(toClientProtocolTemplateRevision(revision)), nil
}

func (adapter *Adapter) RetireClientProtocolTemplate(ctx context.Context, request generated.RetireClientProtocolTemplateRequestObject) (generated.RetireClientProtocolTemplateResponseObject, error) {
	if request.Body == nil {
		return generated.RetireClientProtocolTemplate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Client Protocol Template transition body is required"))}, nil
	}
	manager, err := adapter.clientTemplateManager()
	if err != nil {
		return adapter.retireClientTemplateFailure(ctx, err), nil
	}
	revision, err := manager.Retire(ctx, controlplane.RetireClientProtocolTemplateRequest{
		Revision: request.Revision,
		Actor:    defaultOperatorActor,
		Reason:   "",
	})
	if err != nil {
		return adapter.retireClientTemplateFailure(ctx, err), nil
	}
	return generated.RetireClientProtocolTemplate200JSONResponse(toClientProtocolTemplateRevision(revision)), nil
}

func (adapter *Adapter) clientTemplateManager() (ClientProtocolTemplateManager, error) {
	if adapter == nil || adapter.clientTemplates == nil {
		return nil, errClientTemplateManagerUnavailable
	}
	return adapter.clientTemplates, nil
}

type clientTemplateFailure struct {
	status  int
	code    string
	message string
}

func classifyClientTemplateFailure(err error) clientTemplateFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return clientTemplateFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrClientProtocolTemplateNotFound):
		return clientTemplateFailure{status: 404, code: "template_not_found", message: "The requested Client Protocol Template draft or revision was not found"}
	case errors.Is(err, controlplane.ErrClientProtocolTemplateVersionConflict):
		return clientTemplateFailure{status: 409, code: "template_version_conflict", message: "The Client Protocol Template draft version is stale"}
	case errors.Is(err, controlplane.ErrClientProtocolTemplateStateConflict):
		return clientTemplateFailure{status: 409, code: "template_state_conflict", message: "The Client Protocol Template is not in the requested lifecycle state"}
	case errors.Is(err, controlplane.ErrClientProtocolTemplateConflict):
		return clientTemplateFailure{status: 409, code: "template_conflict", message: "The Client Protocol Template revision already exists or cannot be reused"}
	case errors.Is(err, errClientTemplateManagerUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return clientTemplateFailure{status: 503, code: "operator_unavailable", message: "Client Protocol Template management is temporarily unavailable"}
	default:
		return clientTemplateFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) logClientTemplateFailure(ctx context.Context, operation string, err error, failure clientTemplateFailure) {
	if failure.status == 500 {
		adapter.logger.Error("Client Protocol Template management failed", "operation", operation, "request_id", requestID(ctx), "error", err)
	}
}

func (adapter *Adapter) createClientTemplateFailure(ctx context.Context, err error) generated.CreateClientProtocolTemplateDraftResponseObject {
	failure := classifyClientTemplateFailure(err)
	adapter.logClientTemplateFailure(ctx, "create", err, failure)
	switch failure.status {
	case 400:
		return generated.CreateClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateClientProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateClientProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateClientProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) updateClientTemplateFailure(ctx context.Context, err error) generated.UpdateClientProtocolTemplateDraftResponseObject {
	failure := classifyClientTemplateFailure(err)
	adapter.logClientTemplateFailure(ctx, "update", err, failure)
	switch failure.status {
	case 400:
		return generated.UpdateClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.UpdateClientProtocolTemplateDraft404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.UpdateClientProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.UpdateClientProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.UpdateClientProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) publishClientTemplateFailure(ctx context.Context, err error) generated.PublishClientProtocolTemplateDraftResponseObject {
	failure := classifyClientTemplateFailure(err)
	adapter.logClientTemplateFailure(ctx, "publish", err, failure)
	switch failure.status {
	case 400:
		return generated.PublishClientProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.PublishClientProtocolTemplateDraft404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.PublishClientProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.PublishClientProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.PublishClientProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) retireClientTemplateFailure(ctx context.Context, err error) generated.RetireClientProtocolTemplateResponseObject {
	failure := classifyClientTemplateFailure(err)
	adapter.logClientTemplateFailure(ctx, "retire", err, failure)
	switch failure.status {
	case 400:
		return generated.RetireClientProtocolTemplate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.RetireClientProtocolTemplate404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.RetireClientProtocolTemplate409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.RetireClientProtocolTemplate503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.RetireClientProtocolTemplate500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func toClientProtocolTemplateDraft(source controlplane.ClientProtocolTemplateDraft) generated.ClientProtocolTemplateDraft {
	return generated.ClientProtocolTemplateDraft{
		Revision:        source.Revision,
		Protocol:        generated.ClientProtocolTemplateDraftProtocol(source.Protocol),
		AdapterRevision: generated.ClientProtocolTemplateDraftAdapterRevision(source.AdapterRevision),
		Definition:      generated.ClientProtocolTemplateDefinition(append([]byte(nil), source.Definition...)),
		ChecksumSha256:  hex.EncodeToString(source.Checksum),
		Status:          generated.ClientProtocolTemplateDraftStatus(source.Status),
		Version:         source.Version,
		CreatedAt:       source.CreatedAt,
		UpdatedAt:       source.UpdatedAt,
		PublishedAt:     source.PublishedAt,
	}
}

func toClientProtocolTemplateRevision(source controlplane.ClientProtocolTemplateRevision) generated.ClientProtocolTemplateRevision {
	return generated.ClientProtocolTemplateRevision{
		Revision:        source.Revision,
		Protocol:        generated.ClientProtocolTemplateRevisionProtocol(source.Protocol),
		AdapterRevision: generated.ClientProtocolTemplateRevisionAdapterRevision(source.AdapterRevision),
		Definition:      generated.ClientProtocolTemplateDefinition(append([]byte(nil), source.Definition...)),
		ChecksumSha256:  hex.EncodeToString(source.Checksum),
		Status:          generated.ClientProtocolTemplateRevisionStatus(source.Status),
		CreatedAt:       source.CreatedAt,
		PublishedAt:     source.PublishedAt,
		RetiredAt:       source.RetiredAt,
	}
}

var _ ClientProtocolTemplateManager = (*controlplane.ClientProtocolTemplateManager)(nil)
