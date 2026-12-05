package postgres

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	bundledplugins "github.com/yukkcat/media2api/plugins"
)

func bundledRepositoryInput() controlplane.ProtocolPluginInput {
	definition := json.RawMessage(`{"revision":"package-draft","executor":{"id":"openai-images","version":"1.0.0"}}`)
	return controlplane.ProtocolPluginInput{
		ID: "bundled-openai", Name: "Bundled OpenAI", Author: "Media2API", Version: "1.0.0", Description: "Bundled immutable image protocol package",
		Documentation:       pluginRepositoryDocumentation("Shared package"),
		ClientDocumentation: pluginRepositoryDocumentation("Platform calls"), ProviderDocumentation: pluginRepositoryDocumentation("Upstream channels"),
		ClientDefinition: definition, ProviderDefinition: definition,
	}
}

func TestPostgresBundledCodePluginSeedsWithoutTemplatesAndPreservesRetirement(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	input := bundledRepositoryInput()
	if err := repository.EnsureBundledProtocolPlugins(ctx, []controlplane.ProtocolPluginInput{input}); err != nil {
		t.Fatal(err)
	}
	assertPackage := func(status string) controlplane.ProtocolPlugin {
		t.Helper()
		list, err := repository.ListProtocolPlugins(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("list=%+v err=%v", list, err)
		}
		item := list[0]
		if item.Status != status || item.Documentation == nil || item.Documentation.Summary != "Shared package" ||
			item.ClientDocumentation == nil || item.ClientDocumentation.Summary != "Platform calls" ||
			item.ProviderDocumentation == nil || item.ProviderDocumentation.Summary != "Upstream channels" {
			t.Fatalf("package lifecycle/docs=%+v", item)
		}
		for _, table := range []string{"protocol_templates", "client_protocol_templates"} {
			var count int
			if err := fixture.pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE revision=$1", item.RuntimeRevision).Scan(&count); err != nil || count != 0 {
				t.Fatalf("code package leaked into %s count=%d err=%v", table, count, err)
			}
		}
		return item
	}
	published := assertPackage("PUBLISHED")
	if err := repository.EnsureBundledProtocolPlugins(ctx, []controlplane.ProtocolPluginInput{input}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.RetireProtocolPlugin(ctx, input.ID, input.Version, published.DraftVersion); err != nil {
		t.Fatal(err)
	}
	retired := assertPackage("RETIRED")
	if err := repository.EnsureBundledProtocolPlugins(ctx, []controlplane.ProtocolPluginInput{input}); err != nil {
		t.Fatal(err)
	}
	if after := assertPackage("RETIRED"); after.DraftVersion != retired.DraftVersion {
		t.Fatal("startup changed retired package")
	}
	changed := input
	changed.ProviderDocumentation = pluginRepositoryDocumentation("Changed in place")
	if err := repository.EnsureBundledProtocolPlugins(ctx, []controlplane.ProtocolPluginInput{changed}); !errors.Is(err, controlplane.ErrTemplateConflict) {
		t.Fatalf("changed immutable package accepted: %v", err)
	}
}

func TestPostgresBundledCodePluginNeverPublishesOrOverwritesExistingDraft(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	input := bundledRepositoryInput()
	validation, err := controlplane.ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := repository.SaveProtocolPluginDraft(t.Context(), validation, 0)
	if err != nil {
		t.Fatal(err)
	}
	input.Description = "Local review changes"
	input.ProviderDocumentation = pluginRepositoryDocumentation("Local upstream review")
	validation, err = controlplane.ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := repository.SaveProtocolPluginDraft(t.Context(), validation, draft.DraftVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.EnsureBundledProtocolPlugins(t.Context(), []controlplane.ProtocolPluginInput{bundledRepositoryInput()}); !errors.Is(err, controlplane.ErrTemplateConflict) {
		t.Fatalf("startup accepted a local draft: %v", err)
	}
	items, err := repository.ListProtocolPlugins(t.Context())
	if err != nil || len(items) != 1 || items[0].Status != "DRAFT" || items[0].Description != edited.Description || items[0].DraftVersion != edited.DraftVersion ||
		items[0].ProviderDocumentation.Summary != "Local upstream review" {
		t.Fatalf("startup changed local draft: %+v err=%v", items, err)
	}
}

func TestPostgresSourceCodePluginInstallPublishesOnlyThePackage(t *testing.T) {
	repository, source, _ := sourceRepositoryFixture(t)
	input := bundledRepositoryInput()
	entry := source.Entries[0]
	input.ID, input.Name, input.Version = entry.ID, entry.Name, entry.Version
	validation, err := controlplane.ValidateProtocolPlugin(input)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := repository.InstallPluginSource(t.Context(), source, entry, validation)
	if err != nil || installed.Status != "PUBLISHED" || installed.ClientDocumentation == nil || installed.ProviderDocumentation == nil {
		t.Fatalf("code install=%+v err=%v", installed, err)
	}
	for _, table := range []string{"protocol_templates", "client_protocol_templates"} {
		var count int
		if err := repository.pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE revision=$1", installed.RuntimeRevision).Scan(&count); err != nil || count != 0 {
			t.Fatalf("code install created %s count=%d err=%v", table, count, err)
		}
	}
	again, err := repository.InstallPluginSource(t.Context(), source, entry, validation)
	if err != nil || again.DraftVersion != installed.DraftVersion {
		t.Fatalf("idempotent code install=%+v err=%v", again, err)
	}
	var sourceHash string
	if err := repository.pool.QueryRow(t.Context(), "SELECT sha256 FROM protocol_plugin_source_imports WHERE plugin_id=$1 AND version=$2", entry.ID, entry.Version).Scan(&sourceHash); err != nil || sourceHash != strings.Repeat("c", 64) {
		t.Fatalf("source code package lost provenance hash=%s err=%v", sourceHash, err)
	}

	// Installing a package version already seeded by EnsureBundledProtocolPlugins
	// must also succeed idempotently instead of returning ErrTemplateStateConflict.
	bundledFixture, bundledSource, _ := sourceRepositoryFixture(t)
	bundledEntry := bundledSource.Entries[0]
	bundledInput := bundledRepositoryInput()
	bundledInput.ID, bundledInput.Name, bundledInput.Version = bundledEntry.ID, bundledEntry.Name, bundledEntry.Version
	if err := bundledFixture.EnsureBundledProtocolPlugins(t.Context(), []controlplane.ProtocolPluginInput{bundledInput}); err != nil {
		t.Fatal(err)
	}
	bundledValidation, err := controlplane.ValidateProtocolPlugin(bundledInput)
	if err != nil {
		t.Fatal(err)
	}
	bundledInstalled, err := bundledFixture.InstallPluginSource(t.Context(), bundledSource, bundledEntry, bundledValidation)
	if err != nil || bundledInstalled.Status != "PUBLISHED" {
		t.Fatalf("bundled code package install conflicted: %+v err=%v", bundledInstalled, err)
	}
}

