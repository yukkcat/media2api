package operatorhttp

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// ProviderProtocolTemplateManager is the narrow lifecycle seam used by the
// Operator HTTP adapter. Provider Template revisions describe upstream
// exchanges; they never define a caller-facing Client Protocol.
type ProviderProtocolTemplateManager interface {
	Validate([]byte) (controlplane.ProtocolTemplateValidation, error)
	CreateDraft(context.Context, controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error)
	UpdateDraft(context.Context, controlplane.UpdateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error)
	Publish(context.Context, controlplane.PublishProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error)
	Retire(context.Context, controlplane.RetireProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error)
}

var errProviderTemplateManagerUnavailable = errors.New("Provider Protocol Template Manager is unavailable")

func optionalTemplateVersion(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func (adapter *Adapter) CreateProviderProtocolTemplateDraft(ctx context.Context, request generated.CreateProviderProtocolTemplateDraftRequestObject) (generated.CreateProviderProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.CreateProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Provider Protocol Template draft body is required"))}, nil
	}
	manager, err := adapter.providerTemplateManager()
	if err != nil {
		return adapter.createProviderTemplateFailure(ctx, err), nil
	}
	definition := append([]byte(nil), request.Body.Definition...)
	if err := validateHTTPProviderTemplateDefinition(manager, definition); err != nil {
		return adapter.createProviderTemplateFailure(ctx, err), nil
	}
	draft, err := manager.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{
		Definition: definition,
		Actor:      defaultOperatorActor,
		Reason:     "",
	})
	if err != nil {
		return adapter.createProviderTemplateFailure(ctx, err), nil
	}
	return generated.CreateProviderProtocolTemplateDraft201JSONResponse(toProviderProtocolTemplateDraft(draft)), nil
}

func (adapter *Adapter) UpdateProviderProtocolTemplateDraft(ctx context.Context, request generated.UpdateProviderProtocolTemplateDraftRequestObject) (generated.UpdateProviderProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.UpdateProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Provider Protocol Template draft body is required"))}, nil
	}
	if !validHTTPProviderTemplateRevision(request.Revision) {
		return adapter.updateProviderTemplateFailure(ctx, fmt.Errorf("%w: revision must use the Operator-safe revision format", controlplane.ErrInvalidArgument)), nil
	}
	manager, err := adapter.providerTemplateManager()
	if err != nil {
		return adapter.updateProviderTemplateFailure(ctx, err), nil
	}
	draft, err := manager.UpdateDraft(ctx, controlplane.UpdateProtocolTemplateDraftRequest{
		Revision:        request.Revision,
		Definition:      append([]byte(nil), request.Body.Definition...),
		ExpectedVersion: request.Body.ExpectedVersion,
		Actor:           defaultOperatorActor,
		Reason:          "",
	})
	if err != nil {
		return adapter.updateProviderTemplateFailure(ctx, err), nil
	}
	return generated.UpdateProviderProtocolTemplateDraft200JSONResponse(toProviderProtocolTemplateDraft(draft)), nil
}

func (adapter *Adapter) PublishProviderProtocolTemplateDraft(ctx context.Context, request generated.PublishProviderProtocolTemplateDraftRequestObject) (generated.PublishProviderProtocolTemplateDraftResponseObject, error) {
	if request.Body == nil {
		return generated.PublishProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Provider Protocol Template transition body is required"))}, nil
	}
	if !validHTTPProviderTemplateRevision(request.Revision) {
		return adapter.publishProviderTemplateFailure(ctx, fmt.Errorf("%w: revision must use the Operator-safe revision format", controlplane.ErrInvalidArgument)), nil
	}
	manager, err := adapter.providerTemplateManager()
	if err != nil {
		return adapter.publishProviderTemplateFailure(ctx, err), nil
	}
	revision, err := manager.Publish(ctx, controlplane.PublishProtocolTemplateRequest{
		ExpectedVersion: optionalTemplateVersion(request.Body.ExpectedVersion),
		Revision:        request.Revision,
		Actor:           defaultOperatorActor,
		Reason:          "",
	})
	if err != nil {
		return adapter.publishProviderTemplateFailure(ctx, err), nil
	}
	return generated.PublishProviderProtocolTemplateDraft200JSONResponse(toProviderProtocolTemplateRevision(revision)), nil
}

