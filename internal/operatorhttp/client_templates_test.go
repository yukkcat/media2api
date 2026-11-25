package operatorhttp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

const testClientTemplateDefinition = `{
  "revision": "images-v1",
  "mode": "async",
  "request": {
    "kind": "image",
    "operation": "generate",
    "model_path": "model",
    "prompt_path": "prompt"
  },
  "response": {
    "projection": "metadata",
    "accepted": {"id": {"$ref": "job.id"}},
    "pending": {"id": {"$ref": "job.id"}},
    "succeeded": {"id": {"$ref": "job.id"}},
    "failed": {"id": {"$ref": "job.id"}},
    "canceled": {"id": {"$ref": "job.id"}}
  }
}`

type clientTemplateManagerStub struct {
	create  func(context.Context, controlplane.CreateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error)
	update  func(context.Context, controlplane.UpdateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error)
	publish func(context.Context, controlplane.PublishClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error)
	retire  func(context.Context, controlplane.RetireClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error)
}

func (stub clientTemplateManagerStub) CreateDraft(ctx context.Context, request controlplane.CreateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
	if stub.create == nil {
		return controlplane.ClientProtocolTemplateDraft{}, nil
	}
	return stub.create(ctx, request)
}

func (stub clientTemplateManagerStub) UpdateDraft(ctx context.Context, request controlplane.UpdateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
	if stub.update == nil {
		return controlplane.ClientProtocolTemplateDraft{}, nil
	}
	return stub.update(ctx, request)
}

func (stub clientTemplateManagerStub) Publish(ctx context.Context, request controlplane.PublishClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error) {
	if stub.publish == nil {
		return controlplane.ClientProtocolTemplateRevision{}, nil
	}
	return stub.publish(ctx, request)
}

func (stub clientTemplateManagerStub) Retire(ctx context.Context, request controlplane.RetireClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error) {
	if stub.retire == nil {
		return controlplane.ClientProtocolTemplateRevision{}, nil
	}
	return stub.retire(ctx, request)
}