func TestPostgresOfficialBundledCodePluginsSeedAndRepeat(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	files, err := bundledplugins.Releases()
	if err != nil || len(files) != 19 {
		t.Fatalf("official release files=%d err=%v", len(files), err)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	inputs := make([]controlplane.ProtocolPluginInput, 0, len(names))
	expected := make(map[string]controlplane.ProtocolPluginValidation, len(names))
	for _, name := range names {
		input, err := controlplane.ParseProtocolPluginRelease(files[name])
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		validation, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil || !validation.CodeBacked || input.ClientDocumentation == nil || input.ProviderDocumentation == nil {
			t.Fatalf("official package %s is not a complete executor package: %v", name, err)
		}
		identity := input.ID + "@" + input.Version
		if _, duplicate := expected[identity]; duplicate {
			t.Fatalf("duplicate official package %s", identity)
		}
		expected[identity] = validation
		inputs = append(inputs, input)
	}
	ctx := t.Context()
	if err := repository.EnsureBundledProtocolPlugins(ctx, inputs); err != nil {
		t.Fatal(err)
	}
	published, err := repository.ListProtocolPlugins(ctx)
	if err != nil || len(published) != len(inputs) {
		t.Fatalf("official persisted packages=%d want=%d err=%v", len(published), len(inputs), err)
	}
	for _, item := range published {
		validation, ok := expected[item.ID+"@"+item.Version]
		if !ok || item.Status != "PUBLISHED" || item.PublishedAt == nil || item.RuntimeRevision != validation.RuntimeRevision ||
			item.Name != validation.Input.Name || item.Author != validation.Input.Author || item.Description != validation.Input.Description ||
			!pluginDocumentationEqual(item.Documentation, validation.Input.Documentation) ||
			!pluginDocumentationEqual(item.ClientDocumentation, validation.Input.ClientDocumentation) ||
			!pluginDocumentationEqual(item.ProviderDocumentation, validation.Input.ProviderDocumentation) {
			t.Fatalf("official package lost metadata or lifecycle: %+v", item)
		}
	}
	assertNoTemplates := func() {
		t.Helper()
		for _, table := range []string{"protocol_templates", "client_protocol_templates", "protocol_template_drafts", "client_protocol_template_drafts"} {
			var count int
			if err := fixture.pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("official code packages created %s count=%d err=%v", table, count, err)
			}
		}
	}
	assertNoTemplates()
	if err := repository.EnsureBundledProtocolPlugins(ctx, inputs); err != nil {
		t.Fatal(err)
	}
	afterRepeat, err := repository.ListProtocolPlugins(ctx)
	if err != nil || !reflect.DeepEqual(published, afterRepeat) {
		t.Fatalf("repeat seed changed published metadata, timestamps, or draft versions: err=%v", err)
	}
	retiring := published[0]
	if _, err := repository.RetireProtocolPlugin(ctx, retiring.ID, retiring.Version, retiring.DraftVersion); err != nil {
		t.Fatal(err)
	}
	withRetired, err := repository.ListProtocolPlugins(ctx)
	if err != nil || withRetired[0].Status != "RETIRED" {
		t.Fatalf("retire official package: %v", err)
	}
	if err := repository.EnsureBundledProtocolPlugins(ctx, inputs); err != nil {
		t.Fatal(err)
	}
	afterRetiredRepeat, err := repository.ListProtocolPlugins(ctx)
	if err != nil || !reflect.DeepEqual(withRetired, afterRetiredRepeat) {
		t.Fatalf("repeat seed changed or resurrected retired official package: err=%v", err)
	}
	assertNoTemplates()
}
