package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
)

// UpdatePluginDocumentationFixture is a test-only generator. Run
// MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE=1 go test ./internal/app -run TestBuiltinPluginDocumentationFixture
// after deliberately changing a built-in plugin's documentation. The fixture
// contains the actual registered manifests, never a second frontend catalog.
func UpdatePluginDocumentationFixture(t *testing.T, path string, value any) {
	t.Helper()
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if os.Getenv("MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0644); err != nil {
			t.Fatal(err)
		}
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated plugin fixture: %v; update with MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE=1", err)
	}
	if !bytes.Equal(bytes.ReplaceAll(actual, []byte("\r\n"), []byte("\n")), encoded) {
		t.Fatal("built-in documentation fixture is stale; update with MEDIA2API_UPDATE_PLUGIN_DOC_FIXTURE=1")
	}
}

func TestBuiltinPluginDocumentationFixture(t *testing.T) {
	application := New(Config{}, nil, "documentation-test")
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := map[string]controlplane.PluginDescriptor{}
	want := map[string]string{
		"client/unified-async": providerbuiltin.UnifiedAsyncPluginVersion,
		"client/openai-images": providerbuiltin.PluginVersion, "client/gemini-images": providerbuiltin.GeminiPluginVersion, "client/platform-images": providerbuiltin.PluginVersion,
		"provider/openai-images": providerbuiltin.PluginVersion, "provider/gemini-images": providerbuiltin.GeminiPluginVersion,
		"provider/media2api-images": providerbuiltin.PluginVersion, "provider/unified-async": providerbuiltin.UnifiedAsyncPluginVersion,
		"client/qwen-images": "1.0.0", "client/seedream-images": "1.0.0", "client/grok-images": "1.0.0",
		"provider/qwen-images": "1.0.0", "provider/seedream-images": "1.0.0", "provider/grok-images": "1.0.0",
	}
	for _, id := range []string{"qwen-native-images", "wan-images", "imagen-images", "ideogram-v4-images", "jimeng-images", "flux-images", "stability-images", "hunyuan-images", "zhipu-images", "minimax-images", "recraft-images", "firefly-images"} {
		want["client/"+id] = "1.0.0"
		want["provider/"+id] = "1.0.0"
	}
	for _, entry := range page.Data {
		identity := string(entry.Manifest.Key.Kind) + "/" + entry.Manifest.Key.ID
		version, expected := want[identity]
		doc := entry.Manifest.Documentation
		if !expected {
			if doc != nil {
				t.Fatalf("unexpected documentation on %s", identity)
			}
			continue
		}
		if entry.Manifest.Key.Version != version || doc == nil {
			t.Fatalf("missing exact documentation registration for %s", identity)
		}
		if err := doc.Validate(); err != nil {
			t.Fatalf("%s documentation: %v", identity, err)
		}
		client := entry.Manifest.Key.Kind == "client"
		for _, example := range doc.Examples {
			if client {
				if !strings.HasPrefix(example.Request.Endpoint, "https://your-media2api.example.com/") || strings.Contains(example.Request.Endpoint, "{{model}}") {
					t.Fatalf("client example must use the platform and public model: %s", example.Request.Endpoint)
				}
				for name := range example.Request.Headers {
					if strings.EqualFold(name, "Idempotency-Key") {
						t.Fatalf("%s example %s exposes client idempotency key", identity, example.ID)
					}
				}
			} else if strings.Contains(example.Request.Endpoint, "your-media2api") {
				t.Fatal("provider example must target the upstream")
			}
		}
		// Match the Operator wire projection's non-null routes array.
		entry.Routes = append([]string{}, entry.Routes...)
		fixture[identity] = entry
	}
	if len(fixture) != len(want) {
		t.Fatalf("got %d documented registrations, want %d", len(fixture), len(want))
	}
	UpdatePluginDocumentationFixture(t, filepath.Join("..", "..", "frontend", "tests", "fixtures", "plugin-documentation.json"), fixture)
}
