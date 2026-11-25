package operatorhttp

import (
	"context"
	"errors"
	"net/http"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type PluginSourceManager interface {
	List(context.Context) ([]controlplane.PluginSource, error)
	Add(context.Context, string) (controlplane.PluginSource, error)
	Check(context.Context, string, int64) (controlplane.PluginSource, error)
	Import(context.Context, string, string, string, int64) (controlplane.ProtocolPlugin, error)
	Install(context.Context, string, string, string, int64) (controlplane.ProtocolPlugin, error)
}

func (adapter *Adapter) ListPluginSources(ctx context.Context, _ generated.ListPluginSourcesRequestObject) (generated.ListPluginSourcesResponseObject, error) {
	if adapter.pluginSources == nil {
		return adapter.pluginSourceFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	sources, err := adapter.pluginSources.List(ctx)
	if err != nil {
		return adapter.pluginSourceFailure(ctx, err), nil
	}
	data := make([]generated.PluginSource, 0, len(sources))
	for _, source := range sources {
		data = append(data, toPluginSource(source))
	}
	return generated.ListPluginSources200JSONResponse{Data: data}, nil
}
func (adapter *Adapter) AddPluginSource(ctx context.Context, r generated.AddPluginSourceRequestObject) (generated.AddPluginSourceResponseObject, error) {
	if r.Body == nil {
		return adapter.pluginSourceFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.pluginSources == nil {
		return adapter.pluginSourceFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	source, err := adapter.pluginSources.Add(ctx, r.Body.Url)
	if err != nil {
		return adapter.pluginSourceFailure(ctx, err), nil
	}
	return generated.AddPluginSource200JSONResponse(toPluginSource(source)), nil
}
func (adapter *Adapter) CheckPluginSource(ctx context.Context, r generated.CheckPluginSourceRequestObject) (generated.CheckPluginSourceResponseObject, error) {
	if r.Body == nil {
		return adapter.pluginSourceFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.pluginSources == nil {
		return adapter.pluginSourceFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	source, err := adapter.pluginSources.Check(ctx, r.SourceId, r.Body.ExpectedVersion)
	if err != nil {
		return adapter.pluginSourceFailure(ctx, err), nil
	}
	return generated.CheckPluginSource200JSONResponse(toPluginSource(source)), nil
}
func (adapter *Adapter) ImportPluginSourceVersion(ctx context.Context, r generated.ImportPluginSourceVersionRequestObject) (generated.ImportPluginSourceVersionResponseObject, error) {
	if r.Body == nil {
		return adapter.pluginSourceFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.pluginSources == nil {
		return adapter.pluginSourceFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	plugin, err := adapter.pluginSources.Import(ctx, r.SourceId, r.Body.PluginId, r.Body.Version, r.Body.ExpectedSourceVersion)
	if err != nil {
		return adapter.pluginSourceFailure(ctx, err), nil
	}
	return generated.ImportPluginSourceVersion200JSONResponse(toProtocolPlugin(plugin)), nil
}
func (adapter *Adapter) InstallPluginSourceVersion(ctx context.Context, r generated.InstallPluginSourceVersionRequestObject) (generated.InstallPluginSourceVersionResponseObject, error) {
	if r.Body == nil {
		return adapter.pluginSourceFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.pluginSources == nil {
		return adapter.pluginSourceFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	plugin, err := adapter.pluginSources.Install(ctx, r.SourceId, r.Body.PluginId, r.Body.Version, r.Body.ExpectedSourceVersion)
	if err != nil {
		return adapter.pluginSourceFailure(ctx, err), nil
	}
	return generated.InstallPluginSourceVersion200JSONResponse(toProtocolPlugin(plugin)), nil
}
func toPluginSource(source controlplane.PluginSource) generated.PluginSource {
	result := generated.PluginSource{Id: source.ID, Name: source.Name, Url: source.URL, Sha256: source.SHA256, Version: source.Version, CheckedAt: source.CheckedAt, Entries: []generated.PluginSourceEntry{}, Imports: []generated.PluginSourceImport{}}
	for _, entry := range source.Entries {
		item := generated.PluginSourceEntry{Id: entry.ID, Name: entry.Name, Version: entry.Version, Url: entry.URL, Sha256: entry.SHA256}
		if entry.Description != "" {
			description := entry.Description
			item.Description = &description
		}
		result.Entries = append(result.Entries, item)
	}
	for _, item := range source.Imports {
		result.Imports = append(result.Imports, generated.PluginSourceImport{PluginId: item.PluginID, Version: item.Version, Sha256: item.SHA256, SourceUrl: item.SourceURL, ImportedAt: item.ImportedAt})
	}
	return result
}
func (adapter *Adapter) pluginSourceFailure(ctx context.Context, err error) protocolPluginError {
	if errors.Is(err, controlplane.ErrPluginReleaseUnavailable) {
		return protocolPluginError{status: 502, body: apiError(ctx, "plugin_source_unavailable", "Unable to read the public GitHub plugin source; saved versions remain unchanged")}
	}
	return adapter.protocolPluginFailure(ctx, err)
}
func (r protocolPluginError) VisitListPluginSourcesResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitAddPluginSourceResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitCheckPluginSourceResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitImportPluginSourceVersionResponse(w http.ResponseWriter) error {
	return r.write(w)
}
func (r protocolPluginError) VisitInstallPluginSourceVersionResponse(w http.ResponseWriter) error {
	return r.write(w)
}
