package operatorhttp

import (
	"context"
	"errors"
	"net/http"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) GetPluginRuntime(ctx context.Context, r generated.GetPluginRuntimeRequestObject) (generated.GetPluginRuntimeResponseObject, error) {
	if adapter.pluginRuntime == nil {
		return adapter.pluginRuntimeFailure(ctx, controlplane.ErrPluginCatalogUnavailable), nil
	}
	status, err := adapter.pluginRuntime.PluginRuntime(ctx, controlplane.PluginRuntimeRequest{Kind: string(r.Params.Kind), ID: r.Params.PluginId, Version: r.Params.Version})
	if err != nil {
		return adapter.pluginRuntimeFailure(ctx, err), nil
	}
	nodes := make([]generated.PluginRuntimeNode, 0, len(status.Nodes))
	for _, node := range status.Nodes {
		nodes = append(nodes, generated.PluginRuntimeNode{
			Id: node.ID, Host: node.Host, Build: node.Build, StartedAt: node.StartedAt, LastSeenAt: node.LastSeenAt,
			Liveness: generated.PluginRuntimeNodeLiveness(node.Liveness), State: generated.PluginRuntimeNodeState(node.State),
			Revision: optionalString(node.Revision), Checksum: optionalString(node.Checksum), AcceptsNew: node.AcceptsNew,
		})
	}
	return generated.GetPluginRuntime200JSONResponse{ObservedAt: status.ObservedAt, Nodes: nodes}, nil
}

type pluginRuntimeError struct{ protocolPluginError }

func (r pluginRuntimeError) VisitGetPluginRuntimeResponse(w http.ResponseWriter) error {
	return r.write(w)
}

func (adapter *Adapter) pluginRuntimeFailure(ctx context.Context, err error) pluginRuntimeError {
	status, code, message := 500, "internal_error", "An unexpected control-plane failure occurred"
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		status, code, message = 400, "invalid_request", "Plugin identity is invalid"
	case errors.Is(err, controlplane.ErrPluginNotFound):
		status, code, message = 404, "plugin_not_found", "The requested protocol plugin version was not found"
	case errors.Is(err, controlplane.ErrPluginCatalogChanged):
		status, code, message = 409, "plugin_catalog_changed", "Plugin catalog changed; reload before retrying"
	case errors.Is(err, controlplane.ErrPluginCatalogUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code, message = 503, "operator_unavailable", "Plugin node status is temporarily unavailable"
	default:
		adapter.logger.Error("Read plugin runtime nodes", "request_id", requestID(ctx), "error", err)
	}
	return pluginRuntimeError{protocolPluginError{status: status, body: apiError(ctx, code, message)}}
}
