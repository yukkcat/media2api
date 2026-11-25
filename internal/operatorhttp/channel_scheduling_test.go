package operatorhttp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestChannelSchedulingHTTPFieldsAreForwarded(t *testing.T) {
	manager := providerWriteManagerStub{createChannel: func(_ context.Context, request controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
		if request.Priority != 2 || request.Weight != 5 {
			t.Fatalf("scheduling defaults were not forwarded: %+v", request)
		}
		return controlplane.ChannelRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: request.TenantID, Name: request.Name, Protocol: request.Protocol, Status: "ACTIVE", ConfigVersion: 1, Priority: request.Priority, Weight: request.Weight, MaxRemoteOperations: request.MaxRemoteOperations}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels", strings.NewReader(`{"name":"channel","protocol":"FAKE","priority":2,"weight":5,"max_remote_operations":32}`))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"priority":2`) || !strings.Contains(response.Body.String(), `"weight":5`) {
		t.Fatalf("scheduling response=%d %s", response.Code, response.Body.String())
	}
}
