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

type modelWriteManagerStub struct {
	createPublic   func(context.Context, controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error)
	createRevision func(context.Context, controlplane.ModelRevisionCreate) (controlplane.ModelRevisionRecord, error)
}

func (stub modelWriteManagerStub) CreatePublicModel(ctx context.Context, request controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error) {
	if stub.createPublic == nil {
		return controlplane.PublicModelRecord{}, nil
	}
	return stub.createPublic(ctx, request)
}

func (stub modelWriteManagerStub) CreateModelRevision(ctx context.Context, request controlplane.ModelRevisionCreate) (controlplane.ModelRevisionRecord, error) {
	if stub.createRevision == nil {
		return controlplane.ModelRevisionRecord{}, nil
	}
	return stub.createRevision(ctx, request)
}

func TestModelConfigHTTPCreatesPublicModelAndRevision(t *testing.T) {
	t.Parallel()
	createdAt := time.Date(2026, time.September, 7, 1, 2, 3, 0, time.UTC)
	manager := modelWriteManagerStub{
		createPublic: func(_ context.Context, request controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error) {
			if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.PublicID != "image-pro" || request.Status != "ACTIVE" {
				t.Fatalf("Public Model request = %+v", request)
			}
			return controlplane.PublicModelRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: request.TenantID, PublicID: request.PublicID, Status: request.Status, CreatedAt: createdAt, UpdatedAt: createdAt}, nil
		},
		createRevision: func(_ context.Context, request controlplane.ModelRevisionCreate) (controlplane.ModelRevisionRecord, error) {
			if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.PublicModelID != "01ARZ3NDEKTSV4RRFFQ69G5FB0" || request.SchedulingDomainID != "img:000" || request.Capabilities.MaxOutputs != 1 {
				t.Fatalf("Model Revision request = %+v", request)
			}
			return controlplane.ModelRevisionRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB1", TenantID: request.TenantID, PublicModelID: request.PublicModelID, Revision: 1, Status: "PUBLISHED", SchedulingDomainID: request.SchedulingDomainID, Capabilities: request.Capabilities, PartialOutputPolicy: request.PartialOutputPolicy, CreatedAt: createdAt}, nil
		},
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelConfigManager: manager})
	publicPath := "/operator/v1/tenants/" + testOperatorTenant + "/public-models"
	response := performAuthorized(handler, http.MethodPost, publicPath, strings.NewReader(`{"public_id":"image-pro"}`))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"id":"pm_01ARZ3NDEKTSV4RRFFQ69G5FB0"`) {
		t.Fatalf("Public Model response = %d body = %s", response.Code, response.Body.String())
	}
	revisionPath := publicPath + "/pm_01ARZ3NDEKTSV4RRFFQ69G5FB0/revisions"
	body := `{"scheduling_domain_id":"img:000","capabilities":{"media_kind":"image","operations":["generate"],"max_outputs":1,"max_inputs":0,"max_width":0,"max_height":0,"max_duration_seconds":0,"supports_mask":false,"allowed_aspect_ratios":[],"allowed_qualities":[],"allowed_provider_options":[]}}`
	response = performAuthorized(handler, http.MethodPost, revisionPath, strings.NewReader(body))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"id":"mr_01ARZ3NDEKTSV4RRFFQ69G5FB1"`) || !strings.Contains(response.Body.String(), `"revision":1`) {
		t.Fatalf("Model Revision response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestModelConfigHTTPMapsErrorsAndMissingManager(t *testing.T) {
	t.Parallel()
	publicPath := "/operator/v1/tenants/" + testOperatorTenant + "/public-models"
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "not found", err: controlplane.ErrPublicModelNotFound, wantStatus: http.StatusNotFound, wantCode: "parent_not_found"},
		{name: "conflict", err: controlplane.ErrPublicModelConflict, wantStatus: http.StatusConflict, wantCode: "configuration_conflict"},
		{name: "unavailable", err: controlplane.ErrModelConfigUnavailable, wantStatus: http.StatusServiceUnavailable, wantCode: "operator_unavailable"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelConfigManager: modelWriteManagerStub{createPublic: func(context.Context, controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error) {
				return controlplane.PublicModelRecord{}, test.err
			}}})
			response := performAuthorized(handler, http.MethodPost, publicPath, strings.NewReader(`{"public_id":"image-pro"}`))
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPost, publicPath, strings.NewReader(`{"public_id":"image-pro"}`))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestModelConfigHTTPRejectsMalformedParentIDBeforeManager(t *testing.T) {
	t.Parallel()
	called := false
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelConfigManager: modelWriteManagerStub{createPublic: func(context.Context, controlplane.PublicModelCreate) (controlplane.PublicModelRecord, error) {
		called = true
		return controlplane.PublicModelRecord{}, errors.New("should not be called")
	}}})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/not-a-tenant/public-models", strings.NewReader(`{"public_id":"image-pro"}`))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("malformed Tenant response = %d body = %s", response.Code, response.Body.String())
	}
	if called {
		t.Fatal("manager was called for malformed Tenant ID")
	}
}

var _ ModelConfigManager = modelWriteManagerStub{}
