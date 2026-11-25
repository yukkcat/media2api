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
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type protocolPluginManagerStub struct {
	item        controlplane.ProtocolPlugin
	err         error
	calls       int
	input       controlplane.ProtocolPluginInput
	id, version string
	expected    int64
}

func (s *protocolPluginManagerStub) List(context.Context) ([]controlplane.ProtocolPlugin, error) {
	s.calls++
	return []controlplane.ProtocolPlugin{s.item}, s.err
}
func (s *protocolPluginManagerStub) SaveDraft(_ context.Context, input controlplane.ProtocolPluginInput, expected int64) (controlplane.ProtocolPlugin, error) {
	s.calls++
	s.input = input
	s.expected = expected
	return s.item, s.err
}
func (s *protocolPluginManagerStub) Publish(_ context.Context, id, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	s.calls++
	s.id = id
	s.version = version
	s.expected = expected
	return s.item, s.err
}
func (s *protocolPluginManagerStub) Retire(ctx context.Context, id, version string, expected int64) (controlplane.ProtocolPlugin, error) {
	return s.Publish(ctx, id, version, expected)
}

const pluginTestPath = "/operator/v1/protocol-plugins/my-images/versions/1.0.0-beta.1%2Bbuild.7"
const pluginTestBody = `{"name":"My Images","author":"Test","description":"","expected_version":9007199254740993,"client_definition":{"revision":"draft"},"provider_definition":{"revision":"draft"}}`

