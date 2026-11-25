package operatorhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type releaseReaderFunc func(context.Context, controlplane.PluginReleaseRequest) (controlplane.PluginReleasePreview, error)

func (f releaseReaderFunc) Preview(ctx context.Context, r controlplane.PluginReleaseRequest) (controlplane.PluginReleasePreview, error) {
	return f(ctx, r)
}
func TestPluginReleasePreviewHTTP(t *testing.T) {
	const path = "/operator/v1/protocol-plugins/preview"
	const payload = `{"url":"https://github.com/o/r/blob/main/plugin.json"}`
	calls := 0
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginReleases: releaseReaderFunc(func(_ context.Context, r controlplane.PluginReleaseRequest) (controlplane.PluginReleasePreview, error) {
		calls++
		if r.URL != "https://github.com/o/r/blob/main/plugin.json" {
			t.Errorf("request=%+v", r)
		}
		return controlplane.PluginReleasePreview{SourceURL: r.URL, SHA256: strings.Repeat("a", 64), Plugin: controlplane.ProtocolPluginInput{ID: "my-images", Name: "My Images", Author: "test", Version: "1.0.0", ClientDocumentation: directionDocumentation("Platform preview"), ProviderDocumentation: directionDocumentation("Channel preview"), ClientDefinition: []byte(`{"revision":"test"}`), ProviderDefinition: []byte(`{"revision":"test"}`)}}, nil
	})})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload)))
	if response.Code != 401 || calls != 0 {
		t.Fatalf("unauthorized=%d calls=%d", response.Code, calls)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(payload))
	if response.Code != 200 || calls != 1 || response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Body.String(), `"id":"my-images"`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	for _, expected := range []string{"client_documentation", "provider_documentation", "Platform preview", "Channel preview"} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Fatalf("preview lost %s: %s", expected, response.Body.String())
		}
	}
	// No manager is installed: preview cannot save, publish, or rebind channels.
	for _, tc := range []struct {
		err    error
		status int
	}{{controlplane.ErrInvalidArgument, 400}, {errors.New("SECRET_MARKER network credentials"), 502}, {context.DeadlineExceeded, 502}} {
		h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginReleases: releaseReaderFunc(func(context.Context, controlplane.PluginReleaseRequest) (controlplane.PluginReleasePreview, error) {
			return controlplane.PluginReleasePreview{}, tc.err
		})})
		res := performAuthorized(h, http.MethodPost, path, strings.NewReader(payload))
		if res.Code != tc.status || strings.Contains(res.Body.String(), "SECRET_MARKER") {
			t.Fatalf("response=%d %s", res.Code, res.Body.String())
		}
	}
	h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	if res := performAuthorized(h, http.MethodPost, path, strings.NewReader(payload)); res.Code != 503 {
		t.Fatalf("unconfigured=%d", res.Code)
	}
}
