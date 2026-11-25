package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type protocolPluginStoreStub struct {
	items       []ProtocolPlugin
	err         error
	saves       int
	transitions int
	validated   ProtocolPluginValidation
}

func (s *protocolPluginStoreStub) ListProtocolPlugins(context.Context) ([]ProtocolPlugin, error) {
	return s.items, s.err
}
func (s *protocolPluginStoreStub) SaveProtocolPluginDraft(_ context.Context, v ProtocolPluginValidation, _ int64) (ProtocolPlugin, error) {
	s.saves++
	s.validated = v
	return ProtocolPlugin{}, s.err
}
func (s *protocolPluginStoreStub) PublishProtocolPlugin(context.Context, string, string, int64) (ProtocolPlugin, error) {
	s.transitions++
	return ProtocolPlugin{}, s.err
}
func (s *protocolPluginStoreStub) RetireProtocolPlugin(context.Context, string, string, int64) (ProtocolPlugin, error) {
	s.transitions++
	return ProtocolPlugin{}, s.err
}

func protocolPluginInput() ProtocolPluginInput {
	return ProtocolPluginInput{ID: "my-images", Name: "My Images", Author: "Test author", Version: "1.0.0", ClientDefinition: []byte(validClientProtocolTemplateJSON), ProviderDefinition: []byte(validProtocolTemplateJSON)}
}

func TestProtocolPluginIdentity(t *testing.T) {
	for _, version := range []string{"1.0.0", "0.0.0", "1.2.3-beta.1+build.01", "1.0.0-01a", "1.0.0-alpha-beta"} {
		if err := ValidateProtocolPluginIdentity("test-images", version); err != nil {
			t.Errorf("valid version %s: %v", version, err)
		}
	}
	for _, pair := range [][2]string{{"", "1.0.0"}, {"UPPER", "1.0.0"}, {"../images", "1.0.0"}, {"images", "v1.0.0"}, {"images", "1.0"}, {"images", "01.0.0"}, {"images", "1.0.0-01"}, {"images", "1.0.0-alpha.00"}, {"images", "1.0.0/next"}, {strings.Repeat("a", 97), "1.0.0"}, {"images", "1.0.0+" + strings.Repeat("a", 65)}} {
		if err := ValidateProtocolPluginIdentity(pair[0], pair[1]); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid identity %v: %v", pair, err)
		}
	}
}

func TestProtocolPluginValidationSharesExactRevisionAndRejectsInvalidDefinitions(t *testing.T) {
	input := protocolPluginInput()
	v, err := ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.RuntimeRevision) != 71 || v.Client.Revision != v.RuntimeRevision || v.Provider.Revision != v.RuntimeRevision {
		t.Fatalf("mismatched shared revisions: %+v", v)
	}
	copy, err := ValidateProtocolPlugin(v.Input)
	if err != nil || copy.RuntimeRevision != v.RuntimeRevision || string(copy.Client.Checksum) != string(v.Client.Checksum) || string(copy.Provider.Checksum) != string(v.Provider.Checksum) {
		t.Fatalf("normalization is not stable: %v", err)
	}
	input.Version = "1.0.1"
	next, err := ValidateProtocolPlugin(input)
	if err != nil || next.RuntimeRevision == v.RuntimeRevision {
		t.Fatalf("different release reused revision: %v", err)
	}
	for _, mutate := range []func(*ProtocolPluginInput){
		func(i *ProtocolPluginInput) {
			i.ClientDefinition = []byte(strings.Replace(string(i.ClientDefinition), `"mode":`, `"unknown_field":true,"mode":`, 1))
		},
		func(i *ProtocolPluginInput) {
			i.ProviderDefinition = []byte(strings.Replace(string(i.ProviderDefinition), `"submit":`, `"unknown_field":true,"submit":`, 1))
		},
		func(i *ProtocolPluginInput) {
			i.ProviderDefinition = []byte(strings.Replace(string(i.ProviderDefinition), `"generate":`, `"edit":`, 1))
		},
		func(i *ProtocolPluginInput) { i.Name = " " },
		func(i *ProtocolPluginInput) { i.Description = " padded " },
	} {
		invalid := protocolPluginInput()
		mutate(&invalid)
		if _, err := ValidateProtocolPlugin(invalid); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid package accepted: %v", err)
		}
	}
}

