package controlplane

import (
	"context"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPluginDocumentationIsFrozenAndChangesSnapshot(t *testing.T) {
	descriptor := catalogTestDescriptor("client", "custom-docs", "1")
	descriptor.Origin = "trusted"
	descriptor.Manifest.Documentation = &publicplugin.Documentation{
		SchemaVersion: "v1", Summary: "Trusted plugin guide", Audience: "API callers",
		Models: []publicplugin.DocModel{{ID: "model", Label: "Model", Facts: map[string]string{"format": "png"}}},
	}
	catalog, err := NewPluginCatalog([]PluginDescriptor{descriptor})
	if err != nil {
		t.Fatal(err)
	}
	first, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Manifest.Documentation.Models[0].Facts["format"] = "jpeg"
	first.Data[0].Manifest.Documentation.Models[0].Facts["format"] = "webp"
	second, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Data[0].Manifest.Documentation.Models[0].Facts["format"]; got != "png" {
		t.Fatalf("catalog documentation mutated: %q", got)
	}
	if first.SnapshotID != second.SnapshotID {
		t.Fatal("read changed snapshot ID")
	}
	changed, err := NewPluginCatalog([]PluginDescriptor{descriptor})
	if err != nil {
		t.Fatal(err)
	}
	changedPage, err := changed.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if changedPage.SnapshotID == second.SnapshotID {
		t.Fatal("documentation change did not affect snapshot ID")
	}
}
