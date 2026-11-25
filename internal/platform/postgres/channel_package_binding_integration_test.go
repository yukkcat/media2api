package postgres

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	bundledplugins "github.com/yukkcat/media2api/plugins"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestPostgresChannelPackageBindingRequiresExactPublishedTemplate(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	first := publishImageProtocolPlugin(t, fixture.pool, "studio-package", "1.0.0")
	second := publishImageProtocolPlugin(t, fixture.pool, first.ID, "1.1.0")
	pluginRepository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	pluginManager, err := controlplane.NewProtocolPluginManager(pluginRepository)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := pluginManager.SaveDraft(ctx, controlplane.ProtocolPluginInput{
		ID: first.ID, Name: first.Name, Author: first.Author, Version: "1.2.0",
		ClientDefinition: imageTemplateExample(t, "client"), ProviderDefinition: imageTemplateExample(t, "provider"),
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	request := controlplane.ChannelCreate{
		TenantID: fixture.tenantID, Name: "exact package", Protocol: "CUSTOM", AdapterRevision: "custom-json/v1",
		TemplateRevision: first.RuntimeRevision, PluginID: first.ID, PluginVersion: first.Version,
		Status: "ACTIVE", MaxRemoteOperations: 1, Weight: 1,
	}
	channel, err := repository.CreateChannel(ctx, request, ulid.Make().String())
	if err != nil || channel.PluginID != first.ID || channel.PluginVersion != first.Version || channel.TemplateRevision != first.RuntimeRevision {
		t.Fatalf("exact package create: %+v err=%v", channel, err)
	}
	for _, invalid := range []struct{ id, version, protocol, adapter, revision string }{
		{first.ID, second.Version, request.Protocol, request.AdapterRevision, first.RuntimeRevision},
		{first.ID, draft.Version, request.Protocol, request.AdapterRevision, draft.RuntimeRevision},
		{"missing-package", first.Version, request.Protocol, request.AdapterRevision, first.RuntimeRevision},
		{first.ID, first.Version, "OPENAI", "openai-images/v1", ""},
	} {
		copy := request
		copy.Name = ulid.Make().String()
		copy.PluginID, copy.PluginVersion, copy.Protocol, copy.AdapterRevision, copy.TemplateRevision = invalid.id, invalid.version, invalid.protocol, invalid.adapter, invalid.revision
		if _, err := repository.CreateChannel(ctx, copy, ulid.Make().String()); !errors.Is(err, controlplane.ErrInvalidArgument) {
			t.Fatalf("invalid exact package accepted: %+v err=%v", invalid, err)
		}
	}
	updated, err := repository.UpdateChannelStatus(ctx, controlplane.ChannelStatusUpdate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, Status: "DISABLED", ExpectedVersion: 1, Actor: "package-test",
	})
	if err != nil || updated.PluginID != first.ID || updated.PluginVersion != first.Version || updated.TemplateRevision != first.RuntimeRevision {
		t.Fatalf("status projection lost exact package: %+v err=%v", updated, err)
	}
	channels, err := repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, AdapterRevision: "custom-json/v1", Protocol: "CUSTOM", Limit: 100})
	if err != nil || len(channels) != 1 || channels[0].PluginID != first.ID || channels[0].PluginVersion != first.Version {
		t.Fatalf("list projection lost exact package: %+v err=%v", channels, err)
	}
	update := controlplane.ChannelConfigUpdate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, ExpectedVersion: 2, Actor: "package-test",
		PluginID: &second.ID, PluginVersion: &second.Version,
	}
	if _, err := repository.UpdateChannel(ctx, update); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("package-only update bypassed exact template revision: %v", err)
	}
	update.TemplateRevision = &second.RuntimeRevision
	updated, err = repository.UpdateChannel(ctx, update)
	if err != nil || updated.ConfigVersion != 3 || updated.PluginVersion != second.Version || updated.TemplateRevision != second.RuntimeRevision {
		t.Fatalf("exact template package upgrade: %+v err=%v", updated, err)
	}
}

