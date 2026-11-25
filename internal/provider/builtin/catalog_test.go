package builtin

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/openai"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestCodePluginDescriptorsExposeOnlyRegisteredCodeProviders(t *testing.T) {
	t.Parallel()
	trusted := Revision{
		Protocol: "CUSTOM", AdapterRevision: "plugin/third-party/1",
		Implementation: Implementation("PUBLIC_PLUGIN_V1"),
		PluginManifest: builtInProviderManifest("third-party", "1", "Trusted Provider", "registered code", "image.generate"),
		Planner: provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			panic("catalog inspection must not invoke the planner")
		}),
		Factory: func(ExecutorConfig) (provider.Executor, error) {
			panic("catalog inspection must not construct an executor")
		},
		Authenticate: func(string, http.Header) bool { panic("catalog inspection must not authenticate") },
	}
	trusted.PluginManifest.Lifecycle = publicplugin.LifecycleRetired
	legacy := trusted
	legacy.AdapterRevision = "legacy/v1"
	legacy.PluginManifest = publicplugin.Manifest{}
	revisions := append(builtInRevisions(), trusted, legacy)
	// The exclusion is based on the implementation, never an easily changed
	// name or manifest ID that could otherwise disguise the test Provider.
	revisions[0].PluginManifest.Key.ID = "looks-like-production"
	catalog, err := NewCatalog(revisions...)
	if err != nil {
		t.Fatal(err)
	}
	descriptors := catalog.CodePluginDescriptors()
	if len(descriptors) != 20 {
		t.Fatalf("CodePluginDescriptors() length = %d, want 20", len(descriptors))
	}
	for index, descriptor := range descriptors {
		if index > 0 && descriptors[index-1].Manifest.Key.String() >= descriptor.Manifest.Key.String() {
			t.Fatal("CodePluginDescriptors() is not sorted by exact plugin identity")
		}
		resolved, found := catalog.Resolve(provider.ExecutionSnapshot{Protocol: descriptor.Protocol, AdapterRevision: descriptor.AdapterRevision})
		if !found || !reflect.DeepEqual(resolved.PluginManifest, descriptor.Manifest) {
			t.Fatalf("descriptor does not describe its exact registered revision: %+v", descriptor)
		}
		if descriptor.Manifest.Key.ID == "third-party" {
			if descriptor.Origin != "trusted" || descriptor.Manifest.Lifecycle != publicplugin.LifecycleRetired {
				t.Fatalf("trusted revision metadata = %+v", descriptor)
			}
		} else if IsTrustedRevision(descriptor.Protocol, descriptor.AdapterRevision, "") {
			if descriptor.Origin != "trusted" {
				t.Fatalf("code plugin origin = %q", descriptor.Origin)
			}
		} else if descriptor.Origin != "builtin" {
			t.Fatalf("built-in origin = %q", descriptor.Origin)
		}
	}
	if !reflect.DeepEqual(descriptors, catalog.CodePluginDescriptors()) {
		t.Fatal("CodePluginDescriptors() changed across reads")
	}
	descriptors[0].Manifest.Capabilities[0] = "mutated"
	descriptors[0].Manifest.Name = "mutated"
	again := catalog.CodePluginDescriptors()
	if again[0].Manifest.Capabilities[0] == "mutated" || again[0].Manifest.Name == "mutated" {
		t.Fatal("CodePluginDescriptors() returned mutable catalog metadata")
	}
	for _, empty := range []*Catalog{nil, {}} {
		if len(empty.CodePluginDescriptors()) != 0 {
			t.Fatal("empty catalog returned descriptors")
		}
	}
}

func TestDefaultCatalogExposesImmutableBuiltInProviderManifests(t *testing.T) {
	t.Parallel()
	catalog := DefaultCatalog()
	manifests := catalog.Manifests()
	if len(manifests) != 20 {
		t.Fatalf("Manifests() length = %d, want 20", len(manifests))
	}
	for _, manifest := range manifests {
		if manifest.Key.Kind != publicplugin.PluginKindProvider || manifest.Lifecycle != publicplugin.LifecyclePublished {
			t.Fatalf("invalid built-in Provider manifest: %+v", manifest)
		}
		if _, ok := catalog.LookupManifest(manifest.Key); !ok {
			t.Fatalf("LookupManifest(%s) did not find manifest", manifest.Key)
		}
	}
	mutated := manifests[0]
	mutated.Capabilities[0] = "mutated"
	again := catalog.Manifests()
	if again[0].Capabilities[0] == "mutated" {
		t.Fatal("Manifests() returned mutable capabilities")
	}
}

