package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	bundledplugins "github.com/yukkcat/media2api/plugins"
)

func TestBundledProtocolPackagesMatchInstalledExecutorsAndIndex(t *testing.T) {
	inputs, err := BuiltinProtocolPackages(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	files, err := bundledplugins.Releases()
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 19 || len(files) != len(inputs) {
		t.Fatalf("got %d builtins, %d packages", len(inputs), len(files))
	}
	application := New(Config{}, nil, "package-test")
	installed, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		SchemaVersion string                           `json:"schema_version"`
		Plugins       []controlplane.PluginSourceEntry `json:"plugins"`
	}
	raw, err := os.ReadFile("../../plugins/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob("../../plugins/releases/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if index.SchemaVersion != controlplane.PluginIndexSchema || len(index.Plugins) != len(paths) || len(index.Plugins) < len(inputs) {
		t.Fatal("official index incomplete")
	}
	indexed := map[string]controlplane.PluginSourceEntry{}
	for _, entry := range index.Plugins {
		indexed[entry.ID+"@"+entry.Version] = entry
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		input, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		entry := indexed[input.ID+"@"+input.Version]
		digest := sha256.Sum256(raw)
		if entry.SHA256 != hex.EncodeToString(digest[:]) || entry.Name != input.Name {
			t.Fatalf("index differs from historical package %s", path)
		}
	}
	for _, expected := range inputs {
		filename := "releases/" + expected.ID + "-" + expected.Version + ".json"
		raw, ok := files[filename]
		if !ok {
			t.Fatalf("missing embedded package %s", filename)
		}
		actual, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			t.Fatalf("%s: %v", filename, err)
		}
		// Compare their JSON forms because decoding normalizes empty arrays.
		a, _ := json.Marshal(actual)
		b, _ := json.Marshal(expected)
		if string(a) != string(b) {
			t.Fatalf("stale bundled package %s; regenerate from registered executors", filename)
		}
		if err := controlplane.ValidateProtocolPluginExecutors(actual, installed); err != nil {
			t.Fatalf("%s: %v", filename, err)
		}
		entry := indexed[expected.ID+"@"+expected.Version]
		digest := sha256.Sum256(raw)
		if entry.ID != expected.ID || entry.Version != expected.Version || entry.Name != expected.Name || entry.SHA256 != hex.EncodeToString(digest[:]) || !strings.HasSuffix(entry.URL, "/plugins/"+filename) {
			t.Fatalf("incorrect official index entry %+v", entry)
		}
		delete(files, filename)
	}
	if !reflect.DeepEqual(files, map[string][]byte{}) {
		t.Fatal("unregistered embedded package")
	}
}

