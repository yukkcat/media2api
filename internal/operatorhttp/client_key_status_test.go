package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

const clientKeyStatusTestPath = "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys/ck_01ARZ3NDEKTSV4RRFFQ69G5FB1/status"

func TestClientKeyStatusHTTPProjectsVersionedMetadata(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"ACTIVE", "DISABLED"} {
		t.Run(status, func(t *testing.T) {
			called := false
			manager := clientKeyWriteManagerStub{setStatus: func(_ context.Context, request controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
				called = true
				if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.ClientKeyID != "01ARZ3NDEKTSV4RRFFQ69G5FB1" || request.Status != status || request.ExpectedVersion != 7 || request.Actor != defaultOperatorActor || request.Reason != "" {
					t.Fatalf("status update = %+v", request)
				}
				return clientKeyStatusTestRecord(status, 8), nil
			}}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
			body := `{"status":"` + status + `","expected_version":7}`
			response := performAuthorized(handler, http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(body))
			if response.Code != http.StatusOK || !called {
				t.Fatalf("response = %d %s, called = %v", response.Code, response.Body.String(), called)
			}
			var payload map[string]json.RawMessage
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if string(payload["config_version"]) != "8" || string(payload["status"]) != `"`+status+`"` || string(payload["id"]) != `"ck_01ARZ3NDEKTSV4RRFFQ69G5FB1"` {
				t.Fatalf("metadata = %s", response.Body.String())
			}
			for _, forbidden := range []string{"client_key", "secret_hash", "token", "secret", "actor", "reason"} {
				if _, exists := payload[forbidden]; exists {
					t.Errorf("unexpected field %q in metadata", forbidden)
				}
			}
			if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Request-ID") == "" {
				t.Fatalf("headers = %v", response.Header())
			}
		})
	}
}

func TestClientKeyStatusHTTPPreservesNoopVersionAndOptionalReason(t *testing.T) {
	t.Parallel()
	manager := clientKeyWriteManagerStub{setStatus: func(_ context.Context, request controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
		if request.Status != "DISABLED" || request.ExpectedVersion != 7 || request.Reason != "" {
			t.Fatalf("status update = %+v", request)
		}
		return clientKeyStatusTestRecord("DISABLED", 7), nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
	response := performAuthorized(handler, http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(`{"status":"DISABLED","expected_version":7}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"config_version":7`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestClientKeyStatusHTTPRejectsInvalidRequestsBeforeManager(t *testing.T) {
	t.Parallel()
	valid := `{"status":"DISABLED","expected_version":1}`
	tests := []struct {
		name string
		path string
		body string
	}{
		{name: "missing body"},
		{name: "null body", body: `null`},
		{name: "empty body", body: `{}`},
		{name: "missing status", body: `{"expected_version":1}`},
		{name: "invalid status", body: `{"status":"PENDING","expected_version":1}`},
		{name: "lowercase status", body: `{"status":"disabled","expected_version":1}`},
		{name: "missing version", body: `{"status":"DISABLED"}`},
		{name: "zero version", body: `{"status":"DISABLED","expected_version":0}`},
		{name: "negative version", body: `{"status":"DISABLED","expected_version":-1}`},
		{name: "fractional version", body: `{"status":"DISABLED","expected_version":1.5}`},
		{name: "string version", body: `{"status":"DISABLED","expected_version":"1"}`},
		{name: "overflow version", body: `{"status":"DISABLED","expected_version":9223372036854775808}`},
		{name: "unknown property", body: `{"status":"DISABLED","expected_version":1,"secret":"x"}`},
		{name: "invalid tenant", path: strings.Replace(clientKeyStatusTestPath, "ten_01ARZ3NDEKTSV4RRFFQ69G5FAV", "invalid", 1), body: valid},
		{name: "invalid key", path: strings.Replace(clientKeyStatusTestPath, "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", "invalid", 1), body: valid},
		{name: "overflow tenant ULID", path: strings.Replace(clientKeyStatusTestPath, "ten_01ARZ3NDEKTSV4RRFFQ69G5FAV", "ten_ZZZZZZZZZZZZZZZZZZZZZZZZZZ", 1), body: valid},
		{name: "overflow key ULID", path: strings.Replace(clientKeyStatusTestPath, "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", "ck_ZZZZZZZZZZZZZZZZZZZZZZZZZZ", 1), body: valid},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{setStatus: func(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
				called = true
				return controlplane.ClientKeyRecord{}, errors.New("unexpected manager call")
			}}})
			path := test.path
			if path == "" {
				path = clientKeyStatusTestPath
			}
			response := performAuthorized(handler, http.MethodPatch, path, strings.NewReader(test.body))
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) || called {
				t.Fatalf("response = %d %s, called = %v", response.Code, response.Body.String(), called)
			}
		})
	}
}

