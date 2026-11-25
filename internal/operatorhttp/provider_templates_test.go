package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

const testProviderTemplateDefinition = `{
  "revision": "images-v1",
  "protocol": "CUSTOM",
  "capability": {
    "kinds": ["image"],
    "operations": {"generate": {"minimum_inputs": 0, "maximum_inputs": 1}}
  },
  "submit": {
    "method": "POST",
    "path": "/images/{model}",
    "body": {"prompt": {"$ref": "request.prompt"}},
    "response": {"outputs": {"items_path": "data", "data_path": "b64_json", "encoding": "base64"}}
  }
}`

type providerTemplateManagerStub struct {
	validate func([]byte) (controlplane.ProtocolTemplateValidation, error)
	create   func(context.Context, controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error)
	update   func(context.Context, controlplane.UpdateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error)
	publish  func(context.Context, controlplane.PublishProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error)
	retire   func(context.Context, controlplane.RetireProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error)
}

func (stub providerTemplateManagerStub) Validate(definition []byte) (controlplane.ProtocolTemplateValidation, error) {
	if stub.validate != nil {
		return stub.validate(definition)
	}
	return controlplane.ProtocolTemplateValidation{Revision: "images-v1"}, nil
}

func (stub providerTemplateManagerStub) CreateDraft(ctx context.Context, request controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
	if stub.create == nil {
		return controlplane.ProtocolTemplateDraft{}, nil
	}
	return stub.create(ctx, request)
}

func (stub providerTemplateManagerStub) UpdateDraft(ctx context.Context, request controlplane.UpdateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
	if stub.update == nil {
		return controlplane.ProtocolTemplateDraft{}, nil
	}
	return stub.update(ctx, request)
}

func (stub providerTemplateManagerStub) Publish(ctx context.Context, request controlplane.PublishProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
	if stub.publish == nil {
		return controlplane.ProtocolTemplateRevision{}, nil
	}
	return stub.publish(ctx, request)
}

func (stub providerTemplateManagerStub) Retire(ctx context.Context, request controlplane.RetireProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
	if stub.retire == nil {
		return controlplane.ProtocolTemplateRevision{}, nil
	}
	return stub.retire(ctx, request)
}

