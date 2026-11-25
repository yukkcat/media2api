package builtin

import (
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestProviderCatalogCopiesDeclaredProtocolFamilies(t *testing.T) {
	revision := builtInRevisions()[1]
	want := *revision.PluginManifest.ProtocolFamily
	catalog, err := NewCatalog(revision)
	if err != nil {
		t.Fatal(err)
	}
	revision.PluginManifest.ProtocolFamily.Name = "caller mutation"
	descriptors := catalog.CodePluginDescriptors()
	if len(descriptors) != 1 || *descriptors[0].Manifest.ProtocolFamily != want {
		t.Fatalf("provider family not frozen: %+v", descriptors)
	}
	descriptors[0].Manifest.ProtocolFamily.Name = "descriptor mutation"
	resolved, found := catalog.Resolve(provider.ExecutionSnapshot{Protocol: revision.Protocol, AdapterRevision: revision.AdapterRevision})
	if !found || *resolved.PluginManifest.ProtocolFamily != want {
		t.Fatalf("exact resolve changed family: %+v", resolved)
	}
	resolved.PluginManifest.ProtocolFamily.Author = "resolver mutation"
	manifest, found := catalog.LookupManifest(revision.PluginManifest.Key)
	if !found || *manifest.ProtocolFamily != want {
		t.Fatalf("manifest lookup shares family metadata: %+v", manifest)
	}
	manifest.ProtocolFamily.Author = "lookup mutation"
	if *catalog.CodePluginDescriptors()[0].Manifest.ProtocolFamily != want {
		t.Fatal("lookup returned mutable family metadata")
	}
}

func TestProviderCatalogRejectsFamilyOnlyManifest(t *testing.T) {
	revision := builtInRevisions()[0]
	revision.PluginManifest = publicplugin.Manifest{ProtocolFamily: &publicplugin.ProtocolFamily{ID: "example/images", Name: "Images", Category: publicplugin.ProtocolFamilyCustom, Author: "Example"}}
	if _, err := NewCatalog(revision); err == nil {
		t.Fatal("family-only manifest was treated as an absent legacy manifest")
	}
}
