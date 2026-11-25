package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func sourceRepositoryFixture(t *testing.T) (*ProtocolPluginRepository, controlplane.PluginSource, controlplane.ProtocolPluginValidation) {
	t.Helper()
	fixture := newIntegrationFixture(t)
	repository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	documentation := &publicplugin.Documentation{SchemaVersion: "v1", Summary: "Source package docs", Audience: "Callers", Overview: []publicplugin.DocField{}, Models: []publicplugin.DocModel{}, Operations: []publicplugin.DocOperation{}, Examples: []publicplugin.DocExample{}}
	validated, err := controlplane.ValidateProtocolPlugin(controlplane.ProtocolPluginInput{ID: "source-images", Name: "Source Images", Author: "test", Version: "1.0.0", Documentation: documentation, ClientDocumentation: pluginRepositoryDocumentation("Platform package docs"), ProviderDocumentation: pluginRepositoryDocumentation("Upstream package docs"), ClientDefinition: imageTemplateExample(t, "client"), ProviderDefinition: imageTemplateExample(t, "provider")})
	if err != nil {
		t.Fatal(err)
	}
	source, err := repository.SavePluginSource(t.Context(), controlplane.PluginSource{ID: strings.Repeat("a", 64), Name: "Source", URL: "https://raw.githubusercontent.com/o/r/main/index.json", SHA256: strings.Repeat("b", 64), Entries: []controlplane.PluginSourceEntry{{ID: validated.Input.ID, Name: validated.Input.Name, Version: validated.Input.Version, URL: "https://raw.githubusercontent.com/o/r/main/plugin.json", SHA256: strings.Repeat("c", 64)}}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return repository, source, validated
}

func TestPostgresPluginSourceRoundTripAndImmutableHistory(t *testing.T) {
	repository, source, validated := sourceRepositoryFixture(t)
	ctx := t.Context()
	entry := source.Entries[0]
	if _, err := repository.SavePluginSource(ctx, source, 0); !errors.Is(err, controlplane.ErrTemplateConflict) {
		t.Fatalf("duplicate source: %v", err)
	}
	plugin, err := repository.ImportPluginSource(ctx, source, entry, validated)
	if err != nil || plugin.Status != "DRAFT" {
		t.Fatalf("import=%+v %v", plugin, err)
	}
	if plugin.Documentation == nil || plugin.Documentation.Summary != validated.Input.Documentation.Summary ||
		plugin.ClientDocumentation == nil || plugin.ClientDocumentation.Summary != "Platform package docs" ||
		plugin.ProviderDocumentation == nil || plugin.ProviderDocumentation.Summary != "Upstream package docs" {
		t.Fatal("plugin documentation directions were not persisted with the draft")
	}
	list, err := repository.ListPluginSources(ctx)
	if err != nil || len(list) != 1 || len(list[0].Imports) != 1 || list[0].Imports[0].SHA256 != entry.SHA256 {
		t.Fatalf("list=%+v %v", list, err)
	}
	// An explicit local draft edit must survive reimporting the same source version.
	validated.Input.Description = "local review notes"
	edited, err := repository.SaveProtocolPluginDraft(ctx, validated, plugin.DraftVersion)
	if err != nil {
		t.Fatal(err)
	}
	again, err := repository.ImportPluginSource(ctx, source, entry, validated)
	if err != nil || again.Description != edited.Description || again.DraftVersion != edited.DraftVersion {
		t.Fatalf("idempotent import overwrote review: %+v %v", again, err)
	}
	published, err := repository.PublishProtocolPlugin(ctx, plugin.ID, plugin.Version, edited.DraftVersion)
	if err != nil {
		t.Fatal(err)
	}
	// Removing an index entry hides it from the bounded response, not audit history.
	empty := source
	empty.Entries = []controlplane.PluginSourceEntry{}
	empty, err = repository.SavePluginSource(ctx, empty, source.Version)
	if err != nil {
		t.Fatal(err)
	}
	list, err = repository.ListPluginSources(ctx)
	if err != nil || len(list[0].Imports) != 0 {
		t.Fatalf("removed entry response=%+v %v", list, err)
	}
	var provenance int
	if err = repository.pool.QueryRow(ctx, `SELECT count(*) FROM protocol_plugin_source_imports`).Scan(&provenance); err != nil || provenance != 1 {
		t.Fatalf("history lost: %d %v", provenance, err)
	}
	if _, err = repository.ImportPluginSource(ctx, source, entry, validated); !errors.Is(err, controlplane.ErrTemplateVersionConflict) {
		t.Fatalf("stale import=%v", err)
	}
	reintroduced := empty
	changed := entry
	changed.SHA256 = strings.Repeat("d", 64)
	reintroduced.Entries = []controlplane.PluginSourceEntry{changed}
	if _, err = repository.SavePluginSource(ctx, reintroduced, empty.Version); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("rewritten installed version accepted: %v", err)
	}
	reintroduced.Entries = []controlplane.PluginSourceEntry{entry}
	reintroduced, err = repository.SavePluginSource(ctx, reintroduced, empty.Version)
	if err != nil {
		t.Fatal(err)
	}
	again, err = repository.ImportPluginSource(ctx, reintroduced, entry, validated)
	if err != nil || again.Status != "PUBLISHED" || again.RuntimeRevision != published.RuntimeRevision {
		t.Fatalf("published version changed: %+v %v", again, err)
	}
	if _, err = repository.SavePluginSource(ctx, reintroduced, 1); !errors.Is(err, controlplane.ErrTemplateVersionConflict) {
		t.Fatalf("stale source update=%v", err)
	}
	// A distinct version remains a draft until an explicit publish operation.
	validated.Input.Version = "1.1.0"
	nextValidation, err := controlplane.ValidateProtocolPlugin(validated.Input)
	if err != nil {
		t.Fatal(err)
	}
	nextEntry := entry
	nextEntry.Version = "1.1.0"
	nextEntry.SHA256 = strings.Repeat("e", 64)
	reintroduced.Entries = append(reintroduced.Entries, nextEntry)
	next, err := repository.SavePluginSource(ctx, reintroduced, reintroduced.Version)
	if err != nil {
		t.Fatal(err)
	}
	nextPlugin, err := repository.ImportPluginSource(ctx, next, nextEntry, nextValidation)
	if err != nil || nextPlugin.Status != "DRAFT" || nextPlugin.RuntimeRevision == published.RuntimeRevision {
		t.Fatalf("next=%+v %v", nextPlugin, err)
	}
}

func TestPostgresPluginSourceInstallPublishesBothRuntimeCatalogsAtomically(t *testing.T) {
	repository, source, validated := sourceRepositoryFixture(t)
	ctx := t.Context()
	entry := source.Entries[0]
	installed, err := repository.InstallPluginSource(ctx, source, entry, validated)
	if err != nil || installed.Status != "PUBLISHED" || installed.RuntimeRevision == "" {
		t.Fatalf("install=%+v err=%v", installed, err)
	}
	if installed.Documentation == nil || installed.Documentation.Summary != "Source package docs" ||
		installed.ClientDocumentation == nil || installed.ClientDocumentation.Summary != "Platform package docs" ||
		installed.ProviderDocumentation == nil || installed.ProviderDocumentation.Summary != "Upstream package docs" {
		t.Fatal("source install lost directional package documentation")
	}
	assertPublished := func(plugin controlplane.ProtocolPlugin) {
		t.Helper()
		for _, table := range []string{"protocol_templates", "client_protocol_templates"} {
			var count int
			if err := repository.pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE revision=$1 AND status='PUBLISHED'", plugin.RuntimeRevision).Scan(&count); err != nil || count != 1 {
				t.Fatalf("published runtime catalog %s count=%d err=%v", table, count, err)
			}
		}
	}
	assertPublished(installed)
	if _, err := repository.pool.Exec(ctx, `UPDATE protocol_plugin_versions SET documentation=documentation || '{"summary":"mutated"}'::jsonb WHERE plugin_id=$1 AND version=$2`, installed.ID, installed.Version); err == nil {
		t.Fatal("published plugin documentation was mutable")
	}
	for _, column := range []string{"client_documentation", "provider_documentation"} {
		if _, err := repository.pool.Exec(ctx, "UPDATE protocol_plugin_versions SET "+column+"="+column+" || '{\"summary\":\"mutated\"}'::jsonb WHERE plugin_id=$1 AND version=$2", installed.ID, installed.Version); err == nil {
			t.Fatalf("published %s was mutable", column)
		}
	}
	var binding string
	if err := repository.pool.QueryRow(ctx, `SELECT runtime_revision FROM protocol_plugin_versions WHERE plugin_id=$1 AND version=$2 AND status='PUBLISHED'`, installed.ID, installed.Version).Scan(&binding); err != nil || binding != installed.RuntimeRevision {
		t.Fatalf("published exact version binding=%q err=%v", binding, err)
	}
	again, err := repository.InstallPluginSource(ctx, source, entry, validated)
	if err != nil || again.RuntimeRevision != installed.RuntimeRevision {
		t.Fatalf("idempotent install=%+v err=%v", again, err)
	}

	// A failure while writing provenance must roll back both runtime catalogs
	// and the exact package version.
	validated.Input.Version = "1.1.0"
	nextValidation, err := controlplane.ValidateProtocolPlugin(validated.Input)
	if err != nil {
		t.Fatal(err)
	}
	nextEntry := entry
	nextEntry.Version = "1.1.0"
	nextEntry.SHA256 = strings.Repeat("d", 64)
	updatedSource := source
	updatedSource.Version++
	updatedSource.Entries = append(updatedSource.Entries, nextEntry)
	updatedSource, err = repository.SavePluginSource(ctx, updatedSource, source.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.pool.Exec(ctx, `CREATE FUNCTION reject_test_plugin_install() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected install failure'; END $$;
	CREATE TRIGGER reject_test_plugin_install BEFORE INSERT ON protocol_plugin_source_imports FOR EACH ROW EXECUTE FUNCTION reject_test_plugin_install()`); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.InstallPluginSource(ctx, updatedSource, nextEntry, nextValidation); err == nil {
		t.Fatal("injected install failure succeeded")
	}
	for _, table := range []string{"protocol_plugin_versions", "protocol_templates", "client_protocol_templates", "protocol_plugin_source_imports"} {
		var count int
		query, identity := "", installed.ID
		switch table {
		case "protocol_plugin_versions":
			query = `SELECT count(*) FROM protocol_plugin_versions WHERE plugin_id=$1 AND version='1.1.0'`
		case "protocol_templates":
			query, identity = `SELECT count(*) FROM protocol_templates WHERE revision=$1`, nextValidation.RuntimeRevision
		case "client_protocol_templates":
			query, identity = `SELECT count(*) FROM client_protocol_templates WHERE revision=$1`, nextValidation.RuntimeRevision
		case "protocol_plugin_source_imports":
			query = `SELECT count(*) FROM protocol_plugin_source_imports WHERE plugin_id=$1 AND version='1.1.0'`
		}
		if err := repository.pool.QueryRow(ctx, query, identity).Scan(&count); err != nil {
			t.Fatal(err)
		} else if count != 0 {
			t.Fatalf("partial install remained in %s: count=%d", table, count)
		}
	}
	if _, err := repository.pool.Exec(ctx, `DROP TRIGGER reject_test_plugin_install ON protocol_plugin_source_imports`); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.pool.Exec(ctx, `DROP FUNCTION reject_test_plugin_install()`); err != nil {
		t.Fatal(err)
	}
	newVersion, err := repository.InstallPluginSource(ctx, updatedSource, nextEntry, nextValidation)
	if err != nil || newVersion.Status != "PUBLISHED" || newVersion.RuntimeRevision == installed.RuntimeRevision {
		t.Fatalf("next install=%+v err=%v", newVersion, err)
	}
	assertPublished(installed)
	assertPublished(newVersion)
	var oldStatus string
	if err := repository.pool.QueryRow(ctx, `SELECT status FROM protocol_plugin_versions WHERE plugin_id=$1 AND version='1.0.0'`, installed.ID).Scan(&oldStatus); err != nil || oldStatus != "PUBLISHED" {
		t.Fatalf("previous version changed: status=%s err=%v", oldStatus, err)
	}
}

func TestPostgresPluginSourceImportRollsBackAndPreservesLocalVersion(t *testing.T) {
	repository, source, validated := sourceRepositoryFixture(t)
	ctx := context.Background()
	entry := source.Entries[0]
	// Fail after the draft INSERT: provenance and draft must roll back together.
	_, err := repository.pool.Exec(ctx, `CREATE FUNCTION reject_test_plugin_import() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected import failure'; END $$;
	CREATE TRIGGER reject_test_plugin_import BEFORE INSERT ON protocol_plugin_source_imports FOR EACH ROW EXECUTE FUNCTION reject_test_plugin_import()`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repository.ImportPluginSource(ctx, source, entry, validated); err == nil {
		t.Fatal("injected failure succeeded")
	}
	for _, table := range []string{"protocol_plugins", "protocol_plugin_versions", "protocol_plugin_source_imports"} {
		var count int
		if err = repository.pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("partial commit in %s: %d %v", table, count, err)
		}
	}
	if _, err = repository.pool.Exec(ctx, `DROP TRIGGER reject_test_plugin_import ON protocol_plugin_source_imports`); err != nil {
		t.Fatal(err)
	}
	local, err := repository.SaveProtocolPluginDraft(ctx, validated, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repository.ImportPluginSource(ctx, source, entry, validated); !errors.Is(err, controlplane.ErrTemplateVersionConflict) {
		t.Fatalf("existing local draft overwritten: %v", err)
	}
	if _, err = repository.PublishProtocolPlugin(ctx, local.ID, local.Version, local.DraftVersion); err != nil {
		t.Fatal(err)
	}
	if _, err = repository.ImportPluginSource(ctx, source, entry, validated); !errors.Is(err, controlplane.ErrTemplateStateConflict) {
		t.Fatalf("existing published version overwritten: %v", err)
	}
	list, err := repository.ListPluginSources(ctx)
	if err != nil || len(list[0].Imports) != 0 {
		t.Fatalf("failed import recorded provenance: %+v %v", list, err)
	}
}

func pluginRepositoryDocumentation(summary string) *publicplugin.Documentation {
	return &publicplugin.Documentation{SchemaVersion: "v1", Summary: summary, Audience: "Callers", Overview: []publicplugin.DocField{}, Models: []publicplugin.DocModel{}, Operations: []publicplugin.DocOperation{}, Examples: []publicplugin.DocExample{}}
}