func TestClientKeyStatusHTTPRequiresAuthenticationAndBoundsBody(t *testing.T) {
	t.Parallel()
	called := false
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{setStatus: func(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
		called = true
		return controlplane.ClientKeyRecord{}, errors.New("unexpected manager call")
	}}})
	request := httptest.NewRequest(http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(`{"status":"DISABLED","expected_version":1}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), `"code":"invalid_operator_token"`) || called {
		t.Fatalf("unauthorized response = %d %s, called = %v", response.Code, response.Body.String(), called)
	}
	response = performAuthorized(handler, http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(strings.Repeat(" ", int(maxRequestBodyBytes)+1)))
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) || called {
		t.Fatalf("oversized response = %d %s, called = %v", response.Code, response.Body.String(), called)
	}
}

func TestClientKeyStatusHTTPMapsFailuresWithoutLeakingDetails(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, status: 400, code: "invalid_request"},
		{name: "missing or foreign tenant key", err: fmt.Errorf("%w: internal-key-location", controlplane.ErrClientKeyNotFound), status: 404, code: "client_key_not_found"},
		{name: "stale version including same status", err: fmt.Errorf("%w: internal-key-location", controlplane.ErrClientKeyVersionConflict), status: 409, code: "client_key_version_conflict"},
		{name: "unavailable", err: fmt.Errorf("%w: internal-key-location", controlplane.ErrClientKeyConfigUnavailable), status: 503, code: "operator_unavailable"},
		{name: "canceled", err: context.Canceled, status: 503, code: "operator_unavailable"},
		{name: "timeout", err: context.DeadlineExceeded, status: 503, code: "operator_unavailable"},
		{name: "unexpected", err: errors.New("internal-key-location database credential details"), status: 500, code: "internal_error"},
	}
	body := `{"status":"DISABLED","expected_version":1}`
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: clientKeyWriteManagerStub{setStatus: func(context.Context, controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
				return controlplane.ClientKeyRecord{}, test.err
			}}})
			response := performAuthorized(handler, http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(body))
			if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(response.Body.String(), "internal-key-location") {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
			if test.status == http.StatusServiceUnavailable && response.Header().Get("Retry-After") != "1" {
				t.Fatalf("Retry-After = %q", response.Header().Get("Retry-After"))
			}
		})
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPatch, clientKeyStatusTestPath, strings.NewReader(body))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager response = %d %s", response.Code, response.Body.String())
	}
}

func TestClientKeyCatalogHTTPProjectsConfigurationVersion(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t, catalogStub{listClientKeys: func(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ClientKey], error) {
		return controlplane.Page[controlplane.ClientKey]{Data: []controlplane.ClientKey{{
			ID: "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", TenantID: testOperatorTenant,
			Status: "DISABLED", ConfigVersion: 7,
		}}}, nil
	}}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/client-keys", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"config_version":7`) || strings.Contains(response.Body.String(), `"provider_budget_version"`) {
		t.Fatalf("catalog response = %d %s", response.Code, response.Body.String())
	}
}

func clientKeyStatusTestRecord(status string, version int64) controlplane.ClientKeyRecord {
	now := time.Date(2026, time.September, 10, 1, 2, 3, 0, time.UTC)
	return controlplane.ClientKeyRecord{
		ID: "01ARZ3NDEKTSV4RRFFQ69G5FB1", TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		KeyPrefix: "0123456789abcdef", Status: status, ConfigVersion: version,

		AllowedModels: []string{"image-pro"}, CreatedAt: now, UpdatedAt: now,
	}
}
