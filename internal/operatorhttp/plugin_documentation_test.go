package operatorhttp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestTrustedPluginDocumentationHTTPTransport(t *testing.T) {
	descriptor := pluginCatalogHTTPDescriptors()[3]
	descriptor.Manifest.Documentation = &publicplugin.Documentation{
		SchemaVersion: "v1", Summary: "Third-party image documentation", Audience: "Custom provider callers",
		Overview:   []publicplugin.DocField{{Name: "Model", Value: "{{model}}"}},
		Models:     []publicplugin.DocModel{{ID: "third-party-model", Label: "Third-party model", Facts: map[string]string{"format": "PNG"}, Controls: []publicplugin.DocControl{}}},
		Operations: []publicplugin.DocOperation{{ID: "generate", Label: "Generate", Fields: []publicplugin.DocField{}}},
		Examples:   []publicplugin.DocExample{{ID: "generate", Label: "Generate", Request: publicplugin.DocRequest{Endpoint: "https://custom.example.com/v1/custom", Headers: map[string]string{}, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"model": "third-party-model"}}}, Bindings: []publicplugin.DocBinding{{Source: "model", Target: "body", Path: []string{"model"}}}, Response: map[string]any{"images": []any{map[string]any{"data": "BASE64"}}}, ResponseNote: "Image bytes", ResponseImages: &publicplugin.DocResponseImages{Path: []string{"images", "*"}, DataField: "data", MimeType: "image/png", SkipField: "thought"}}},
		Links:      []publicplugin.DocLink{{Label: "Custom reference", URL: "https://custom.example.com/docs"}},
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, []controlplane.PluginDescriptor{descriptor})})
	response := performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
	page := readPluginCatalogHTTPPage(t, response)
	if len(page.Data) != 1 || page.Data[0].Origin != "trusted" {
		t.Fatalf("trusted plugin missing: %+v", page)
	}
	doc := page.Data[0].Manifest.Documentation
	if doc == nil || doc.SchemaVersion != "v1" || doc.Models[0].ID != "third-party-model" || doc.Examples[0].Bindings[0].Path[0] != "model" || doc.Examples[0].ResponseImages.SkipField != "thought" {
		t.Fatalf("documentation lost during transport: %+v", doc)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("transported documentation invalid: %v", err)
	}
	converted := toPluginDescriptor(descriptor)
	converted.Manifest.Documentation.Models[0].Facts["format"] = "changed"
	if descriptor.Manifest.Documentation.Models[0].Facts["format"] != "PNG" {
		t.Fatal("HTTP descriptor conversion shares mutable documentation")
	}
	without := pluginCatalogHTTPDescriptors()[3]
	handler = newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, []controlplane.PluginDescriptor{without})})
	response = performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
	if strings.Contains(response.Body.String(), `"documentation"`) {
		t.Fatalf("absent documentation was not omitted: %s", response.Body.String())
	}
}
