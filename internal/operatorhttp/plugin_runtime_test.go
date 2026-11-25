package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type pluginRuntimeReaderFunc func(context.Context, controlplane.PluginRuntimeRequest) (controlplane.PluginRuntimeStatus, error)

func (f pluginRuntimeReaderFunc) PluginRuntime(ctx context.Context, r controlplane.PluginRuntimeRequest) (controlplane.PluginRuntimeStatus, error) {
	return f(ctx, r)
}

const pluginRuntimeURL = "/operator/v1/plugins/runtime?kind=client&plugin_id=images&version=1.0.0"

func TestPluginRuntimeHTTPAuthenticationAndProjection(t *testing.T) {
	calls := 0
	now := time.Now().UTC().Truncate(time.Second)
	active := false
	expected := controlplane.PluginRuntimeStatus{ObservedAt: now, Nodes: []controlplane.PluginRuntimeNode{{ID: strings.Repeat("a", 32), Host: "api-1", Build: "build-one", StartedAt: now, LastSeenAt: now, Liveness: "online", State: "mismatch", Revision: "plugin-one", Checksum: strings.Repeat("b", 64), AcceptsNew: &active}}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginRuntime: pluginRuntimeReaderFunc(func(_ context.Context, r controlplane.PluginRuntimeRequest) (controlplane.PluginRuntimeStatus, error) {
		calls++
		if r != (controlplane.PluginRuntimeRequest{Kind: "client", ID: "images", Version: "1.0.0"}) {
			t.Errorf("request=%+v", r)
		}
		return expected, nil
	})})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, pluginRuntimeURL, nil))
	if response.Code != 401 || calls != 0 {
		t.Fatalf("unauthorized status=%d calls=%d", response.Code, calls)
	}
	response = performAuthorized(handler, http.MethodGet, pluginRuntimeURL, nil)
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	var got controlplane.PluginRuntimeStatus
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Nodes) != 1 || got.Nodes[0].State != "mismatch" || got.Nodes[0].AcceptsNew == nil || *got.Nodes[0].AcceptsNew || got.Nodes[0].Revision != "plugin-one" {
		t.Fatalf("status=%+v", got)
	}
}

func TestPluginRuntimeHTTPErrorsAreSanitized(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{controlplane.ErrInvalidArgument, 400, "invalid_request"}, {controlplane.ErrPluginNotFound, 404, "plugin_not_found"},
		{controlplane.ErrPluginCatalogChanged, 409, "plugin_catalog_changed"}, {controlplane.ErrPluginCatalogUnavailable, 503, "operator_unavailable"},
		{context.DeadlineExceeded, 503, "operator_unavailable"}, {errors.New("SECRET_MARKER database credentials"), 500, "internal_error"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginRuntime: pluginRuntimeReaderFunc(func(context.Context, controlplane.PluginRuntimeRequest) (controlplane.PluginRuntimeStatus, error) {
				return controlplane.PluginRuntimeStatus{}, tc.err
			})})
			response := performAuthorized(handler, http.MethodGet, pluginRuntimeURL, nil)
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) || strings.Contains(response.Body.String(), "SECRET_MARKER") {
				t.Fatalf("response=%d %s", response.Code, response.Body.String())
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	if response := performAuthorized(handler, http.MethodGet, pluginRuntimeURL, nil); response.Code != 503 {
		t.Fatalf("unconfigured=%d", response.Code)
	}
}
