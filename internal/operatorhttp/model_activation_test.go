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

type activationManagerFunc func(context.Context, controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error)

func (fn activationManagerFunc) ActivateModelRevision(ctx context.Context, request controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error) {
	return fn(ctx, request)
}

const activationPath = "/operator/v1/tenants/" + testOperatorTenant + "/public-models/pm_01ARZ3NDEKTSV4RRFFQ69G5FB0/revisions/mr_01ARZ3NDEKTSV4RRFFQ69G5FB1/activate"

func TestModelActivationHTTPValidatesExpectationAndConvertsIdentities(t *testing.T) {
	t.Parallel()
	calls := 0
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelActivationManager: activationManagerFunc(func(_ context.Context, request controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error) {
		calls++
		if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.PublicModelID != "01ARZ3NDEKTSV4RRFFQ69G5FB0" || request.ModelRevisionID != "01ARZ3NDEKTSV4RRFFQ69G5FB1" {
			t.Fatalf("raw identities = %+v", request)
		}
		if calls == 1 && (request.ExpectedActiveRevisionID == nil || *request.ExpectedActiveRevisionID != "01ARZ3NDEKTSV4RRFFQ69G5FB2") {
			t.Fatalf("expectation = %+v", request)
		}
		if calls == 2 && request.ExpectedActiveRevisionID != nil {
			t.Fatal("null expectation was not preserved")
		}
		now := time.Now().UTC()
		return controlplane.PublicModelRecord{ID: request.PublicModelID, TenantID: request.TenantID, PublicID: "image-pro", Status: "ACTIVE", ActiveRevisionID: &request.ModelRevisionID, CreatedAt: now, UpdatedAt: now}, nil
	})})
	for _, body := range []string{
		`{"expected_active_revision_id":"mr_01ARZ3NDEKTSV4RRFFQ69G5FB2"}`,
		`{"expected_active_revision_id":null}`,
	} {
		response := performAuthorized(handler, http.MethodPost, activationPath, strings.NewReader(body))
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"active_revision_id":"mr_01ARZ3NDEKTSV4RRFFQ69G5FB1"`) {
			t.Fatalf("activation = %d %s", response.Code, response.Body.String())
		}
	}
	for _, body := range []string{`{}`, `{"expected_active_revision_id":"wrong"}`} {
		response := performAuthorized(handler, http.MethodPost, activationPath, strings.NewReader(body))
		if response.Code != 400 {
			t.Fatalf("invalid expectation = %d %s", response.Code, response.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("invalid expectation reached manager: %d calls", calls)
	}
}

func TestModelActivationHTTPMapsDomainErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{controlplane.ErrModelActivationConflict, 409, "active_revision_conflict"},
		{controlplane.ErrModelRevisionNotReady, 409, "revision_not_ready"},
		{controlplane.ErrModelRevisionNotFound, 404, "model_not_found"},
		{controlplane.ErrPublicModelNotFound, 404, "model_not_found"},
		{controlplane.ErrInvalidArgument, 400, "invalid_request"},
		{controlplane.ErrModelConfigUnavailable, 503, "operator_unavailable"},
		{errors.New("private database diagnostic"), 500, "internal_error"},
	} {
		handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelActivationManager: activationManagerFunc(func(context.Context, controlplane.ModelRevisionActivation) (controlplane.PublicModelRecord, error) {
			return controlplane.PublicModelRecord{}, test.err
		})})
		response := performAuthorized(handler, http.MethodPost, activationPath, strings.NewReader(`{"expected_active_revision_id":null}`))
		if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(response.Body.String(), "private database diagnostic") {
			t.Fatalf("%v = %d %s", test.err, response.Code, response.Body.String())
		}
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPost, activationPath, strings.NewReader(`{"expected_active_revision_id":null}`))
	if response.Code != 503 {
		t.Fatalf("missing manager = %d", response.Code)
	}
}
