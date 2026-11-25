package postgres

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

func TestProtocolTemplateControlRepositoryLifecycle(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()

	store, err := NewProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewProtocolTemplateControlRepository() error = %v", err)
	}
	manager, err := controlplane.NewProtocolTemplateManager(store)
	if err != nil {
		t.Fatalf("NewProtocolTemplateManager() error = %v", err)
	}

	initial := testRepositoryTemplate(t, "control-images/v1")
	initialDefinition, err := initial.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode initial Protocol Template: %v", err)
	}
	draft, err := manager.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{
		Definition: initialDefinition,
		Actor:      "operator-create",
		Reason:     "initial import",
	})
	if err != nil {
		t.Fatalf("CreateDraft() error = %v", err)
	}
	if draft.Revision != initial.Revision() || draft.Status != controlplane.ProtocolTemplateDraftStatus || draft.Version != 1 {
		t.Fatalf("created draft = %+v", draft)
	}

	if _, err := manager.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{
		Definition: initialDefinition,
		Actor:      "operator-create",
		Reason:     "duplicate",
	}); !errors.Is(err, controlplane.ErrTemplateConflict) {
		t.Fatalf("duplicate CreateDraft() error = %v, want ErrTemplateConflict", err)
	}

	updatedDefinition := initial.Definition()
	updatedDefinition.Submit.Path = "/images/v2/{model}"
	updated, err := providertemplate.Compile(updatedDefinition)
	if err != nil {
		t.Fatalf("compile updated Protocol Template: %v", err)
	}
	updatedJSON, err := updated.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode updated Protocol Template: %v", err)
	}
	changed, err := manager.UpdateDraft(ctx, controlplane.UpdateProtocolTemplateDraftRequest{
		Revision:        draft.Revision,
		Definition:      updatedJSON,
		ExpectedVersion: draft.Version,
		Actor:           "operator-update",
		Reason:          "change upstream path",
	})
	if err != nil {
		t.Fatalf("UpdateDraft() error = %v", err)
	}
	if changed.Version != 2 || changed.Status != controlplane.ProtocolTemplateDraftStatus || !bytes.Equal(changed.Checksum, updatedChecksum(t, updated)) {
		t.Fatalf("updated draft = %+v", changed)
	}
	if _, err := manager.UpdateDraft(ctx, controlplane.UpdateProtocolTemplateDraftRequest{
		Revision:        draft.Revision,
		Definition:      updatedJSON,
		ExpectedVersion: draft.Version,
		Actor:           "operator-stale",
		Reason:          "stale write",
	}); !errors.Is(err, controlplane.ErrTemplateVersionConflict) {
		t.Fatalf("stale UpdateDraft() error = %v, want ErrTemplateVersionConflict", err)
	}

	if _, err := manager.Publish(ctx, controlplane.PublishProtocolTemplateRequest{
		Revision: draft.Revision, Actor: "stale-publisher", ExpectedVersion: draft.Version,
	}); !errors.Is(err, controlplane.ErrTemplateVersionConflict) {
		t.Fatalf("stale publication error = %v", err)
	}
	var prematureRevisions int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM protocol_templates WHERE revision=$1`, draft.Revision).Scan(&prematureRevisions); err != nil || prematureRevisions != 0 {
		t.Fatalf("stale publication wrote a runtime revision: count=%d err=%v", prematureRevisions, err)
	}
	published, err := manager.Publish(ctx, controlplane.PublishProtocolTemplateRequest{
		ExpectedVersion: changed.Version,
		Revision:        draft.Revision,
		Actor:           "operator-publish",
		Reason:          "enable route",
	})
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if published.Revision != draft.Revision || published.Status != controlplane.ProtocolTemplatePublishedStatus {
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
		FROM protocol_template_drafts
		WHERE revision = $1`, draft.Revision).Scan(&draftStatus, &draftVersion, &draftPublished); err != nil {
		t.Fatalf("load published draft: %v", err)
	}
	if draftStatus != controlplane.ProtocolTemplatePublishedStatus || draftVersion != 3 || !draftPublished {
		t.Fatalf("stored published draft = status=%q version=%d published=%t", draftStatus, draftVersion, draftPublished)
	}

	var runtimeStatus string
	var runtimeDefinition, runtimeChecksum []byte
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, definition, checksum_sha256
		FROM protocol_templates
		WHERE revision = $1`, draft.Revision).Scan(&runtimeStatus, &runtimeDefinition, &runtimeChecksum); err != nil {
		t.Fatalf("load published runtime revision: %v", err)
	}
	if runtimeStatus != controlplane.ProtocolTemplatePublishedStatus || !bytes.Equal(runtimeDefinition, changed.Definition) || !bytes.Equal(runtimeChecksum, changed.Checksum) {
		t.Fatalf("stored runtime revision = status=%q definition=%s checksum=%x", runtimeStatus, runtimeDefinition, runtimeChecksum)
	}

	if _, err := manager.UpdateDraft(ctx, controlplane.UpdateProtocolTemplateDraftRequest{
		Revision:        draft.Revision,
		Definition:      updatedJSON,
		ExpectedVersion: draftVersion,
		Actor:           "operator-update-after-publish",
		Reason:          "must fail",
	}); !errors.Is(err, controlplane.ErrTemplateStateConflict) {
		t.Fatalf("UpdateDraft() after publication error = %v, want ErrTemplateStateConflict", err)
	}
	if _, err := manager.Publish(ctx, controlplane.PublishProtocolTemplateRequest{
		Revision: draft.Revision,
		Actor:    "operator-publish-again",
		Reason:   "must fail",
	}); !errors.Is(err, controlplane.ErrTemplateStateConflict) {
		t.Fatalf("second Publish() error = %v, want ErrTemplateStateConflict", err)
	}

	retired, err := manager.Retire(ctx, controlplane.RetireProtocolTemplateRequest{
		Revision: draft.Revision,
		Actor:    "operator-retire",
		Reason:   "remove route",
	})
	if err != nil {
		t.Fatalf("Retire() error = %v", err)
	}
	if retired.Status != controlplane.ProtocolTemplateRetiredStatus || retired.RetiredAt == nil {
		t.Fatalf("retired revision = %+v", retired)
	}
	if _, err := manager.Retire(ctx, controlplane.RetireProtocolTemplateRequest{
		Revision: draft.Revision,
		Actor:    "operator-retire-again",
		Reason:   "must fail",
	}); !errors.Is(err, controlplane.ErrTemplateStateConflict) {
		t.Fatalf("second Retire() error = %v, want ErrTemplateStateConflict", err)
	}
	if _, err := manager.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{
		Definition: updatedJSON,
		Actor:      "operator-recreate",
		Reason:     "must fail",
	}); !errors.Is(err, controlplane.ErrTemplateConflict) {
		t.Fatalf("recreate retired revision error = %v, want ErrTemplateConflict", err)
	}

	var runtimeRetired bool
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, definition, checksum_sha256, retired_at IS NOT NULL
		FROM protocol_templates WHERE revision = $1`, draft.Revision).Scan(&runtimeStatus, &runtimeDefinition, &runtimeChecksum, &runtimeRetired); err != nil {
		t.Fatalf("load retired runtime revision: %v", err)
	}
	if runtimeStatus != controlplane.ProtocolTemplateRetiredStatus || !runtimeRetired || !bytes.Equal(runtimeDefinition, changed.Definition) || !bytes.Equal(runtimeChecksum, changed.Checksum) {
		t.Fatal("retirement or rejected lifecycle changes altered the stored definition")
	}
	if err := fixture.pool.QueryRow(ctx, `
		SELECT status, version, published_at IS NOT NULL FROM protocol_template_drafts
		WHERE revision = $1`, draft.Revision).Scan(&draftStatus, &draftVersion, &draftPublished); err != nil {
		t.Fatal(err)
	}
	if draftStatus != controlplane.ProtocolTemplatePublishedStatus || draftVersion != 3 || !draftPublished {
		t.Fatalf("retirement mutated published draft: status=%s version=%d published=%t", draftStatus, draftVersion, draftPublished)
	}
}

func updatedChecksum(t *testing.T, template *providertemplate.Template) []byte {
	t.Helper()
	checksum, err := template.Checksum()
	if err != nil {
		t.Fatalf("checksum Protocol Template: %v", err)
	}
	return checksum[:]
}
