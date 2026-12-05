package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/app"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
)

func TestReleaseGenerationNeverOverwritesExistingVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "images-1.0.0.json")
	old := []byte(`{"version":"1.0.0","documentation":"published"}`)
	if current, err := immutableReleaseBytes(path, old); err != nil || current != nil {
		t.Fatalf("new release: %s %v", current, err)
	}
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if current, err := immutableReleaseBytes(path, old); err != nil || string(current) != string(old) {
		t.Fatalf("idempotent release: %s %v", current, err)
	}
	if current, err := immutableReleaseBytes(path, []byte(`{"documentation":"published","version":"1.0.0"}`)); err != nil || string(current) != string(old) {
		t.Fatalf("reordered object lost published bytes: %s %v", current, err)
	}
	if _, err := immutableReleaseBytes(path, []byte(`{"version":"1.0.0","documentation":"changed"}`)); err == nil {
		t.Fatal("changed version permitted")
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != string(old) {
		t.Fatalf("published release overwritten: %s %v", actual, err)
	}
}

func TestGenerationRetainsHistoryOutsideBundledBaseline(t *testing.T) {
	output := t.TempDir()
	if err := generate(output, "main", false); err != nil {
		t.Fatal(err)
	}
	currentOpenAIVersion := app.BuiltinPackageVersion("openai-images", providerbuiltin.PluginVersion)
	raw, err := os.ReadFile(filepath.Join(output, "releases", "openai-images-"+currentOpenAIVersion+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["version"] = json.RawMessage(`"0.9.0"`)
	next, err := encode(fields)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(output, "releases", "openai-images-0.9.0.json")
	if err := os.WriteFile(path, next, 0600); err != nil {
		t.Fatal(err)
	}
	if err := generate(output, "release-0.9", false); err != nil {
		t.Fatal(err)
	}
	var index packageIndex
	raw, err = os.ReadFile(filepath.Join(output, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	if len(index.Plugins) != 20 {
		t.Fatalf("historical release lost: %d entries", len(index.Plugins))
	}
	for _, entry := range index.Plugins {
		if entry.ID == "openai-images" && entry.Version == "0.9.0" && entry.URL != "https://raw.githubusercontent.com/yukkcat/media2api/release-0.9/plugins/releases/openai-images-0.9.0.json" {
			t.Fatalf("new release ref missing: %+v", entry)
		}
		if entry.ID == "openai-images" && entry.Version == currentOpenAIVersion && !strings.Contains(entry.URL, "/main/") {
			t.Fatalf("old source URL changed: %+v", entry)
		}
	}
	var baseline []string
	raw, err = os.ReadFile(filepath.Join(output, "bundled.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &baseline); err != nil {
		t.Fatal(err)
	}
	if len(baseline) != 19 || slices.Contains(baseline, "releases/openai-images-0.9.0.json") {
		t.Fatal("history leaked into startup baseline")
	}
	if err := generate(output, "main", true); err != nil {
		t.Fatal(err)
	}
	fields["description"] = json.RawMessage(`"Rewritten history"`)
	changed, _ := encode(fields)
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := generate(output, "main", false); err == nil {
		t.Fatal("published history rewrite permitted")
	}
}
