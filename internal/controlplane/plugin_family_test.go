package controlplane

import (
	"errors"
	"reflect"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPluginCatalogFamiliesRequireConsistentMetadataWithinOrigin(t *testing.T) {
	client := catalogTestDescriptor("client", "input-v1", "1")
	client.Manifest.ProtocolFamily = &publicplugin.ProtocolFamily{ID: "example/images", Name: "Images", Category: publicplugin.ProtocolFamilyOfficial, Author: "Example"}
	provider := catalogTestDescriptor("provider", "output-v2", "2")
	provider.Manifest.ProtocolFamily = publicplugin.CloneManifest(client.Manifest).ProtocolFamily
	for name, mutate := range map[string]func(*publicplugin.ProtocolFamily){
		"name":     func(f *publicplugin.ProtocolFamily) { f.Name = "Other Images" },
		"category": func(f *publicplugin.ProtocolFamily) { f.Category = publicplugin.ProtocolFamilyCustom },
		"author":   func(f *publicplugin.ProtocolFamily) { f.Author = "Another publisher" },
	} {
		t.Run(name, func(t *testing.T) {
			conflict := clonePluginDescriptor(provider)
			mutate(conflict.Manifest.ProtocolFamily)
			if _, err := NewPluginCatalog([]PluginDescriptor{client, conflict}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("contradictory family metadata error = %v", err)
			}
			conflict.Origin = "trusted"
			catalog, err := NewPluginCatalog([]PluginDescriptor{client, conflict})
			if err != nil {
				t.Fatalf("different origins must remain separate: %v", err)
			}
			page, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{})
			if err != nil || len(page.Data) != 2 || page.Data[0].Origin == page.Data[1].Origin || reflect.DeepEqual(page.Data[0].Manifest.ProtocolFamily, page.Data[1].Manifest.ProtocolFamily) {
				t.Fatalf("origin-specific declarations changed: %+v, %v", page, err)
			}
		})
	}
	catalog, err := NewPluginCatalog([]PluginDescriptor{client, provider})
	if err != nil {
		t.Fatal(err)
	}
	want, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{})
	if err != nil || len(want.Data) != 2 || want.Data[0].Manifest.Key != client.Manifest.Key || want.Data[1].Manifest.Key != provider.Manifest.Key || !reflect.DeepEqual(want.Data[1].ProviderBinding, provider.ProviderBinding) {
		t.Fatalf("family grouping changed exact descriptors: %+v, %v", want, err)
	}
	client.Manifest.ProtocolFamily.Name = "caller mutation"
	page, _ := catalog.ListPlugins(t.Context(), PluginCatalogRequest{})
	page.Data[0].Manifest.ProtocolFamily.Author = "reader mutation"
	again, _ := catalog.ListPlugins(t.Context(), PluginCatalogRequest{})
	if !reflect.DeepEqual(again, want) {
		t.Fatal("family metadata escaped immutable snapshot")
	}

	// Changing explicit family data invalidates cursors exactly as other
	// startup-frozen metadata does, even when exact plugin keys stay unchanged.
	changed := []PluginDescriptor{clonePluginDescriptor(want.Data[0]), clonePluginDescriptor(want.Data[1])}
	for index := range changed {
		changed[index].Manifest.ProtocolFamily.Name = "Images renamed"
	}
	updated, err := NewPluginCatalog(changed)
	if err != nil || updated.snapshotID == catalog.snapshotID {
		t.Fatalf("family metadata missing from snapshot digest: %v", err)
	}
}