func TestBuiltinPackageVersionDecouplesMetadataReleaseFromInstalledExecutor(t *testing.T) {
	inputs, err := buildBuiltinProtocolPackages(t.Context(), map[string]string{
		"openai-images": "1.3.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	application := New(Config{}, nil, "package-decouple-test")
	installed, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, input := range inputs {
		if input.ID != "openai-images" {
			continue
		}
		found = true
		if input.Version != "1.3.0" {
			t.Fatalf("got package version %q, want 1.3.0", input.Version)
		}
		if !strings.Contains(string(input.ClientDefinition), `"version":"`+providerbuiltin.PluginVersion+`"`) ||
			!strings.Contains(string(input.ProviderDefinition), `"version":"`+providerbuiltin.PluginVersion+`"`) {
			t.Fatalf("package bumped executor version instead of reusing %s: client=%s provider=%s",
				providerbuiltin.PluginVersion, input.ClientDefinition, input.ProviderDefinition)
		}
		input.ClientDocumentation.Summary = "Online-synced model catalog update"
		validated, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil {
			t.Fatal(err)
		}
		if err := controlplane.ValidateProtocolPluginExecutors(validated.Input, installed); err != nil {
			t.Fatalf("online metadata update rejected by existing executor %s: %v", providerbuiltin.PluginVersion, err)
		}
	}
	if !found {
		t.Fatal("openai-images package not exported")
	}
}

type historicalPackageStoreStub struct {
	items []controlplane.ProtocolPlugin
}

func (s *historicalPackageStoreStub) ListProtocolPlugins(context.Context) ([]controlplane.ProtocolPlugin, error) {
	return append([]controlplane.ProtocolPlugin(nil), s.items...), nil
}

func (s *historicalPackageStoreStub) SaveProtocolPluginDraft(context.Context, controlplane.ProtocolPluginValidation, int64) (controlplane.ProtocolPlugin, error) {
	panic("unexpected SaveProtocolPluginDraft")
}

func (s *historicalPackageStoreStub) PublishProtocolPlugin(context.Context, string, string, int64) (controlplane.ProtocolPlugin, error) {
	panic("unexpected PublishProtocolPlugin")
}

func (s *historicalPackageStoreStub) RetireProtocolPlugin(context.Context, string, string, int64) (controlplane.ProtocolPlugin, error) {
	panic("unexpected RetireProtocolPlugin")
}

func TestHistoricalAndBundledPackagesCoexistInCatalogAndManager(t *testing.T) {
	application := New(Config{}, nil, "historical-coexistence-test")
	installed, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Fresh DB with only bundled.json packages: every bundled package replaces
	// its unpackaged native registration cleanly without leaving duplicate phantom versions.
	bundledFiles, err := bundledplugins.Releases()
	if err != nil {
		t.Fatal(err)
	}
	freshItems := make([]controlplane.ProtocolPlugin, 0, len(bundledFiles))
	for name, raw := range bundledFiles {
		input, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		validated, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil {
			t.Fatalf("validate %s: %v", name, err)
		}
		freshItems = append(freshItems, controlplane.ProtocolPlugin{
			ID: input.ID, Name: input.Name, Author: input.Author, Version: input.Version, Description: input.Description,
			Documentation: input.Documentation, ClientDocumentation: input.ClientDocumentation, ProviderDocumentation: input.ProviderDocumentation,
			ClientDefinition: validated.Input.ClientDefinition, ProviderDefinition: validated.Input.ProviderDefinition,
			RuntimeRevision: validated.RuntimeRevision, Status: "PUBLISHED",
		})
	}
	freshCatalog := controlplane.NewCatalogWithProtocolPlugins(installed, &historicalPackageStoreStub{items: freshItems})
	freshPage, err := freshCatalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{Limit: 100})
	if err != nil {
		t.Fatalf("fresh catalog failed: %v", err)
	}
	if len(freshPage.Data) != len(bundledFiles)*2 {
		t.Fatalf("fresh catalog got %d descriptors, want %d (no unpackaged duplicates)", len(freshPage.Data), len(bundledFiles)*2)
	}
	for _, descriptor := range freshPage.Data {
		if descriptor.PackageID == "" || descriptor.ExecutionKey == nil {
			t.Fatalf("fresh catalog left unpackaged native descriptor: %+v", descriptor)
		}
	}

	// 2. Upgraded DB containing ALL historical + current releases in plugins/releases/*.json:
	// neither ListPlugins nor ProtocolPluginManager.List may fail when an executor
	// advances its exported package documentation under a new package version.
	paths, err := filepath.Glob("../../plugins/releases/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob releases: %v", err)
	}
	allItems := make([]controlplane.ProtocolPlugin, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		input, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		validated, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil {
			t.Fatalf("validate %s: %v", path, err)
		}
		allItems = append(allItems, controlplane.ProtocolPlugin{
			ID: input.ID, Name: input.Name, Author: input.Author, Version: input.Version, Description: input.Description,
			Documentation: input.Documentation, ClientDocumentation: input.ClientDocumentation, ProviderDocumentation: input.ProviderDocumentation,
			ClientDefinition: validated.Input.ClientDefinition, ProviderDefinition: validated.Input.ProviderDefinition,
			RuntimeRevision: validated.RuntimeRevision, Status: "PUBLISHED",
		})
	}
	upgradedStore := &historicalPackageStoreStub{items: allItems}
	upgradedCatalog := controlplane.NewCatalogWithProtocolPlugins(installed, upgradedStore)
	if _, err := upgradedCatalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{Limit: 100}); err != nil {
		t.Fatalf("upgraded catalog with historical 1.1.0 + 1.2.0 packages failed: %v", err)
	}
	manager, err := controlplane.NewProtocolPluginManager(upgradedStore)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := manager.WithPluginCatalog(installed).List(t.Context())
	if err != nil || len(listed) != len(allItems) {
		t.Fatalf("upgraded manager list count=%d want=%d err=%v", len(listed), len(allItems), err)
	}
	availability := map[string]bool{}
	for _, item := range listed {
		if item.ExecutorAvailable == nil {
			t.Fatalf("expected code-backed availability on %s@%s", item.ID, item.Version)
		}
		availability[item.ID+"@"+item.Version] = *item.ExecutorAvailable
	}
	for _, key := range []string{
		"gemini-images@1.1.0", "gemini-images@1.2.0",
		"openai-images@1.1.0", "openai-images@1.2.0",
		"platform-images@1.1.0", "platform-images@1.2.0",
	} {
		if !availability[key] {
			t.Fatalf("expected %s to remain executable on %s executor", key, providerbuiltin.PluginVersion)
		}
	}
}
