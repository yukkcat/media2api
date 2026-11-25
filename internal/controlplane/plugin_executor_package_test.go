package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func codePackageFixture(t *testing.T) (ProtocolPluginInput, *PluginCatalog) {
	t.Helper()
	family := &publicplugin.ProtocolFamily{ID: "media2api/platform-images", Name: "Platform Images", Author: "Media2API", Category: publicplugin.ProtocolFamilyPlatform}
	client := catalogTestDescriptor("client", "platform-images", "1.0.0")
	client.Manifest.ProtocolFamily = family
	client.Manifest.Capabilities = []string{"image.generate"}
	client.Routes = []string{"/v1/images/generations"}
	client.ClientPermission = "MEDIA2API"
	client.Manifest.Documentation = packageTestDocumentation("Platform callers")
	provider := catalogTestDescriptor("provider", "media2api-images", "1.0.0")
	provider.Manifest.ProtocolFamily = family
	provider.Manifest.Capabilities = []string{"image.generate"}
	provider.Manifest.Documentation = packageTestDocumentation("Upstream operators")
	catalog, err := NewPluginCatalog([]PluginDescriptor{client, provider})
	if err != nil {
		t.Fatal(err)
	}
	input := ProtocolPluginInput{ID: "platform-images", Name: family.Name, Author: family.Author, Version: "1.0.0",
		ClientDocumentation: client.Manifest.Documentation, ProviderDocumentation: provider.Manifest.Documentation,
		ClientDefinition:   json.RawMessage(`{"executor":{"id":"platform-images","version":"1.0.0"}}`),
		ProviderDefinition: json.RawMessage(`{"executor":{"id":"media2api-images","version":"1.0.0"}}`)}
	return input, catalog
}

func packageTestDocumentation(summary string) *publicplugin.Documentation {
	return &publicplugin.Documentation{SchemaVersion: "v1", Summary: summary, Audience: "Developers"}
}

func packageRecord(t *testing.T, input ProtocolPluginInput) ProtocolPlugin {
	t.Helper()
	validated, err := ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	return ProtocolPlugin{ID: input.ID, Name: input.Name, Author: input.Author, Version: input.Version,
		Description: input.Description, Documentation: input.Documentation, ClientDocumentation: input.ClientDocumentation,
		ProviderDocumentation: input.ProviderDocumentation, ClientDefinition: validated.Input.ClientDefinition,
		ProviderDefinition: validated.Input.ProviderDefinition, RuntimeRevision: validated.RuntimeRevision, Status: "PUBLISHED"}
}

func TestCodePackageValidationAndExactExecutorResolution(t *testing.T) {
	input, catalog := codePackageFixture(t)
	validated, err := ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	if !validated.CodeBacked || validated.Client.Revision != validated.RuntimeRevision || validated.Provider.Revision != validated.RuntimeRevision {
		t.Fatalf("package did not share a revision: %+v", validated)
	}
	if err := ValidateProtocolPluginExecutors(validated.Input, catalog); err != nil {
		t.Fatal(err)
	}
	next, err := ValidateProtocolPlugin(validated.Input)
	if err != nil || !reflect.DeepEqual(next, validated) {
		t.Fatalf("unstable normalization: %v", err)
	}
	if err := ValidateProtocolPluginExecutors(input, nil); !errors.Is(err, ErrPluginExecutorUnavailable) {
		t.Fatalf("missing host: %v", err)
	}
	missing := input
	missing.ProviderDefinition = json.RawMessage(`{"executor":{"id":"media2api-images","version":"2.0.0"}}`)
	if err := ValidateProtocolPluginExecutors(missing, catalog); !errors.Is(err, ErrPluginExecutorUnavailable) {
		t.Fatalf("missing executor: %v", err)
	}
	for name, change := range map[string]func(*ProtocolPluginInput){
		"mixed": func(i *ProtocolPluginInput) { i.ProviderDefinition = []byte(validProtocolTemplateJSON) },
		"unknown-mapping": func(i *ProtocolPluginInput) {
			i.ClientDefinition = json.RawMessage(`{"executor":{"id":"platform-images","version":"1.0.0"},"request":{}}`)
		},
		"duplicate": func(i *ProtocolPluginInput) {
			i.ClientDefinition = json.RawMessage(`{"executor":{"id":"wrong","id":"platform-images","version":"1.0.0"}}`)
		},
		"range": func(i *ProtocolPluginInput) {
			i.ProviderDefinition = json.RawMessage(`{"executor":{"id":"media2api-images","version":"^1"}}`)
		},
		"empty": func(i *ProtocolPluginInput) { i.ProviderDefinition = json.RawMessage(`{"executor":null}`) },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := input
			change(&invalid)
			if _, err := ValidateProtocolPlugin(invalid); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("invalid reference accepted: %v", err)
			}
		})
	}
	for name, change := range map[string]func(*ProtocolPluginInput){
		"alias":                func(i *ProtocolPluginInput) { i.ID = "alias" },
		"author":               func(i *ProtocolPluginInput) { i.Author = "Other author" },
		"name":                 func(i *ProtocolPluginInput) { i.Name = "Other name" },
		"changed-baseline-doc": func(i *ProtocolPluginInput) { i.ClientDocumentation = packageTestDocumentation("Changed") },
		"removed-baseline-doc": func(i *ProtocolPluginInput) { i.ClientDocumentation = nil },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := input
			change(&invalid)
			if err := ValidateProtocolPluginExecutors(invalid, catalog); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("invalid identity accepted: %v", err)
			}
		})
	}
	foreign := clonePluginDescriptor(catalog.descriptors[1])
	foreign.Manifest.ProtocolFamily = &publicplugin.ProtocolFamily{ID: "media2api/foreign", Name: "Foreign", Author: "Media2API", Category: publicplugin.ProtocolFamilyPlatform}
	unrelated, err := NewPluginCatalog([]PluginDescriptor{catalog.descriptors[0], foreign})
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateProtocolPluginExecutors(input, unrelated); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unrelated pair accepted: %v", err)
	}
}

