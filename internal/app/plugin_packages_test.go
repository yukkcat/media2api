package app

import (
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
		"openai-images": "1.2.0",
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
		if input.Version != "1.2.0" {
			t.Fatalf("got package version %q, want 1.2.0", input.Version)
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
