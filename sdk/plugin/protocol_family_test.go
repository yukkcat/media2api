package plugin

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestManifestProtocolFamilyIsOptionalAndValidated(t *testing.T) {
	manifest := validManifest("unrelated-plugin-id", PluginKindClient)
	encoded, err := json.Marshal(manifest)
	if err != nil || strings.Contains(string(encoded), "protocol_family") {
		t.Fatalf("legacy manifest acquired a family: %s, %v", encoded, err)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("legacy manifest rejected: %v", err)
	}
	family := ProtocolFamily{ID: "example/images-v2", Name: "Image protocol", Category: ProtocolFamilyOfficial, Author: "示例 publisher"}
	manifest.ProtocolFamily = &family
	for _, category := range []ProtocolFamilyCategory{ProtocolFamilyOfficial, ProtocolFamilyPlatform, ProtocolFamilyCustom} {
		manifest.ProtocolFamily.Category = category
		if err := manifest.Validate(); err != nil {
			t.Fatalf("valid family category %s rejected: %v", category, err)
		}
	}
	for name, mutate := range map[string]func(*ProtocolFamily){
		"empty ID":         func(f *ProtocolFamily) { f.ID = "" },
		"unscoped ID":      func(f *ProtocolFamily) { f.ID = "images" },
		"empty scope":      func(f *ProtocolFamily) { f.ID = "/images" },
		"empty local":      func(f *ProtocolFamily) { f.ID = "example/" },
		"extra segment":    func(f *ProtocolFamily) { f.ID = "example/images/v2" },
		"mixed case ID":    func(f *ProtocolFamily) { f.ID = "Example/images" },
		"long ID":          func(f *ProtocolFamily) { f.ID = "example/" + strings.Repeat("a", 249) },
		"empty name":       func(f *ProtocolFamily) { f.Name = "" },
		"padded name":      func(f *ProtocolFamily) { f.Name = " Images" },
		"long name":        func(f *ProtocolFamily) { f.Name = strings.Repeat("a", 257) },
		"name byte bound":  func(f *ProtocolFamily) { f.Name = strings.Repeat("图", 86) },
		"name control":     func(f *ProtocolFamily) { f.Name = "Image\x00protocol" },
		"invalid UTF-8":    func(f *ProtocolFamily) { f.Name = string([]byte{0xff}) },
		"empty author":     func(f *ProtocolFamily) { f.Author = "" },
		"author control":   func(f *ProtocolFamily) { f.Author = "Test\tPublisher" },
		"long author":      func(f *ProtocolFamily) { f.Author = strings.Repeat("a", 257) },
		"padded author":    func(f *ProtocolFamily) { f.Author = "Publisher " },
		"empty category":   func(f *ProtocolFamily) { f.Category = "" },
		"unknown category": func(f *ProtocolFamily) { f.Category = "trusted" },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := CloneManifest(manifest)
			mutate(invalid.ProtocolFamily)
			if err := invalid.Validate(); err == nil {
				t.Fatal("invalid family metadata accepted")
			}
		})
	}
}

func TestCatalogSnapshotProtocolFamilyCopiesPreserveExactIdentity(t *testing.T) {
	client := validManifest("inbound-images", PluginKindClient)
	client.ProtocolFamily = &ProtocolFamily{ID: "example/images", Name: "Images", Category: ProtocolFamilyCustom, Author: "Example"}
	provider := CloneManifest(client)
	provider.Key = PluginKey{Kind: PluginKindProvider, ID: "outbound-images", Version: "2.0.0"}
	wantFamily := *client.ProtocolFamily
	snapshot, err := NewCatalogSnapshot([]Manifest{client, provider})
	if err != nil {
		t.Fatal(err)
	}
	client.ProtocolFamily.Name = "changed by caller"
	for _, entry := range snapshot.Manifests() {
		if *entry.ProtocolFamily != wantFamily {
			t.Fatalf("catalog retained mutable input: %+v", entry.ProtocolFamily)
		}
		entry.ProtocolFamily.Author = "changed by reader"
		found, ok := snapshot.Lookup(entry.Key)
		if !ok || found.Key != entry.Key || *found.ProtocolFamily != wantFamily {
			t.Fatalf("family grouping changed exact lookup: %+v", found)
		}
		found.ProtocolFamily.Category = ProtocolFamilyOfficial
		again, _ := snapshot.Lookup(entry.Key)
		if *again.ProtocolFamily != wantFamily {
			t.Fatal("Lookup returned mutable family state")
		}
	}
	if snapshot.Len() != 2 {
		t.Fatal("family metadata merged exact plugin identities")
	}
}
