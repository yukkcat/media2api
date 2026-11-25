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

type clientKeyWriteManagerStub struct {
	create    func(context.Context, controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error)
	setStatus func(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error)
	delete    func(context.Context, controlplane.ClientKeyDelete) error
}

func (stub clientKeyWriteManagerStub) CreateClientKey(ctx context.Context, request controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error) {
	if stub.create == nil {
		return controlplane.CreatedClientKey{}, nil
	}
	return stub.create(ctx, request)
}

func (stub clientKeyWriteManagerStub) SetClientKeyStatus(ctx context.Context, request controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
	if stub.setStatus == nil {
		return controlplane.ClientKeyRecord{}, nil
	}
	return stub.setStatus(ctx, request)
}

func (stub clientKeyWriteManagerStub) DeleteClientKey(ctx context.Context, request controlplane.ClientKeyDelete) error {
	if stub.delete == nil {
		return nil
	}
	return stub.delete(ctx, request)
}

func TestClientKeyHTTPEmptyModelGrantsRemainAnArray(t *testing.T) {
	t.Parallel()
	for _, grants := range [][]string{nil, {}} {
		record := clientKeyStatusTestRecord("DISABLED", 2)
		record.AllowedModels = grants
		catalog := catalogStub{listClientKeys: func(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ClientKey], error) {
			return controlplane.Page[controlplane.ClientKey]{Data: []controlplane.ClientKey{{
				ID: "ck_" + record.ID, TenantID: "ten_" + record.TenantID,
				KeyPrefix: record.KeyPrefix, Status: record.Status, ConfigVersion: record.ConfigVersion,
				AllowedModels: grants,
				CreatedAt:     record.CreatedAt, UpdatedAt: record.UpdatedAt,
			}}}, nil
		}}
		manager := clientKeyWriteManagerStub{setStatus: func(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
			return record, nil
		}}
		handler := newTestHandler(t, catalog, simulatorStub{}, Options{ClientKeyConfigManager: manager})
		base := "/operator/v1/tenants/ten_" + record.TenantID + "/client-keys"
		listed := performAuthorized(handler, http.MethodGet, base, nil)
		if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"allowed_models":[]`) {
			t.Fatalf("empty-grant list must contain an array: status=%d body=%s", listed.Code, listed.Body.String())
		}
		updated := performAuthorized(handler, http.MethodPatch, base+"/ck_"+record.ID+"/status", strings.NewReader(`{"status":"DISABLED","expected_version":1}`))
		if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), `"allowed_models":[]`) {
			t.Fatalf("empty-grant status response must contain an array: status=%d body=%s", updated.Code, updated.Body.String())
		}
	}
}

func TestClientKeyConfigHTTPCreatesKeyAndReturnsPlaintextOnce(t *testing.T) {
	t.Parallel()
	createdAt := time.Date(2026, time.September, 7, 1, 2, 3, 0, time.UTC)
	manager := clientKeyWriteManagerStub{create: func(_ context.Context, request controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error) {
		if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.Status != "ACTIVE" || len(request.AllowedPublicModelIDs) != 1 || request.AllowedPublicModelIDs[0] != "01ARZ3NDEKTSV4RRFFQ69G5FB0" {
			t.Fatalf("Client Key request = %+v", request)
		}
		return controlplane.CreatedClientKey{
			Token: "m2a_live_0123456789abcdef_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			Record: controlplane.ClientKeyRecord{
				ID: "01ARZ3NDEKTSV4RRFFQ69G5FB1", TenantID: request.TenantID, KeyPrefix: "0123456789abcdef", Status: "ACTIVE", ConfigVersion: 1,

				AllowedModels: []string{"image-pro"}, CreatedAt: createdAt, UpdatedAt: createdAt,
			},
		}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
	body := `{"allowed_public_model_ids":["pm_01ARZ3NDEKTSV4RRFFQ69G5FB0"]}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys", strings.NewReader(body))
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"client_key":"m2a_live_`) || !strings.Contains(response.Body.String(), `"status":"ACTIVE"`) || !strings.Contains(response.Body.String(), `"config_version":1`) {
		t.Fatalf("create response = %s", response.Body.String())
	}
	if strings.Contains(response.Body.String(), "secret_hash") || strings.Contains(response.Body.String(), "hash") {
		t.Fatalf("create response leaked verifier: %s", response.Body.String())
	}
}

func TestClientKeyConfigHTTPMapsErrorsAndMissingManager(t *testing.T) {
	t.Parallel()
	path := "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys"
	body := `{"allowed_public_model_ids":["pm_01ARZ3NDEKTSV4RRFFQ69G5FB0"]}`
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, status: http.StatusBadRequest, code: "invalid_request"},
		{name: "parent missing", err: controlplane.ErrClientKeyModelNotFound, status: http.StatusNotFound, code: "parent_not_found"},
		{name: "conflict", err: controlplane.ErrClientKeyConflict, status: http.StatusConflict, code: "configuration_conflict"},
		{name: "unavailable", err: controlplane.ErrClientKeyConfigUnavailable, status: http.StatusServiceUnavailable, code: "operator_unavailable"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{create: func(context.Context, controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error) {
				return controlplane.CreatedClientKey{}, test.err
			}}})
			response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
			if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager response = %d body = %s", response.Code, response.Body.String())
	}
	response = performAuthorized(handler, http.MethodPost, path, nil)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("missing body response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestClientKeyConfigHTTPRejectsMalformedIDsBeforeManager(t *testing.T) {
	t.Parallel()
	called := false
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{create: func(context.Context, controlplane.ClientKeyCreate) (controlplane.CreatedClientKey, error) {
		called = true
		return controlplane.CreatedClientKey{}, errors.New("manager should not be called")
	}}})
	body := `{"allowed_public_model_ids":["pm_01ARZ3NDEKTSV4RRFFQ69G5FB0"]}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/not-a-tenant/client-keys", strings.NewReader(body))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) || called {
		t.Fatalf("malformed tenant response = %d body = %s called=%v", response.Code, response.Body.String(), called)
	}
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys", strings.NewReader(strings.Replace(body, "pm_01ARZ3NDEKTSV4RRFFQ69G5FB0", "bad-model", 1)))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) || called {
		t.Fatalf("malformed model response = %d body = %s called=%v", response.Code, response.Body.String(), called)
	}
}

var _ ClientKeyConfigManager = clientKeyWriteManagerStub{}
