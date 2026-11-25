package operatorhttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type modelDiscoveryStub struct {
	discover func(context.Context, controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error)
}

func (s modelDiscoveryStub) DiscoverModels(ctx context.Context, r controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error) {
	return s.discover(ctx, r)
}

func TestModelDiscoveryHTTPUsesSavedIDsAndRedactedInventory(t *testing.T) {
	// Use the canonical Credential prefix from the domain rather than assume
	// a display label is a database identifier.
	credential, err := controlplane.EncodeID("01ARZ3NDEKTSV4RRFFQ69G5FB1", controlplane.IDCredential)
	if err != nil {
		t.Fatal(err)
	}
	manager := modelDiscoveryStub{discover: func(_ context.Context, r controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error) {
		if r.TenantID == testOperatorTenant || r.ChannelID == testOperatorChannel || r.CredentialID == credential {
			t.Fatal("public IDs were not decoded")
		}
		return controlplane.ModelDiscoveryResult{Models: []controlplane.DiscoveredModel{{ID: "image-model", DisplayName: "Image model"}}, Protocol: "OPENAI", CredentialID: r.CredentialID, FetchedAt: time.Now().UTC()}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelDiscovery: manager})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/model-discoveries"
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"credential_id":%q}`, credential)))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"id":"image-model"`) || !strings.Contains(response.Body.String(), `"credential_id":"`+credential+`"`) || !strings.Contains(response.Body.String(), `"object":"list"`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"credential_id":%q,"base_url":"http://127.0.0.1"}`, credential)))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("accepted arbitrary upstream: %d", response.Code)
	}
}

func TestModelDiscoveryHTTPMapsBoundedFailuresWithoutProviderSecrets(t *testing.T) {
	credential, _ := controlplane.EncodeID("01ARZ3NDEKTSV4RRFFQ69G5FB1", controlplane.IDCredential)
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{controlplane.ErrModelDiscoveryUnsupported, 400, "model_discovery_unsupported"},
		{controlplane.ErrModelDiscoveryTarget, 400, "model_discovery_target_denied"},
		{controlplane.ErrCredentialNotFound, 404, "parent_not_found"},
		{controlplane.ErrModelDiscoveryDisabled, 409, "model_discovery_disabled"},
		{fmt.Errorf("%w: secret-upstream-body", controlplane.ErrModelDiscoveryUpstream), 502, "model_discovery_failed"},
		{controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureHTTP, http.StatusUnauthorized), 502, "model_discovery_failed"},
		{errors.New("secret-database-error"), 503, "operator_unavailable"},
	} {
		t.Run(test.code, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelDiscovery: modelDiscoveryStub{discover: func(context.Context, controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error) {
				return controlplane.ModelDiscoveryResult{}, test.err
			}}})
			response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel+"/model-discoveries", strings.NewReader(fmt.Sprintf(`{"credential_id":%q}`, credential)))
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) || strings.Contains(response.Body.String(), "secret-") {
				t.Fatalf("unsafe failure %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestModelDiscoveryHTTPExposesSafeFailureReason(t *testing.T) {
	credential, _ := controlplane.EncodeID("01ARZ3NDEKTSV4RRFFQ69G5FB1", controlplane.IDCredential)
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelDiscovery: modelDiscoveryStub{discover: func(context.Context, controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error) {
		return controlplane.ModelDiscoveryResult{}, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureHTTP, http.StatusUnauthorized)
	}}})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel+"/model-discoveries", strings.NewReader(fmt.Sprintf(`{"credential_id":%q}`, credential)))
	body := response.Body.String()
	if response.Code != http.StatusBadGateway || !strings.Contains(body, "HTTP 401") || strings.Contains(body, "secret") {
		t.Fatalf("response=%d %s", response.Code, body)
	}
}

func TestModelDiscoveryHTTPExplainsFakeIPWithoutProxy(t *testing.T) {
	credential, _ := controlplane.EncodeID("01ARZ3NDEKTSV4RRFFQ69G5FB1", controlplane.IDCredential)
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelDiscovery: modelDiscoveryStub{discover: func(context.Context, controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error) {
		return controlplane.ModelDiscoveryResult{}, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFakeIP, 0)
	}}})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel+"/model-discoveries", strings.NewReader(fmt.Sprintf(`{"credential_id":%q}`, credential)))
	body := response.Body.String()
	if response.Code != http.StatusBadGateway || !strings.Contains(body, "Fake-IP") || !strings.Contains(body, "全局代理") {
		t.Fatalf("response=%d %s", response.Code, body)
	}
}
