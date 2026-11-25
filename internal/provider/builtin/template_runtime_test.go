package builtin

import (
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

func TestTemplateRuntimeRequiresPublishedTemplate(t *testing.T) {
	if _, ok := DefaultCatalog().Resolve(provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: providertemplate.AdapterRevision}); ok {
		t.Fatal("runtime enabled execution without a template")
	}
	if _, ok := DefaultCatalog().ResolveCapabilityPlanner(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: providertemplate.AdapterRevision}); ok {
		t.Fatal("runtime enabled planning without a template")
	}
}
