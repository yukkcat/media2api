package postgres

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

func TestClientProtocolTemplateControlRepositoryLifecycle(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()

	store, err := NewClientProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewClientProtocolTemplateControlRepository() error = %v", err)
	}
	manager, err := controlplane.NewClientProtocolTemplateManager(store)
	if err != nil {
		t.Fatalf("NewClientProtocolTemplateManager() error = %v", err)
	}

	initial := testClientRepositoryTemplate(t, "client-images-v1")
	initialDefinition, err := initial.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode initial Client Protocol Template: %v", err)
	}
	draft, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{
		Definition: initialDefinition,
		Actor:      "operator-create",
		Reason:     "initial import",
	})
	if err != nil {
		t.Fatalf("CreateDraft() error = %v", err)
	}
	if draft.Revision != initial.Revision() || draft.Protocol != customin.Protocol || draft.AdapterRevision != customin.AdapterRevision || draft.Status != controlplane.ClientProtocolTemplateDraftStatus || draft.Version != 1 {
		t.Fatalf("created draft = %+v", draft)
	}

	if _, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{
		Definition: initialDefinition,
		Actor:      "operator-create",
		Reason:     "duplicate",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateConflict) {
		t.Fatalf("duplicate CreateDraft() error = %v, want ErrClientProtocolTemplateConflict", err)
	}

	updatedDefinition := initial.Definition()
	updatedDefinition.Response.Projection = customin.ProjectionURL
	// JSONB reorders keys (id, status); publication must accept the same mapping.
	updatedDefinition.Response.Succeeded = []byte(`{"status":{"$ref":"job.status"},"id":{"$ref":"job.id"}}`)
	updated, err := customin.Compile(updatedDefinition)
	if err != nil {
		t.Fatalf("compile updated Client Protocol Template: %v", err)
	}
	updatedJSON, err := updated.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode updated Client Protocol Template: %v", err)
	}
	changed, err := manager.UpdateDraft(ctx, controlplane.UpdateClientProtocolTemplateDraftRequest{
		Revision:        draft.Revision,
		Definition:      updatedJSON,
		ExpectedVersion: draft.Version,
		Actor:           "operator-update",
		Reason:          "change projection",
	})
	if err != nil {
		t.Fatalf("UpdateDraft() error = %v", err)
	}
	if changed.Version != 2 || changed.Status != controlplane.ClientProtocolTemplateDraftStatus || !bytes.Equal(changed.Checksum, updatedChecksumForClient(t, updated)) {
		t.Fatalf("updated draft = %+v", changed)
	}
	if _, err := manager.UpdateDraft(ctx, controlplane.UpdateClientProtocolTemplateDraftRequest{
		Revision:        draft.Revision,
		Definition:      updatedJSON,
		ExpectedVersion: draft.Version,
		Actor:           "operator-stale",
		Reason:          "stale write",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateVersionConflict) {
		t.Fatalf("stale UpdateDraft() error = %v, want ErrClientProtocolTemplateVersionConflict", err)
	}

	if _, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{
		Revision: draft.Revision, Actor: "stale-publisher", ExpectedVersion: draft.Version,
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateVersionConflict) {
		t.Fatalf("stale publication error = %v", err)
	}
	var prematureRevisions int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM client_protocol_templates WHERE revision=$1`, draft.Revision).Scan(&prematureRevisions); err != nil || prematureRevisions != 0 {
		t.Fatalf("stale publication wrote a runtime revision: count=%d err=%v", prematureRevisions, err)
	}
	published, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{
		ExpectedVersion: changed.Version,
		Revision:        draft.Revision,
		Actor:           "operator-publish",
		Reason:          "enable caller contract",
	})
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if published.Revision != draft.Revision || published.Protocol != customin.Protocol || published.Status != controlplane.ClientProtocolTemplatePublishedStatus {
		t.Fatalf("published revision = %+v", published)
	}
	if !bytes.Equal(published.Definition, changed.Definition) || !bytes.Equal(published.Checksum, changed.Checksum) {
		t.Fatalf("published revision does not match the final draft: %+v / %+v", published, changed)
	}

	var draftStatus string
	var draftVersion int64
	var draftPublished bool
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, version, published_at IS NOT NULL
		FROM client_protocol_template_drafts
		WHERE revision = $1`, draft.Revision).Scan(&draftStatus, &draftVersion, &draftPublished); err != nil {
		t.Fatalf("load published Client Protocol Template draft: %v", err)
	}
	if draftStatus != controlplane.ClientProtocolTemplatePublishedStatus || draftVersion != 3 || !draftPublished {
		t.Fatalf("stored published draft = status=%q version=%d published=%t", draftStatus, draftVersion, draftPublished)
	}

	var runtimeStatus string
	var runtimeDefinition, runtimeChecksum []byte
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, definition, checksum_sha256
		FROM client_protocol_templates
		WHERE revision = $1`, draft.Revision).Scan(&runtimeStatus, &runtimeDefinition, &runtimeChecksum); err != nil {
		t.Fatalf("load published Client Protocol Template revision: %v", err)
	}
	if runtimeStatus != controlplane.ClientProtocolTemplatePublishedStatus || !bytes.Equal(runtimeDefinition, changed.Definition) || !bytes.Equal(runtimeChecksum, changed.Checksum) {
		t.Fatalf("stored runtime revision = status=%q definition=%s checksum=%x", runtimeStatus, runtimeDefinition, runtimeChecksum)
	}

	if _, err := manager.UpdateDraft(ctx, controlplane.UpdateClientProtocolTemplateDraftRequest{
		Revision: draft.Revision, Definition: updatedJSON, ExpectedVersion: draftVersion,
		Actor: "operator-update-after-publish", Reason: "must fail",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateStateConflict) {
		t.Fatalf("UpdateDraft() after publication error = %v, want state conflict", err)
	}
	if _, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{
		Revision: draft.Revision, Actor: "operator-publish-again", Reason: "must fail",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateStateConflict) {
		t.Fatalf("second Publish() error = %v, want state conflict", err)
	}

	retired, err := manager.Retire(ctx, controlplane.RetireClientProtocolTemplateRequest{
		Revision: draft.Revision, Actor: "operator-retire", Reason: "remove caller contract",
	})
	if err != nil {
		t.Fatalf("Retire() error = %v", err)
	}
	if retired.Status != controlplane.ClientProtocolTemplateRetiredStatus || retired.RetiredAt == nil {
		t.Fatalf("retired revision = %+v", retired)
	}
	if _, err := manager.Retire(ctx, controlplane.RetireClientProtocolTemplateRequest{
		Revision: draft.Revision, Actor: "operator-retire-again", Reason: "must fail",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateStateConflict) {
		t.Fatalf("second Retire() error = %v, want state conflict", err)
	}
	if _, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{
		Definition: updatedJSON, Actor: "operator-recreate", Reason: "must fail",
	}); !errors.Is(err, controlplane.ErrClientProtocolTemplateConflict) {
		t.Fatalf("recreate retired revision error = %v, want conflict", err)
	}

	var runtimeRetired bool
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, definition, checksum_sha256, retired_at IS NOT NULL
		FROM client_protocol_templates WHERE revision = $1`, draft.Revision).Scan(&runtimeStatus, &runtimeDefinition, &runtimeChecksum, &runtimeRetired); err != nil {
		t.Fatalf("load retired runtime revision: %v", err)
	}
	if runtimeStatus != controlplane.ClientProtocolTemplateRetiredStatus || !runtimeRetired || !bytes.Equal(runtimeDefinition, changed.Definition) || !bytes.Equal(runtimeChecksum, changed.Checksum) {
		t.Fatal("retirement or rejected lifecycle changes altered the stored definition")
	}
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, version, published_at IS NOT NULL FROM client_protocol_template_drafts
		WHERE revision = $1`, draft.Revision).Scan(&draftStatus, &draftVersion, &draftPublished); err != nil {
		t.Fatal(err)
	}
	if draftStatus != controlplane.ClientProtocolTemplatePublishedStatus || draftVersion != 3 || !draftPublished {
		t.Fatalf("retirement mutated published draft: status=%s version=%d published=%t", draftStatus, draftVersion, draftPublished)
	}
}

func updatedChecksumForClient(t *testing.T, template *customin.Template) []byte {
	t.Helper()
	checksum, err := template.Checksum()
	if err != nil {
		t.Fatalf("checksum Client Protocol Template: %v", err)
	}
	return checksum[:]
}
