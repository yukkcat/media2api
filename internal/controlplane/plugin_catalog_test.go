package controlplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPluginCatalogPaginationAndFilter(t *testing.T) {
	catalog, err := NewPluginCatalog([]PluginDescriptor{
		catalogTestDescriptor("provider", "z", "1"),
		catalogTestDescriptor("client", "z", "1"),
		catalogTestDescriptor("client", "a", "2"),
		catalogTestDescriptor("provider", "a", "1"),
		catalogTestDescriptor("client", "a", "1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		kind string
		want []string
	}{
		{"", []string{"client/a/1", "client/a/2", "client/z/1", "provider/a/1", "provider/z/1"}},
		{"client", []string{"client/a/1", "client/a/2", "client/z/1"}},
		{"provider", []string{"provider/a/1", "provider/z/1"}},
	} {
		t.Run(test.kind, func(t *testing.T) {
			var got []string
			after, snapshotID := "", ""
			for pageCount := 0; ; pageCount++ {
				if pageCount > 5 {
					t.Fatal("pagination did not terminate")
				}
				page, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Kind: test.kind, Limit: 2, After: after})
				if err != nil {
					t.Fatal(err)
				}
				if page.Data == nil || len(page.Data) > 2 || len(page.SnapshotID) != 64 {
					t.Fatalf("invalid page: %+v", page)
				}
				if snapshotID != "" && page.SnapshotID != snapshotID {
					t.Fatal("snapshot changed during pagination")
				}
				snapshotID = page.SnapshotID
				for _, descriptor := range page.Data {
					key := descriptor.Manifest.Key
					got = append(got, fmt.Sprintf("%s/%s/%s", key.Kind, key.ID, key.Version))
				}
				after = page.NextAfter
				if after == "" {
					break
				}
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("plugins = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPluginCatalogLimitsAndEmptyPages(t *testing.T) {
	descriptors := make([]PluginDescriptor, MaxPluginCatalogDescriptors)
	for index := range descriptors {
		descriptors[index] = catalogTestDescriptor("client", fmt.Sprintf("plugin-%03d", index), "1")
	}
	catalog, err := NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil || len(page.Data) != DefaultPageLimit || page.NextAfter == "" {
		t.Fatalf("default page = %+v, error = %v", page, err)
	}
	page, err = catalog.ListPlugins(context.Background(), PluginCatalogRequest{Limit: MaxPageLimit})
	if err != nil || len(page.Data) != MaxPageLimit {
		t.Fatalf("maximum page size = %d, error = %v", len(page.Data), err)
	}
	for _, request := range []PluginCatalogRequest{{Limit: -1}, {Limit: MaxPageLimit + 1}, {Kind: "Client"}, {Kind: "unknown"}} {
		if _, err := catalog.ListPlugins(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("request %+v error = %v, want ErrInvalidArgument", request, err)
		}
	}
	page, err = catalog.ListPlugins(context.Background(), PluginCatalogRequest{Kind: "provider"})
	if err != nil || page.Data == nil || len(page.Data) != 0 || page.NextAfter != "" {
		t.Fatalf("empty filter page = %+v, error = %v", page, err)
	}
	empty, err := NewPluginCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err = empty.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil || page.Data == nil || len(page.Data) != 0 || page.SnapshotID == "" {
		t.Fatalf("empty catalog page = %+v, error = %v", page, err)
	}
}

func TestPluginCatalogCursorValidation(t *testing.T) {
	descriptors := []PluginDescriptor{catalogTestDescriptor("client", "a", "1"), catalogTestDescriptor("client", "b", "1")}
	catalog, err := NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	first, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Kind: "client", Limit: 1})
	if err != nil || first.NextAfter == "" {
		t.Fatalf("first page = %+v, error = %v", first, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(first.NextAfter)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(value string) string { return base64.RawURLEncoding.EncodeToString([]byte(value)) }
	for name, value := range map[string]string{
		"not base64":          "!not-base64",
		"too long":            strings.Repeat("a", MaxPluginCatalogCursorBytes+1),
		"padded":              first.NextAfter + "=",
		"line break":          first.NextAfter + "\n",
		"empty JSON":          encode("{}"),
		"unknown field":       encode(strings.TrimSuffix(string(raw), "}") + `,"unknown":true}`),
		"duplicate field":     encode(strings.TrimSuffix(string(raw), "}") + `,"kind":"client"}`),
		"trailing JSON":       encode(string(raw) + "{}"),
		"unknown key":         encode(strings.Replace(string(raw), `"id":"a"`, `"id":"missing"`, 1)),
		"invalid key":         encode(strings.Replace(string(raw), `"id":"a"`, `"id":""`, 1)),
		"filter key mismatch": encode(strings.Replace(string(raw), `"last_key":{"kind":"client"`, `"last_key":{"kind":"provider"`, 1)),
		"bad snapshot":        encode(strings.Replace(string(raw), first.SnapshotID, "invalid", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Kind: "client", After: value})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
	for _, kind := range []string{"", "provider"} {
		if _, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Kind: kind, After: first.NextAfter}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("cursor reused for kind %q error = %v", kind, err)
		}
	}
	descriptors[0].Manifest.Description = "Changed deployment metadata"
	changed, err := NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := changed.ListPlugins(context.Background(), PluginCatalogRequest{Kind: "client", After: first.NextAfter}); !errors.Is(err, ErrPluginCatalogChanged) {
		t.Fatalf("different snapshot cursor error = %v, want ErrPluginCatalogChanged", err)
	}
}

func TestPluginCatalogSnapshotIsCanonicalAndIsolated(t *testing.T) {
	client := catalogTestDescriptor("client", "images", "1")
	client.Manifest.Capabilities = []string{"images.generate", "images.edit"}
	client.Routes = []string{"POST /v1/images/generations", "POST /v1/images/edits"}
	provider := catalogTestDescriptor("provider", "images", "1")
	input := []PluginDescriptor{provider, client}
	catalog, err := NewPluginCatalog(input)
	if err != nil {
		t.Fatal(err)
	}
	want, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	client.Manifest.Capabilities = []string{"images.edit", "images.generate"}
	client.Routes = []string{"POST /v1/images/edits", "POST /v1/images/generations"}
	reordered, err := NewPluginCatalog([]PluginDescriptor{client, provider})
	if err != nil {
		t.Fatal(err)
	}
	other, err := reordered.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil || !reflect.DeepEqual(want, other) {
		t.Fatalf("registration order changed snapshot: %v", err)
	}
	input[0].ProviderBinding.AdapterRevision = "mutated-source"
	input[1].Manifest.Capabilities[0] = "mutated-source"
	input[1].Routes[0] = "mutated-source"
	input[1].Manifest.Name = "mutated-source"
	input[1].Manifest.Key.ID = "mutated-source"
	page, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
	if err != nil || !reflect.DeepEqual(page, want) {
		t.Fatalf("source mutation changed catalog: %v", err)
	}
	page.Data[0].Manifest.Capabilities[0] = "mutated-result"
	page.Data[0].Routes[0] = "mutated-result"
	page.Data[1].ProviderBinding.Protocol = "mutated-result"

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 20 {
				page, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{})
				if err != nil || !reflect.DeepEqual(page, want) {
					t.Errorf("concurrent reader saw mutation: %v", err)
					return
				}
				page.Data[0].Manifest.Capabilities[0] = "isolated"
				page.Data[0].Routes[0] = "isolated"
				page.Data[1].ProviderBinding.AdapterRevision = "isolated"
			}
		})
	}
	wg.Wait()
}

