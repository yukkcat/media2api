package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolPluginRepository owns the shared lifecycle. The two runtime catalogs
// are written in the same transaction and are never assembled by revision name.
type ProtocolPluginRepository struct{ pool *pgxpool.Pool }

func NewProtocolPluginRepository(pool *pgxpool.Pool) (*ProtocolPluginRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &ProtocolPluginRepository{pool: pool}, nil
}

const protocolPluginColumns = `p.id,p.name,p.author,v.version,v.description,v.runtime_revision,v.status,v.draft_version,
	v.client_definition,v.provider_definition,v.documentation,v.client_documentation,v.provider_documentation,v.created_at,v.updated_at,v.published_at,v.retired_at`
const protocolPluginSelect = `SELECT ` + protocolPluginColumns + ` FROM protocol_plugins p JOIN protocol_plugin_versions v ON v.plugin_id=p.id`

func scanProtocolPlugin(row interface{ Scan(...any) error }) (controlplane.ProtocolPlugin, error) {
	var result controlplane.ProtocolPlugin
	var documentation, clientDocumentation, providerDocumentation []byte
	err := row.Scan(&result.ID, &result.Name, &result.Author, &result.Version, &result.Description, &result.RuntimeRevision, &result.Status, &result.DraftVersion,
		&result.ClientDefinition, &result.ProviderDefinition, &documentation, &clientDocumentation, &providerDocumentation, &result.CreatedAt, &result.UpdatedAt, &result.PublishedAt, &result.RetiredAt)
	if err == nil {
		for _, item := range []struct {
			raw    []byte
			target **publicplugin.Documentation
		}{{documentation, &result.Documentation}, {clientDocumentation, &result.ClientDocumentation}, {providerDocumentation, &result.ProviderDocumentation}} {
			if len(item.raw) == 0 {
				continue
			}
			var value publicplugin.Documentation
			if err = json.Unmarshal(item.raw, &value); err != nil {
				break
			}
			*item.target = &value
		}
	}
	return result, err
}

// EnsureBundledProtocolPlugins seeds immutable metadata packages supplied with
// this build. Existing retired packages remain retired; startup never overwrites
// an operator-owned draft or silently changes a published package.
func (r *ProtocolPluginRepository) EnsureBundledProtocolPlugins(ctx context.Context, inputs []controlplane.ProtocolPluginInput) error {
	for _, input := range inputs {
		canonical, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil {
			return err
		}
		if !canonical.CodeBacked {
			return controlplane.ErrInvalidArgument
		}
		if err := r.ensureBundledProtocolPlugin(ctx, canonical); err != nil {
			return err
		}
	}
	return nil
}

