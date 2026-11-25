package app

import (
	"net/http"

	platformimagein "github.com/yukkcat/media2api/internal/protocol/inbound/platformimage"
	inboundregistry "github.com/yukkcat/media2api/internal/protocol/inbound/registry"
	unifiedasync "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	"github.com/yukkcat/media2api/internal/provider/openai"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// Client declarations are shared by API mounting and Operator discovery. They
// contain no handlers, credentials, or runtime dependencies. A route is a host
// routing prefix/pattern, not a promise that every method below it is supported.
type clientProtocolDeclaration struct {
	manifest publicplugin.Manifest
	routes   []string
	// Internal declarations are mounted runtime seams shared by public
	// protocols. They are intentionally omitted from operator discovery.
	internal bool
}

func builtinClientProtocolDeclarations() []clientProtocolDeclaration {
	declarations := []clientProtocolDeclaration{
		{
			withClientProtocolFamily(clientRouteManifest("artifact-ingress", "images/v1", "Artifact Ingress", "bounded image input artifact upload", "artifact.ingress"), "media2api/artifact-ingress", "Artifact Ingress", publicplugin.ProtocolFamilyPlatform),
			[]string{"/v1/artifacts/ingress", "/v1/artifacts/ingress/"},
			true,
		},
		{
			withClientProtocolFamily(withClientDocumentation(clientRouteManifest("platform-images", providerbuiltin.PluginVersion, "M2A OpenAI Images", "Media2API image generation with OpenAI Images shape and platform extensions", "image.generate", "image.edit", "image.job"), platformimagein.ProtocolDocumentation()), "media2api/platform-images", "M2A OpenAI Images", publicplugin.ProtocolFamilyPlatform),
			// Media2API Images deliberately uses the same public entry points as
			// OpenAI Images. The Client Key's protocol policy selects the
			// semantics at runtime; "platform" is not a URL namespace.
			[]string{"/v1/images/generations", "/v1/images/edits", "/v1/images/jobs/"},
			false,
		},
		{
			withClientProtocolFamily(withClientDocumentation(clientRouteManifest("openai-images", providerbuiltin.PluginVersion, "OpenAI Images", "OpenAI Images generation, editing, variations and streaming", "image.generate", "image.edit", "image.variation", "image.stream"), openai.ProtocolDocumentation(true)), "media2api/openai-images", "OpenAI Images", publicplugin.ProtocolFamilyOfficial),
			[]string{"/v1/images/generations", "/v1/images/edits", "/v1/images/variations"},
			false,
		},
		{
			withClientProtocolFamily(withClientDocumentation(clientRouteManifest("gemini-images", providerbuiltin.GeminiPluginVersion, "Gemini Images", "Gemini image generation, editing and streaming", "image.generate", "image.edit", "image.stream"), gemini.ProtocolDocumentation(true)), "media2api/gemini-images", "Gemini Images", publicplugin.ProtocolFamilyOfficial),
			[]string{"/v1beta/models/", "/v1/models/"},
			false,
		},
		{
			withClientProtocolFamily(clientRouteManifest("custom", "template/v1", "Custom JSON Client", "declarative image protocol template runtime", "image.generate", "template.json"), "media2api/custom-json", "Custom JSON", publicplugin.ProtocolFamilyCustom),
			[]string{"/v1/custom", "/v1/custom/"},
			true,
		},
		{
			withClientProtocolFamily(withClientDocumentation(clientRouteManifest("unified-async", providerbuiltin.UnifiedAsyncPluginVersion, "M2A Async Jobs", "平台统一异步任务协议，支持提交、查询、结果和取消，并参与上下游协议的中间态转换", "image.generate", "image.edit", "job.async"), unifiedasync.ProtocolDocumentation()), "media2api/unified-async", "M2A Async Jobs", publicplugin.ProtocolFamilyPlatform),
			[]string{"/v1/jobs", "/v1/jobs/"},
			false,
		},
	}
	for _, v := range jsonimage.Vendors() {
		name := v.Name()
		declarations = append(declarations, clientProtocolDeclaration{
			manifest: withClientProtocolFamily(withClientDocumentation(clientRouteManifest(string(v), jsonimage.Version, name, "Image protocols through the shared image contract", v.Capabilities()...), v.ClientDocumentation()), "media2api/"+string(v), name, publicplugin.ProtocolFamilyOfficial),
			routes:   []string{v.ClientPrefix() + "/"},
		})
	}
	return declarations
}

// publicBuiltinClientProtocolDeclarations is the operator-facing projection.
// Internal handlers remain mounted so public adapters can share artifact
// preparation and job control without exposing those implementation seams as
// selectable user protocols.
func publicBuiltinClientProtocolDeclarations() []clientProtocolDeclaration {
	all := builtinClientProtocolDeclarations()
	public := make([]clientProtocolDeclaration, 0, len(all))
	for _, declaration := range all {
		if !declaration.internal {
			// Runtime retains its fallback mount; discovery describes public endpoints.
			if declaration.manifest.Key.ID == "unified-async" {
				declaration.routes = []string{"/v1/jobs", "/v1/jobs/"}
			}
			public = append(public, declaration)
		}
	}
	return public
}

func (declaration clientProtocolDeclaration) origin() string {
	switch declaration.manifest.Key.ID {
	case "qwen-images", "qwen-native-images", "seedream-images", "grok-images", "wan-images", "imagen-images", "ideogram-v4-images", "jimeng-images", "flux-images", "stability-images", "hunyuan-images", "zhipu-images", "minimax-images", "recraft-images", "firefly-images":
		return "trusted"
	}
	return "builtin"
}

func withClientProtocolFamily(manifest publicplugin.Manifest, id, name string, category publicplugin.ProtocolFamilyCategory) publicplugin.Manifest {
	manifest.ProtocolFamily = &publicplugin.ProtocolFamily{ID: id, Name: name, Category: category, Author: "Media2API"}
	return manifest
}

func withClientDocumentation(manifest publicplugin.Manifest, documentation *publicplugin.Documentation) publicplugin.Manifest {
	manifest.Documentation = documentation
	return manifest
}

func (declaration clientProtocolDeclaration) bind(handler http.Handler) inboundregistry.Plugin {
	patterns := declaration.routes
	if declaration.manifest.Key.ID == "openai-images" {
		// The shared dispatcher must also receive platform job lookup and
		// cancellation paths. Keep the narrower list above for operator docs.
		patterns = append(append([]string(nil), patterns...), "/v1/images", "/v1/images/")
	}
	routes := make([]inboundregistry.Route, len(patterns))
	for index, pattern := range patterns {
		routes[index] = inboundregistry.Route{Pattern: pattern, Handler: handler}
	}
	return inboundregistry.Plugin{
		ID: declaration.manifest.Key.ID, Revision: declaration.manifest.Key.Version,
		Manifest: declaration.manifest, Routes: routes,
	}
}

func clientRouteManifest(id, revision, name, description string, capabilities ...string) publicplugin.Manifest {
	return publicplugin.Manifest{
		Key:           publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: id, Version: revision},
		APIVersion:    publicplugin.APIVersionV1,
		SchemaVersion: publicplugin.SchemaVersionV1,
		Name:          name,
		Description:   description,
		Capabilities:  append([]string(nil), capabilities...),
		Lifecycle:     publicplugin.LifecyclePublished,
	}
}
