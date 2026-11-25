package operatorhttp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

const clientKeyDeleteTestPath = "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys/ck_01ARZ3NDEKTSV4RRFFQ69G5FB1"

func TestClientKeyDeleteHTTPRetiresKeyWithExpectedVersion(t *testing.T) {
	t.Parallel()
	called := false
	manager := clientKeyWriteManagerStub{delete: func(_ context.Context, request controlplane.ClientKeyDelete) error {
		called = true
		if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.ClientKeyID != "01ARZ3NDEKTSV4RRFFQ69G5FB1" || request.ExpectedVersion != 7 || request.Actor != defaultOperatorActor {
			t.Fatalf("delete request = %+v", request)
		}
		return nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
	response := performAuthorized(handler, http.MethodDelete, clientKeyDeleteTestPath, strings.NewReader(`{"expected_version":7}`))
	if response.Code != http.StatusNoContent || !called || response.Body.Len() != 0 {
		t.Fatalf("response = %d %q, called = %v", response.Code, response.Body.String(), called)
	}
}

func TestClientKeyDeleteHTTPMapsConflictsAndRejectsMalformedIDs(t *testing.T) {
	t.Parallel()
	called := false
	manager := clientKeyWriteManagerStub{delete: func(context.Context, controlplane.ClientKeyDelete) error {
		called = true
		return controlplane.ErrClientKeyVersionConflict
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
	response := performAuthorized(handler, http.MethodDelete, clientKeyDeleteTestPath, strings.NewReader(`{"expected_version":7}`))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"client_key_version_conflict"`) {
		t.Fatalf("version conflict = %d %s", response.Code, response.Body.String())
	}
	called = false
	path := strings.Replace(clientKeyDeleteTestPath, "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", "bad", 1)
	response = performAuthorized(handler, http.MethodDelete, path, strings.NewReader(`{"expected_version":7}`))
	if response.Code != http.StatusBadRequest || called {
		t.Fatalf("invalid ID = %d %s, called = %v", response.Code, response.Body.String(), called)
	}
}

func TestClientKeyDeleteHTTPMapsUnavailableAndNotFound(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		err  error
		want int
	}{{name: "not found", err: controlplane.ErrClientKeyNotFound, want: http.StatusNotFound}, {name: "unavailable", err: controlplane.ErrClientKeyConfigUnavailable, want: http.StatusServiceUnavailable}} {
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{delete: func(context.Context, controlplane.ClientKeyDelete) error { return test.err }}})
			response := performAuthorized(handler, http.MethodDelete, clientKeyDeleteTestPath, strings.NewReader(`{"expected_version":7}`))
			if response.Code != test.want {
				t.Fatalf("response = %d %s, want %d", response.Code, response.Body.String(), test.want)
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodDelete, clientKeyDeleteTestPath, strings.NewReader(`{"expected_version":7}`))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager = %d %s", response.Code, response.Body.String())
	}
}
