package app

import (
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/controlplane"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
)

type providerPluginDescriptorReader interface {
	CodePluginDescriptors() []providerbuiltin.CodePluginDescriptor
}

// buildPluginCatalog captures this process's code registrations at startup.
// Declarative revisions have separate managed catalogs; their refresh does not
// install code. API/Worker replicas must deploy the same build/registrations.
func (a *Application) buildPluginCatalog() (*controlplane.PluginCatalog, error) {
	entries := make([]controlplane.PluginDescriptor, 0)
	for _, declaration := range publicBuiltinClientProtocolDeclarations() {
		protocol := strings.ToUpper(strings.ReplaceAll(declaration.manifest.Key.ID, "-", "_"))
		switch declaration.manifest.Key.ID {
		case "platform-images":
			protocol = "MEDIA2API"
		case "openai-images":
			protocol = "OPENAI"
		case "gemini-images":
			protocol = "GEMINI"
		}
		entries = append(entries, controlplane.PluginDescriptor{
			Manifest: declaration.manifest, Origin: declaration.origin(), Routes: declaration.routes,
			ClientPermission: protocol,
		})
	}
	for _, registration := range a.trustedClientRoutes {
		entries = append(entries, controlplane.PluginDescriptor{
			Manifest: registration.client.Manifest(), Origin: "trusted", Routes: []string{registration.prefix},
			ClientPermission: registration.client.Identity().PermissionID(),
		})
	}
	catalog := a.providerCatalog
	if catalog == nil {
		catalog = providerbuiltin.DefaultCatalog()
	}
	reader, ok := catalog.(providerPluginDescriptorReader)
	if !ok {
		return nil, fmt.Errorf("Provider catalog does not expose code plugin metadata")
	}
	for _, descriptor := range reader.CodePluginDescriptors() {
		entries = append(entries, controlplane.PluginDescriptor{
			Manifest: descriptor.Manifest, Origin: descriptor.Origin,
			ProviderBinding: &controlplane.PluginProviderBinding{
				Protocol: descriptor.Protocol, AdapterRevision: descriptor.AdapterRevision,
			},
		})
	}
	return controlplane.NewPluginCatalog(entries)
}
