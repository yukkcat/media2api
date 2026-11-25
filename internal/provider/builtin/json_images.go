package builtin

import (
	"net/http"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func jsonImageRevision(v jsonimage.Vendor) Revision {
	name := v.Name()
	docs := v.ProtocolDocumentation()
	capabilities := append(v.Capabilities(), publicplugin.CapabilityArtifactOutput)
	if slices.Contains(v.Capabilities(), "image.edit") {
		capabilities = append(capabilities, publicplugin.CapabilityArtifactInput)
	}
	manifest := withProtocolFamily(withDocumentation(builtInProviderManifest(string(v), jsonimage.Version, name, "Image conversion through the image contract", capabilities...), docs), "media2api/"+string(v), name, publicplugin.ProtocolFamilyOfficial)
	return Revision{
		Protocol: "CUSTOM", AdapterRevision: v.AdapterRevision(), Implementation: Implementation("JSON_IMAGES_V1"), PluginManifest: manifest,
		Planner: v,
		Factory: func(c ExecutorConfig) (provider.Executor, error) {
			return jsonimage.New(jsonimage.Config{Vendor: v, BaseURL: c.BaseURL, APIKey: c.APIKey, Signing: c.Signing, Headers: c.Headers, HTTP: c.HTTP, InputResolver: c.InputResolver, MaxInputBytes: c.MaxInputBytes, MaxOutputBytes: c.MaxOutputBytes, Egress: c.Egress})
		},
		Authenticate: func(apiKey string, headers http.Header) bool {
			// Signed credentials are validated by the factory before any request.
			if v == jsonimage.Jimeng || v == jsonimage.Hunyuan {
				return true
			}
			if v == jsonimage.Flux {
				return strings.TrimSpace(apiKey) != "" || headers.Get("X-Key") != ""
			}
			if v == jsonimage.Ideogram {
				return strings.TrimSpace(apiKey) != "" || headers.Get("Api-Key") != ""
			}
			if v == jsonimage.Firefly {
				return openAIAuthenticator(apiKey, headers) && strings.TrimSpace(headers.Get("x-api-key")) != ""
			}
			return openAIAuthenticator(apiKey, headers)
		},
	}
}