func TestProviderTemplateHTTPLifecyclePreservesDefinitionBytes(t *testing.T) {
	t.Parallel()

	definition := []byte(testProviderTemplateDefinition)
	manager := providerTemplateManagerStub{
		validate: func(raw []byte) (controlplane.ProtocolTemplateValidation, error) {
			if !strings.Contains(string(raw), `"revision": "images-v1"`) {
				t.Fatalf("Validate definition = %s", raw)
			}
			return controlplane.ProtocolTemplateValidation{Revision: "images-v1"}, nil
		},
		create: func(_ context.Context, request controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
			if request.Actor != defaultOperatorActor || request.Reason != "" || !strings.Contains(string(request.Definition), `"revision": "images-v1"`) {
				t.Fatalf("CreateDraft request = %+v", request)
			}
			return testProviderDraft(definition, controlplane.ProtocolTemplateDraftStatus), nil
		},
		update: func(_ context.Context, request controlplane.UpdateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
			if request.Revision != "images-v1" || request.ExpectedVersion != 1 || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("UpdateDraft request = %+v", request)
			}
			return testProviderDraft(definition, controlplane.ProtocolTemplateDraftStatus), nil
		},
		publish: func(_ context.Context, request controlplane.PublishProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
			if request.Revision != "images-v1" || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("Publish request = %+v", request)
			}
			return testProviderRevision(definition, controlplane.ProtocolTemplatePublishedStatus), nil
		},
		retire: func(_ context.Context, request controlplane.RetireProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
			if request.Revision != "images-v1" || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("Retire request = %+v", request)
			}
			return testProviderRevision(definition, controlplane.ProtocolTemplateRetiredStatus), nil
		},
	}
	handler := newTestHandlerWithProviderTemplates(t, catalogStub{}, simulatorStub{}, manager, Options{})

	createBody := `{"definition":` + string(definition) + `}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/provider-protocol-templates/drafts", strings.NewReader(createBody))
	if response.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", response.Code, response.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created["revision"] != "images-v1" || created["checksum_sha256"] != strings.Repeat("61", 32) {
		t.Fatalf("create response metadata = %v", created)
	}
	definitionValue, ok := created["definition"].(map[string]any)
	if !ok || definitionValue["revision"] != "images-v1" {
		t.Fatalf("create definition = %#v", created["definition"])
	}

	updateBody := `{"definition":` + string(definition) + `,"expected_version":1}`
	response = performAuthorized(handler, http.MethodPut, "/operator/v1/provider-protocol-templates/images-v1/draft", strings.NewReader(updateBody))
	if response.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", response.Code, response.Body.String())
	}

	transition := `{}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/provider-protocol-templates/images-v1/publish", strings.NewReader(transition))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"PUBLISHED"`) {
		t.Fatalf("publish response = %d, body = %s", response.Code, response.Body.String())
	}
	transition = `{}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/provider-protocol-templates/images-v1/retire", strings.NewReader(transition))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"RETIRED"`) {
		t.Fatalf("retire response = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestProviderTemplateHTTPMapsLifecycleErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		err        error
		method     string
		target     string
		wantStatus int
		wantCode   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, method: http.MethodPost, target: "/operator/v1/provider-protocol-templates/drafts", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "not found", err: controlplane.ErrTemplateNotFound, method: http.MethodPut, target: "/operator/v1/provider-protocol-templates/images-v1/draft", wantStatus: http.StatusNotFound, wantCode: "template_not_found"},
		{name: "version", err: controlplane.ErrTemplateVersionConflict, method: http.MethodPut, target: "/operator/v1/provider-protocol-templates/images-v1/draft", wantStatus: http.StatusConflict, wantCode: "template_version_conflict"},
		{name: "state", err: controlplane.ErrTemplateStateConflict, method: http.MethodPost, target: "/operator/v1/provider-protocol-templates/images-v1/publish", wantStatus: http.StatusConflict, wantCode: "template_state_conflict"},
		{name: "duplicate", err: controlplane.ErrTemplateConflict, method: http.MethodPost, target: "/operator/v1/provider-protocol-templates/drafts", wantStatus: http.StatusConflict, wantCode: "template_conflict"},
		{name: "canceled", err: context.Canceled, method: http.MethodPost, target: "/operator/v1/provider-protocol-templates/images-v1/retire", wantStatus: http.StatusServiceUnavailable, wantCode: "operator_unavailable"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			manager := providerTemplateManagerStub{}
			switch {
			case test.method == http.MethodPut:
				manager.update = func(context.Context, controlplane.UpdateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
					return controlplane.ProtocolTemplateDraft{}, test.err
				}
			case strings.HasSuffix(test.target, "/publish"):
				manager.publish = func(context.Context, controlplane.PublishProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
					return controlplane.ProtocolTemplateRevision{}, test.err
				}
			case strings.HasSuffix(test.target, "/retire"):
				manager.retire = func(context.Context, controlplane.RetireProtocolTemplateRequest) (controlplane.ProtocolTemplateRevision, error) {
					return controlplane.ProtocolTemplateRevision{}, test.err
				}
			default:
				manager.create = func(context.Context, controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
					return controlplane.ProtocolTemplateDraft{}, test.err
				}
			}
			handler := newTestHandlerWithProviderTemplates(t, catalogStub{}, simulatorStub{}, manager, Options{})
			var body string
			switch {
			case test.method == http.MethodPut:
				body = `{"definition":` + testProviderTemplateDefinition + `,"expected_version":1}`
			case strings.HasSuffix(test.target, "/publish"), strings.HasSuffix(test.target, "/retire"):
				body = `{}`
			default:
				body = `{"definition":` + testProviderTemplateDefinition + `}`
			}
			response := performAuthorized(handler, test.method, test.target, strings.NewReader(body))
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestProviderTemplateHTTPRejectsUnsafeDefinitionRevisionBeforeMutation(t *testing.T) {
	t.Parallel()

	called := false
	manager := providerTemplateManagerStub{
		validate: func([]byte) (controlplane.ProtocolTemplateValidation, error) {
			return controlplane.ProtocolTemplateValidation{Revision: "images/v1"}, nil
		},
		create: func(context.Context, controlplane.CreateProtocolTemplateDraftRequest) (controlplane.ProtocolTemplateDraft, error) {
			called = true
			return controlplane.ProtocolTemplateDraft{}, nil
		},
	}
	handler := newTestHandlerWithProviderTemplates(t, catalogStub{}, simulatorStub{}, manager, Options{})
	body := `{"definition":` + testProviderTemplateDefinition + `}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/provider-protocol-templates/drafts", strings.NewReader(body))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
	}
	if called {
		t.Fatal("CreateDraft was called for an HTTP-unsafe revision")
	}
}

func TestValidHTTPProviderTemplateRevision(t *testing.T) {
	t.Parallel()

	for revision, want := range map[string]bool{
		"images-v1":              true,
		"v1.2_3~a":               true,
		"":                       false,
		"-v1":                    false,
		"images/v1":              false,
		"images v1":              false,
		"images\nv1":             false,
		strings.Repeat("a", 129): false,
	} {
		if got := validHTTPProviderTemplateRevision(revision); got != want {
			t.Errorf("validHTTPProviderTemplateRevision(%q) = %t, want %t", revision, got, want)
		}
	}
}

func newTestHandlerWithProviderTemplates(t *testing.T, catalog controlplane.CatalogReader, simulator controlplane.RouteSimulator, manager ProviderProtocolTemplateManager, options Options) http.Handler {
	t.Helper()
	options.ProviderTemplateManager = manager
	return newTestHandler(t, catalog, simulator, options)
}

func testProviderDraft(definition []byte, status string) controlplane.ProtocolTemplateDraft {
	return controlplane.ProtocolTemplateDraft{
		Revision: "images-v1", Protocol: "CUSTOM", AdapterRevision: "custom-json/v1",
		Definition: append([]byte(nil), definition...), Checksum: []byte(strings.Repeat("a", 32)), Status: status,
		Version: 1, CreatedAt: time.Unix(10, 0).UTC(), UpdatedAt: time.Unix(11, 0).UTC(),
	}
}

func testProviderRevision(definition []byte, status string) controlplane.ProtocolTemplateRevision {
	return controlplane.ProtocolTemplateRevision{
		Revision: "images-v1", Protocol: "CUSTOM", AdapterRevision: "custom-json/v1",
		Definition: append([]byte(nil), definition...), Checksum: []byte(strings.Repeat("a", 32)), Status: status,
		CreatedAt: time.Unix(10, 0).UTC(), PublishedAt: time.Unix(11, 0).UTC(),
	}
}

var _ ProviderProtocolTemplateManager = providerTemplateManagerStub{}
