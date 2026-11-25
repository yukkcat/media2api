package registry

import (
	"net/http"
	"net/http/httptest"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestCatalogMountsDeclaredRoutesAndPreservesSpecificity(t *testing.T) {
	t.Parallel()
	specific := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Plugin", "specific")
		writer.WriteHeader(http.StatusAccepted)
	})
	fallback := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Plugin", "fallback")
		writer.WriteHeader(http.StatusOK)
	})
	catalog, err := New(
		Plugin{ID: "specific", Revision: "v1", Routes: []Route{{Pattern: "/v1/images", Handler: specific}}},
		Plugin{ID: "fallback", Revision: "v1", Routes: []Route{{Pattern: "/", Handler: fallback}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := catalog.Handler()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/images", nil))
	if response.Code != http.StatusAccepted || response.Header().Get("X-Plugin") != "specific" {
		t.Fatalf("specific route = %d/%q", response.Code, response.Header().Get("X-Plugin"))
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/other", nil))
	if response.Code != http.StatusOK || response.Header().Get("X-Plugin") != "fallback" {
		t.Fatalf("fallback route = %d/%q", response.Code, response.Header().Get("X-Plugin"))
	}
}

func TestCatalogRejectsDuplicateIdentityAndRoute(t *testing.T) {
	t.Parallel()
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	tests := []struct {
		name    string
		plugins []Plugin
	}{
		{
			name: "duplicate identity",
			plugins: []Plugin{
				{ID: "p", Revision: "v1", Routes: []Route{{Pattern: "/one", Handler: handler}}},
				{ID: "p", Revision: "v1", Routes: []Route{{Pattern: "/two", Handler: handler}}},
			},
		},
		{
			name: "duplicate route",
			plugins: []Plugin{
				{ID: "one", Revision: "v1", Routes: []Route{{Pattern: "/same", Handler: handler}}},
				{ID: "two", Revision: "v1", Routes: []Route{{Pattern: "/same", Handler: handler}}},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := New(test.plugins...); err == nil {
				t.Fatal("New() accepted an invalid catalog")
			}
		})
	}
}

func TestCatalogCopiesRouteDeclarations(t *testing.T) {
	t.Parallel()
	handler := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusNoContent) })
	routes := []Route{{Pattern: "/stable", Handler: handler}}
	catalog, err := New(Plugin{ID: "stable", Revision: "v1", Routes: routes})
	if err != nil {
		t.Fatal(err)
	}
	routes[0].Pattern = "/mutated"
	host, err := catalog.Handler()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	host.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/stable", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("copied route status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestCatalogFreezesAndExposesClientManifestSnapshot(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	manifest := publicplugin.Manifest{
		Key:           publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: "images", Version: "images/v1"},
		APIVersion:    publicplugin.APIVersionV1,
		SchemaVersion: publicplugin.SchemaVersionV1,
		Name:          "Images",
		Capabilities:  []string{"image.generate"},
		Lifecycle:     publicplugin.LifecyclePublished,
	}
	plugin := Plugin{ID: "images", Revision: "images/v1", Manifest: manifest, Routes: []Route{{Pattern: "/images", Handler: handler}}}
	catalog, err := New(plugin)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Capabilities[0] = "mutated"
	plugin.Manifest.Capabilities[0] = "mutated-again"
	plugins := catalog.Plugins()
	if len(plugins) != 1 || plugins[0].Manifest.Key != (publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: "images", Version: "images/v1"}) {
		t.Fatalf("manifest snapshot = %#v", plugins)
	}
	if plugins[0].Manifest.Capabilities[0] != "image.generate" {
		t.Fatalf("manifest capabilities were not frozen: %#v", plugins[0].Manifest.Capabilities)
	}
	plugins[0].Manifest.Capabilities[0] = "caller-mutation"
	if catalog.Plugins()[0].Manifest.Capabilities[0] != "image.generate" {
		t.Fatal("Plugins() returned mutable manifest state")
	}
}

func TestCatalogRejectsInvalidActiveClientManifest(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	base := publicplugin.Manifest{
		Key:           publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: "images", Version: "images/v1"},
		APIVersion:    publicplugin.APIVersionV1,
		SchemaVersion: publicplugin.SchemaVersionV1,
		Name:          "Images",
		Lifecycle:     publicplugin.LifecyclePublished,
	}
	tests := []struct {
		name     string
		manifest publicplugin.Manifest
	}{
		{name: "family-only manifest", manifest: publicplugin.Manifest{ProtocolFamily: &publicplugin.ProtocolFamily{ID: "example/images", Name: "Images", Category: publicplugin.ProtocolFamilyCustom, Author: "Example"}}},
		{name: "provider kind", manifest: func() publicplugin.Manifest {
			value := base
			value.Key.Kind = publicplugin.PluginKindProvider
			return value
		}()},
		{name: "identity mismatch", manifest: func() publicplugin.Manifest {
			value := base
			value.Key.Version = "images/v2"
			return value
		}()},
		{name: "draft", manifest: func() publicplugin.Manifest {
			value := base
			value.Lifecycle = publicplugin.LifecycleDraft
			return value
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := New(Plugin{ID: "images", Revision: "images/v1", Manifest: test.manifest, Routes: []Route{{Pattern: "/images", Handler: handler}}}); err == nil {
				t.Fatal("New() accepted an invalid active Client manifest")
			}
		})
	}
}