func (adapter *Adapter) RetireProviderProtocolTemplate(ctx context.Context, request generated.RetireProviderProtocolTemplateRequestObject) (generated.RetireProviderProtocolTemplateResponseObject, error) {
	if request.Body == nil {
		return generated.RetireProviderProtocolTemplate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Provider Protocol Template transition body is required"))}, nil
	}
	if !validHTTPProviderTemplateRevision(request.Revision) {
		return adapter.retireProviderTemplateFailure(ctx, fmt.Errorf("%w: revision must use the Operator-safe revision format", controlplane.ErrInvalidArgument)), nil
	}
	manager, err := adapter.providerTemplateManager()
	if err != nil {
		return adapter.retireProviderTemplateFailure(ctx, err), nil
	}
	revision, err := manager.Retire(ctx, controlplane.RetireProtocolTemplateRequest{
		Revision: request.Revision,
		Actor:    defaultOperatorActor,
		Reason:   "",
	})
	if err != nil {
		return adapter.retireProviderTemplateFailure(ctx, err), nil
	}
	return generated.RetireProviderProtocolTemplate200JSONResponse(toProviderProtocolTemplateRevision(revision)), nil
}

func (adapter *Adapter) providerTemplateManager() (ProviderProtocolTemplateManager, error) {
	if adapter == nil || adapter.providerTemplates == nil {
		return nil, errProviderTemplateManagerUnavailable
	}
	return adapter.providerTemplates, nil
}

func validateHTTPProviderTemplateDefinition(manager ProviderProtocolTemplateManager, definition []byte) error {
	validated, err := manager.Validate(definition)
	if err != nil {
		return err
	}
	if !validHTTPProviderTemplateRevision(validated.Revision) {
		return fmt.Errorf("%w: definition revision must use the Operator-safe revision format", controlplane.ErrInvalidArgument)
	}
	return nil
}

