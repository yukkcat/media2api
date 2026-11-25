package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) PreviewProtocolPluginRelease(ctx context.Context, r generated.PreviewProtocolPluginReleaseRequestObject) (generated.PreviewProtocolPluginReleaseResponseObject, error) {
	if r.Body == nil {
		return adapter.protocolPluginFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.pluginReleases == nil {
		return adapter.protocolPluginFailure(ctx, errProtocolPluginsUnavailable), nil
	}
	request := controlplane.PluginReleaseRequest{URL: r.Body.Url}
	if r.Body.ExpectedSha256 != nil {
		request.ExpectedSHA256 = *r.Body.ExpectedSha256
	}
	preview, err := adapter.pluginReleases.Preview(ctx, request)
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return adapter.protocolPluginFailure(ctx, err), nil
		}
		return protocolPluginError{status: 502, body: apiError(ctx, "plugin_source_unavailable", "Unable to read the public GitHub plugin file; check the URL and try again")}, nil
	}
	out := generated.PreviewProtocolPluginRelease200JSONResponse{SourceUrl: preview.SourceURL, Sha256: preview.SHA256}
	out.Plugin.Id = preview.Plugin.ID
	out.Plugin.Name = preview.Plugin.Name
	out.Plugin.Author = preview.Plugin.Author
	out.Plugin.Description = preview.Plugin.Description
	out.Plugin.Version = preview.Plugin.Version
	out.Plugin.Documentation = preview.Plugin.Documentation
	out.Plugin.ClientDocumentation = preview.Plugin.ClientDocumentation
	out.Plugin.ProviderDocumentation = preview.Plugin.ProviderDocumentation
	out.Plugin.ClientDefinition = append(json.RawMessage(nil), preview.Plugin.ClientDefinition...)
	out.Plugin.ProviderDefinition = append(json.RawMessage(nil), preview.Plugin.ProviderDefinition...)
	return out, nil
}
func (r protocolPluginError) VisitPreviewProtocolPluginReleaseResponse(w http.ResponseWriter) error {
	return r.write(w)
}