func TestCodePackageCatalogKeepsExecutionAndPackageVersionsSeparate(t *testing.T) {
	input, installed := codePackageFixture(t)
	baseline := packageRecord(t, input)
	input.Version = "1.1.0"
	input.ClientDocumentation = packageTestDocumentation("Updated platform guide")
	update := packageRecord(t, input)
	store := &protocolPluginStoreStub{items: []ProtocolPlugin{baseline, update}}
	catalog := NewCatalogWithProtocolPlugins(installed, store)
	page, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 4 {
		t.Fatalf("baseline duplicated: %d descriptors", len(page.Data))
	}
	for _, descriptor := range page.Data {
		if descriptor.PackageID != input.ID || descriptor.ExecutionKey == nil || descriptor.ExecutionKey.Version != "1.0.0" || descriptor.RuntimeRevision != "" {
			t.Fatalf("package identity leaked into execution: %+v", descriptor)
		}
		var native PluginDescriptor
		for _, item := range installed.descriptors {
			if item.Manifest.Key == *descriptor.ExecutionKey {
				native = item
			}
		}
		if !reflect.DeepEqual(descriptor.Routes, native.Routes) || descriptor.ClientPermission != native.ClientPermission || !reflect.DeepEqual(descriptor.ProviderBinding, native.ProviderBinding) || descriptor.Origin != native.Origin {
			t.Fatalf("metadata update changed execution binding: %+v", descriptor)
		}
		if descriptor.Manifest.Key.Kind == "client" && descriptor.Manifest.Key.Version == "1.1.0" && descriptor.Manifest.Documentation.Summary != "Updated platform guide" {
			t.Fatal("updated guide missing")
		}
	}
	page.Data[0].ExecutionKey.Version = "99.0.0"
	again, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{Limit: 100})
	if err != nil || again.Data[0].ExecutionKey.Version != "1.0.0" {
		t.Fatalf("caller mutated catalog: %v", err)
	}
	if err := ValidateCodePackageBinding(input, installed, "OPENAI", "openai-images-v1"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCodePackageBinding(input, installed, "GEMINI", "openai-images-v1"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("wrong channel binding accepted: %v", err)
	}

	now := time.Now()
	nodes := runtimeNodesFunc(func(_ context.Context, _ string) (pluginruntime.Snapshot, error) {
		return pluginruntime.Snapshot{ObservedAt: now, Nodes: []pluginruntime.Node{{LastSeenAt: now, Entries: []pluginruntime.Entry{{Kind: "client", ID: "platform-images", Version: "1.0.0"}}}}}, nil
	})
	status, err := NewPluginRuntimeService(catalog, nodes).PluginRuntime(t.Context(), PluginRuntimeRequest{Kind: "client", ID: "platform-images", Version: "1.1.0"})
	if err != nil || len(status.Nodes) != 1 || status.Nodes[0].State != "loaded" {
		t.Fatalf("package version incorrectly used as executor: %+v %v", status, err)
	}
}

