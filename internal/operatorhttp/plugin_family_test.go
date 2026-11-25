package operatorhttp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPluginProtocolFamilyHTTPTransportIsOptionalAndIsolated(t *testing.T) {
	descriptor := pluginCatalogHTTPDescriptors()[3]
	family := publicplugin.ProtocolFamily{ID: "example/images", Name: "Example images", Category: publicplugin.ProtocolFamilyCustom, Author: "Example"}
	descriptor.Manifest.ProtocolFamily = &family
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, []controlplane.PluginDescriptor{descriptor})})
	response := performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
	page := readPluginCatalogHTTPPage(t, response)
	if len(page.Data) != 1 || page.Data[0].Manifest.ProtocolFamily == nil || *page.Data[0].Manifest.ProtocolFamily != family {
		t.Fatalf("family metadata lost in HTTP transport: %s", response.Body.String())
	}
	converted := toPluginDescriptor(descriptor)
	converted.Manifest.ProtocolFamily.Name = "changed"
	if descriptor.Manifest.ProtocolFamily.Name != "Example images" {
		t.Fatal("HTTP conversion shares mutable family metadata")
	}
	descriptor.Manifest.ProtocolFamily = nil
	handler = newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, []controlplane.PluginDescriptor{descriptor})})
	response = performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
	if strings.Contains(response.Body.String(), `"protocol_family"`) {
		t.Fatalf("absent family was not omitted: %s", response.Body.String())
	}
}
