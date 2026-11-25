package operatorhttp

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type channelBindingCatalogStub struct {
	catalogStub
	request controlplane.ScopedPageRequest
}

func (stub *channelBindingCatalogStub) ListChannels(_ context.Context, request controlplane.ScopedPageRequest) (controlplane.Page[controlplane.Channel], error) {
	stub.request = request
	return controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{}}, nil
}

func TestChannelHTTPForwardsExactPluginFilter(t *testing.T) {
	t.Parallel()
	catalog := &channelBindingCatalogStub{}
	handler := newTestHandler(t, catalog, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels?adapter_revision="+url.QueryEscape("plugin/example/v1")+"&protocol=CUSTOM&limit=20&after="+testOperatorChannel, nil)
	if response.Code != http.StatusOK || catalog.request.AdapterRevision != "plugin/example/v1" || catalog.request.Protocol != "CUSTOM" || catalog.request.Limit != 20 || catalog.request.After != testOperatorChannel {
		t.Fatalf("filtered Channel response=%d request=%+v body=%s", response.Code, catalog.request, response.Body.String())
	}
}

func TestChannelHTTPPersistsAndProjectsPluginBinding(t *testing.T) {
	t.Parallel()
	now := time.Now()
	manager := providerWriteManagerStub{createChannel: func(_ context.Context, request controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
		if request.AdapterRevision != "plugin/example/v1" || request.Protocol != "CUSTOM" || request.PluginID != "example" || request.PluginVersion != "1.0.0" {
			t.Fatalf("binding request=%+v", request)
		}
		return controlplane.ChannelRecord{
			ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: request.TenantID, Name: request.Name,
			Protocol: request.Protocol, AdapterRevision: request.AdapterRevision, PluginID: request.PluginID, PluginVersion: request.PluginVersion, Status: "ACTIVE",
			ConfigVersion: 1, MaxRemoteOperations: 1, CreatedAt: now, UpdatedAt: now,
		}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels", strings.NewReader(`{"name":"Trusted","protocol":"CUSTOM","adapter_revision":"plugin/example/v1","plugin_id":"example","plugin_version":"1.0.0","max_remote_operations":1}`))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"adapter_revision":"plugin/example/v1"`) || !strings.Contains(response.Body.String(), `"plugin_id":"example"`) || !strings.Contains(response.Body.String(), `"plugin_version":"1.0.0"`) {
		t.Fatalf("bound Channel response=%d %s", response.Code, response.Body.String())
	}
	page := toChannelPage(controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{
		{ID: testOperatorChannel, AdapterRevision: "plugin/example/v1", PluginID: "example", PluginVersion: "1.0.0"},
		{ID: testOperatorChannel},
	}})
	if page.Data[0].AdapterRevision == nil || *page.Data[0].AdapterRevision != "plugin/example/v1" || page.Data[1].AdapterRevision != nil || page.Data[0].PluginId == nil || *page.Data[0].PluginId != "example" || page.Data[0].PluginVersion == nil || *page.Data[0].PluginVersion != "1.0.0" || page.Data[1].PluginId != nil || page.Data[1].PluginVersion != nil {
		t.Fatalf("bound and legacy Channel projections=%+v", page.Data)
	}
}

func TestChannelHTTPForwardsPackageOnlySelectionAndExplicitDetach(t *testing.T) {
	t.Parallel()
	for _, fields := range []struct{ id, version string }{{"example", "2.0.0"}, {"", ""}} {
		manager := providerWriteManagerStub{updateChannel: func(_ context.Context, request controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
			if request.PluginID == nil || request.PluginVersion == nil || *request.PluginID != fields.id || *request.PluginVersion != fields.version || request.AdapterRevision != nil || request.TemplateRevision != nil || request.Protocol != nil {
				t.Fatalf("package-only update: %+v", request)
			}
			now := time.Now()
			return controlplane.ChannelRecord{ID: request.ChannelID, TenantID: request.TenantID, Name: "package channel", Protocol: "OPENAI", AdapterRevision: "openai-images/v1", PluginID: fields.id, PluginVersion: fields.version, Status: "ACTIVE", ConfigVersion: 2, MaxRemoteOperations: 1, CreatedAt: now, UpdatedAt: now}, nil
		}}
		handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
		body := `{"plugin_id":"` + fields.id + `","plugin_version":"` + fields.version + `","expected_version":1}`
		response := performAuthorized(handler, http.MethodPatch, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel, strings.NewReader(body))
		if response.Code != http.StatusOK {
			t.Fatalf("package selection status=%d body=%s", response.Code, response.Body.String())
		}
		if fields.id == "" && (strings.Contains(response.Body.String(), `"plugin_id"`) || strings.Contains(response.Body.String(), `"plugin_version"`)) {
			t.Fatalf("detached package projection: %s", response.Body.String())
		}
	}
}
