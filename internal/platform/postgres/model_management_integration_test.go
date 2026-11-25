package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresManagedModelAtomicConfiguration(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repo, _ := NewOperatorRepository(f.pool)
	manager := channelSelectionIntegrationManager(t, repo)
	createChannel := func(protocol, adapter, template string) controlplane.ChannelRecord {
		ch, err := repo.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: protocol, Protocol: protocol, AdapterRevision: adapter, TemplateRevision: template, Status: "ACTIVE", MaxRemoteOperations: 1000}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	one := createChannel("OPENAI", "openai-images-v1", "")
	two := createChannel("GEMINI", "gemini-native/v1", "")
	for _, spec := range []struct {
		channel controlplane.ChannelRecord
		names   []string
	}{{one, []string{"gpt-image", "updated-image"}}, {two, []string{"gemini-image"}}} {
		if _, err := manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{Actor: "integration", TenantID: "ten_" + f.tenantID, ChannelID: "chn_" + spec.channel.ID, ExpectedVersion: spec.channel.ConfigVersion, Add: spec.names}); err != nil {
			t.Fatal(err)
		}
	}
	route := func(ch controlplane.ChannelRecord, upstream string) controlplane.ModelChannelConfiguration {
		var version int64
		if err := f.pool.QueryRow(ctx, `SELECT config_version FROM channels WHERE id=$1`, ch.ID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return controlplane.ModelChannelConfiguration{ChannelID: "chn_" + ch.ID, ExpectedChannelVersion: version, UpstreamModelID: upstream, Weight: 1, Status: "ACTIVE"}
	}
	firstRoute, secondRoute := route(one, "gpt-image"), route(two, "gemini-image")
	firstRoute.Weight, secondRoute.Weight = 2, 9
	request := controlplane.ModelConfiguration{TenantID: "ten_" + f.tenantID, PublicID: "managed-image", Status: "ACTIVE", Routes: []controlplane.ModelChannelConfiguration{firstRoute, secondRoute}}
	model, err := manager.SaveModelConfiguration(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	originalRevision := *model.ActiveRevisionID
	var count int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM model_revision_routes WHERE model_revision_id=$1`, originalRevision).Scan(&count); err != nil || count != 2 {
		t.Fatalf("routes=%d err=%v", count, err)
	}
	for _, want := range []struct {
		channel string
		version int64
	}{{one.ID, firstRoute.ExpectedChannelVersion}, {two.ID, secondRoute.ExpectedChannelVersion}} {
		var version int64
		if err = f.pool.QueryRow(ctx, `SELECT config_version FROM channels WHERE id=$1`, want.channel).Scan(&version); err != nil {
			t.Fatalf("read channel version after model save: %v", err)
		}
		if version != want.version {
			t.Fatalf("model route save changed channel %s version to %d, want unchanged %d", want.channel, version, want.version)
		}
	}
	for _, want := range []struct {
		channel string
		weight  int
	}{{one.ID, 2}, {two.ID, 9}} {
		var priority, weight int
		if err = f.pool.QueryRow(ctx, `SELECT route_priority, route_weight FROM model_revision_routes WHERE model_revision_id=$1 AND channel_id=$2`, originalRevision, want.channel).Scan(&priority, &weight); err != nil {
			t.Fatalf("read saved same-priority route for channel %s: %v", want.channel, err)
		}
		if priority != 0 || weight != want.weight {
			t.Fatalf("saved route for channel %s = priority %d, weight %d; want priority 0, weight %d", want.channel, priority, weight, want.weight)
		}
	}
	request.ModelID = "pm_" + model.ID
	request.ExpectedUpdatedAt = model.UpdatedAt
	request.Routes = []controlplane.ModelChannelConfiguration{firstRoute, secondRoute}
	request.Routes[0].UpstreamModelID = "updated-image"
	request.Routes[0].Priority = 2
	request.Routes[0].Weight = 7
	request.PublicID = "renamed-image"
	updated, err := manager.SaveModelConfiguration(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM model_revision_routes WHERE model_revision_id=$1`, *updated.ActiveRevisionID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("shared model limits=%d: %v", count, err)
	}
	projection, projectionErr := repo.ListModelRouting(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if projectionErr != nil {
		t.Fatal(projectionErr)
	}
	found := false
	for _, item := range projection {
		if item.Model.ID == model.ID {
			found = len(item.Routes) == 2
		}
	}
	if !found {
		t.Fatal("model routing projection lost concurrency limit")
	}
	if *updated.ActiveRevisionID == originalRevision {
		t.Fatal("configuration edited frozen revision")
	}
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM model_revisions WHERE public_model_id=$1`, model.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("one atomic edit must allocate one revision, got %d err=%v", count, err)
	}
	var originalUpstream string
	if err = f.pool.QueryRow(ctx, `SELECT upstream_model_id FROM model_revision_routes WHERE model_revision_id=$1 AND channel_id=$2`, originalRevision, one.ID).Scan(&originalUpstream); err != nil || originalUpstream != "gpt-image" {
		t.Fatalf("old route changed: %q %v", originalUpstream, err)
	}
	// A real channel edit invalidates the channel snapshot; model-route edits do not.
	if _, err = f.pool.Exec(ctx, `UPDATE channels SET config_version=config_version+1 WHERE id=$1`, two.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = manager.SaveModelConfiguration(ctx, request); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("stale channel: %v", err)
	}
	request.Routes = []controlplane.ModelChannelConfiguration{route(one, "updated-image"), route(two, "gemini-image")}
	if _, err = manager.SaveModelConfiguration(ctx, request); !errors.Is(err, controlplane.ErrPublicModelVersionConflict) {
		t.Fatalf("stale model: %v", err)
	}
	request.ExpectedUpdatedAt = updated.UpdatedAt
	request.Routes = request.Routes[:1]
	updated, err = manager.SaveModelConfiguration(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ListChannelModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, ParentID: two.ID, Limit: 100})
	if err != nil || len(rows) != 1 || rows[0].Model.PublicID != "gemini-image" {
		t.Fatalf("removed channel remains linked: %+v %v", rows, err)
	}
	// A late template-validation error rolls back model, revision, and channels.
	published := publishImageProtocolPlugin(t, f.pool, "managed-model", "1.0.0")
	custom := createChannel("CUSTOM", "custom-json/v1", published.RuntimeRevision)
	bad := controlplane.ModelConfiguration{TenantID: request.TenantID, PublicID: "must-not-exist", Status: "ACTIVE", Routes: []controlplane.ModelChannelConfiguration{route(one, "image"), route(custom, "image")}}
	if _, err = manager.SaveModelConfiguration(ctx, bad); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("invalid template: %v", err)
	}
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM public_models WHERE public_id='must-not-exist'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial creation: %d %v", count, err)
	}
	bad.PublicID = "renamed-image"
	bad.Routes = nil
	if _, err = manager.SaveModelConfiguration(ctx, bad); !errors.Is(err, controlplane.ErrPublicModelConflict) {
		t.Fatalf("duplicate public name: %v", err)
	}
	bad.PublicID = "foreign"
	bad.TenantID = "ten_" + ulid.Make().String()
	bad.Routes = []controlplane.ModelChannelConfiguration{route(one, "image")}
	if _, err = manager.SaveModelConfiguration(ctx, bad); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("tenant isolation: %v", err)
	}
}

func TestPostgresManagedModelStatusDeleteAndNameReuse(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repo, _ := NewOperatorRepository(f.pool)
	manager := channelSelectionIntegrationManager(t, repo)
	models, err := repo.ListPublicModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil || len(models) != 1 {
		t.Fatalf("seed model: %+v %v", models, err)
	}
	model := models[0]
	// Accept real intake work before disabling/deleting the configuration.
	if _, err = f.module.CreateJob(ctx, f.client, integrationCommand("before-delete", "preserve history")); err != nil {
		t.Fatal(err)
	}
	mutation := controlplane.ModelMutation{TenantID: "ten_" + f.tenantID, ModelID: "pm_" + model.ID, ExpectedUpdatedAt: model.UpdatedAt, Status: "DISABLED"}
	disabled, err := manager.ChangeModelStatus(ctx, mutation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.repository.ResolveModelRevision(ctx, f.client, model.PublicID); err == nil {
		t.Fatal("disabled model remains callable")
	}
	mutation.ExpectedUpdatedAt = disabled.UpdatedAt
	mutation.Status = "ACTIVE"
	active, err := manager.ChangeModelStatus(ctx, mutation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.repository.ResolveModelRevision(ctx, f.client, model.PublicID); err != nil {
		t.Fatalf("reenable: %v", err)
	}
	mutation.ExpectedUpdatedAt = active.UpdatedAt
	if err = manager.DeleteManagedModel(ctx, mutation); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repository.ResolveModelRevision(ctx, f.client, model.PublicID); err == nil {
		t.Fatal("deleted model remains callable")
	}
	models, err = repo.ListPublicModels(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil || len(models) != 0 {
		t.Fatalf("deleted model in public list: %+v %v", models, err)
	}
	routing, err := repo.ListModelRouting(ctx, controlplane.ListQuery{TenantID: f.tenantID, Limit: 100})
	if err != nil || len(routing) != 0 {
		t.Fatalf("deleted model in routing list: %+v %v", routing, err)
	}
	var jobs, grants int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE public_model_id=$1 AND model_revision_id=$2`, model.ID, *model.ActiveRevisionID).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("accepted work/history lost: %d %v", jobs, err)
	}
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM client_key_model_grants WHERE public_model_id=$1`, model.ID).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("grant remains: %d %v", grants, err)
	}
	if _, err = manager.ChangeModelStatus(ctx, mutation); !errors.Is(err, controlplane.ErrPublicModelNotFound) {
		t.Fatalf("deleted model can be reenabled: %v", err)
	}
	recreated, err := manager.SaveModelConfiguration(ctx, controlplane.ModelConfiguration{TenantID: mutation.TenantID, PublicID: model.PublicID, Status: "ACTIVE"})
	if err != nil {
		t.Fatal(err)
	}
	if recreated.ID == model.ID {
		t.Fatal("deleted identity resurrected")
	}
	if _, err = f.repository.ResolveModelRevision(ctx, f.client, model.PublicID); err == nil {
		t.Fatal("old grant leaked into recreated model")
	}
}
