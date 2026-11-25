package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ProtocolPluginManager interface {
	List(context.Context) ([]controlplane.ProtocolPlugin, error)
	SaveDraft(context.Context, controlplane.ProtocolPluginInput, int64) (controlplane.ProtocolPlugin, error)
	Publish(context.Context, string, string, int64) (controlplane.ProtocolPlugin, error)
	Retire(context.Context, string, string, int64) (controlplane.ProtocolPlugin, error)
}

var errProtocolPluginsUnavailable = errors.New("protocol plugin management is unavailable")

func (adapter *Adapter) ListProtocolPlugins(ctx context.Context, _ generated.ListProtocolPluginsRequestObject) (generated.ListProtocolPluginsResponseObject, error) {
	if adapter.protocolPlugins == nil {
		return adapter.protocolPluginFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	items, err := adapter.protocolPlugins.List(ctx)
	if err != nil {
		return adapter.protocolPluginFailure(ctx, err), nil
	}
	data := make([]generated.ProtocolPlugin, 0, len(items))
	for _, item := range items {
		data = append(data, toProtocolPlugin(item))
	}
	return generated.ListProtocolPlugins200JSONResponse{Data: data}, nil
}

func (adapter *Adapter) SaveProtocolPluginDraft(ctx context.Context, r generated.SaveProtocolPluginDraftRequestObject) (generated.SaveProtocolPluginDraftResponseObject, error) {
	if r.Body == nil {
		return adapter.protocolPluginFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.protocolPlugins == nil {
		return adapter.protocolPluginFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	item, err := adapter.protocolPlugins.SaveDraft(ctx, controlplane.ProtocolPluginInput{
		ID: r.PluginId, Version: r.Version, Name: r.Body.Name, Author: r.Body.Author, Description: r.Body.Description,
		Documentation: r.Body.Documentation, ClientDocumentation: r.Body.ClientDocumentation, ProviderDocumentation: r.Body.ProviderDocumentation,
		ClientDefinition: append(json.RawMessage(nil), r.Body.ClientDefinition...), ProviderDefinition: append(json.RawMessage(nil), r.Body.ProviderDefinition...),
	}, r.Body.ExpectedVersion)
	if err != nil {
		return adapter.protocolPluginFailure(ctx, err), nil
	}
	return generated.SaveProtocolPluginDraft200JSONResponse(toProtocolPlugin(item)), nil
}

func (adapter *Adapter) PublishProtocolPlugin(ctx context.Context, r generated.PublishProtocolPluginRequestObject) (generated.PublishProtocolPluginResponseObject, error) {
	if r.Body == nil {
		return adapter.protocolPluginFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.protocolPlugins == nil {
		return adapter.protocolPluginFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	item, err := adapter.protocolPlugins.Publish(ctx, r.PluginId, r.Version, r.Body.ExpectedVersion)
	if err != nil {
		return adapter.protocolPluginFailure(ctx, err), nil
	}
	return generated.PublishProtocolPlugin200JSONResponse(toProtocolPlugin(item)), nil
}

func (adapter *Adapter) RetireProtocolPlugin(ctx context.Context, r generated.RetireProtocolPluginRequestObject) (generated.RetireProtocolPluginResponseObject, error) {
	if r.Body == nil {
		return adapter.protocolPluginFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.protocolPlugins == nil {
		return adapter.protocolPluginFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	item, err := adapter.protocolPlugins.Retire(ctx, r.PluginId, r.Version, r.Body.ExpectedVersion)
	if err != nil {
		return adapter.protocolPluginFailure(ctx, err), nil
	}
	return generated.RetireProtocolPlugin200JSONResponse(toProtocolPlugin(item)), nil
}

func toProtocolPlugin(p controlplane.ProtocolPlugin) generated.ProtocolPlugin {
	return generated.ProtocolPlugin{Id: p.ID, Name: p.Name, Author: p.Author, Description: p.Description, Version: p.Version,
		ExecutorAvailable: p.ExecutorAvailable, RuntimeRevision: p.RuntimeRevision, Status: generated.ProtocolPluginStatus(p.Status), DraftVersion: p.DraftVersion,
		Documentation: p.Documentation, ClientDocumentation: p.ClientDocumentation, ProviderDocumentation: p.ProviderDocumentation,
		ClientDefinition: append(json.RawMessage(nil), p.ClientDefinition...), ProviderDefinition: append(json.RawMessage(nil), p.ProviderDefinition...),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, PublishedAt: p.PublishedAt, RetiredAt: p.RetiredAt}
}

// All lifecycle operations use the same error contract. Only unexpected failures
// are logged, without returning database details to the caller.
type protocolPluginError struct {
	status int
	body   generated.ErrorResponse
}

func (adapter *Adapter) protocolPluginFailure(ctx context.Context, err error) protocolPluginError {
	status, code, message := 500, "internal_error", "An unexpected control-plane failure occurred"
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		status, code, message = 400, "invalid_request", err.Error()
	case errors.Is(err, controlplane.ErrPluginExecutorUnavailable):
		status, code, message = 409, "plugin_executor_unavailable", "Upgrade Media2API to load the exact executor required by this plugin package"
	case errors.Is(err, controlplane.ErrTemplateNotFound):
		status, code, message = 404, "plugin_not_found", "The requested protocol plugin version was not found"
	case errors.Is(err, controlplane.ErrTemplateVersionConflict):
		status, code, message = 409, "plugin_version_conflict", "The protocol plugin has changed; reload before saving"
	case errors.Is(err, controlplane.ErrTemplateStateConflict), errors.Is(err, controlplane.ErrTemplateConflict):
		status, code, message = 409, "plugin_state_conflict", "The protocol plugin version is immutable or cannot enter the requested state"
	case errors.Is(err, errProtocolPluginsUnavailable), errors.Is(err, controlplane.ErrPluginCatalogUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code, message = 503, "operator_unavailable", "Protocol plugin management is temporarily unavailable"
	default:
		adapter.logger.Error("Protocol plugin operation failed", "request_id", requestID(ctx), "error", err)
	}
	return protocolPluginError{status: status, body: apiError(ctx, code, message)}
}

func (r protocolPluginError) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	if r.status == 503 {
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(r.status)
	return json.NewEncoder(w).Encode(r.body)
}
func (r protocolPluginError) VisitListProtocolPluginsResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitSaveProtocolPluginDraftResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitPublishProtocolPluginResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitRetireProtocolPluginResponse(w http.ResponseWriter) error {
	return r.write(w)
}