func TestCatalogRejectsInvalidOrDuplicateProviderManifest(t *testing.T) {
	t.Parallel()
	base := builtInRevisions()[0]
	invalid := base
	invalid.PluginManifest.Key.Kind = publicplugin.PluginKindClient
	if _, err := NewCatalog(invalid); err == nil {
		t.Fatal("NewCatalog() accepted a client manifest in Provider catalog")
	}
	duplicate := builtInRevisions()
	duplicate[1].PluginManifest = duplicate[0].PluginManifest
	if _, err := NewCatalog(duplicate...); err == nil {
		t.Fatal("NewCatalog() accepted duplicate Provider plugin manifests")
	}
}

func TestCatalogCopiesProviderManifestCapabilities(t *testing.T) {
	t.Parallel()
	base := builtInRevisions()[0]
	capabilities := []string{"image.generate"}
	base.PluginManifest.Capabilities = capabilities
	catalog, err := NewCatalog(base)
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	capabilities[0] = "mutated"
	manifest, ok := catalog.LookupManifest(base.PluginManifest.Key)
	if !ok {
		t.Fatal("LookupManifest() did not find copied manifest")
	}
	if manifest.Capabilities[0] != "image.generate" {
		t.Fatalf("catalog retained caller mutation: %+v", manifest.Capabilities)
	}
}

func TestDefaultCatalogResolvesExactBuiltInRevisions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		protocol        string
		adapterRevision string
		implementation  Implementation
	}{
		{protocol: "FAKE", adapterRevision: providerfake.AdapterRevision, implementation: ImplementationFake},
		{protocol: "OPENAI", adapterRevision: openai.AdapterRevision, implementation: ImplementationOpenAIImagesV1},
		{protocol: "GEMINI", adapterRevision: gemini.AdapterRevision, implementation: ImplementationGeminiGenerateV1},
	}
	for _, test := range tests {
		test := test
		t.Run(test.protocol, func(t *testing.T) {
			t.Parallel()
			snapshot := provider.ExecutionSnapshot{Protocol: test.protocol, AdapterRevision: test.adapterRevision}
			revision, ok := DefaultCatalog().Resolve(snapshot)
			if !ok || revision.Implementation != test.implementation || revision.Planner == nil {
				t.Fatalf("Resolve() = %+v, %t", revision, ok)
			}
			if revision.Factory == nil || revision.Authenticate == nil {
				t.Fatalf("Resolve() returned an executable revision without Factory/authenticator: %+v", revision)
			}
			planner, ok := DefaultCatalog().ResolveCapabilityPlanner(snapshot.Capability())
			if !ok || planner == nil {
				t.Fatal("ResolveCapabilityPlanner() did not return the exact planner")
			}
		})
	}
}

func TestDefaultCatalogFailsClosedForRevisionMismatch(t *testing.T) {
	t.Parallel()
	for _, snapshot := range []provider.ExecutionSnapshot{
		{Protocol: "OPENAI", AdapterRevision: "unknown/v1"},
		{Protocol: "OPENAI", AdapterRevision: openai.AdapterRevision, TemplateRevision: "template/v1"},
		{Protocol: "GEMINI", AdapterRevision: openai.AdapterRevision},
		{Protocol: "CUSTOM", AdapterRevision: "custom/v1", TemplateRevision: "template/v1"},
	} {
		if revision, ok := DefaultCatalog().Resolve(snapshot); ok || revision.Protocol != "" || revision.Planner != nil {
			t.Fatalf("unknown identity resolved revision = %+v, %t for %+v", revision, ok, snapshot)
		}
		if planner, ok := DefaultCatalog().ResolveCapabilityPlanner(snapshot.Capability()); ok || planner != nil {
			t.Fatalf("unknown identity resolved planner = %v, %t for %+v", planner, ok, snapshot)
		}
	}
}

func TestIsTrustedRevisionRequiresReservedExactShape(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		protocol string
		adapter  string
		template string
		want     bool
	}{
		"trusted":              {protocol: "CUSTOM", adapter: "plugin/example/1", want: true},
		"normalized protocol":  {protocol: " custom ", adapter: "plugin/example/1", want: true},
		"empty id":             {protocol: "CUSTOM", adapter: "plugin//1"},
		"empty version":        {protocol: "CUSTOM", adapter: "plugin/example/"},
		"extra path segment":   {protocol: "CUSTOM", adapter: "plugin/example/1/extra"},
		"adapter whitespace":   {protocol: "CUSTOM", adapter: " plugin/example/1"},
		"wildcard segment":     {protocol: "CUSTOM", adapter: "plugin/example/*"},
		"space segment":        {protocol: "CUSTOM", adapter: "plugin/example/one two"},
		"declarative template": {protocol: "CUSTOM", adapter: "custom-json/v1", template: "example/v1"},
		"template attached":    {protocol: "CUSTOM", adapter: "plugin/example/1", template: "example/v1"},
		"unreserved adapter":   {protocol: "CUSTOM", adapter: "example/1"},
		"built in protocol":    {protocol: "OPENAI", adapter: "plugin/example/1"},
	} {
		test := test
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := IsTrustedRevision(test.protocol, test.adapter, test.template); got != test.want {
				t.Fatalf("IsTrustedRevision(%q, %q, %q) = %t, want %t", test.protocol, test.adapter, test.template, got, test.want)
			}
		})
	}
}

