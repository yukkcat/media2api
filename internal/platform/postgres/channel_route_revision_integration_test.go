package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPostgresChannelRouteClonePreservesOtherBindingsAndTemplates(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	var source, modelID string
	if err := fixture.pool.QueryRow(ctx, `SELECT id,public_model_id FROM model_revisions WHERE id=(SELECT model_revision_id FROM jobs WHERE tenant_id=$1 AND id=$2)`, fixture.tenantID, fixture.jobID).Scan(&source, &modelID); err != nil {
		t.Fatal(err)
	}
	published := publishImageProtocolPlugin(t, fixture.pool, "channel-rebind", "1.0.0")
	createRoute := func(adapter, template string) controlplane.ChannelRecord {
		t.Helper()
		selectedTemplate := ""
		if adapter == "custom-json/v1" {
			selectedTemplate = template
		}
		channel, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: ulid.Make().String(), Protocol: "CUSTOM", AdapterRevision: adapter, TemplateRevision: selectedTemplate, Status: "ACTIVE", MaxRemoteOperations: 1}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		_, err = repository.CreateRoute(ctx, controlplane.RouteCreate{TenantID: fixture.tenantID, ModelRevisionID: source, ChannelID: channel.ID, UpstreamModelID: "preserved", AdapterRevision: adapter, TemplateRevision: template, Priority: 2, Weight: 3, Status: "ACTIVE"})
		if err != nil {
			t.Fatal(err)
		}
		return channel
	}
	target := createRoute("custom-json/v1", published.RuntimeRevision)
	stale := createRoute("plugin/stale/v1", "")
	retired := createRoute("custom-json/v1", published.RuntimeRevision)
	if _, err := fixture.pool.Exec(ctx, `UPDATE channels SET adapter_revision='plugin/stale/v2' WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, stale.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE protocol_templates SET status='RETIRED',retired_at=clock_timestamp() WHERE revision=$1`, published.RuntimeRevision); err != nil {
		t.Fatal(err)
	}
	manager := channelRebindingTestManager(t, repository, "plugin/replacement/v2", "custom-json/v1")
	adapter := "plugin/replacement/v2"
	priority, weight := 4, 8
	updated, err := manager.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: fixture.tenantID, ChannelID: target.ID, AdapterRevision: &adapter, Priority: &priority, Weight: &weight, ApplyRoutingToModels: true, ExpectedVersion: 1, Actor: "binding-test"})
	if err != nil || updated.ConfigVersion != 2 {
		t.Fatalf("template to code: %+v %v", updated, err)
	}
	var next, nextAdapter, nextTemplate string
	var nextPriority, nextWeight int
	if err := fixture.pool.QueryRow(ctx, `SELECT m.active_revision_id,r.adapter_revision,r.template_revision,r.route_priority,r.route_weight FROM public_models m JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id WHERE m.tenant_id=$1 AND m.id=$2 AND r.channel_id=$3`, fixture.tenantID, modelID, target.ID).Scan(&next, &nextAdapter, &nextTemplate, &nextPriority, &nextWeight); err != nil {
		t.Fatal(err)
	}
	if next == source || nextAdapter != adapter || nextTemplate != "" || nextPriority != priority || nextWeight != weight {
		t.Fatalf("incorrect replacement: %s %s %s priority=%d weight=%d", next, nextAdapter, nextTemplate, nextPriority, nextWeight)
	}
	for _, preserved := range []string{stale.ID, retired.ID} {
		var equal bool
		if err := fixture.pool.QueryRow(ctx, `SELECT to_jsonb(old)-'model_revision_id'=to_jsonb(new)-'model_revision_id' FROM model_revision_routes old JOIN model_revision_routes new ON new.tenant_id=old.tenant_id AND new.channel_id=old.channel_id WHERE old.tenant_id=$1 AND old.model_revision_id=$2 AND new.model_revision_id=$3 AND old.channel_id=$4`, fixture.tenantID, source, next, preserved).Scan(&equal); err != nil || !equal {
			t.Fatalf("unrelated route %s changed: equal=%v err=%v", preserved, equal, err)
		}
	}
	// The JSON adapter cannot infer a template. Reject and roll back all state,
	// including the already staged Channel update and any new revisions/audits.
	adapter = "custom-json/v1"
	_, err = manager.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: fixture.tenantID, ChannelID: target.ID, AdapterRevision: &adapter, ExpectedVersion: 2, Actor: "binding-test"})
	if !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("missing template: %v", err)
	}
	var binding, active string
	var version, revisions int
	if err := fixture.pool.QueryRow(ctx, `SELECT c.adapter_revision,c.config_version,m.active_revision_id,
	 (SELECT count(*) FROM model_revisions WHERE tenant_id=$1 AND public_model_id=$3)
	 FROM channels c CROSS JOIN public_models m WHERE c.tenant_id=$1 AND c.id=$2 AND m.tenant_id=$1 AND m.id=$3`, fixture.tenantID, target.ID, modelID).Scan(&binding, &version, &active, &revisions); err != nil {
		t.Fatal(err)
	}
	if binding != "plugin/replacement/v2" || version != 2 || active != next || revisions != 2 {
		t.Fatalf("partial failed update: binding=%s version=%d active=%s revisions=%d", binding, version, active, revisions)
	}
	for _, removed := range []string{stale.ID, retired.ID} {
		tx, err := fixture.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		disabled := "DISABLED"
		removedRevision, err := cloneChannelRouteRevision(ctx, tx, fixture.tenantID, modelID, next, removed, channelRouteReplacement{Status: &disabled, Actor: "removal-test"})
		if err != nil {
			if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
				t.Errorf("rollback failed route removal: %v", rollbackErr)
			}
			t.Fatalf("remove stale or retired route: %v", err)
		}
		var previousStatus, nextStatus string
		err = tx.QueryRow(ctx, `SELECT old.status,new.status FROM model_revision_routes old JOIN model_revision_routes new ON new.tenant_id=old.tenant_id AND new.channel_id=old.channel_id WHERE old.tenant_id=$1 AND old.model_revision_id=$2 AND new.model_revision_id=$3 AND old.channel_id=$4`, fixture.tenantID, next, removedRevision, removed).Scan(&previousStatus, &nextStatus)
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
			t.Errorf("rollback route removal: %v", rollbackErr)
		}
		if err != nil || previousStatus != "ACTIVE" || nextStatus != "DISABLED" {
			t.Fatalf("removal did not preserve old snapshot: %s/%s %v", previousStatus, nextStatus, err)
		}
	}
	newChannel, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "new route", Protocol: "CUSTOM", AdapterRevision: "plugin/replacement/v2", Status: "ACTIVE", MaxRemoteOperations: 1}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	tx, err := fixture.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	joinedRevision, err := cloneChannelRouteRevision(ctx, tx, fixture.tenantID, modelID, next, newChannel.ID, channelRouteReplacement{Actor: "join-test", NewRoute: &postgresdb.InsertOperatorRouteParams{
		UpstreamModelID: "new-upstream", AdapterRevision: "plugin/replacement/v2", RouteWeight: 1, Status: "ACTIVE",
	}})
	if err != nil {
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
			t.Errorf("rollback failed route join: %v", rollbackErr)
		}
		t.Fatal(err)
	}
	var oldCount, newCount int
	err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$4),(SELECT count(*) FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$3 AND channel_id=$4)`, fixture.tenantID, next, joinedRevision, newChannel.ID).Scan(&oldCount, &newCount)
	if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
		t.Errorf("rollback route join: %v", rollbackErr)
	}
	if err != nil || oldCount != 0 || newCount != 1 {
		t.Fatalf("joining channel changed old candidates: %d/%d %v", oldCount, newCount, err)
	}
	// An explicit re-save repairs the historical channel-only update bug even
	// when the requested adapter already equals the Channel configuration.
	staleAdapter := "plugin/stale/v2"
	repairManager := channelRebindingTestManager(t, repository, staleAdapter)
	if repaired, err := repairManager.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: fixture.tenantID, ChannelID: stale.ID, AdapterRevision: &staleAdapter, ExpectedVersion: 1, Actor: "repair-test"}); err != nil || repaired.ConfigVersion != 2 {
		t.Fatalf("repair legacy channel-only binding: %+v %v", repaired, err)
	}
	if err := fixture.pool.QueryRow(ctx, `SELECT r.adapter_revision FROM public_models m JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id WHERE m.tenant_id=$1 AND m.id=$2 AND r.channel_id=$3`, fixture.tenantID, modelID, stale.ID).Scan(&binding); err != nil || binding != staleAdapter {
		t.Fatalf("legacy binding was not repaired: %s %v", binding, err)
	}
}

func TestPostgresChannelRouteCloneGuardrails(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	var source, modelID, channelID string
	if err := fixture.pool.QueryRow(ctx, `SELECT r.model_revision_id,m.public_model_id,r.channel_id FROM model_revision_routes r JOIN model_revisions m ON m.tenant_id=r.tenant_id AND m.id=r.model_revision_id WHERE r.tenant_id=$1`, fixture.tenantID).Scan(&source, &modelID, &channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE channels SET adapter_revision='fake/v2' WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, channelID); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"exact copy", "other model", "changed upstream", "changed adapter", "changed weight", "active target", "update bypass"} {
		t.Run(scenario, func(t *testing.T) {
			tx, err := fixture.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := tx.Rollback(ctx); err != nil {
					t.Errorf("rollback route guardrail transaction: %v", err)
				}
			}()
			targetModel := modelID
			if scenario == "other model" {
				targetModel = ulid.Make().String()
				if _, err := tx.Exec(ctx, `INSERT INTO public_models(id,tenant_id,public_id) VALUES($1,$2,'unrelated')`, targetModel, fixture.tenantID); err != nil {
					t.Fatal(err)
				}
			}
			next := insertRouteCloneTestRevision(t, tx, fixture.tenantID, targetModel, source)
			if scenario == "active target" {
				if _, err := tx.Exec(ctx, `UPDATE public_models SET active_revision_id=$1 WHERE tenant_id=$2 AND id=$3`, next, fixture.tenantID, modelID); err != nil {
					t.Fatal(err)
				}
			}
			_, err = tx.Exec(ctx, `INSERT INTO model_revision_routes SELECT
			 tenant_id,$1,channel_id,route_priority,CASE WHEN $4='changed weight' THEN route_weight+1 ELSE route_weight END,
			 CASE WHEN $4='changed upstream' THEN 'different-model' ELSE upstream_model_id END,
			 CASE WHEN $4='changed adapter' THEN 'fake/v3' ELSE adapter_revision END,
			 template_revision,status,created_at
			 FROM model_revision_routes WHERE tenant_id=$2 AND model_revision_id=$3`, next, fixture.tenantID, source, scenario)
			if scenario == "exact copy" || scenario == "update bypass" {
				if err != nil {
					t.Fatalf("exact copy rejected: %v", err)
				}
				if scenario == "update bypass" {
					_, err = tx.Exec(ctx, `UPDATE model_revision_routes SET adapter_revision=adapter_revision WHERE tenant_id=$1 AND model_revision_id=$2`, fixture.tenantID, next)
					if err == nil {
						t.Fatal("UPDATE bypassed channel binding validation")
					}
				}
			} else if err == nil {
				t.Fatalf("%s bypassed binding validation", scenario)
			}
		})
	}
}

func insertRouteCloneTestRevision(t *testing.T, tx pgx.Tx, tenantID, modelID, source string) string {
	t.Helper()
	next := ulid.Make().String()
	_, err := tx.Exec(context.Background(), `INSERT INTO model_revisions (
	 id,tenant_id,public_model_id,revision,status,scheduling_domain_id,capabilities,partial_output_policy)
	 SELECT $1,tenant_id,$2,revision+1,status,scheduling_domain_id,capabilities,partial_output_policy FROM model_revisions WHERE tenant_id=$3 AND id=$4`, next, modelID, tenantID, source)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func channelRebindingTestManager(t *testing.T, repository *OperatorRepository, adapters ...string) *controlplane.ProviderConfigManager {
	t.Helper()
	var descriptors []controlplane.PluginDescriptor
	for index, adapter := range adapters {
		descriptors = append(descriptors, controlplane.PluginDescriptor{
			Manifest: publicplugin.Manifest{Key: publicplugin.PluginKey{Kind: publicplugin.PluginKindProvider, ID: "binding-" + string(rune('a'+index)), Version: "v1"}, APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1, Name: adapter, Lifecycle: publicplugin.LifecyclePublished},
			Origin:   "trusted", ProviderBinding: &controlplane.PluginProviderBinding{Protocol: "CUSTOM", AdapterRevision: adapter},
		})
	}
	catalog, err := controlplane.NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewProviderConfigManager(repository, idgen.NewULIDGenerator(nil), nil, "v1", catalog)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}