func TestProtocolPluginHTTPIdentityAndExactCAS(t *testing.T) {
	now := time.Now().UTC()
	s := &protocolPluginManagerStub{item: controlplane.ProtocolPlugin{ID: "my-images", Name: "My Images", Author: "Test", Version: "1.0.0-beta.1+build.7", Status: "DRAFT", DraftVersion: 9007199254740993, ClientDefinition: json.RawMessage(`{"revision":"shared"}`), ProviderDefinition: json.RawMessage(`{"revision":"shared"}`), CreatedAt: now, UpdatedAt: now}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: s})
	r := performAuthorized(handler, http.MethodPut, pluginTestPath, strings.NewReader(pluginTestBody))
	if r.Code != 200 {
		t.Fatalf("save: %d %s", r.Code, r.Body.String())
	}
	if s.input.ID != "my-images" || s.input.Version != s.item.Version || s.expected != 9007199254740993 || string(s.input.ClientDefinition) != `{"revision":"draft"}` || string(s.input.ProviderDefinition) != `{"revision":"draft"}` {
		t.Fatalf("lost exact request: %+v expected=%d", s.input, s.expected)
	}
	if !strings.Contains(r.Body.String(), `"draft_version":9007199254740993`) {
		t.Fatal("response lost int64 CAS")
	}
	for _, transition := range []string{"publish", "retire"} {
		r = performAuthorized(handler, http.MethodPost, pluginTestPath+"/"+transition, strings.NewReader(`{"expected_version":9007199254740993}`))
		if r.Code != 200 || s.id != s.item.ID || s.version != s.item.Version || s.expected != 9007199254740993 {
			t.Fatalf("%s: %d %s", transition, r.Code, r.Body.String())
		}
	}
	r = performAuthorized(handler, http.MethodGet, "/operator/v1/protocol-plugins", nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"data":[`) {
		t.Fatalf("list: %d %s", r.Code, r.Body.String())
	}
}

func TestProtocolPluginHTTPAuthAndRequestValidation(t *testing.T) {
	s := &protocolPluginManagerStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: s})
	for _, path := range []string{"/operator/v1/protocol-plugins", pluginTestPath, pluginTestPath + "/publish", pluginTestPath + "/retire"} {
		method := http.MethodPost
		switch path {
		case "/operator/v1/protocol-plugins":
			method = http.MethodGet
		case pluginTestPath:
			method = http.MethodPut
		}
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
		if r.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", path, r.Code)
		}
	}
	for _, test := range []struct{ method, path, body string }{
		{http.MethodPut, pluginTestPath, `{}`},
		{http.MethodPut, pluginTestPath, strings.Replace(pluginTestBody, `9007199254740993`, `-1`, 1)},
		{http.MethodPut, pluginTestPath, strings.Replace(pluginTestBody, `"name":`, `"unknown":true,"name":`, 1)},
		{http.MethodPut, strings.Replace(pluginTestPath, "my-images", "UPPER", 1), pluginTestBody},
		{http.MethodPost, pluginTestPath + "/publish", `{}`},
		{http.MethodPost, pluginTestPath + "/publish", `{"expected_version":0}`},
		{http.MethodPost, pluginTestPath + "/retire", `{"expected_version":1,"id":"other"}`},
		{http.MethodPost, pluginTestPath + "/retire", `{"expected_version":9223372036854775808}`},
	} {
		r := performAuthorized(handler, test.method, test.path, strings.NewReader(test.body))
		if r.Code != 400 {
			t.Fatalf("invalid %s %s: %d %s", test.method, test.path, r.Code, r.Body.String())
		}
	}
	if s.calls != 0 {
		t.Fatal("invalid or unauthenticated commands reached manager")
	}
}

func TestProtocolPluginHTTPErrorContract(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{controlplane.ErrInvalidArgument, 400, "invalid_request"},
		{controlplane.ErrPluginExecutorUnavailable, 409, "plugin_executor_unavailable"},
		{controlplane.ErrTemplateNotFound, 404, "plugin_not_found"},
		{controlplane.ErrTemplateVersionConflict, 409, "plugin_version_conflict"},
		{controlplane.ErrTemplateStateConflict, 409, "plugin_state_conflict"},
		{controlplane.ErrTemplateConflict, 409, "plugin_state_conflict"},
		{context.Canceled, 503, "operator_unavailable"},
		{context.DeadlineExceeded, 503, "operator_unavailable"},
		{controlplane.ErrPluginCatalogUnavailable, 503, "operator_unavailable"},
		{errors.New("private database SECRET_MARKER"), 500, "internal_error"},
	} {
		s := &protocolPluginManagerStub{err: test.err}
		handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: s})
		for _, action := range []string{"save", "publish", "retire", "list"} {
			method, path, body := http.MethodPost, pluginTestPath+"/"+action, `{"expected_version":1}`
			if action == "save" {
				method, path, body = http.MethodPut, pluginTestPath, pluginTestBody
			}
			if action == "list" {
				method, path, body = http.MethodGet, "/operator/v1/protocol-plugins", ""
			}
			r := performAuthorized(handler, method, path, strings.NewReader(body))
			if r.Code != test.status || !strings.Contains(r.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(r.Body.String(), "SECRET_MARKER") {
				t.Fatalf("%s error %v: %d %s", action, test.err, r.Code, r.Body.String())
			}
			if test.status == 503 && r.Header().Get("Retry-After") != "1" {
				t.Fatal("503 missing retry hint")
			}
		}
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	r := performAuthorized(handler, http.MethodPut, pluginTestPath, strings.NewReader(pluginTestBody))
	if r.Code != 503 || r.Header().Get("Retry-After") != "1" {
		t.Fatalf("unavailable manager: %d", r.Code)
	}
}

func directionDocumentation(summary string) *publicplugin.Documentation {
	return &publicplugin.Documentation{SchemaVersion: "v1", Summary: summary, Audience: "Tests", Overview: []publicplugin.DocField{}, Models: []publicplugin.DocModel{}, Operations: []publicplugin.DocOperation{}, Examples: []publicplugin.DocExample{}}
}

func TestProtocolPluginHTTPDirectionalDocsAndExecutorReferences(t *testing.T) {
	client := directionDocumentation("Platform request documentation")
	provider := directionDocumentation("Upstream channel documentation")
	definition := json.RawMessage(`{"revision":"plugin-reference","executor":{"id":"openai-images","version":"1.0.0"}}`)
	now := time.Now().UTC()
	item := controlplane.ProtocolPlugin{ID: "my-images", Name: "My Images", Author: "Tests", Version: "1.0.0", Status: "DRAFT", DraftVersion: 1,
		ClientDocumentation: client, ProviderDocumentation: provider, ClientDefinition: definition, ProviderDefinition: definition, CreatedAt: now, UpdatedAt: now}
	manager := &protocolPluginManagerStub{item: item}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: manager})
	body, err := json.Marshal(map[string]any{"name": item.Name, "author": item.Author, "description": "", "expected_version": 0,
		"client_documentation": client, "provider_documentation": provider, "client_definition": definition, "provider_definition": definition})
	if err != nil {
		t.Fatal(err)
	}
	path := "/operator/v1/protocol-plugins/my-images/versions/1.0.0"
	response := performAuthorized(handler, http.MethodPut, path, strings.NewReader(string(body)))
	if response.Code != 200 {
		t.Fatalf("save=%d %s", response.Code, response.Body.String())
	}
	if manager.input.ClientDocumentation == nil || manager.input.ClientDocumentation.Summary != client.Summary || manager.input.ProviderDocumentation == nil || manager.input.ProviderDocumentation.Summary != provider.Summary {
		t.Fatal("directional documentation was lost at the HTTP boundary")
	}
	if string(manager.input.ClientDefinition) != string(definition) || string(manager.input.ProviderDefinition) != string(definition) {
		t.Fatal("executor reference was rewritten at the HTTP boundary")
	}
	var decoded controlplane.ProtocolPlugin
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ClientDocumentation.Summary != client.Summary || decoded.ProviderDocumentation.Summary != provider.Summary {
		t.Fatal("response mixed documentation directions")
	}
	for _, mixed := range []string{
		`{"revision":"test","executor":{"id":"openai-images","version":"1.0.0"},"request":{}}`,
		`{"revision":"test","executor":{"id":"openai-images","version":"1.0.0","script":"run"}}`,
	} {
		bad := strings.Replace(string(body), string(definition), mixed, 1)
		before := manager.calls
		response := performAuthorized(handler, http.MethodPut, path, strings.NewReader(bad))
		if response.Code != 400 || manager.calls != before {
			t.Fatalf("mixed executor definition reached manager: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestProtocolPluginHTTPExecutorReferenceRevisionOptional(t *testing.T) {
	definition := json.RawMessage(`{"executor":{"id":"openai-images","version":"1.0.0"}}`)
	manager := &protocolPluginManagerStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: manager})
	body, err := json.Marshal(map[string]any{
		"name": "My Images", "author": "Tests", "description": "", "expected_version": 0,
		"client_definition": definition, "provider_definition": definition,
	})
	if err != nil {
		t.Fatal(err)
	}
	response := performAuthorized(handler, http.MethodPut, "/operator/v1/protocol-plugins/my-images/versions/1.0.0", strings.NewReader(string(body)))
	if response.Code != http.StatusOK || manager.calls != 1 {
		t.Fatalf("save without reference revision: %d %s", response.Code, response.Body.String())
	}
	if string(manager.input.ClientDefinition) != string(definition) || string(manager.input.ProviderDefinition) != string(definition) {
		t.Fatal("executor references must reach normalization without a required revision")
	}
}

func TestProtocolPluginHTTPExecutorAvailabilityIsReadOnly(t *testing.T) {
	for _, test := range []struct {
		name         string
		availability *bool
	}{
		{name: "missing", availability: func() *bool { value := false; return &value }()},
		{name: "available", availability: func() *bool { value := true; return &value }()},
		{name: "declarative"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Now().UTC()
			item := controlplane.ProtocolPlugin{ID: "my-images", Name: "My Images", Author: "Test", Version: "1.0.0", Status: "PUBLISHED", DraftVersion: 2,
				ExecutorAvailable: test.availability, ClientDefinition: json.RawMessage(`{"revision":"draft"}`), ProviderDefinition: json.RawMessage(`{"revision":"draft"}`), CreatedAt: now, UpdatedAt: now}
			manager := &protocolPluginManagerStub{item: item}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProtocolPluginManager: manager})
			response := performAuthorized(handler, http.MethodGet, "/operator/v1/protocol-plugins", nil)
			if response.Code != http.StatusOK {
				t.Fatalf("list: %d %s", response.Code, response.Body.String())
			}
			var decoded struct {
				Data []map[string]json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil || len(decoded.Data) != 1 {
				t.Fatalf("decode list: %v", err)
			}
			value, exists := decoded.Data[0]["executor_available"]
			if test.availability == nil {
				if exists {
					t.Fatal("declarative package has an executor availability flag")
				}
			} else if expected, _ := json.Marshal(*test.availability); !exists || string(value) != string(expected) {
				t.Fatalf("executor availability lost: %s", response.Body.String())
			}
			before := manager.calls
			body := strings.Replace(pluginTestBody, `"name":`, `"executor_available":true,"name":`, 1)
			response = performAuthorized(handler, http.MethodPut, pluginTestPath, strings.NewReader(body))
			if response.Code != http.StatusBadRequest || manager.calls != before {
				t.Fatalf("read-only executor availability reached manager: %d %s", response.Code, response.Body.String())
			}
		})
	}
}
