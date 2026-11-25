package operatorhttp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type modelManagementStub struct {
	calls    int
	err      error
	saved    controlplane.ModelConfiguration
	mutation controlplane.ModelMutation
}

func (s *modelManagementStub) record() controlplane.PublicModelRecord {
	return controlplane.PublicModelRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", PublicID: "image", Status: "ACTIVE", CreatedAt: time.Now(), UpdatedAt: time.Now()}
}
func (s *modelManagementStub) SaveModelConfiguration(_ context.Context, r controlplane.ModelConfiguration) (controlplane.PublicModelRecord, error) {
	s.calls++
	s.saved = r
	return s.record(), s.err
}
func (s *modelManagementStub) ChangeModelStatus(_ context.Context, r controlplane.ModelMutation) (controlplane.PublicModelRecord, error) {
	s.calls++
	s.mutation = r
	return s.record(), s.err
}
func (s *modelManagementStub) DeleteManagedModel(_ context.Context, r controlplane.ModelMutation) error {
	s.calls++
	s.mutation = r
	return s.err
}

func TestModelManagementHTTPContract(t *testing.T) {
	base := "/operator/v1/tenants/" + testOperatorTenant
	for _, tc := range []struct{ path, body string }{
		{base + "/model-configurations", `{"public_id":"image","status":"ACTIVE","routes":[{"channel_id":"chn_01ARZ3NDEKTSV4RRFFQ69G5FB1","expected_channel_version":7,"upstream_model_id":"vendor-image","priority":0,"weight":3,"status":"ACTIVE"}]}`},
		{base + "/public-models/pm_01ARZ3NDEKTSV4RRFFQ69G5FB0/status", `{"status":"DISABLED","expected_updated_at":"2026-10-09T00:00:00.123456Z"}`},
		{base + "/public-models/pm_01ARZ3NDEKTSV4RRFFQ69G5FB0/delete", `{"expected_updated_at":"2026-10-09T00:00:00.123456Z"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			stub := &modelManagementStub{}
			h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelManagement: stub})
			response := performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
			if response.Code != 200 || stub.calls != 1 {
				t.Fatalf("response=%d %s calls=%d", response.Code, response.Body.String(), stub.calls)
			}
			if len(stub.saved.Routes) > 0 && (stub.saved.Routes[0].Weight != 3 || stub.saved.Routes[0].ExpectedChannelVersion != 7) {
				t.Fatalf("route projection: %+v", stub.saved)
			}
			if !stub.mutation.ExpectedUpdatedAt.IsZero() && stub.mutation.ExpectedUpdatedAt.Nanosecond() != 123456000 {
				t.Fatal("optimistic timestamp lost precision")
			}
			stub.err = controlplane.ErrChannelVersionConflict
			response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
			if response.Code != 409 || !strings.Contains(response.Body.String(), `"channel_version_conflict"`) {
				t.Fatalf("conflict=%d %s", response.Code, response.Body.String())
			}
			if len(stub.saved.Routes) > 0 {
				stub.err = controlplane.ErrChannelModelNotConfigured
				response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
				if response.Code != 400 || !strings.Contains(response.Body.String(), "channel_model_not_configured") {
					t.Fatalf("unconfigured model=%d %s", response.Code, response.Body.String())
				}
			}
			if len(stub.saved.Routes) > 0 {
				stub.err = controlplane.ErrPublicModelVersionConflict
				response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
				if response.Code != 409 || !strings.Contains(response.Body.String(), `"model_version_conflict"`) {
					t.Fatalf("model version conflict=%d %s", response.Code, response.Body.String())
				}
				stub.err = controlplane.ErrPublicModelConflict
				response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
				if response.Code != 409 || !strings.Contains(response.Body.String(), `"model_name_conflict"`) {
					t.Fatalf("model name conflict=%d %s", response.Code, response.Body.String())
				}
			}
			stub.err = controlplane.ErrPublicModelNotFound
			response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(tc.body))
			if response.Code != 404 {
				t.Fatalf("not found=%d", response.Code)
			}
			calls := stub.calls
			response = performAuthorized(h, http.MethodPost, tc.path, strings.NewReader(`{}`))
			if response.Code != 400 || stub.calls != calls {
				t.Fatalf("invalid body reached store: %d", response.Code)
			}
		})
	}
}