func TestCatalogRejectsInvalidOrDuplicateRevision(t *testing.T) {
	t.Parallel()
	planner := provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
		return provider.LosslessCapability()
	})
	valid := Revision{
		Protocol:        "OPENAI",
		AdapterRevision: "images/v1",
		Implementation:  ImplementationOpenAIImagesV1,
		Planner:         planner,
	}
	if _, err := newCatalog(valid, valid); err == nil {
		t.Fatal("newCatalog() accepted a duplicate revision")
	}
	invalid := valid
	invalid.Implementation = Implementation("UNKNOWN")
	if _, err := newCatalog(invalid); err == nil {
		t.Fatal("newCatalog() accepted an implementation without a Factory")
	}
	invalid = valid
	invalid.Implementation = Implementation("bad implementation")
	invalid.Factory = func(ExecutorConfig) (provider.Executor, error) { return &providerfake.Executor{}, nil }
	invalid.Authenticate = func(string, http.Header) bool { return true }
	if _, err := newCatalog(invalid); err == nil {
		t.Fatal("newCatalog() accepted an invalid implementation identifier")
	}
}

func TestCatalogAcceptsExactTrustedExtensionFactory(t *testing.T) {
	t.Parallel()
	factory := func(ExecutorConfig) (provider.Executor, error) { return &providerfake.Executor{}, nil }
	authenticator := func(string, http.Header) bool { return true }
	planner := provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
		return provider.LosslessCapability()
	})
	catalog, err := NewCatalog(Revision{
		Protocol:        "CUSTOM",
		AdapterRevision: "example/images-v1",
		Implementation:  Implementation("example/images-v1"),
		Planner:         planner,
		Factory:         factory,
		Authenticate:    authenticator,
	})
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	snapshot := provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: "example/images-v1"}
	revision, ok := catalog.Resolve(snapshot)
	if !ok {
		t.Fatal("Resolve() did not find extension revision")
	}
	if revision.Factory == nil || revision.Authenticate == nil {
		t.Fatal("Resolve() lost extension factory or authenticator")
	}
	executor, err := revision.NewExecutor(ExecutorConfig{})
	if err != nil {
		t.Fatalf("NewExecutor() error = %v", err)
	}
	if _, ok := executor.(*providerfake.Executor); !ok {
		t.Fatalf("NewExecutor() type = %T, want fake test executor", executor)
	}
}

func TestCatalogRegistersCustomTemplateAsOneExactRevision(t *testing.T) {
	t.Parallel()

	var body providertemplate.Value
	if err := json.Unmarshal([]byte(`{"prompt":{"$ref":"request.prompt"}}`), &body); err != nil {
		t.Fatal(err)
	}
	compiled, err := providertemplate.Compile(providertemplate.Definition{
		Revision: "images/v1",
		Protocol: "CUSTOM",
		Capability: providertemplate.Capability{
			Kinds: []media.Kind{media.KindImage},
			Operations: map[media.Operation]providertemplate.OperationCapability{
				media.OperationGenerate: {MaximumInputs: 0},
			},
		},
		Submit: providertemplate.Operation{
			Method: "POST",
			Path:   "/generate/{model}",
			Body:   body,
			Response: providertemplate.ResponseMapping{Outputs: &providertemplate.OutputMapping{
				ItemsPath: "data", DataPath: "value", Encoding: "base64",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := NewCatalogWithCustomTemplates(compiled)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := provider.ExecutionSnapshot{
		Protocol:         "CUSTOM",
		AdapterRevision:  providertemplate.AdapterRevision,
		TemplateRevision: compiled.Revision(),
	}
	revision, ok := catalog.Resolve(snapshot)
	if !ok || revision.Implementation != ImplementationCustomJSONV1 || revision.Template != compiled {
		t.Fatalf("custom revision = %+v, found=%t", revision, ok)
	}
	planner, ok := catalog.ResolveCapabilityPlanner(snapshot.Capability())
	if !ok || planner != compiled {
		t.Fatalf("custom planner = %T, found=%t", planner, ok)
	}
	// A declarative template stays in the existing template catalog even if a
	// caller attaches a descriptive manifest to its runtime revision.
	revision.PluginManifest = builtInProviderManifest("declared-template", "1", "Template", "declarative", "image.generate")
	templateOnly, err := NewCatalog(revision)
	if err != nil {
		t.Fatal(err)
	}
	if descriptors := templateOnly.CodePluginDescriptors(); len(descriptors) != 0 {
		t.Fatalf("template appeared as a code plugin: %+v", descriptors)
	}
}