func TestPostgresChannelCodePackageSelectionPreservesExecutorAndModelRevisions(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	family := &publicplugin.ProtocolFamily{ID: "media2api/studio-images", Name: "Studio Images", Author: "Media2API", Category: publicplugin.ProtocolFamilyOfficial}
	var descriptors []controlplane.PluginDescriptor
	for _, kind := range []publicplugin.PluginKind{publicplugin.PluginKindClient, publicplugin.PluginKindProvider} {
		descriptor := controlplane.PluginDescriptor{Manifest: publicplugin.Manifest{
			Key:        publicplugin.PluginKey{Kind: kind, ID: "studio-images", Version: "1.0.0"},
			APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1,
			Name: family.Name, ProtocolFamily: family, Lifecycle: publicplugin.LifecyclePublished,
		}, Origin: "builtin"}
		if kind == publicplugin.PluginKindProvider {
			descriptor.ProviderBinding = &controlplane.PluginProviderBinding{Protocol: "OPENAI", AdapterRevision: "studio-images/v1"}
		}
		descriptors = append(descriptors, descriptor)
	}
	catalog, err := controlplane.NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	pluginRepository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	pluginManager, err := controlplane.NewProtocolPluginManager(pluginRepository)
	if err != nil {
		t.Fatal(err)
	}
	pluginManager.WithPluginCatalog(catalog)
	publish := func(version string) controlplane.ProtocolPlugin {
		t.Helper()
		definition := json.RawMessage(`{"executor":{"id":"studio-images","version":"1.0.0"}}`)
		draft, err := pluginManager.SaveDraft(ctx, controlplane.ProtocolPluginInput{
			ID: "studio-images", Name: family.Name, Author: family.Author, Version: version,
			ClientDefinition: definition, ProviderDefinition: definition,
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		published, err := pluginManager.Publish(ctx, draft.ID, draft.Version, draft.DraftVersion)
		if err != nil {
			t.Fatal(err)
		}
		return published
	}
	first, second := publish("2.0.0"), publish("2.1.0")
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewProviderConfigManager(repository, idgen.NewULIDGenerator(nil), nil, "v1", catalog)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := manager.CreateChannel(ctx, controlplane.ChannelCreate{
		TenantID: fixture.tenantID, Name: "code package", Protocol: "OPENAI", AdapterRevision: "studio-images/v1",
		PluginID: first.ID, PluginVersion: first.Version, MaxRemoteOperations: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var revisionID string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&revisionID); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateRoute(ctx, controlplane.RouteCreate{
		TenantID: fixture.tenantID, ModelRevisionID: revisionID, ChannelID: channel.ID,
		UpstreamModelID: "studio-image", AdapterRevision: channel.AdapterRevision, Weight: 1, Status: "ACTIVE",
	}); err != nil {
		t.Fatal(err)
	}
	readModelState := func() string {
		t.Helper()
		var value string
		if err := fixture.pool.QueryRow(ctx, `SELECT json_build_object(
			'models', (SELECT json_agg(m ORDER BY m.id) FROM public_models m WHERE m.tenant_id=$1),
			'revisions', (SELECT json_agg(r ORDER BY r.id) FROM model_revisions r WHERE r.tenant_id=$1),
			'routes', (SELECT json_agg(r ORDER BY r.model_revision_id,r.channel_id) FROM model_revision_routes r WHERE r.tenant_id=$1),
			'jobs', (SELECT json_agg(j ORDER BY j.id) FROM jobs j WHERE j.tenant_id=$1))::text`, fixture.tenantID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := readModelState()
	update := controlplane.ChannelConfigUpdate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, ExpectedVersion: 1, Actor: "package-test",
		PluginID: &second.ID, PluginVersion: &second.Version,
	}
	if _, err := repository.UpdateChannel(ctx, update); !errors.Is(err, controlplane.ErrPluginExecutorUnavailable) {
		t.Fatalf("code package update without installed executor evidence: %v", err)
	}
	updated, err := manager.UpdateChannel(ctx, update)
	if err != nil || updated.ConfigVersion != 2 || updated.PluginVersion != second.Version || updated.Protocol != channel.Protocol || updated.AdapterRevision != channel.AdapterRevision || updated.TemplateRevision != "" {
		t.Fatalf("code package-only upgrade: %+v err=%v", updated, err)
	}
	if after := readModelState(); after != before {
		t.Fatal("package-only upgrade rewrote model routes, revisions, or accepted jobs")
	}
	retired, err := pluginManager.Retire(ctx, second.ID, second.Version, second.DraftVersion)
	if err != nil || retired.Status != "RETIRED" {
		t.Fatalf("retire package: %+v err=%v", retired, err)
	}
	name := "renamed code channel"
	if _, err := manager.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, ExpectedVersion: 2, Actor: "package-test", Name: &name,
	}); err != nil {
		t.Fatalf("retired selected package blocked unrelated metadata: %v", err)
	}
	update.ExpectedVersion = 3
	if _, err := manager.UpdateChannel(ctx, update); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("retired package was newly selectable: %v", err)
	}
	empty := ""
	update.PluginID, update.PluginVersion = &empty, &empty
	updated, err = manager.UpdateChannel(ctx, update)
	if err != nil || updated.PluginID != "" || updated.PluginVersion != "" || updated.AdapterRevision != channel.AdapterRevision {
		t.Fatalf("explicit package detach changed executor: %+v err=%v", updated, err)
	}
	if after := readModelState(); after != before {
		t.Fatal("package detach rewrote model state")
	}
}

func TestPostgresChannelOfficialBaselinePackagesBindWithDirectionalDocumentation(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := t.Context()
	files, err := bundledplugins.Releases()
	if err != nil {
		t.Fatal(err)
	}
	var inputs []controlplane.ProtocolPluginInput
	var descriptors []controlplane.PluginDescriptor
	providers := providerbuiltin.DefaultCatalog().CodePluginDescriptors()
	bindings := map[string]controlplane.PluginProviderBinding{}
	for _, raw := range files {
		input, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			t.Fatal(err)
		}
		if input.ClientDocumentation == nil || input.ProviderDocumentation == nil {
			t.Fatalf("baseline package has no real directional documentation: %s", input.ID)
		}
		var clientRef, providerRef struct {
			Executor controlplane.ExecutorReference `json:"executor"`
		}
		if err := json.Unmarshal(input.ClientDefinition, &clientRef); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(input.ProviderDefinition, &providerRef); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, installed := range providers {
			if installed.Manifest.Key.ID != providerRef.Executor.ID || installed.Manifest.Key.Version != providerRef.Executor.Version {
				continue
			}
			binding := controlplane.PluginProviderBinding{Protocol: installed.Protocol, AdapterRevision: installed.AdapterRevision}
			bindings[input.ID] = binding
			descriptors = append(descriptors, controlplane.PluginDescriptor{Manifest: installed.Manifest, Origin: installed.Origin, ProviderBinding: &binding})
			client := publicplugin.CloneManifest(installed.Manifest)
			client.Key = publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: clientRef.Executor.ID, Version: clientRef.Executor.Version}
			client.Documentation = input.ClientDocumentation
			descriptors = append(descriptors, controlplane.PluginDescriptor{Manifest: client, Origin: installed.Origin})
			found = true
			break
		}
		if !found {
			t.Fatalf("baseline provider executor is not installed: %s", input.ID)
		}
		inputs = append(inputs, input)
	}
	catalog, err := controlplane.NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	pluginRepository, err := NewProtocolPluginRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := pluginRepository.EnsureBundledProtocolPlugins(ctx, inputs); err != nil {
		t.Fatal(err)
	}
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewProviderConfigManager(repository, idgen.NewULIDGenerator(nil), nil, "v1", catalog)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range inputs {
		binding := bindings[input.ID]
		channel, err := manager.CreateChannel(ctx, controlplane.ChannelCreate{
			TenantID: fixture.tenantID, Name: input.Name, Protocol: binding.Protocol, AdapterRevision: binding.AdapterRevision,
			PluginID: input.ID, PluginVersion: input.Version, MaxRemoteOperations: 1,
		})
		if err != nil || channel.PluginID != input.ID || channel.PluginVersion != input.Version || channel.TemplateRevision != "" {
			t.Fatalf("official baseline binding %s@%s: %+v err=%v", input.ID, input.Version, channel, err)
		}
	}
}