// validHTTPProviderTemplateRevision deliberately uses the same ASCII grammar
// as the path parameter. The lower-level lifecycle Module remains compatible
// with historical revisions such as images/v1 already stored in PostgreSQL.
func validHTTPProviderTemplateRevision(revision string) bool {
	if len(revision) == 0 || len(revision) > 128 {
		return false
	}
	for index := 0; index < len(revision); index++ {
		character := revision[index]
		alphaNumeric := (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9')
		if index == 0 {
			if !alphaNumeric {
				return false
			}
			continue
		}
		if !alphaNumeric && character != '.' && character != '_' && character != '~' && character != '-' {
			return false
		}
	}
	return true
}

type providerTemplateFailure struct {
	status  int
	code    string
	message string
}

func classifyProviderTemplateFailure(err error) providerTemplateFailure {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return providerTemplateFailure{status: 400, code: "invalid_request", message: err.Error()}
	case errors.Is(err, controlplane.ErrTemplateNotFound):
		return providerTemplateFailure{status: 404, code: "template_not_found", message: "The requested Provider Protocol Template draft or revision was not found"}
	case errors.Is(err, controlplane.ErrTemplateVersionConflict):
		return providerTemplateFailure{status: 409, code: "template_version_conflict", message: "The Provider Protocol Template draft version is stale"}
	case errors.Is(err, controlplane.ErrTemplateStateConflict):
		return providerTemplateFailure{status: 409, code: "template_state_conflict", message: "The Provider Protocol Template is not in the requested lifecycle state"}
	case errors.Is(err, controlplane.ErrTemplateConflict):
		return providerTemplateFailure{status: 409, code: "template_conflict", message: "The Provider Protocol Template revision already exists or cannot be reused"}
	case errors.Is(err, errProviderTemplateManagerUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return providerTemplateFailure{status: 503, code: "operator_unavailable", message: "Provider Protocol Template management is temporarily unavailable"}
	default:
		return providerTemplateFailure{status: 500, code: "internal_error", message: "An unexpected control-plane failure occurred"}
	}
}

func (adapter *Adapter) logProviderTemplateFailure(ctx context.Context, operation string, err error, failure providerTemplateFailure) {
	if failure.status == 500 {
		adapter.logger.Error("Provider Protocol Template management failed", "operation", operation, "request_id", requestID(ctx), "error", err)
	}
}

func (adapter *Adapter) createProviderTemplateFailure(ctx context.Context, err error) generated.CreateProviderProtocolTemplateDraftResponseObject {
	failure := classifyProviderTemplateFailure(err)
	adapter.logProviderTemplateFailure(ctx, "create", err, failure)
	switch failure.status {
	case 400:
		return generated.CreateProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.CreateProviderProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.CreateProviderProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.CreateProviderProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) updateProviderTemplateFailure(ctx context.Context, err error) generated.UpdateProviderProtocolTemplateDraftResponseObject {
	failure := classifyProviderTemplateFailure(err)
	adapter.logProviderTemplateFailure(ctx, "update", err, failure)
	switch failure.status {
	case 400:
		return generated.UpdateProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.UpdateProviderProtocolTemplateDraft404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.UpdateProviderProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.UpdateProviderProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.UpdateProviderProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) publishProviderTemplateFailure(ctx context.Context, err error) generated.PublishProviderProtocolTemplateDraftResponseObject {
	failure := classifyProviderTemplateFailure(err)
	adapter.logProviderTemplateFailure(ctx, "publish", err, failure)
	switch failure.status {
	case 400:
		return generated.PublishProviderProtocolTemplateDraft400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.PublishProviderProtocolTemplateDraft404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.PublishProviderProtocolTemplateDraft409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.PublishProviderProtocolTemplateDraft503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.PublishProviderProtocolTemplateDraft500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func (adapter *Adapter) retireProviderTemplateFailure(ctx context.Context, err error) generated.RetireProviderProtocolTemplateResponseObject {
	failure := classifyProviderTemplateFailure(err)
	adapter.logProviderTemplateFailure(ctx, "retire", err, failure)
	switch failure.status {
	case 400:
		return generated.RetireProviderProtocolTemplate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 404:
		return generated.RetireProviderProtocolTemplate404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 409:
		return generated.RetireProviderProtocolTemplate409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, failure.code, failure.message))}
	case 503:
		retryAfter := 1
		return generated.RetireProviderProtocolTemplate503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, failure.code, failure.message), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	default:
		return generated.RetireProviderProtocolTemplate500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, failure.code, failure.message))}
	}
}

func toProviderProtocolTemplateDraft(source controlplane.ProtocolTemplateDraft) generated.ProviderProtocolTemplateDraft {
	return generated.ProviderProtocolTemplateDraft{
		Revision:        source.Revision,
		Protocol:        generated.ProviderProtocolTemplateDraftProtocol(source.Protocol),
		AdapterRevision: generated.ProviderProtocolTemplateDraftAdapterRevision(source.AdapterRevision),
		Definition:      generated.ProviderProtocolTemplateDefinition(append([]byte(nil), source.Definition...)),
		ChecksumSha256:  hex.EncodeToString(source.Checksum),
		Status:          generated.ProviderProtocolTemplateDraftStatus(source.Status),
		Version:         source.Version,
		CreatedAt:       source.CreatedAt,
		UpdatedAt:       source.UpdatedAt,
		PublishedAt:     source.PublishedAt,
	}
}

func toProviderProtocolTemplateRevision(source controlplane.ProtocolTemplateRevision) generated.ProviderProtocolTemplateRevision {
	return generated.ProviderProtocolTemplateRevision{
		Revision:        source.Revision,
		Protocol:        generated.ProviderProtocolTemplateRevisionProtocol(source.Protocol),
		AdapterRevision: generated.ProviderProtocolTemplateRevisionAdapterRevision(source.AdapterRevision),
		Definition:      generated.ProviderProtocolTemplateDefinition(append([]byte(nil), source.Definition...)),
		ChecksumSha256:  hex.EncodeToString(source.Checksum),
		Status:          generated.ProviderProtocolTemplateRevisionStatus(source.Status),
		CreatedAt:       source.CreatedAt,
		PublishedAt:     source.PublishedAt,
		RetiredAt:       source.RetiredAt,
	}
}

var _ ProviderProtocolTemplateManager = (*controlplane.ProtocolTemplateManager)(nil)
