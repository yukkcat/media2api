package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
)

const pluginSourceSelect = `SELECT id,name,source_url,index_sha256,version,checked_at,entries FROM protocol_plugin_sources`

func scanPluginSource(row interface{ Scan(...any) error }) (controlplane.PluginSource, error) {
	var result controlplane.PluginSource
	var raw []byte
	err := row.Scan(&result.ID, &result.Name, &result.URL, &result.SHA256, &result.Version, &result.CheckedAt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, controlplane.ErrTemplateNotFound
	}
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result.Entries)
	result.Imports = []controlplane.PluginSourceImport{}
	return result, err
}
func (r *ProtocolPluginRepository) ListPluginSources(ctx context.Context) ([]controlplane.PluginSource, error) {
	rows, err := r.pool.Query(ctx, pluginSourceSelect+` ORDER BY name,id LIMIT 33`)
	if err != nil {
		return nil, err
	}
	result := []controlplane.PluginSource{}
	for rows.Next() {
		item, e := scanPluginSource(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		result = append(result, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(result) > controlplane.MaxPluginSources {
		return nil, fmt.Errorf("plugin source limit exceeded")
	}
	// Only return provenance for entries in this bounded snapshot. Historical
	// imports remain in the database for immutability checks when checking updates.
	wanted := make([]map[string]string, 0)
	for _, source := range result {
		for _, entry := range source.Entries {
			wanted = append(wanted, map[string]string{"source_id": source.ID, "plugin_id": entry.ID, "version": entry.Version})
		}
	}
	keys, err := json.Marshal(wanted)
	if err != nil {
		return nil, err
	}
	imports, err := r.pool.Query(ctx, `SELECT i.source_id,i.plugin_id,i.version,i.sha256,i.source_url,i.imported_at
		FROM jsonb_to_recordset($1::jsonb) AS wanted(source_id text,plugin_id text,version text)
		JOIN protocol_plugin_source_imports i USING(source_id,plugin_id,version) ORDER BY i.imported_at DESC`, keys)
	if err != nil {
		return nil, err
	}
	defer imports.Close()
	positions := map[string]int{}
	for i, item := range result {
		positions[item.ID] = i
	}
	for imports.Next() {
		var id string
		var item controlplane.PluginSourceImport
		if err := imports.Scan(&id, &item.PluginID, &item.Version, &item.SHA256, &item.SourceURL, &item.ImportedAt); err != nil {
			return nil, err
		}
		if i, ok := positions[id]; ok {
			result[i].Imports = append(result[i].Imports, item)
		}
	}
	return result, imports.Err()
}
func (r *ProtocolPluginRepository) GetPluginSource(ctx context.Context, id string) (controlplane.PluginSource, error) {
	return scanPluginSource(r.pool.QueryRow(ctx, pluginSourceSelect+` WHERE id=$1`, id))
}
func (r *ProtocolPluginRepository) SavePluginSource(ctx context.Context, source controlplane.PluginSource, expected int64) (result controlplane.PluginSource, err error) {
	defer func() { err = translateProtocolTemplateDatabaseError("save plugin source", err) }()
	if expected < 0 {
		return result, controlplane.ErrInvalidArgument
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer rollbackTemplateTransaction(tx)
	raw, err := json.Marshal(source.Entries)
	if err != nil {
		return result, err
	}
	if expected == 0 {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(9021866)`); err != nil {
			return result, err
		}
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM protocol_plugin_sources`).Scan(&count); err != nil {
			return result, err
		}
		if count >= controlplane.MaxPluginSources {
			return result, fmt.Errorf("%w: at most 32 plugin sources are supported", controlplane.ErrInvalidArgument)
		}
		tag, e := tx.Exec(ctx, `INSERT INTO protocol_plugin_sources(id,name,source_url,index_sha256,entries) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, source.ID, source.Name, source.URL, source.SHA256, raw)
		if e != nil {
			return result, e
		}
		if tag.RowsAffected() != 1 {
			return result, controlplane.ErrTemplateConflict
		}
	} else {
		// Serialize updates against imports before inspecting provenance. An
		// import holds FOR SHARE until both its draft and provenance are committed.
		current, e := scanPluginSource(tx.QueryRow(ctx, pluginSourceSelect+` WHERE id=$1 FOR UPDATE`, source.ID))
		if e != nil {
			return result, e
		}
		if current.Version != expected {
			return result, controlplane.ErrTemplateVersionConflict
		}
		// Do not let a source reintroduce altered bytes for a previously installed version.
		for _, entry := range source.Entries {
			var conflict bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM protocol_plugin_source_imports WHERE source_id=$1 AND plugin_id=$2 AND version=$3 AND sha256<>$4)`, source.ID, entry.ID, entry.Version, entry.SHA256).Scan(&conflict); err != nil {
				return result, err
			}
			if conflict {
				return result, fmt.Errorf("%w: source rewrote an installed plugin version", controlplane.ErrInvalidArgument)
			}
		}
		tag, e := tx.Exec(ctx, `UPDATE protocol_plugin_sources SET name=$2,index_sha256=$3,entries=$4,version=version+1,checked_at=GREATEST(now(),checked_at) WHERE id=$1 AND version=$5`, source.ID, source.Name, source.SHA256, raw, expected)
		if e != nil {
			return result, e
		}
		if tag.RowsAffected() != 1 {
			return result, controlplane.ErrTemplateVersionConflict
		}
	}
	result, err = scanPluginSource(tx.QueryRow(ctx, pluginSourceSelect+` WHERE id=$1`, source.ID))
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}
func (r *ProtocolPluginRepository) ImportPluginSource(ctx context.Context, source controlplane.PluginSource, entry controlplane.PluginSourceEntry, validated controlplane.ProtocolPluginValidation) (result controlplane.ProtocolPlugin, err error) {
	defer func() { err = translateProtocolTemplateDatabaseError("import plugin source", err) }()
	canonical, err := controlplane.ValidateProtocolPlugin(validated.Input)
	if err != nil {
		return result, err
	}
	if canonical.Input.ID != entry.ID || canonical.Input.Version != entry.Version || canonical.Input.Name != entry.Name {
		return result, controlplane.ErrInvalidArgument
	}
	tx, err := r.begin(ctx, entry.ID)
	if err != nil {
		return result, err
	}
	defer rollbackTemplateTransaction(tx)
	current, err := scanPluginSource(tx.QueryRow(ctx, pluginSourceSelect+` WHERE id=$1 FOR SHARE`, source.ID))
	if err != nil {
		return result, err
	}
	if current.Version != source.Version {
		return result, controlplane.ErrTemplateVersionConflict
	}
	matched := false
	for _, item := range current.Entries {
		if item.ID == entry.ID && item.Version == entry.Version && item.SHA256 == entry.SHA256 && item.URL == entry.URL {
			matched = true
		}
	}
	if !matched {
		return result, controlplane.ErrTemplateVersionConflict
	}
	var importedSource, importedHash string
	err = tx.QueryRow(ctx, `SELECT source_id,sha256 FROM protocol_plugin_source_imports WHERE plugin_id=$1 AND version=$2`, entry.ID, entry.Version).Scan(&importedSource, &importedHash)
	if err == nil {
		if importedSource != source.ID || importedHash != entry.SHA256 {
			return result, controlplane.ErrTemplateConflict
		}
		result, err = getProtocolPlugin(ctx, tx, entry.ID, entry.Version)
		if err != nil {
			return result, err
		}
		return result, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	result, err = saveProtocolPluginDraft(ctx, tx, canonical, 0)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO protocol_plugin_source_imports(source_id,plugin_id,version,source_url,sha256) VALUES($1,$2,$3,$4,$5)`, source.ID, entry.ID, entry.Version, entry.URL, entry.SHA256)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (r *ProtocolPluginRepository) InstallPluginSource(ctx context.Context, source controlplane.PluginSource, entry controlplane.PluginSourceEntry, validated controlplane.ProtocolPluginValidation) (result controlplane.ProtocolPlugin, err error) {
	defer func() { err = translateProtocolTemplateDatabaseError("install plugin source", err) }()
	canonical, err := controlplane.ValidateProtocolPlugin(validated.Input)
	if err != nil {
		return result, err
	}
	if canonical.Input.ID != entry.ID || canonical.Input.Version != entry.Version || canonical.Input.Name != entry.Name {
		return result, controlplane.ErrInvalidArgument
	}
	tx, err := r.begin(ctx, entry.ID)
	if err != nil {
		return result, err
	}
	defer rollbackTemplateTransaction(tx)
	current, err := scanPluginSource(tx.QueryRow(ctx, pluginSourceSelect+` WHERE id=$1 FOR SHARE`, source.ID))
	if err != nil {
		return result, err
	}
	if current.Version != source.Version {
		return result, controlplane.ErrTemplateVersionConflict
	}
	matched := false
	for _, item := range current.Entries {
		if item.ID == entry.ID && item.Version == entry.Version && item.SHA256 == entry.SHA256 && item.URL == entry.URL {
			matched = true
		}
	}
	if !matched {
		return result, controlplane.ErrTemplateVersionConflict
	}

	var importedSource, importedHash string
	err = tx.QueryRow(ctx, `SELECT source_id,sha256 FROM protocol_plugin_source_imports WHERE plugin_id=$1 AND version=$2`, entry.ID, entry.Version).Scan(&importedSource, &importedHash)
	if err == nil {
		if importedSource != source.ID || importedHash != entry.SHA256 {
			return result, controlplane.ErrTemplateConflict
		}
		stored, getErr := getProtocolPlugin(ctx, tx, entry.ID, entry.Version)
		if getErr != nil {
			return result, getErr
		}
		if stored.Status == "PUBLISHED" && stored.RuntimeRevision == canonical.RuntimeRevision {
			return stored, tx.Commit(ctx)
		}
		// A prior draft import can be installed only if it still exactly matches
		// the verified package. Local review edits are never silently published.
		storedCanonical, validationErr := controlplane.ValidateProtocolPlugin(controlplane.ProtocolPluginInput{
			ID: stored.ID, Name: stored.Name, Author: stored.Author, Version: stored.Version, Description: stored.Description,
			Documentation: stored.Documentation, ClientDocumentation: stored.ClientDocumentation, ProviderDocumentation: stored.ProviderDocumentation, ClientDefinition: stored.ClientDefinition, ProviderDefinition: stored.ProviderDefinition,
		})
		if stored.Status != "DRAFT" || validationErr != nil || stored.Name != canonical.Input.Name || stored.Author != canonical.Input.Author || stored.Description != canonical.Input.Description ||
			!pluginDocumentationEqual(storedCanonical.Input.Documentation, canonical.Input.Documentation) ||
			!pluginDocumentationEqual(storedCanonical.Input.ClientDocumentation, canonical.Input.ClientDocumentation) ||
			!pluginDocumentationEqual(storedCanonical.Input.ProviderDocumentation, canonical.Input.ProviderDocumentation) ||
			!bytes.Equal(storedCanonical.Client.Checksum, canonical.Client.Checksum) || !bytes.Equal(storedCanonical.Provider.Checksum, canonical.Provider.Checksum) {
			return result, controlplane.ErrTemplateStateConflict
		}
		if err = publishProtocolPluginVersion(ctx, tx, canonical, stored); err != nil {
			return result, err
		}
		result, err = getProtocolPlugin(ctx, tx, entry.ID, entry.Version)
		if err != nil {
			return result, err
		}
		return result, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	if canonical.CodeBacked {
		if stored, getErr := getProtocolPlugin(ctx, tx, entry.ID, entry.Version); getErr == nil {
			storedCanonical, validationErr := controlplane.ValidateProtocolPlugin(controlplane.ProtocolPluginInput{
				ID: stored.ID, Name: stored.Name, Author: stored.Author, Version: stored.Version, Description: stored.Description,
				Documentation: stored.Documentation, ClientDocumentation: stored.ClientDocumentation, ProviderDocumentation: stored.ProviderDocumentation,
				ClientDefinition: stored.ClientDefinition, ProviderDefinition: stored.ProviderDefinition,
			})
			if stored.Status == "PUBLISHED" && validationErr == nil && storedCanonical.CodeBacked &&
				stored.RuntimeRevision == canonical.RuntimeRevision &&
				stored.Name == canonical.Input.Name && stored.Author == canonical.Input.Author && stored.Description == canonical.Input.Description &&
				pluginDocumentationEqual(storedCanonical.Input.Documentation, canonical.Input.Documentation) &&
				pluginDocumentationEqual(storedCanonical.Input.ClientDocumentation, canonical.Input.ClientDocumentation) &&
				pluginDocumentationEqual(storedCanonical.Input.ProviderDocumentation, canonical.Input.ProviderDocumentation) &&
				bytes.Equal(storedCanonical.Client.Checksum, canonical.Client.Checksum) &&
				bytes.Equal(storedCanonical.Provider.Checksum, canonical.Provider.Checksum) {
				return stored, tx.Commit(ctx)
			}
		} else if !errors.Is(getErr, pgx.ErrNoRows) {
			return result, getErr
		}
	}
	result, err = saveProtocolPluginDraft(ctx, tx, canonical, 0)
	if err != nil {
		return result, err
	}
	if err = publishProtocolPluginVersion(ctx, tx, canonical, result); err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO protocol_plugin_source_imports(source_id,plugin_id,version,source_url,sha256) VALUES($1,$2,$3,$4,$5)`, source.ID, entry.ID, entry.Version, entry.URL, entry.SHA256)
	if err != nil {
		return result, err
	}
	result, err = getProtocolPlugin(ctx, tx, entry.ID, entry.Version)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func pluginDocumentationEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftJSON, rightJSON)
}

var _ controlplane.PluginSourceStore = (*ProtocolPluginRepository)(nil)
