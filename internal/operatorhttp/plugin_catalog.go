package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func (adapter *Adapter) ListPlugins(ctx context.Context, request generated.ListPluginsRequestObject) (generated.ListPluginsResponseObject, error) {
	if adapter.pluginCatalog == nil {
		return adapter.listPluginsFailure(ctx, controlplane.ErrPluginCatalogUnavailable), nil
	}
	query := controlplane.PluginCatalogRequest{}
	if request.Params.Kind != nil {
		query.Kind = string(*request.Params.Kind)
	}
	if request.Params.After != nil {
		query.After = *request.Params.After
	}
	if request.Params.Limit != nil {
		query.Limit = *request.Params.Limit
	}
	page, err := adapter.pluginCatalog.ListPlugins(ctx, query)
	if err != nil {
		return adapter.listPluginsFailure(ctx, err), nil
	}
	data := make([]generated.PluginDescriptor, 0, len(page.Data))
	for _, descriptor := range page.Data {
		data = append(data, toPluginDescriptor(descriptor))
	}
	return generated.ListPlugins200JSONResponse{
		Data: data, NextAfter: optionalString(page.NextAfter), SnapshotId: page.SnapshotID,
		Scope: generated.PluginCatalogPageScope("operator_process"),
	}, nil
}

func toPluginDescriptor(source controlplane.PluginDescriptor) generated.PluginDescriptor {
	manifest := publicplugin.CloneManifest(source.Manifest)
	descriptor := generated.PluginDescriptor{
		Manifest: generated.PluginManifest{
			Key:        generated.PluginKey{Kind: generated.PluginKind(manifest.Key.Kind), Id: manifest.Key.ID, Version: manifest.Key.Version},
			ApiVersion: manifest.APIVersion, SchemaVersion: manifest.SchemaVersion,
			Name: manifest.Name, Description: optionalString(manifest.Description),
			Capabilities:   append([]string{}, manifest.Capabilities...),
			Lifecycle:      generated.PluginManifestLifecycle(manifest.Lifecycle),
			Documentation:  manifest.Documentation,
			ProtocolFamily: manifest.ProtocolFamily,
		},
		Origin:           generated.PluginDescriptorOrigin(source.Origin),
		Routes:           append([]string{}, source.Routes...),
		ClientPermission: optionalString(source.ClientPermission),
		RuntimeRevision:  optionalString(source.RuntimeRevision),
		Checksum:         optionalString(source.Checksum),
		PackageId:        optionalString(source.PackageID),
	}
	if source.ExecutionKey != nil {
		descriptor.ExecutionKey = &generated.PluginKey{Kind: generated.PluginKind(source.ExecutionKey.Kind), Id: source.ExecutionKey.ID, Version: source.ExecutionKey.Version}
	}
	if source.ProviderBinding != nil {
		descriptor.ProviderBinding = &generated.PluginProviderBinding{
			Protocol: source.ProviderBinding.Protocol, AdapterRevision: source.ProviderBinding.AdapterRevision,
			TemplateRevision: optionalString(source.ProviderBinding.TemplateRevision),
		}
	}
	return descriptor
}

func (adapter *Adapter) listPluginsFailure(ctx context.Context, err error) generated.ListPluginsResponseObject {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return generated.ListPlugins400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Plugin catalog parameters are invalid"))}
	case errors.Is(err, controlplane.ErrPluginCatalogChanged):
		return generated.ListPlugins409JSONResponse(apiError(ctx, "plugin_catalog_changed", "Plugin catalog changed; restart from the first page"))
	case errors.Is(err, controlplane.ErrPluginCatalogUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		retryAfter := 1
		return generated.ListPlugins503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{
			Body:    apiError(ctx, "operator_unavailable", "Plugin catalog is temporarily unavailable"),
			Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter},
		}}
	default:
		adapter.logger.Error("Plugin catalog read failed", "request_id", requestID(ctx), "error", err)
		return generated.ListPlugins500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}
	}
}
