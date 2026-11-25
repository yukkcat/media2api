package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPostgresChannelPluginBindingEditsPublishRoutesAndPreserveAcceptedWork(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{
		TenantID: fixture.tenantID, Name: "editable binding", Protocol: "CUSTOM",
		AdapterRevision: "plugin/original/v1", Status: "ACTIVE", MaxRemoteOperations: 1,
	}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	var revisionID string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&revisionID); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateRoute(ctx, controlplane.RouteCreate{
		TenantID: fixture.tenantID, ModelRevisionID: revisionID, ChannelID: channel.ID,
		Weight: 1, UpstreamModelID: "image-test", AdapterRevision: channel.AdapterRevision,
		Status: "ACTIVE",
	}); err != nil {
		t.Fatal(err)
	}
	readRoute := func() string {
		t.Helper()
		var value string
		if err := fixture.pool.QueryRow(ctx, `SELECT row_to_json(r)::text FROM model_revision_routes r WHERE tenant_id=$1 AND channel_id=$2 AND model_revision_id=$3`, fixture.tenantID, channel.ID, revisionID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	beforeRoute := readRoute()
	// Prepare an actual Attempt against the old adapter. The configuration edit
	// must also preserve the already accepted Job's revision before preparation.
	if _, err := fixture.pool.Exec(ctx, `UPDATE model_revision_routes SET status='DISABLED' WHERE tenant_id=$1 AND channel_id<>$2`, fixture.tenantID, channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `INSERT INTO provider_credentials (id, tenant_id, channel_id, name) VALUES ($1, $2, $3, 'binding credential')`, ulid.Make().String(), fixture.tenantID, channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.module.Prepare(ctx, fixture.work); err != nil {
		t.Fatal(err)
	}
	var beforeAttempt string
	if err := fixture.pool.QueryRow(ctx, `SELECT row_to_json(a)::text FROM attempts a WHERE tenant_id=$1 AND job_id=$2`, fixture.tenantID, fixture.jobID).Scan(&beforeAttempt); err != nil {
		t.Fatal(err)
	}
	var descriptors []controlplane.PluginDescriptor
	for _, entry := range []struct {
		id, protocol string
		lifecycle    publicplugin.Lifecycle
	}{
		{"edited", "CUSTOM", publicplugin.LifecyclePublished},
		{"incompatible", "GEMINI", publicplugin.LifecyclePublished},
		{"draft", "CUSTOM", publicplugin.LifecycleDraft},
		{"retired", "CUSTOM", publicplugin.LifecycleRetired},
	} {
		descriptors = append(descriptors, controlplane.PluginDescriptor{
			Manifest: publicplugin.Manifest{
				Key:        publicplugin.PluginKey{Kind: publicplugin.PluginKindProvider, ID: entry.id, Version: "v2"},
				APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1,
				Name: entry.id, Lifecycle: entry.lifecycle,
			},
			Origin: "trusted", ProviderBinding: &controlplane.PluginProviderBinding{Protocol: entry.protocol, AdapterRevision: "plugin/" + entry.id + "/v2"},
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
	adapter := "plugin/edited/v2"
	request := controlplane.ChannelConfigUpdate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, AdapterRevision: &adapter,
		ExpectedVersion: 1, Actor: "binding-test", Reason: "upgrade adapter",
	}
	for _, invalid := range []string{"plugin/missing/v2", "plugin/incompatible/v2", "plugin/draft/v2", "plugin/retired/v2", channel.AdapterRevision} {
		request.AdapterRevision = &invalid
		if _, err := manager.UpdateChannel(ctx, request); !errors.Is(err, controlplane.ErrInvalidArgument) {
			t.Fatalf("invalid binding %q: %v", invalid, err)
		}
	}
	request.AdapterRevision = &adapter
	if _, err := repository.UpdateChannel(ctx, request); !errors.Is(err, controlplane.ErrProviderConfigUnavailable) {
		t.Fatalf("binding update without manager catalog: %v", err)
	}
	var binding string
	var version int64
	if err := fixture.pool.QueryRow(ctx, `SELECT adapter_revision, config_version FROM channels WHERE id=$1`, channel.ID).Scan(&binding, &version); err != nil {
		t.Fatal(err)
	}
	if binding != channel.AdapterRevision || version != 1 {
		t.Fatalf("rejected binding mutated state: %s version=%d", binding, version)
	}
	updated, err := manager.UpdateChannel(ctx, request)
	if err != nil || updated.AdapterRevision != adapter || updated.Protocol != "CUSTOM" || updated.ConfigVersion != 2 {
		t.Fatalf("binding edit: %+v err=%v", updated, err)
	}
	if _, err := manager.UpdateChannel(ctx, request); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("stale binding edit: %v", err)
	}
	request.ExpectedVersion = 2
	if unchanged, err := manager.UpdateChannel(ctx, request); err != nil || unchanged.ConfigVersion != 2 || !unchanged.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatalf("binding no-op: %+v err=%v", unchanged, err)
	}
	if err := fixture.pool.QueryRow(ctx, `SELECT adapter_revision, config_version FROM channels WHERE id=$1`, channel.ID).Scan(&binding, &version); err != nil {
		t.Fatal(err)
	}
	if binding != adapter || version != 2 {
		t.Fatalf("binding edit, stale retry or no-op persisted incorrect state: %s version=%d", binding, version)
	}
	if afterRoute := readRoute(); afterRoute != beforeRoute {
		t.Fatal("binding edit rewrote an accepted Job's route")
	}
	var activeRevision, activeBinding, jobRevision, afterAttempt string
	if err := fixture.pool.QueryRow(ctx, `SELECT m.active_revision_id,r.adapter_revision FROM public_models m JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id WHERE m.tenant_id=$1 AND r.channel_id=$2`, fixture.tenantID, channel.ID).Scan(&activeRevision, &activeBinding); err != nil {
		t.Fatal(err)
	}
	if activeRevision == revisionID || activeBinding != adapter {
		t.Fatalf("future route was not upgraded: revision=%s adapter=%s", activeRevision, activeBinding)
	}
	if err := fixture.pool.QueryRow(ctx, `SELECT j.model_revision_id,row_to_json(a)::text FROM jobs j JOIN attempts a ON a.tenant_id=j.tenant_id AND a.job_id=j.id WHERE j.tenant_id=$1 AND j.id=$2`, fixture.tenantID, fixture.jobID).Scan(&jobRevision, &afterAttempt); err != nil {
		t.Fatal(err)
	}
	if jobRevision != revisionID || beforeAttempt != afterAttempt {
		t.Fatal("binding edit changed accepted work")
	}
	var revisions int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM model_revisions WHERE tenant_id=$1 AND public_model_id=(SELECT public_model_id FROM model_revisions WHERE id=$2)`, fixture.tenantID, revisionID).Scan(&revisions); err != nil || revisions != 2 {
		t.Fatalf("binding edit, stale retry or no-op cloned unexpected revisions: %d err=%v", revisions, err)
	}
}

func TestPostgresChannelPluginBindingPersistsFiltersAndGuardsRoutes(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	var revisionID string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&revisionID); err != nil {
		t.Fatal(err)
	}
	adapter := "plugin/" + strings.Repeat("a", 128) + "/" + strings.Repeat("b", 120)
	create := func(protocol, binding string) controlplane.ChannelRecord {
		t.Helper()
		record, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{
			TenantID: fixture.tenantID, Name: ulid.Make().String(), Protocol: protocol,
			AdapterRevision: binding, Status: "ACTIVE", MaxRemoteOperations: 1,
		}, ulid.Make().String())
		if err != nil || record.AdapterRevision != binding {
			t.Fatalf("CreateChannel binding=%q record=%+v err=%v", binding, record, err)
		}
		return record
	}
	bound := create("CUSTOM", adapter)
	secondBound := create("CUSTOM", adapter)
	legacy := create("OPENAI", "")
	create("OPENAI", "openai-images-v1")
	filtered, err := repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, AdapterRevision: adapter, Protocol: "CUSTOM", Limit: 1})
	if err != nil || len(filtered) != 1 || filtered[0].ID != bound.ID || filtered[0].AdapterRevision != adapter {
		t.Fatalf("filtered Channels=%+v err=%v", filtered, err)
	}
	filtered, err = repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, AdapterRevision: adapter, Protocol: "CUSTOM", AfterID: bound.ID, Limit: 1})
	if err != nil || len(filtered) != 1 || filtered[0].ID != secondBound.ID {
		t.Fatalf("filtered next page=%+v err=%v", filtered, err)
	}
	filtered, err = repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, AdapterRevision: adapter, Protocol: "OPENAI", Limit: 10})
	if err != nil || len(filtered) != 0 {
		t.Fatalf("protocol filter leaked Channels=%+v err=%v", filtered, err)
	}
	request := controlplane.RouteCreate{
		TenantID: fixture.tenantID, ModelRevisionID: revisionID, ChannelID: bound.ID,
		Weight: 1, UpstreamModelID: "image-test", AdapterRevision: "plugin/other/v1",
		Status: "ACTIVE",
	}
	if _, err := repository.CreateRoute(ctx, request); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("mismatched Channel plugin route error=%v", err)
	}
	request.AdapterRevision = adapter
	if _, err := repository.CreateRoute(ctx, request); err != nil {
		t.Fatalf("trusted Provider without template error=%v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE model_revision_routes SET adapter_revision='plugin/other/v1' WHERE tenant_id=$1 AND channel_id=$2`, fixture.tenantID, bound.ID); err == nil {
		t.Fatal("direct route update changed a Channel's selected plugin")
	}
	request.ChannelID = legacy.ID
	request.AdapterRevision = "legacy-explicit-adapter/v1"
	if _, err := repository.CreateRoute(ctx, request); err != nil {
		t.Fatalf("legacy unbound Channel lost explicit route compatibility: %v", err)
	}
	declarative := create("CUSTOM", "")
	request.ChannelID, request.AdapterRevision = declarative.ID, "custom-json/v1"
	if _, err := repository.CreateRoute(ctx, request); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("declarative route without template error=%v", err)
	}
	updated, err := repository.UpdateChannelStatus(ctx, controlplane.ChannelStatusUpdate{
		TenantID: fixture.tenantID, ChannelID: bound.ID, Status: "DISABLED", ExpectedVersion: 1, Actor: "plugin-binding-test",
	})
	if err != nil || updated.AdapterRevision != adapter || updated.ConfigVersion != 2 {
		t.Fatalf("status projection lost binding: %+v err=%v", updated, err)
	}
}