func TestPluginCatalogConstructorRejectsInvalidDescriptors(t *testing.T) {
	for name, mutate := range map[string]func(*PluginDescriptor){
		"kind":             func(d *PluginDescriptor) { d.Manifest.Key.Kind = "other" },
		"api version":      func(d *PluginDescriptor) { d.Manifest.APIVersion = "v999" },
		"latest version":   func(d *PluginDescriptor) { d.Manifest.Key.Version = "latest" },
		"origin":           func(d *PluginDescriptor) { d.Origin = "dynamic" },
		"capability count": func(d *PluginDescriptor) { d.Manifest.Capabilities = make([]string, 65) },
		"capability bytes": func(d *PluginDescriptor) { d.Manifest.Capabilities = []string{strings.Repeat("a", 257)} },
		"invalid UTF8":     func(d *PluginDescriptor) { d.Manifest.Description = string([]byte{0xff}) },
		"route count":      func(d *PluginDescriptor) { d.Routes = make([]string, 33) },
		"route bytes":      func(d *PluginDescriptor) { d.Routes = []string{strings.Repeat("a", 513)} },
		"route blank":      func(d *PluginDescriptor) { d.Routes = []string{" "} },
		"route control":    func(d *PluginDescriptor) { d.Routes = []string{"POST /a\x00"} },
		"route duplicate":  func(d *PluginDescriptor) { d.Routes = []string{"POST /a", "POST /a"} },
		"client binding": func(d *PluginDescriptor) {
			d.ProviderBinding = &PluginProviderBinding{Protocol: "OPENAI", AdapterRevision: "1"}
		},
		"missing binding": func(d *PluginDescriptor) { d.Manifest.Key.Kind = "provider" },
	} {
		t.Run(name, func(t *testing.T) {
			descriptor := catalogTestDescriptor("client", "images", "1")
			mutate(&descriptor)
			if _, err := NewPluginCatalog([]PluginDescriptor{descriptor}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
	for name, mutate := range map[string]func(*PluginDescriptor){
		"provider routes":  func(d *PluginDescriptor) { d.Routes = []string{"POST /images"} },
		"protocol":         func(d *PluginDescriptor) { d.ProviderBinding.Protocol = "VIDEO" },
		"adapter blank":    func(d *PluginDescriptor) { d.ProviderBinding.AdapterRevision = "" },
		"adapter bytes":    func(d *PluginDescriptor) { d.ProviderBinding.AdapterRevision = strings.Repeat("a", 257) },
		"adapter controls": func(d *PluginDescriptor) { d.ProviderBinding.AdapterRevision = "a\x00" },
	} {
		t.Run(name, func(t *testing.T) {
			descriptor := catalogTestDescriptor("provider", "images", "1")
			mutate(&descriptor)
			if _, err := NewPluginCatalog([]PluginDescriptor{descriptor}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
	duplicate := catalogTestDescriptor("client", "images", "1")
	if _, err := NewPluginCatalog([]PluginDescriptor{duplicate, duplicate}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("duplicate identity error = %v", err)
	}
	if _, err := NewPluginCatalog(make([]PluginDescriptor, MaxPluginCatalogDescriptors+1)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("too many descriptors error = %v", err)
	}
}

func TestPluginCatalogCancellationAndUnavailable(t *testing.T) {
	catalog, err := NewPluginCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := catalog.ListPlugins(ctx, PluginCatalogRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v", err)
	}
	for _, missing := range []*PluginCatalog{nil, {}} {
		if _, err := missing.ListPlugins(context.Background(), PluginCatalogRequest{}); !errors.Is(err, ErrPluginCatalogUnavailable) {
			t.Fatalf("unconfigured catalog error = %v", err)
		}
	}
}

func catalogTestDescriptor(kind, id, version string) PluginDescriptor {
	descriptor := PluginDescriptor{
		Manifest: publicplugin.Manifest{
			Key:        publicplugin.PluginKey{Kind: publicplugin.PluginKind(kind), ID: id, Version: version},
			APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1,
			Name: "Images", Lifecycle: publicplugin.LifecyclePublished,
		},
		Origin: "builtin",
	}
	if kind == "provider" {
		descriptor.ProviderBinding = &PluginProviderBinding{Protocol: "OPENAI", AdapterRevision: "openai-images-v1"}
	}
	return descriptor
}
