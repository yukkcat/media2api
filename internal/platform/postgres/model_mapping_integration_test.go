package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/routing"
)

func TestPostgresChannelModelCapacitySchemaRequiresMigration(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	checks := map[string]func(context.Context, *pgxpool.Pool) error{
		"api": CheckIntakeSchema, "operator": CheckOperatorSchema, "worker": CheckExecutionSchema,
		"scheduler": CheckSchedulingSchema, "reconciler": CheckReconciliationSchema,
	}
	for name, check := range checks {
		if err := check(ctx, f.pool); err != nil {
			t.Fatalf("%s with current schema: %v", name, err)
		}
	}
	for _, statement := range []string{
		"ALTER TABLE attempts ADD COLUMN max_channel_model_remote_operations integer",
		"CREATE TABLE channel_model_limits(id integer)",
	} {
		if _, err := f.pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
		for name, check := range checks {
			if err := check(ctx, f.pool); err == nil {
				t.Fatalf("%s accepted incomplete capacity schema", name)
			}
		}
	}
}

func TestPostgresModelEditsPreserveSharedChannelCapacity(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repo, _ := NewOperatorRepository(f.pool)
	manager := channelSelectionIntegrationManager(t, repo)
	create := func(name string, limit int) controlplane.ChannelRecord {
		ch, err := repo.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: name, Protocol: "OPENAI", AdapterRevision: "openai-images-v1", Status: "ACTIVE", MaxRemoteOperations: limit}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	one, two, empty := create("one", 17), create("two", 31), create("unconfigured", 0)
	mappings := []controlplane.ChannelModelMapping{{PublicID: "alias-a", UpstreamModelID: "gpt-6"}, {PublicID: "alias-b", UpstreamModelID: "gpt-6"}, {PublicID: "other-model", UpstreamModelID: "other"}}
	for _, ch := range []controlplane.ChannelRecord{one, two} {
		if _, err := manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{Actor: "integration", TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + ch.ID, ExpectedVersion: ch.ConfigVersion, Mappings: mappings}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := repo.ListModelRouting(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var source controlplane.ModelRoutingRecord
	for _, entry := range rows {
		if entry.Model.PublicID == "alias-a" {
			source = entry
		}
	}
	route := func(ch controlplane.ChannelRecord, upstream string) controlplane.ModelChannelConfiguration {
		var version int64
		if err := f.pool.QueryRow(ctx, `SELECT config_version FROM channels WHERE id=$1`, ch.ID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return controlplane.ModelChannelConfiguration{ChannelID: "chn_" + ch.ID, ExpectedChannelVersion: version, UpstreamModelID: upstream, Weight: 1, Status: "ACTIVE"}
	}
	request := controlplane.ModelConfiguration{TenantID: "ten_" + f.tenantID, ModelID: "pm_" + source.Model.ID, ExpectedUpdatedAt: source.Model.UpdatedAt, PublicID: "alias-a", Status: "ACTIVE", Routes: []controlplane.ModelChannelConfiguration{route(one, "gpt-6"), route(two, "gpt-6")}}
	for _, invalid := range []int{-1, 1000001} {
		bad := request
		bad.Routes = append([]controlplane.ModelChannelConfiguration(nil), request.Routes...)
		bad.Routes[0].Priority = invalid
		if _, err := manager.SaveModelConfiguration(ctx, bad); !errors.Is(err, controlplane.ErrInvalidArgument) {
			t.Fatalf("invalid priority: %v", err)
		}
	}
	updated, err := manager.SaveModelConfiguration(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = repo.ListModelRouting(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, entry := range rows {
		for _, r := range entry.Routes {
			if r.UpstreamModelID == "gpt-6" {
				seen++
			}
		}
	}
	if seen != 4 {
		t.Fatalf("alias routes=%d", seen)
	}
	// Execution must use the shared resource cap, not just display it in the UI.
	routingRepo, err := NewRoutingRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range rows {
		if entry.Model.PublicID != "alias-a" && entry.Model.PublicID != "alias-b" {
			continue
		}
		candidates, err := routingRepo.ListChannelCandidates(ctx, routing.ChannelCandidateQuery{TenantID: f.tenantID, ModelRevisionID: *entry.Model.ActiveRevisionID, Limit: routing.MaxCandidates})
		if err != nil || len(candidates) != 2 {
			t.Fatalf("execution candidates=%+v err=%v", candidates, err)
		}
		for _, candidate := range candidates {
			want := 17
			if candidate.ChannelID == two.ID {
				want = 31
			}
			if candidate.MaxChannelRemoteOperations != want {
				t.Fatalf("execution capacity drift: %+v", candidate)
			}
		}
	}
	// A nonexistent channel/model pair must fail atomically without changing capacity.
	request.ExpectedUpdatedAt = updated.UpdatedAt
	request.Routes = []controlplane.ModelChannelConfiguration{route(one, "gpt-6"), route(empty, "gpt-6")}
	if _, err = manager.SaveModelConfiguration(ctx, request); !errors.Is(err, controlplane.ErrChannelModelNotConfigured) {
		t.Fatalf("unconfigured channel accepted: %v", err)
	}
	var limit int
	if err = f.pool.QueryRow(ctx, `SELECT max_remote_operations FROM channels WHERE id=$1`, one.ID).Scan(&limit); err != nil || limit != 17 {
		t.Fatalf("partial cap update=%d %v", limit, err)
	}
	// A new alias selects only an already configured target and preserves the shared limit.
	request.ModelID = ""
	request.PublicID = "alias-c"
	request.Routes = []controlplane.ModelChannelConfiguration{route(one, "gpt-6")}
	if _, err = manager.SaveModelConfiguration(ctx, request); err != nil {
		t.Fatal(err)
	}
	request.PublicID = "invalid-target"
	request.Routes = []controlplane.ModelChannelConfiguration{route(one, "not-configured")}
	if _, err = manager.SaveModelConfiguration(ctx, request); !errors.Is(err, controlplane.ErrChannelModelNotConfigured) {
		t.Fatalf("unconfigured target accepted: %v", err)
	}
	var count int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM public_models WHERE public_id='invalid-target'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("invalid model partially created")
	}
}

func TestPostgresManyAliasesOneUpstreamAndFinalRemoval(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repo, _ := NewOperatorRepository(f.pool)
	manager := channelSelectionIntegrationManager(t, repo)
	channel, err := repo.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "mapping", Protocol: "OPENAI", AdapterRevision: "openai-images-v1", Status: "ACTIVE", MaxRemoteOperations: 0}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	channel, err = manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{Actor: "integration", TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + channel.ID, ExpectedVersion: channel.ConfigVersion, Mappings: []controlplane.ChannelModelMapping{{PublicID: "gpt-6-1", UpstreamModelID: "gpt-6"}, {PublicID: "gpt-6-2", UpstreamModelID: "gpt-6"}}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ListChannelModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, ParentID: channel.ID, Limit: 100})
	if err != nil || len(rows) != 2 {
		t.Fatalf("mappings=%+v %v", rows, err)
	}
	for _, row := range rows {
		if row.Model.PublicID == "gpt-6" || row.Route.UpstreamModelID != "gpt-6" {
			t.Fatalf("unexpected automatic original name: %+v", row)
		}
	}
	removed := rows[0]
	clientKeyID, err := databaseID(f.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `INSERT INTO client_key_model_grants(tenant_id,client_key_id,public_model_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, f.tenantID, clientKeyID, removed.Model.ID); err != nil {
		t.Fatal(err)
	}
	_, err = manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{Actor: "integration", TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + channel.ID, ExpectedVersion: channel.ConfigVersion, RemoveRevisionIDs: []string{"mr_" + removed.Revision.ID}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err = repo.ListChannelModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, ParentID: channel.ID, Limit: 100})
	if err != nil || len(rows) != 1 || rows[0].Model.ID == removed.Model.ID {
		t.Fatalf("mapping remains: %+v %v", rows, err)
	}
	var deleted bool
	var grants, oldRoutes int
	err = f.pool.QueryRow(ctx, `SELECT deleted_at IS NOT NULL AND status='DISABLED' AND active_revision_id IS NULL,(SELECT count(*) FROM client_key_model_grants WHERE public_model_id=$1),(SELECT count(*) FROM model_revision_routes WHERE model_revision_id=$2) FROM public_models WHERE id=$1`, removed.Model.ID, removed.Revision.ID).Scan(&deleted, &grants, &oldRoutes)
	if err != nil || !deleted || grants != 0 || oldRoutes != 1 {
		t.Fatalf("removal/history: deleted=%t grants=%d old=%d err=%v", deleted, grants, oldRoutes, err)
	}
}
