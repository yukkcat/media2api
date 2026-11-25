package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/controlplane"
)

// publishImageProtocolPlugin publishes the same client/provider pair used by
// the image template integration tests through the real shared plugin
// lifecycle. Tests that bind a CUSTOM channel must use this runtime revision;
// inserting a standalone protocol_templates row does not satisfy the channel
// binding contract.
func publishImageProtocolPlugin(t *testing.T, pool *pgxpool.Pool, id, version string) controlplane.ProtocolPlugin {
	t.Helper()
	ctx := t.Context()
	repository, err := NewProtocolPluginRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewProtocolPluginManager(repository)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := manager.SaveDraft(ctx, controlplane.ProtocolPluginInput{
		ID:                 id,
		Name:               id,
		Author:             "media2api integration tests",
		Version:            version,
		Description:        "Published image protocol fixture",
		ClientDefinition:   imageTemplateExample(t, "client"),
		ProviderDefinition: imageTemplateExample(t, "provider"),
	}, 0)
	if err != nil {
		t.Fatalf("save protocol plugin draft: %v", err)
	}
	published, err := manager.Publish(ctx, id, version, draft.DraftVersion)
	if err != nil {
		t.Fatalf("publish protocol plugin: %v", err)
	}
	if published.Status != "PUBLISHED" || published.RuntimeRevision == "" {
		t.Fatalf("published protocol plugin is incomplete: %+v", published)
	}
	return published
}
