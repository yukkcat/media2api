package operatorhttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type sourceManagerStub struct {
	calls                      int
	id, pluginID, version, url string
	expected                   int64
	err                        error
}

func (s *sourceManagerStub) item() controlplane.PluginSource {
	return controlplane.PluginSource{ID: strings.Repeat("a", 64), Name: "Test", URL: "https://raw.githubusercontent.com/o/r/main/index.json", SHA256: strings.Repeat("b", 64), Version: 9007199254740993, CheckedAt: time.Now().UTC()}
}
func (s *sourceManagerStub) List(context.Context) ([]controlplane.PluginSource, error) {
	s.calls++
	return []controlplane.PluginSource{s.item()}, s.err
}
func (s *sourceManagerStub) Add(_ context.Context, url string) (controlplane.PluginSource, error) {
	s.calls++
	s.url = url
	return s.item(), s.err
}
func (s *sourceManagerStub) Check(_ context.Context, id string, expected int64) (controlplane.PluginSource, error) {
	s.calls++
	s.id = id
	s.expected = expected
	return s.item(), s.err
}
func (s *sourceManagerStub) Import(_ context.Context, id, pluginID, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	s.calls++
	s.id = id
	s.pluginID = pluginID
	s.version = version
	s.expected = expected
	return controlplane.ProtocolPlugin{ID: pluginID, Version: version, Status: "DRAFT"}, s.err
}
func (s *sourceManagerStub) Install(_ context.Context, id, pluginID, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	s.calls++
	s.id = id
	s.pluginID = pluginID
	s.version = version
	s.expected = expected
	return controlplane.ProtocolPlugin{ID: pluginID, Version: version, Status: "PUBLISHED"}, s.err
}

func TestPluginSourceHTTPAuthAndExactSnapshot(t *testing.T) {
	base := "/operator/v1/plugin-sources"
	path := base + "/" + strings.Repeat("a", 64)
	for _, test := range []struct{ method, path, body string }{
		{http.MethodGet, base, ""},
		{http.MethodPost, base, `{"url":"https://github.com/o/r/blob/main/index.json"}`},
		{http.MethodPost, path + "/check", `{"expected_version":9007199254740993}`},
		{http.MethodPost, path + "/imports", `{"plugin_id":"my-images","version":"1.0.0","expected_source_version":9007199254740993}`},
		{http.MethodPost, path + "/install", `{"plugin_id":"my-images","version":"1.0.0","expected_source_version":9007199254740993}`},
	} {
		t.Run(test.method+test.path, func(t *testing.T) {
			s := &sourceManagerStub{}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginSources: s})
			r := httptest.NewRecorder()
			handler.ServeHTTP(r, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
			if r.Code != 401 || s.calls != 0 {
				t.Fatalf("unauthorized: %d calls=%d", r.Code, s.calls)
			}
			r = performAuthorized(handler, test.method, test.path, strings.NewReader(test.body))
			if r.Code != 200 || s.calls != 1 || r.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("response=%d %s", r.Code, r.Body.String())
			}
			if strings.HasSuffix(test.path, "/check") || strings.HasSuffix(test.path, "/imports") || strings.HasSuffix(test.path, "/install") {
				if s.id != strings.Repeat("a", 64) || s.expected != 9007199254740993 {
					t.Fatalf("lost exact CAS: %+v", s)
				}
			}
			if (strings.HasSuffix(test.path, "/imports") || strings.HasSuffix(test.path, "/install")) && (s.pluginID != "my-images" || s.version != "1.0.0") {
				t.Fatalf("lost plugin identity: %+v", s)
			}
		})
	}
}

func TestPluginSourceHTTPRejectsInvalidCommandsAndSanitizesErrors(t *testing.T) {
	base := "/operator/v1/plugin-sources"
	path := base + "/" + strings.Repeat("a", 64)
	s := &sourceManagerStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginSources: s})
	for _, test := range []struct{ path, body string }{
		{base, `{}`}, {base, `{"url":"https://github.com/o/r/blob/main/index.json","execute":true}`},
		{path + "/check", `{"expected_version":0}`}, {base + "/bad/check", `{"expected_version":1}`},
		{path + "/imports", `{"plugin_id":"my-images","version":"1.0.0"}`},
		{path + "/imports", `{"plugin_id":"UPPER","version":"1.0.0","expected_source_version":1}`},
		{path + "/install", `{"plugin_id":"my-images","version":"1.0.0"}`},
		{path + "/install", `{"plugin_id":"UPPER","version":"1.0.0","expected_source_version":1}`},
	} {
		r := performAuthorized(handler, http.MethodPost, test.path, strings.NewReader(test.body))
		if r.Code != 400 {
			t.Fatalf("invalid request=%d %s", r.Code, r.Body.String())
		}
	}
	if s.calls != 0 {
		t.Fatal("invalid command reached manager")
	}
	for _, test := range []struct {
		err    error
		status int
	}{
		{controlplane.ErrInvalidArgument, 400}, {controlplane.ErrTemplateVersionConflict, 409}, {controlplane.ErrTemplateStateConflict, 409}, {controlplane.ErrTemplateNotFound, 404},
		{fmt.Errorf("%w: SECRET_MARKER", controlplane.ErrPluginReleaseUnavailable), 502}, {errors.New("SECRET_MARKER database"), 500},
	} {
		s.err = test.err
		r := performAuthorized(handler, http.MethodPost, path+"/check", strings.NewReader(`{"expected_version":1}`))
		if r.Code != test.status || strings.Contains(r.Body.String(), "SECRET_MARKER") {
			t.Fatalf("error=%d %s", r.Code, r.Body.String())
		}
	}
	handler = newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	r := performAuthorized(handler, http.MethodGet, base, nil)
	if r.Code != 503 {
		t.Fatalf("unavailable: %d", r.Code)
	}
}