func TestProtocolPluginDocumentationIsValidatedAndProjected(t *testing.T) {
	input := protocolPluginInput()
	input.Documentation = &publicplugin.Documentation{
		SchemaVersion: publicplugin.DocumentationSchemaVersionV1,
		Summary:       "Image API guide",
		Audience:      "API callers",
		Overview:      []publicplugin.DocField{{Name: "Endpoint", Value: "POST /images"}},
		Models:        []publicplugin.DocModel{{ID: "image-v1", Label: "Image v1", Controls: []publicplugin.DocControl{}}},
		Operations:    []publicplugin.DocOperation{},
		Examples:      []publicplugin.DocExample{},
	}
	validated, err := ValidateProtocolPlugin(input)
	if err != nil || validated.Input.Documentation == nil {
		t.Fatalf("documentation rejected: %v", err)
	}
	input.Documentation.SchemaVersion = "unsupported"
	if _, err := ValidateProtocolPlugin(input); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid documentation accepted: %v", err)
	}
}

func TestProtocolPluginManagerValidatesBeforeWriting(t *testing.T) {
	if _, err := NewProtocolPluginManager(nil); err == nil {
		t.Fatal("nil store accepted")
	}
	store := &protocolPluginStoreStub{}
	manager, err := NewProtocolPluginManager(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SaveDraft(context.Background(), protocolPluginInput(), -1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatal(err)
	}
	if _, err := manager.Publish(context.Background(), "my-images", "1.0.0", 0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatal(err)
	}
	if _, err := manager.Retire(context.Background(), "my-images", "latest", 1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatal(err)
	}
	if store.saves != 0 || store.transitions != 0 {
		t.Fatal("invalid commands reached store")
	}
	if _, err := manager.SaveDraft(context.Background(), protocolPluginInput(), 0); err != nil {
		t.Fatal(err)
	}
	if store.validated.RuntimeRevision == "" || store.validated.Client.Revision != store.validated.Provider.Revision {
		t.Fatal("unvalidated definitions reached store")
	}
}

func TestProtocolPluginCatalogUsesOnePackageSnapshotAndExactVersions(t *testing.T) {
	installed, err := NewPluginCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ValidateProtocolPlugin(protocolPluginInput())
	if err != nil {
		t.Fatal(err)
	}
	store := &protocolPluginStoreStub{items: []ProtocolPlugin{{ID: v.Input.ID, Name: v.Input.Name, Author: v.Input.Author, Version: v.Input.Version, RuntimeRevision: v.RuntimeRevision, Status: "PUBLISHED", ClientDefinition: v.Client.Definition, ProviderDefinition: v.Provider.Definition}}}
	store.items[0].Documentation = &publicplugin.Documentation{SchemaVersion: "v1", Summary: "Versioned docs", Audience: "Callers", Overview: []publicplugin.DocField{}, Models: []publicplugin.DocModel{}, Operations: []publicplugin.DocOperation{}, Examples: []publicplugin.DocExample{}}
	catalog := NewCatalogWithProtocolPlugins(installed, store)
	page, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Limit: 1})
	if err != nil || len(page.Data) != 1 || page.NextAfter == "" {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	second, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Limit: 1, After: page.NextAfter})
	if err != nil || len(second.Data) != 1 {
		t.Fatalf("second page: %+v, %v", second, err)
	}
	client, provider := page.Data[0], second.Data[0]
	if client.Manifest.Key.ID != "custom/my-images" || client.Manifest.Key.Version != provider.Manifest.Key.Version || provider.ProviderBinding.TemplateRevision != v.RuntimeRevision || client.Routes[0] != "/v1/custom/"+v.RuntimeRevision+"/jobs" {
		t.Fatal("catalog release pairing lost exact identity")
	}
	if client.Manifest.Documentation == nil || provider.Manifest.Documentation == nil || client.Manifest.Documentation.Summary != "Versioned docs" || provider.Manifest.Documentation.Summary != "Versioned docs" {
		t.Fatal("package documentation was not projected to both protocol directions")
	}
	store.items[0].Description = "updated metadata"
	if _, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{Limit: 1, After: page.NextAfter}); !errors.Is(err, ErrPluginCatalogChanged) {
		t.Fatalf("changed snapshot accepted: %v", err)
	}
	store.err = errors.New("database unavailable")
	if _, err := catalog.ListPlugins(context.Background(), PluginCatalogRequest{}); !errors.Is(err, ErrPluginCatalogUnavailable) {
		t.Fatalf("unavailable store: %v", err)
	}
	// No mutation of the submitted JSON or builtin catalog is required to project a package.
	var definition map[string]any
	if err := json.Unmarshal(v.Input.ClientDefinition, &definition); err != nil || definition["revision"] != v.RuntimeRevision {
		t.Fatal("canonical definition was damaged")
	}
}
