package pluginbridge

import (
	"net/http"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/sdk/plugin"
)

func bridgeDocumentation() *plugin.Documentation {
	return &plugin.Documentation{SchemaVersion: "v1", Summary: "Custom guide", Audience: "Callers", Models: []plugin.DocModel{{ID: "custom", Label: "Custom", Facts: map[string]string{"format": "png"}}}}
}

func TestClientBridgeFreezesDocumentation(t *testing.T) {
	manifest := clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished)
	manifest.Documentation = bridgeDocumentation()
	bridge, err := NewClient(&scriptedClient{manifest: manifest})
	if err != nil {
		t.Fatal(err)
	}
	manifest.Documentation.Models[0].Facts["format"] = "jpeg"
	bridge.Manifest().Documentation.Models[0].Facts["format"] = "webp"
	if bridge.Manifest().Documentation.Models[0].Facts["format"] != "png" {
		t.Fatal("client bridge shared documentation")
	}
}

func TestTrustedProviderCatalogFreezesDocumentation(t *testing.T) {
	manifest := (&catalogProvider{}).Manifest()
	manifest.Documentation = bridgeDocumentation()
	revision, err := NewTrustedRevision(TrustedProviderRegistration{Provider: &catalogProvider{manifest: manifest}, Authenticate: func(string, http.Header) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	manifest.Documentation.Models[0].Facts["format"] = "jpeg"
	if revision.PluginManifest.Documentation.Models[0].Facts["format"] != "png" {
		t.Fatal("trusted revision shared delegate documentation")
	}
	catalog, err := providerbuiltin.NewCatalog(revision)
	if err != nil {
		t.Fatal(err)
	}
	revision.PluginManifest.Documentation.Models[0].Facts["format"] = "webp"
	lookup, ok := catalog.LookupManifest(revision.PluginManifest.Key)
	if !ok || lookup.Documentation.Models[0].Facts["format"] != "png" {
		t.Fatal("provider catalog shared revision documentation")
	}
	lookup.Documentation.Models[0].Facts["format"] = "mutated"
	catalog.Manifests()[0].Documentation.Models[0].Facts["format"] = "mutated"
	catalog.CodePluginDescriptors()[0].Manifest.Documentation.Models[0].Facts["format"] = "mutated"
	resolved, ok := catalog.Resolve(provider.ExecutionSnapshot{Protocol: revision.Protocol, AdapterRevision: revision.AdapterRevision})
	if !ok {
		t.Fatal("trusted revision missing")
	}
	resolved.PluginManifest.Documentation.Models[0].Facts["format"] = "mutated"
	lookup, _ = catalog.LookupManifest(revision.PluginManifest.Key)
	if lookup.Documentation.Models[0].Facts["format"] != "png" {
		t.Fatal("provider catalog exposed documentation storage")
	}
}