func TestProtocolPackageCommonAndDirectionalDocumentation(t *testing.T) {
	input := protocolPluginInput()
	input.Documentation = packageTestDocumentation("Common")
	input.Documentation.Overview = []publicplugin.DocField{{Name: "Shared", Value: "Shared value"}, {Name: "Overridden", Value: "Common value"}}
	input.Documentation.Links = []publicplugin.DocLink{{Label: "Docs", URL: "https://example.com/docs"}}
	input.ClientDocumentation = packageTestDocumentation("Platform guide")
	input.ClientDocumentation.Overview = []publicplugin.DocField{{Name: "Overridden", Value: "Platform value"}}
	input.ClientDocumentation.Links = []publicplugin.DocLink{{Label: "Docs", URL: "https://example.com/docs"}}
	if _, err := ValidateProtocolPlugin(input); err != nil {
		t.Fatal(err)
	}
	item := packageRecord(t, input)
	client, provider := packageDocumentation(item, "client"), packageDocumentation(item, "provider")
	if client.Summary != "Platform guide" || len(client.Overview) != 2 || client.Overview[1].Value != "Platform value" || len(client.Links) != 1 || provider.Summary != "Common" {
		t.Fatalf("incorrect purpose merge: %+v %+v", client, provider)
	}
	client.Overview[0].Value = "Changed"
	if input.Documentation.Overview[0].Value != "Shared value" {
		t.Fatal("merge mutated common docs")
	}

	// Separate documents fit the schema, but their merged overview exceeds the
	// per-descriptor bound. Reject the package before it poisons the catalog.
	input.Documentation = packageTestDocumentation("Common")
	input.ClientDocumentation = packageTestDocumentation("Platform")
	for index := 0; index < 20; index++ {
		input.Documentation.Overview = append(input.Documentation.Overview, publicplugin.DocField{Name: fmt.Sprintf("Common %d", index), Value: strings.Repeat("a", 4000)})
		input.ClientDocumentation.Overview = append(input.ClientDocumentation.Overview, publicplugin.DocField{Name: fmt.Sprintf("Platform %d", index), Value: strings.Repeat("b", 4000)})
	}
	if err := input.Documentation.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := input.ClientDocumentation.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateProtocolPlugin(input); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("oversized merged docs accepted: %v", err)
	}
}

func TestCodePackageMissingHistoricalExecutorDoesNotBlockCurrentCatalog(t *testing.T) {
	oldInput, oldInstalled := codePackageFixture(t)
	oldRecord := packageRecord(t, oldInput)
	currentInput := oldInput
	currentInput.Version = "1.1.0"
	currentInput.ClientDefinition, _ = json.Marshal(executorDefinition{Executor: ExecutorReference{ID: "platform-images", Version: "1.1.0"}})
	currentInput.ProviderDefinition, _ = json.Marshal(executorDefinition{Executor: ExecutorReference{ID: "media2api-images", Version: "1.1.0"}})
	currentRecord := packageRecord(t, currentInput)
	installedDescriptors := make([]PluginDescriptor, len(oldInstalled.descriptors))
	for index, descriptor := range oldInstalled.descriptors {
		installedDescriptors[index] = clonePluginDescriptor(descriptor)
		installedDescriptors[index].Manifest.Key.Version = "1.1.0"
	}
	installed, err := NewPluginCatalog(installedDescriptors)
	if err != nil {
		t.Fatal(err)
	}
	store := &protocolPluginStoreStub{items: []ProtocolPlugin{oldRecord, currentRecord}}
	catalog := NewCatalogWithProtocolPlugins(installed, store)
	page, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{Limit: 100})
	if err != nil || len(page.Data) != 2 {
		t.Fatalf("old missing executor blocked current catalog: descriptors=%d err=%v", len(page.Data), err)
	}
	for _, descriptor := range page.Data {
		if descriptor.PackageID != currentInput.ID || descriptor.Manifest.Key.Version != currentInput.Version || descriptor.ExecutionKey == nil || descriptor.ExecutionKey.Version != "1.1.0" {
			t.Fatalf("catalog advertised unavailable historical executor: %+v", descriptor)
		}
	}
	declarative := packageRecord(t, protocolPluginInput())
	store.items = append(store.items, declarative)
	manager, err := NewProtocolPluginManager(store)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := manager.WithPluginCatalog(installed).List(t.Context())
	if err != nil || len(versions) != 3 {
		t.Fatalf("raw version list lost historical package: count=%d err=%v", len(versions), err)
	}
	if versions[0].Version != oldInput.Version || versions[0].ExecutorAvailable == nil || *versions[0].ExecutorAvailable ||
		versions[1].ExecutorAvailable == nil || !*versions[1].ExecutorAvailable || versions[2].ExecutorAvailable != nil {
		t.Fatalf("incorrect code/declarative availability: %+v", versions)
	}
	for _, item := range store.items {
		if item.ExecutorAvailable != nil {
			t.Fatal("read-only availability modified stored package records")
		}
	}
	invalid := currentInput
	invalid.Name = "Mismatched installed family"
	store.items = []ProtocolPlugin{oldRecord, packageRecord(t, invalid)}
	if _, err := catalog.ListPlugins(t.Context(), PluginCatalogRequest{Limit: 100}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("catalog hid an integrity error: %v", err)
	}
}
