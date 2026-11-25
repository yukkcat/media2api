package postgres

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func TestPostgresChannelDeletionPreservesHistoryAndRemovesCurrentRoutes(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	m := channelSelectionIntegrationManager(t, r)
	channelID, keyID := ulid.Make().String(), ulid.Make().String()
	envelope := []byte("encrypted-test-envelope")
	first, err := r.CreateChannelWithCredential(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "primary", Protocol: "OPENAI", AdapterRevision: "openai-images-v1", Status: "ACTIVE"}, channelID, controlplane.CredentialCreate{TenantID: f.tenantID, ChannelID: channelID, Name: "Key", Status: "ACTIVE", KeyVersion: "v1", Weight: 1}, keyID, envelope)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "backup", Protocol: "OPENAI", AdapterRevision: "openai-images-v1", Status: "ACTIVE"}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	importModels := func(ch controlplane.ChannelRecord, names []string) controlplane.ChannelRecord {
		updated, e := m.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + ch.ID, ExpectedVersion: ch.ConfigVersion, Add: names, Actor: "test"})
		if e != nil {
			t.Fatal(e)
		}
		return updated
	}
	first = importModels(first, []string{"shared-image", "only-primary"})
	second = importModels(second, []string{"shared-image"})
	before, err := r.ListChannelModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, ParentID: first.ID, Limit: 100})
	if err != nil || len(before) != 2 {
		t.Fatalf("models: %v %d", err, len(before))
	}
	request := controlplane.ChannelDeletion{TenantID: f.tenantID, ChannelID: first.ID, ExpectedVersion: first.ConfigVersion}
	wrongTenant := request
	wrongTenant.TenantID = ulid.Make().String()
	if err = r.DeleteManagedChannel(ctx, wrongTenant); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("tenant isolation: %v", err)
	}
	stale := request
	stale.ExpectedVersion--
	if err = r.DeleteManagedChannel(ctx, stale); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("version conflict: %v", err)
	}
	var currentRoutes int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM model_revision_routes r JOIN public_models m ON m.tenant_id=r.tenant_id AND m.active_revision_id=r.model_revision_id WHERE r.channel_id=$1`, first.ID).Scan(&currentRoutes); err != nil || currentRoutes != 2 {
		t.Fatalf("conflict changed routes: %d %v", currentRoutes, err)
	}
	if err = r.DeleteManagedChannel(ctx, request); err != nil {
		t.Fatal(err)
	}
	channels, err := r.ListChannels(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil || len(channels) != 1 || channels[0].ID != second.ID {
		t.Fatalf("live channels: %v %+v", err, channels)
	}
	if err = r.DeleteManagedChannel(ctx, request); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("repeat: %v", err)
	}
	if _, err = r.UpdateChannelStatus(ctx, controlplane.ChannelStatusUpdate{TenantID: f.tenantID, ChannelID: first.ID, ExpectedVersion: first.ConfigVersion + 1, Status: "ACTIVE"}); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("reactivation: %v", err)
	}
	name := "resurrect"
	if _, err = r.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: f.tenantID, ChannelID: first.ID, ExpectedVersion: first.ConfigVersion + 1, Name: &name}); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("edit deleted: %v", err)
	}
	if _, err = m.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + first.ID, ExpectedVersion: first.ConfigVersion + 1, Add: []string{"new-image"}, Actor: "test"}); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("remap deleted: %v", err)
	}
	remaining, err := r.ListChannelModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, ParentID: second.ID, Limit: 100})
	if err != nil || len(remaining) != 1 || remaining[0].Model.PublicID != "shared-image" {
		t.Fatalf("shared model: %v %+v", err, remaining)
	}
	for _, old := range before {
		var historical int
		if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3`, f.tenantID, old.Revision.ID, first.ID).Scan(&historical); err != nil || historical != 1 {
			t.Fatalf("historical route lost: %v %d", err, historical)
		}
		if old.Model.PublicID == "only-primary" {
			var deleted bool
			if err = f.pool.QueryRow(ctx, `SELECT deleted_at IS NOT NULL AND active_revision_id IS NULL FROM public_models WHERE id=$1`, old.Model.ID).Scan(&deleted); err != nil || !deleted {
				t.Fatalf("orphan model remained: %v", err)
			}
		}
	}
	var status string
	var saved []byte
	if err = f.pool.QueryRow(ctx, `SELECT status,secret_envelope FROM provider_credentials WHERE id=$1`, keyID).Scan(&status, &saved); err != nil || status != "DISABLED" || !bytes.Equal(saved, envelope) {
		t.Fatalf("credential history: %s %v", status, err)
	}
	exists, err := r.queries.OperatorChannelExists(ctx, postgresdb.OperatorChannelExistsParams{TenantID: f.tenantID, ChannelID: first.ID})
	if err != nil || exists {
		t.Fatalf("deleted selectable: %v", err)
	}
}