func TestClientTemplateHTTPLifecyclePreservesDefinitionBytes(t *testing.T) {
	t.Parallel()

	definition := []byte(testClientTemplateDefinition)
	manager := clientTemplateManagerStub{
		create: func(_ context.Context, request controlplane.CreateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
			if request.Actor != defaultOperatorActor || request.Reason != "" || !strings.Contains(string(request.Definition), `"revision": "images-v1"`) {
				t.Fatalf("CreateDraft request = %+v", request)
			}
			return testClientDraft(definition, controlplane.ClientProtocolTemplateDraftStatus), nil
		},
		update: func(_ context.Context, request controlplane.UpdateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
			if request.Revision != "images-v1" || request.ExpectedVersion != 1 || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("UpdateDraft request = %+v", request)
			}
			return testClientDraft(definition, controlplane.ClientProtocolTemplateDraftStatus), nil
		},
		publish: func(_ context.Context, request controlplane.PublishClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error) {
			if request.Revision != "images-v1" || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("Publish request = %+v", request)
			}
			return testClientRevision(definition, controlplane.ClientProtocolTemplatePublishedStatus), nil
		},
		retire: func(_ context.Context, request controlplane.RetireClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error) {
			if request.Revision != "images-v1" || request.Actor != defaultOperatorActor || request.Reason != "" {
				t.Fatalf("Retire request = %+v", request)
			}
			return testClientRevision(definition, controlplane.ClientProtocolTemplateRetiredStatus), nil
		},
	}
	handler := newTestHandlerWithClientTemplates(t, catalogStub{}, simulatorStub{}, manager, Options{})

	createBody := `{"definition":` + string(definition) + `}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/client-protocol-templates/drafts", strings.NewReader(createBody))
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
	response = performAuthorized(handler, http.MethodPut, "/operator/v1/client-protocol-templates/images-v1/draft", strings.NewReader(updateBody))
	if response.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", response.Code, response.Body.String())
	}

	transition := `{}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/client-protocol-templates/images-v1/publish", strings.NewReader(transition))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"PUBLISHED"`) {
		t.Fatalf("publish response = %d, body = %s", response.Code, response.Body.String())
	}
	transition = `{}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/client-protocol-templates/images-v1/retire", strings.NewReader(transition))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"RETIRED"`) {
		t.Fatalf("retire response = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestClientTemplateHTTPMapsLifecycleErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		err        error
		method     string
		target     string
		wantStatus int
		wantCode   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, method: http.MethodPost, target: "/operator/v1/client-protocol-templates/drafts", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "not found", err: controlplane.ErrClientProtocolTemplateNotFound, method: http.MethodPut, target: "/operator/v1/client-protocol-templates/images-v1/draft", wantStatus: http.StatusNotFound, wantCode: "template_not_found"},
		{name: "version", err: controlplane.ErrClientProtocolTemplateVersionConflict, method: http.MethodPut, target: "/operator/v1/client-protocol-templates/images-v1/draft", wantStatus: http.StatusConflict, wantCode: "template_version_conflict"},
		{name: "state", err: controlplane.ErrClientProtocolTemplateStateConflict, method: http.MethodPost, target: "/operator/v1/client-protocol-templates/images-v1/publish", wantStatus: http.StatusConflict, wantCode: "template_state_conflict"},
		{name: "duplicate", err: controlplane.ErrClientProtocolTemplateConflict, method: http.MethodPost, target: "/operator/v1/client-protocol-templates/drafts", wantStatus: http.StatusConflict, wantCode: "template_conflict"},
		{name: "canceled", err: context.Canceled, method: http.MethodPost, target: "/operator/v1/client-protocol-templates/drafts", wantStatus: http.StatusServiceUnavailable, wantCode: "operator_unavailable"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			manager := clientTemplateManagerStub{}
			switch test.method {
			case http.MethodPut:
				manager.update = func(context.Context, controlplane.UpdateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
					return controlplane.ClientProtocolTemplateDraft{}, test.err
				}
			case http.MethodPost:
				if strings.HasSuffix(test.target, "/publish") {
					manager.publish = func(context.Context, controlplane.PublishClientProtocolTemplateRequest) (controlplane.ClientProtocolTemplateRevision, error) {
						return controlplane.ClientProtocolTemplateRevision{}, test.err
					}
				} else {
					manager.create = func(context.Context, controlplane.CreateClientProtocolTemplateDraftRequest) (controlplane.ClientProtocolTemplateDraft, error) {
						return controlplane.ClientProtocolTemplateDraft{}, test.err
					}
				}
			}
			handler := newTestHandlerWithClientTemplates(t, catalogStub{}, simulatorStub{}, manager, Options{})
			var body string
			if test.method == http.MethodPut {
				body = `{"definition":` + testClientTemplateDefinition + `,"expected_version":1}`
			} else if strings.HasSuffix(test.target, "/publish") {
				body = `{}`
			} else {
				body = `{"definition":` + testClientTemplateDefinition + `}`
			}
			response := performAuthorized(handler, test.method, test.target, strings.NewReader(body))
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestClientTemplateHTTPRejectsOversizedBodyAndUnavailableManager(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	oversized := `{"definition":` + strings.Repeat("x", int(maxRequestBodyBytes)) + `}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/client-protocol-templates/drafts", strings.NewReader(oversized))
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized response = %d, body = %s", response.Code, response.Body.String())
	}

	valid := `{"definition":` + testClientTemplateDefinition + `}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/client-protocol-templates/drafts", strings.NewReader(valid))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("unavailable manager response = %d, body = %s", response.Code, response.Body.String())
	}
}

func newTestHandlerWithClientTemplates(t *testing.T, catalog controlplane.CatalogReader, simulator controlplane.RouteSimulator, manager ClientProtocolTemplateManager, options Options) http.Handler {
	t.Helper()
	options.ClientTemplateManager = manager
	handler, err := NewHandler(catalog, simulator, testOperatorToken, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func testClientDraft(definition []byte, status string) controlplane.ClientProtocolTemplateDraft {
	return controlplane.ClientProtocolTemplateDraft{
		Revision: "images-v1", Protocol: "CUSTOM_CLIENT", AdapterRevision: "custom-client-json/v1",
		Definition: append([]byte(nil), definition...), Checksum: []byte(strings.Repeat("a", 32)), Status: status,
		Version: 1, CreatedAt: time.Unix(10, 0).UTC(), UpdatedAt: time.Unix(11, 0).UTC(),
	}
}

func testClientRevision(definition []byte, status string) controlplane.ClientProtocolTemplateRevision {
	return controlplane.ClientProtocolTemplateRevision{
		Revision: "images-v1", Protocol: "CUSTOM_CLIENT", AdapterRevision: "custom-client-json/v1",
		Definition: append([]byte(nil), definition...), Checksum: []byte(strings.Repeat("a", 32)), Status: status,
		CreatedAt: time.Unix(10, 0).UTC(), PublishedAt: time.Unix(11, 0).UTC(),
	}
}

var _ ClientProtocolTemplateManager = clientTemplateManagerStub{}
