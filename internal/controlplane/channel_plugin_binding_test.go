package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestChannelBindingRequiresPublishedRegisteredProvider(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		lifecycle publicplugin.Lifecycle
		protocol  string
		adapter   string
		wantError bool
	}{
		{"published", publicplugin.LifecyclePublished, "OPENAI", "openai-images-v1", false},
		{"draft", publicplugin.LifecycleDraft, "OPENAI", "openai-images-v1", true},
		{"retired", publicplugin.LifecycleRetired, "OPENAI", "openai-images-v1", true},
		{"different protocol", publicplugin.LifecyclePublished, "GEMINI", "openai-images-v1", true},
		{"unregistered", publicplugin.LifecyclePublished, "OPENAI", "missing/v1", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			descriptor := catalogTestDescriptor("provider", "openai-images", "v1")
			descriptor.Manifest.Lifecycle = test.lifecycle
			catalog, err := NewPluginCatalog([]PluginDescriptor{descriptor})
			if err != nil {
				t.Fatal(err)
			}
			store := &providerConfigStoreStub{}
			ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
			manager, err := NewProviderConfigManager(store, ids, nil, "v1", catalog)
			if err != nil {
				t.Fatal(err)
			}
			_, err = manager.CreateChannel(context.Background(), ChannelCreate{
				TenantID: testProviderConfigTenantRaw, Name: "Bound provider", Protocol: test.protocol,
				AdapterRevision: test.adapter, MaxRemoteOperations: 1,
			})
			if test.wantError {
				if !errors.Is(err, ErrInvalidArgument) || store.channelCalls != 0 || len(ids.calls) != 0 {
					t.Fatalf("invalid binding reached persistence: err=%v calls=%d ids=%v", err, store.channelCalls, ids.calls)
				}
			} else if err != nil || store.channelCalls != 1 || store.channelRequest.AdapterRevision != test.adapter {
				t.Fatalf("binding was not persisted: err=%v request=%+v", err, store.channelRequest)
			}
		})
	}
}

func TestChannelBindingSupportsFullTrustedRevisionAndLegacyRequests(t *testing.T) {
	t.Parallel()
	adapter := "plugin/" + strings.Repeat("a", 128) + "/" + strings.Repeat("b", 120)
	descriptor := catalogTestDescriptor("provider", "trusted", "v1")
	descriptor.Origin = "trusted"
	descriptor.ProviderBinding = &PluginProviderBinding{Protocol: "CUSTOM", AdapterRevision: adapter}
	catalog, err := NewPluginCatalog([]PluginDescriptor{descriptor})
	if err != nil {
		t.Fatal(err)
	}
	store := &providerConfigStoreStub{}
	manager, err := NewProviderConfigManager(store, &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}, nil, "v1", catalog)
	if err != nil {
		t.Fatal(err)
	}
	request := ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "Trusted", Protocol: "CUSTOM", AdapterRevision: adapter, MaxRemoteOperations: 1}
	if _, err := manager.CreateChannel(context.Background(), request); err != nil || store.channelRequest.AdapterRevision != adapter {
		t.Fatalf("256-byte trusted revision: error=%v request=%+v", err, store.channelRequest)
	}
	route := validRouteCreate()
	route.AdapterRevision = adapter
	if _, err := normalizeRouteCreate(route); err != nil {
		t.Fatalf("256-byte trusted route revision: %v", err)
	}
	manager.plugins = nil
	if _, err := manager.CreateChannel(context.Background(), request); !errors.Is(err, ErrProviderConfigUnavailable) {
		t.Fatalf("binding without catalog error=%v", err)
	}
	request.AdapterRevision = ""
	if _, err := manager.CreateChannel(context.Background(), request); err != nil {
		t.Fatalf("legacy unbound request: %v", err)
	}
}

func TestChannelBindingUpdateRequiresCompatiblePublishedProvider(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		lifecycle publicplugin.Lifecycle
		protocol  string
		adapter   string
		wantError bool
	}{
		{"published", publicplugin.LifecyclePublished, "OPENAI", " openai-images-v1 ", false},
		{"draft", publicplugin.LifecycleDraft, "OPENAI", "openai-images-v1", true},
		{"retired", publicplugin.LifecycleRetired, "OPENAI", "openai-images-v1", true},
		{"different protocol", publicplugin.LifecyclePublished, "GEMINI", "openai-images-v1", true},
		{"unregistered", publicplugin.LifecyclePublished, "OPENAI", "missing/v1", true},
		{"empty", publicplugin.LifecyclePublished, "OPENAI", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			descriptor := catalogTestDescriptor("provider", "openai-images", "v1")
			descriptor.Manifest.Lifecycle = test.lifecycle
			catalog, err := NewPluginCatalog([]PluginDescriptor{descriptor})
			if err != nil {
				t.Fatal(err)
			}
			store := &providerConfigStoreStub{channelResult: ChannelRecord{Protocol: test.protocol}}
			manager := &ProviderConfigManager{store: store, plugins: catalog}
			_, err = manager.UpdateChannel(context.Background(), ChannelConfigUpdate{
				TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw,
				AdapterRevision: &test.adapter, ExpectedVersion: 1, Actor: "operator",
			})
			if test.wantError {
				if !errors.Is(err, ErrInvalidArgument) || store.channelConfigCalls != 0 {
					t.Fatalf("invalid update persisted: err=%v writes=%d", err, store.channelConfigCalls)
				}
			} else if err != nil || store.channelConfigCalls != 1 || *store.channelConfigRequest.AdapterRevision != "openai-images-v1" {
				t.Fatalf("valid update: err=%v request=%+v", err, store.channelConfigRequest)
			}
		})
	}
}