func (r *ProtocolPluginRepository) ensureBundledProtocolPlugin(ctx context.Context, canonical controlplane.ProtocolPluginValidation) error {
	tx, err := r.begin(ctx, canonical.Input.ID)
	if err != nil {
		return err
	}
	defer rollbackTemplateTransaction(tx)
	stored, err := getProtocolPlugin(ctx, tx, canonical.Input.ID, canonical.Input.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		stored, err = saveProtocolPluginDraft(ctx, tx, canonical, 0)
		if err != nil {
			return err
		}
		if err := publishProtocolPluginVersion(ctx, tx, canonical, stored); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	actual, err := controlplane.ValidateProtocolPlugin(controlplane.ProtocolPluginInput{
		ID: stored.ID, Name: stored.Name, Author: stored.Author, Version: stored.Version, Description: stored.Description,
		Documentation: stored.Documentation, ClientDocumentation: stored.ClientDocumentation, ProviderDocumentation: stored.ProviderDocumentation,
		ClientDefinition: stored.ClientDefinition, ProviderDefinition: stored.ProviderDefinition,
	})
	if err != nil {
		return err
	}
	if stored.Status == "DRAFT" || stored.Name != canonical.Input.Name || stored.Author != canonical.Input.Author ||
		stored.Description != canonical.Input.Description || stored.RuntimeRevision != canonical.RuntimeRevision || !actual.CodeBacked ||
		!pluginDocumentationEqual(actual.Input.Documentation, canonical.Input.Documentation) ||
		!pluginDocumentationEqual(actual.Input.ClientDocumentation, canonical.Input.ClientDocumentation) ||
		!pluginDocumentationEqual(actual.Input.ProviderDocumentation, canonical.Input.ProviderDocumentation) ||
		!bytes.Equal(actual.Client.Checksum, canonical.Client.Checksum) || !bytes.Equal(actual.Provider.Checksum, canonical.Provider.Checksum) {
		return fmt.Errorf("%w: bundled protocol plugin %s@%s differs from its stored immutable package", controlplane.ErrTemplateConflict, canonical.Input.ID, canonical.Input.Version)
	}
	return tx.Commit(ctx)
}

func (r *ProtocolPluginRepository) ListProtocolPlugins(ctx context.Context) ([]controlplane.ProtocolPlugin, error) {
	rows, err := r.pool.Query(ctx, protocolPluginSelect+` ORDER BY p.id,v.created_at,v.version`)
	if err != nil {
		return nil, translateProtocolTemplateDatabaseError("list protocol plugins", err)
	}
	defer rows.Close()
	result := make([]controlplane.ProtocolPlugin, 0)
	for rows.Next() {
		item, err := scanProtocolPlugin(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *ProtocolPluginRepository) begin(ctx context.Context, id string) (pgx.Tx, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	// Lock ordering is plugin identity, provider revision, client revision.
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout='3s'; SET LOCAL statement_timeout='10s'`); err == nil {
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,90218))`, id)
	}
	if err != nil {
		rollbackTemplateTransaction(tx)
		return nil, err
	}
	return tx, nil
}

func getProtocolPlugin(ctx context.Context, tx pgx.Tx, id, version string) (controlplane.ProtocolPlugin, error) {
	return scanProtocolPlugin(tx.QueryRow(ctx, protocolPluginSelect+` WHERE p.id=$1 AND v.version=$2 FOR UPDATE OF p,v`, id, version))
}

func (r *ProtocolPluginRepository) SaveProtocolPluginDraft(ctx context.Context, validated controlplane.ProtocolPluginValidation, expected int64) (result controlplane.ProtocolPlugin, err error) {
	defer func() { err = translateProtocolTemplateDatabaseError("save protocol plugin", err) }()
	canonical, err := controlplane.ValidateProtocolPlugin(validated.Input)
	if err != nil {
		return result, err
	}
	if expected < 0 {
		return result, controlplane.ErrInvalidArgument
	}
	tx, err := r.begin(ctx, canonical.Input.ID)
	if err != nil {
		return result, err
	}
	defer rollbackTemplateTransaction(tx)
	result, err = saveProtocolPluginDraft(ctx, tx, canonical, expected)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func marshalPluginDocumentation(doc *publicplugin.Documentation) ([]byte, error) {
	if doc == nil {
		return nil, nil
	}
	return json.Marshal(doc)
}

func saveProtocolPluginDraft(ctx context.Context, tx pgx.Tx, canonical controlplane.ProtocolPluginValidation, expected int64) (result controlplane.ProtocolPlugin, err error) {
	input := canonical.Input
	documentation, err := marshalPluginDocumentation(input.Documentation)
	if err != nil {
		return result, err
	}
	clientDocumentation, err := marshalPluginDocumentation(input.ClientDocumentation)
	if err != nil {
		return result, err
	}
	providerDocumentation, err := marshalPluginDocumentation(input.ProviderDocumentation)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO protocol_plugins(id,name,author) VALUES($1,$2,$3) ON CONFLICT(id) DO NOTHING`, input.ID, input.Name, input.Author)
	if err != nil {
		return result, err
	}
	var name, author string
	if err = tx.QueryRow(ctx, `SELECT name,author FROM protocol_plugins WHERE id=$1 FOR UPDATE`, input.ID).Scan(&name, &author); err != nil {
		return result, err
	}
	if name != input.Name || author != input.Author {
		return result, fmt.Errorf("%w: plugin name and author must agree across versions", controlplane.ErrInvalidArgument)
	}
	stored, err := getProtocolPlugin(ctx, tx, input.ID, input.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		if expected != 0 {
			return result, controlplane.ErrTemplateVersionConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO protocol_plugin_versions(plugin_id,version,description,runtime_revision,client_definition,provider_definition,documentation,client_documentation,provider_documentation)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, input.ID, input.Version, input.Description, canonical.RuntimeRevision, []byte(input.ClientDefinition), []byte(input.ProviderDefinition), documentation, clientDocumentation, providerDocumentation)
	} else if err == nil {
		if stored.Status != "DRAFT" {
			return result, controlplane.ErrTemplateStateConflict
		}
		if expected != stored.DraftVersion {
			return result, controlplane.ErrTemplateVersionConflict
		}
		_, err = tx.Exec(ctx, `UPDATE protocol_plugin_versions SET description=$3,client_definition=$4,provider_definition=$5,documentation=$6,client_documentation=$7,provider_documentation=$8,draft_version=draft_version+1,updated_at=GREATEST(now(),updated_at)
			WHERE plugin_id=$1 AND version=$2`, input.ID, input.Version, input.Description, []byte(input.ClientDefinition), []byte(input.ProviderDefinition), documentation, clientDocumentation, providerDocumentation)
	}
	if err != nil {
		return result, err
	}
	result, err = getProtocolPlugin(ctx, tx, input.ID, input.Version)
	if err != nil {
		return result, err
	}
	return result, nil
}

func (r *ProtocolPluginRepository) PublishProtocolPlugin(ctx context.Context, id, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	return r.transition(ctx, id, version, expected, false)
}
func (r *ProtocolPluginRepository) RetireProtocolPlugin(ctx context.Context, id, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	return r.transition(ctx, id, version, expected, true)
}

func (r *ProtocolPluginRepository) transition(ctx context.Context, id, version string, expected int64, retire bool) (result controlplane.ProtocolPlugin, err error) {
	defer func() { err = translateProtocolTemplateDatabaseError("transition protocol plugin", err) }()
	if err = controlplane.ValidateProtocolPluginIdentity(id, version); err != nil {
		return result, err
	}
	tx, err := r.begin(ctx, id)
	if err != nil {
		return result, err
	}
	defer rollbackTemplateTransaction(tx)
	stored, err := getProtocolPlugin(ctx, tx, id, version)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, controlplane.ErrTemplateNotFound
	}
	if err != nil {
		return result, err
	}
	required := "DRAFT"
	if retire {
		required = "PUBLISHED"
	}
	if stored.Status != required {
		return result, controlplane.ErrTemplateStateConflict
	}
	if expected < 1 || stored.DraftVersion != expected {
		return result, controlplane.ErrTemplateVersionConflict
	}
	canonical, err := controlplane.ValidateProtocolPlugin(controlplane.ProtocolPluginInput{ID: id, Name: stored.Name, Author: stored.Author, Version: version, Description: stored.Description, Documentation: stored.Documentation, ClientDocumentation: stored.ClientDocumentation, ProviderDocumentation: stored.ProviderDocumentation, ClientDefinition: stored.ClientDefinition, ProviderDefinition: stored.ProviderDefinition})
	if err != nil {
		return result, err
	}
	if canonical.RuntimeRevision != stored.RuntimeRevision {
		return result, fmt.Errorf("stored plugin identity is inconsistent")
	}
	queries := postgresdb.New(tx)
	transitionTime := time.Now().UTC()
	for _, timestamp := range []time.Time{stored.CreatedAt, stored.UpdatedAt} {
		if timestamp.After(transitionTime) {
			transitionTime = timestamp
		}
	}
	if stored.PublishedAt != nil && stored.PublishedAt.After(transitionTime) {
		transitionTime = *stored.PublishedAt
	}
	now := templateTimestamp(transitionTime)
	if retire {
		if !canonical.CodeBacked {
			if err = lockProtocolTemplateRevision(ctx, tx, stored.RuntimeRevision); err != nil {
				return result, err
			}
			if err = lockClientProtocolTemplateRevision(ctx, tx, stored.RuntimeRevision); err != nil {
				return result, err
			}
			providerRow, e := queries.RetireProtocolTemplateRevision(ctx, postgresdb.RetireProtocolTemplateRevisionParams{Revision: stored.RuntimeRevision, RetiredAt: now})
			if e != nil {
				return result, e
			}
			if e = validateRuntimeTemplateRow(providerRow); e != nil {
				return result, e
			}
			clientRow, e := queries.RetireClientProtocolTemplateRevision(ctx, postgresdb.RetireClientProtocolTemplateRevisionParams{Revision: stored.RuntimeRevision, RetiredAt: now})
			if e != nil {
				return result, e
			}
			if e = validateClientProtocolTemplateRuntimeRow(clientRow); e != nil {
				return result, e
			}
		}
		_, err = tx.Exec(ctx, `UPDATE protocol_plugin_versions SET status='RETIRED',retired_at=$3,updated_at=$3,draft_version=draft_version+1 WHERE plugin_id=$1 AND version=$2`, id, version, now)
	} else {
		err = publishProtocolPluginVersion(ctx, tx, canonical, stored)
	}
	if err != nil {
		return result, err
	}
	result, err = getProtocolPlugin(ctx, tx, id, version)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func publishProtocolPluginVersion(ctx context.Context, tx pgx.Tx, canonical controlplane.ProtocolPluginValidation, stored controlplane.ProtocolPlugin) error {
	if canonical.RuntimeRevision != stored.RuntimeRevision {
		return fmt.Errorf("stored plugin identity is inconsistent")
	}
	if !canonical.CodeBacked {
		if err := lockProtocolTemplateRevision(ctx, tx, stored.RuntimeRevision); err != nil {
			return err
		}
		if err := lockClientProtocolTemplateRevision(ctx, tx, stored.RuntimeRevision); err != nil {
			return err
		}
		// Reserve both revision namespaces, including separately created drafts.
		var occupied bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM protocol_templates WHERE revision=$1 UNION ALL SELECT 1 FROM client_protocol_templates WHERE revision=$1
		UNION ALL SELECT 1 FROM protocol_template_drafts WHERE revision=$1 UNION ALL SELECT 1 FROM client_protocol_template_drafts WHERE revision=$1)`, stored.RuntimeRevision).Scan(&occupied)
		if err != nil {
			return err
		}
		if occupied {
			return controlplane.ErrTemplateConflict
		}
	}
	transitionTime := time.Now().UTC()
	for _, timestamp := range []time.Time{stored.CreatedAt, stored.UpdatedAt} {
		if timestamp.After(transitionTime) {
			transitionTime = timestamp
		}
	}
	if stored.PublishedAt != nil && stored.PublishedAt.After(transitionTime) {
		transitionTime = *stored.PublishedAt
	}
	now := templateTimestamp(transitionTime)
	if !canonical.CodeBacked {
		queries := postgresdb.New(tx)
		if _, err := queries.InsertProtocolTemplateRevision(ctx, postgresdb.InsertProtocolTemplateRevisionParams{Revision: canonical.RuntimeRevision, Protocol: canonical.Provider.Protocol, AdapterRevision: canonical.Provider.AdapterRevision, Definition: canonical.Provider.Definition, ChecksumSha256: canonical.Provider.Checksum, CreatedAt: now, PublishedAt: now}); err != nil {
			return err
		}
		if _, err := queries.InsertClientProtocolTemplateRevision(ctx, postgresdb.InsertClientProtocolTemplateRevisionParams{Revision: canonical.RuntimeRevision, Protocol: canonical.Client.Protocol, AdapterRevision: canonical.Client.AdapterRevision, Definition: canonical.Client.Definition, ChecksumSha256: canonical.Client.Checksum, CreatedAt: now, PublishedAt: now}); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE protocol_plugin_versions SET status='PUBLISHED',published_at=$3,updated_at=$3,draft_version=draft_version+1 WHERE plugin_id=$1 AND version=$2 AND status='DRAFT'`, stored.ID, stored.Version, now)
	return err
}

// Independently managed definitions can be imported explicitly into a package.
// Once a package owns a runtime revision, only its shared lifecycle may retire it.
func requireStandaloneTemplate(ctx context.Context, tx pgx.Tx, revision string) error {
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM protocol_plugin_versions WHERE runtime_revision=$1)`, revision).Scan(&owned); err != nil {
		return err
	}
	if owned {
		return fmt.Errorf("%w: retire this revision through its protocol plugin", controlplane.ErrTemplateStateConflict)
	}
	return nil
}

var _ controlplane.ProtocolPluginStore = (*ProtocolPluginRepository)(nil)

// A channel selects one exact package version. The share lock serializes new
// bindings with retirement; frozen jobs continue resolving immutable catalogs.
func validateChannelProtocolPlugin(ctx context.Context, tx pgx.Tx, protocol, adapter, revision string) error {
	if protocol != "CUSTOM" || adapter != "custom-json/v1" {
		if revision != "" {
			return fmt.Errorf("%w: template_revision requires a custom protocol plugin", controlplane.ErrInvalidArgument)
		}
		return nil
	}
	if revision == "" {
		return fmt.Errorf("%w: select an exact published protocol plugin version", controlplane.ErrInvalidArgument)
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM protocol_plugin_versions WHERE runtime_revision=$1 FOR SHARE`, revision).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && status != "PUBLISHED" {
		return fmt.Errorf("%w: protocol plugin version is not published", controlplane.ErrInvalidArgument)
	}
	return err
}
