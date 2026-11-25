package operatorhttp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type routeWriteManagerStub struct {
	create func(context.Context, controlplane.RouteCreate) (controlplane.RouteRecord, error)
}

func (stub routeWriteManagerStub) CreateRoute(ctx context.Context, request controlplane.RouteCreate) (controlplane.RouteRecord, error) {
	if stub.create == nil {
		return controlplane.RouteRecord{}, nil
	}
	return stub.create(ctx, request)
}

func TestRouteConfigHTTPCreatesRouteCandidate(t *testing.T) {
	t.Parallel()
	createdAt := time.Date(2026, time.September, 7, 1, 2, 3, 0, time.UTC)
	manager := routeWriteManagerStub{create: func(_ context.Context, request controlplane.RouteCreate) (controlplane.RouteRecord, error) {
		if request.TenantID == "" || request.ModelRevisionID == "" || request.ChannelID == "" || request.Priority != 2 || request.Weight != 3 || request.Status != "ACTIVE" || request.TemplateRevision != "" {
			t.Fatalf("Route request = %+v", request)
		}
		return controlplane.RouteRecord{TenantID: request.TenantID, ModelRevisionID: request.ModelRevisionID, ChannelID: request.ChannelID, Priority: request.Priority, Weight: request.Weight, UpstreamModelID: request.UpstreamModelID, AdapterRevision: request.AdapterRevision, Status: request.Status, CreatedAt: createdAt}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{RouteConfigManager: manager})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/model-revisions/" + testOperatorRevision + "/routes"
	body := `{"channel_id":"chn_01ARZ3NDEKTSV4RRFFQ69G5FB0","priority":2,"weight":3,"upstream_model_id":"gpt-image-1","adapter_revision":"openai-images/v1"}`
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"channel_id":"chn_01ARZ3NDEKTSV4RRFFQ69G5FB0"`) || !strings.Contains(response.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("Route response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestRouteConfigHTTPMapsErrorsAndMissingManager(t *testing.T) {
	t.Parallel()
	path := "/operator/v1/tenants/" + testOperatorTenant + "/model-revisions/" + testOperatorRevision + "/routes"
	body := `{"channel_id":"chn_01ARZ3NDEKTSV4RRFFQ69G5FB0","priority":0,"weight":1,"upstream_model_id":"model","adapter_revision":"adapter"}`
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, status: http.StatusBadRequest, code: "invalid_request"},
		{name: "parent missing", err: controlplane.ErrModelRevisionNotFound, status: http.StatusNotFound, code: "parent_not_found"},
		{name: "channel missing", err: controlplane.ErrChannelNotFound, status: http.StatusNotFound, code: "parent_not_found"},
		{name: "conflict", err: controlplane.ErrRouteConflict, status: http.StatusConflict, code: "configuration_conflict"},
		{name: "unavailable", err: controlplane.ErrRouteConfigUnavailable, status: http.StatusServiceUnavailable, code: "operator_unavailable"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{RouteConfigManager: routeWriteManagerStub{create: func(context.Context, controlplane.RouteCreate) (controlplane.RouteRecord, error) {
				return controlplane.RouteRecord{}, test.err
			}}})
			response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
			if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestRouteConfigHTTPRejectsMalformedIDsBeforeManager(t *testing.T) {
	t.Parallel()
	called := false
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{RouteConfigManager: routeWriteManagerStub{create: func(context.Context, controlplane.RouteCreate) (controlplane.RouteRecord, error) {
		called = true
		return controlplane.RouteRecord{}, errors.New("should not be called")
	}}})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/model-revisions/not-a-revision/routes"
	body := `{"channel_id":"chn_01ARZ3NDEKTSV4RRFFQ69G5FB0","priority":0,"weight":1,"upstream_model_id":"model","adapter_revision":"adapter"}`
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) || called {
		t.Fatalf("malformed ID response = %d body = %s called=%t", response.Code, response.Body.String(), called)
	}
}

var _ RouteConfigManager = routeWriteManagerStub{}