func TestChannelBindingUpdateRequiresCatalogOnlyForAdapterEdits(t *testing.T) {
	t.Parallel()
	store := &providerConfigStoreStub{channelResult: ChannelRecord{Protocol: "OPENAI"}}
	manager := &ProviderConfigManager{store: store}
	adapter, name := "openai-images-v1", "renamed"
	request := ChannelConfigUpdate{
		TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw,
		AdapterRevision: &adapter, ExpectedVersion: 1, Actor: "operator",
	}
	if _, err := manager.UpdateChannel(context.Background(), request); !errors.Is(err, ErrProviderConfigUnavailable) || store.channelConfigCalls != 0 {
		t.Fatalf("update without catalog: err=%v writes=%d", err, store.channelConfigCalls)
	}
	request.AdapterRevision, request.Name = nil, &name
	if _, err := manager.UpdateChannel(context.Background(), request); err != nil || store.channelConfigCalls != 1 {
		t.Fatalf("metadata edit without catalog: err=%v writes=%d", err, store.channelConfigCalls)
	}
}

func TestChannelCatalogForwardsBindingFilterAndPreservesPagination(t *testing.T) {
	t.Parallel()
	catalog, err := NewCatalog(catalogRepositoryStub{listChannels: func(_ context.Context, query ListQuery) ([]ChannelRecord, error) {
		if query.AdapterRevision != "plugin/example/v1" || query.Protocol != "CUSTOM" || query.Limit != 2 || query.AfterID != testFirstResourceULID {
			t.Fatalf("Channel query = %+v", query)
		}
		return []ChannelRecord{
			{ID: testNextResourceULID, TenantID: testTenantULID, Protocol: "CUSTOM", AdapterRevision: query.AdapterRevision},
			{ID: testExtraResourceULID, TenantID: testTenantULID, Protocol: "CUSTOM", AdapterRevision: query.AdapterRevision},
		}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListChannels(context.Background(), ScopedPageRequest{
		TenantID: "ten_" + testTenantULID, After: "chn_" + testFirstResourceULID, Limit: 1,
		AdapterRevision: "plugin/example/v1", Protocol: "CUSTOM",
	})
	if err != nil || len(page.Data) != 1 || page.Data[0].AdapterRevision != "plugin/example/v1" || page.NextAfter != "chn_"+testNextResourceULID {
		t.Fatalf("filtered Channel page=%+v err=%v", page, err)
	}
}

func TestChannelPackageIdentityRequiresAnExactPairedVersion(t *testing.T) {
	t.Parallel()
	for _, fields := range []struct{ id, version string }{
		{"studio-images", ""}, {"", "1.0.0"}, {"Studio Images", "1.0.0"},
		{"studio-images", "latest"}, {"studio-images", "1.0.0-01"},
	} {
		store := &providerConfigStoreStub{}
		ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
		manager, err := NewProviderConfigManager(store, ids, nil, "v1")
		if err != nil {
			t.Fatal(err)
		}
		_, err = manager.CreateChannel(t.Context(), ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "Package channel", Protocol: "OPENAI", PluginID: fields.id, PluginVersion: fields.version})
		if !errors.Is(err, ErrInvalidArgument) || store.channelCalls != 0 || len(ids.calls) != 0 {
			t.Fatalf("invalid package reached persistence: fields=%+v err=%v writes=%d ids=%v", fields, err, store.channelCalls, ids.calls)
		}
	}
	created, err := normalizeChannelCreate(ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "Package channel", Protocol: "OPENAI", PluginID: " studio-images ", PluginVersion: " 1.0.0 "})
	if err != nil || created.PluginID != "studio-images" || created.PluginVersion != "1.0.0" {
		t.Fatalf("exact create package: %+v err=%v", created, err)
	}
}

func TestChannelPackageUpdateRequiresBothFieldsAndAllowsExplicitDetach(t *testing.T) {
	t.Parallel()
	id, version, empty := " studio-images ", " 1.0.0 ", ""
	base := ChannelConfigUpdate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, ExpectedVersion: 1, Actor: "operator"}
	for _, request := range []ChannelConfigUpdate{
		func() ChannelConfigUpdate { r := base; r.PluginID = &id; return r }(),
		func() ChannelConfigUpdate { r := base; r.PluginVersion = &version; return r }(),
		func() ChannelConfigUpdate { r := base; r.PluginID = &id; r.PluginVersion = &empty; return r }(),
	} {
		if _, err := normalizeChannelConfigUpdate(request); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("partial package update: %+v err=%v", request, err)
		}
	}
	store := &providerConfigStoreStub{channelResult: ChannelRecord{Protocol: "OPENAI"}}
	manager := &ProviderConfigManager{store: store}
	base.PluginID, base.PluginVersion = &id, &version
	if _, err := manager.UpdateChannel(t.Context(), base); err != nil || store.channelConfigCalls != 1 || *store.channelConfigRequest.PluginID != "studio-images" || *store.channelConfigRequest.PluginVersion != "1.0.0" {
		t.Fatalf("package-only update: %+v err=%v", store.channelConfigRequest, err)
	}
	base.PluginID, base.PluginVersion = &empty, &empty
	if normalized, err := normalizeChannelConfigUpdate(base); err != nil || normalized.PluginID == nil || normalized.PluginVersion == nil || *normalized.PluginID != "" || *normalized.PluginVersion != "" {
		t.Fatalf("explicit package detach: %+v err=%v", normalized, err)
	}
}
