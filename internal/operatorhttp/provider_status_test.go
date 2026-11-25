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

const providerStatusTestCredential = "cred_01ARZ3NDEKTSV4RRFFQ69G5FB1"

func providerStatusTestPath(kind string) string {
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel
	if kind == "Credential" {
		path += "/credentials/" + providerStatusTestCredential
	}
	return path + "/status"
}

func providerStatusTestManager(check func(controlplane.CredentialStatusUpdate) error, version int64) providerWriteManagerStub {
	now := time.Date(2026, time.September, 10, 1, 2, 3, 0, time.UTC)
	return providerWriteManagerStub{
		updateChannelStatus: func(_ context.Context, request controlplane.ChannelStatusUpdate) (controlplane.ChannelRecord, error) {
			if err := check(controlplane.CredentialStatusUpdate{TenantID: request.TenantID, ChannelID: request.ChannelID,
				Status: request.Status, ExpectedVersion: request.ExpectedVersion, Actor: request.Actor, Reason: request.Reason}); err != nil {
				return controlplane.ChannelRecord{}, err
			}
			return controlplane.ChannelRecord{ID: request.ChannelID, TenantID: request.TenantID, Name: "upstream", Protocol: "OPENAI",
				Status: request.Status, ConfigVersion: version, MaxRemoteOperations: 8, CreatedAt: now, UpdatedAt: now}, nil
		},
		updateCredentialStatus: func(_ context.Context, request controlplane.CredentialStatusUpdate) (controlplane.CredentialRecord, error) {
			if err := check(request); err != nil {
				return controlplane.CredentialRecord{}, err
			}
			keyVersion := "encryption-v31"
			return controlplane.CredentialRecord{ID: request.CredentialID, TenantID: request.TenantID, ChannelID: request.ChannelID, Name: "primary",
				Status: request.Status, ConfigVersion: version, KeyVersion: &keyVersion, SecretConfigured: true,
				Priority: 1, Weight: 2, CreatedAt: now, UpdatedAt: now}, nil
		},
	}
}

func TestProviderStatusHTTPProjectsVersionedMetadata(t *testing.T) {
	t.Skip("credential status endpoint was removed")
	t.Parallel()
	for _, kind := range []string{"Channel", "Credential"} {
		for _, status := range []string{"ACTIVE", "DISABLED"} {
			t.Run(kind+status, func(t *testing.T) {
				called := false
				manager := providerStatusTestManager(func(request controlplane.CredentialStatusUpdate) error {
					called = true
					if request.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || request.ChannelID != "01ARZ3NDEKTSV4RRFFQ69G5FB0" || request.Status != status || request.ExpectedVersion != 7 || request.Actor != defaultOperatorActor || request.Reason != "" {
						t.Fatalf("status update = %+v", request)
					}
					if kind == "Credential" && request.CredentialID != "01ARZ3NDEKTSV4RRFFQ69G5FB1" {
						t.Fatalf("Credential ID = %q", request.CredentialID)
					}
					return nil
				}, 8)
				handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
				body := `{"status":"` + status + `","expected_version":7}`
				response := performAuthorized(handler, http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(body))
				if response.Code != http.StatusOK || !called {
					t.Fatalf("response = %d %s, called = %v", response.Code, response.Body.String(), called)
				}
				var payload map[string]json.RawMessage
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
					t.Fatal(err)
				}
				if string(payload["config_version"]) != "8" || string(payload["status"]) != `"`+status+`"` {
					t.Fatalf("metadata = %s", response.Body.String())
				}
				if kind == "Credential" && (string(payload["key_version"]) != `"encryption-v31"` || string(payload["secret_configured"]) != "true" || string(payload["id"]) != `"`+providerStatusTestCredential+`"`) {
					t.Fatalf("Credential metadata = %s", response.Body.String())
				}
				if kind == "Channel" && string(payload["id"]) != `"`+testOperatorChannel+`"` {
					t.Fatalf("Channel metadata = %s", response.Body.String())
				}
				for _, forbidden := range []string{"secret_envelope", "secret", "token", "actor", "reason"} {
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
}

func TestProviderStatusHTTPPreservesNoopVersionAndOptionalReason(t *testing.T) {
	t.Skip("credential status endpoint was removed")
	t.Parallel()
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			manager := providerStatusTestManager(func(request controlplane.CredentialStatusUpdate) error {
				if request.Status != "DISABLED" || request.ExpectedVersion != 7 || request.Reason != "" {
					t.Fatalf("status update = %+v", request)
				}
				return nil
			}, 7)
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
			response := performAuthorized(handler, http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(`{"status":"DISABLED","expected_version":7}`))
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"config_version":7`) {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestProviderStatusHTTPRejectsInvalidRequestsBeforeManager(t *testing.T) {
	t.Skip("credential status endpoint was removed")
	t.Parallel()
	valid := `{"status":"DISABLED","expected_version":1}`
	cases := []struct {
		name string
		body string
	}{
		{"missing body", ""}, {"null body", `null`}, {"empty body", `{}`},
		{"missing status", `{"expected_version":1}`},
		{"invalid status", `{"status":"PENDING","expected_version":1}`},
		{"lowercase status", `{"status":"disabled","expected_version":1}`},
		{"missing version", `{"status":"DISABLED"}`},
		{"zero version", `{"status":"DISABLED","expected_version":0}`},
		{"negative version", `{"status":"DISABLED","expected_version":-1}`},
		{"fractional version", `{"status":"DISABLED","expected_version":1.5}`},
		{"string version", `{"status":"DISABLED","expected_version":"1"}`},
		{"overflow version", `{"status":"DISABLED","expected_version":9223372036854775808}`},
		{"unknown property", `{"status":"DISABLED","expected_version":1,"secret":"x"}`},
	}
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			called := false
			manager := providerStatusTestManager(func(controlplane.CredentialStatusUpdate) error {
				called = true
				return errors.New("unexpected manager call")
			}, 0)
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
			check := func(path, body string) {
				t.Helper()
				response := performAuthorized(handler, http.MethodPatch, path, strings.NewReader(body))
				if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) || called {
					t.Fatalf("response = %d %s, called = %v", response.Code, response.Body.String(), called)
				}
			}
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) { check(providerStatusTestPath(kind), test.body) })
			}
			ids := []string{testOperatorTenant, testOperatorChannel}
			if kind == "Credential" {
				ids = append(ids, providerStatusTestCredential)
			}
			for _, id := range ids {
				for _, invalid := range []string{"invalid", strings.Split(id, "_")[0] + "_ZZZZZZZZZZZZZZZZZZZZZZZZZZ"} {
					t.Run(invalid, func(t *testing.T) { check(strings.Replace(providerStatusTestPath(kind), id, invalid, 1), valid) })
				}
			}
		})
	}
}

func TestProviderStatusHTTPRequiresAuthenticationAndBoundsBody(t *testing.T) {
	t.Skip("credential status endpoint was removed")
	t.Parallel()
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			called := false
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: providerStatusTestManager(func(controlplane.CredentialStatusUpdate) error {
				called = true
				return errors.New("unexpected manager call")
			}, 0)})
			request := httptest.NewRequest(http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(`{"status":"DISABLED","expected_version":1}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), `"code":"invalid_operator_token"`) || called {
				t.Fatalf("unauthorized response = %d %s, called = %v", response.Code, response.Body.String(), called)
			}
			response = performAuthorized(handler, http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(strings.Repeat(" ", int(maxRequestBodyBytes)+1)))
			if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) || called {
				t.Fatalf("oversized response = %d %s, called = %v", response.Code, response.Body.String(), called)
			}
		})
	}
}

func TestProviderStatusHTTPMapsFailuresWithoutLeakingDetails(t *testing.T) {
	t.Skip("credential status endpoint was removed")
	t.Parallel()
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid argument", controlplane.ErrInvalidArgument, 400, "invalid_request"},
		{"missing tenant", controlplane.ErrTenantNotFound, 404, "configuration_not_found"},
		{"missing channel", fmt.Errorf("%w: private-provider-details", controlplane.ErrChannelNotFound), 404, "configuration_not_found"},
		{"missing credential", fmt.Errorf("%w: private-provider-details", controlplane.ErrCredentialNotFound), 404, "configuration_not_found"},
		{"channel stale version including same status", fmt.Errorf("%w: private-provider-details", controlplane.ErrChannelVersionConflict), 409, "configuration_version_conflict"},
		{"credential stale version including same status", fmt.Errorf("%w: private-provider-details", controlplane.ErrCredentialVersionConflict), 409, "configuration_version_conflict"},
		{"unavailable", fmt.Errorf("%w: private-provider-details", controlplane.ErrProviderConfigUnavailable), 503, "operator_unavailable"},
		{"canceled", context.Canceled, 503, "operator_unavailable"},
		{"timeout", context.DeadlineExceeded, 503, "operator_unavailable"},
		{"unexpected", errors.New("private-provider-details database secrets"), 500, "internal_error"},
	}
	body := `{"status":"DISABLED","expected_version":1}`
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: providerStatusTestManager(func(controlplane.CredentialStatusUpdate) error { return test.err }, 0)})
					response := performAuthorized(handler, http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(body))
					if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(response.Body.String(), "private-provider-details") {
						t.Fatalf("response = %d %s", response.Code, response.Body.String())
					}
					if test.status == http.StatusServiceUnavailable && response.Header().Get("Retry-After") != "1" {
						t.Fatalf("Retry-After = %q", response.Header().Get("Retry-After"))
					}
				})
			}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
			response := performAuthorized(handler, http.MethodPatch, providerStatusTestPath(kind), strings.NewReader(body))
			if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
				t.Fatalf("missing manager response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestProviderCatalogHTTPPreservesConfigurationVersion(t *testing.T) {
	t.Parallel()
	keyVersion := "encryption-v31"
	catalog := providerStatusCatalogStub{catalogStub: catalogStub{listCredentials: func(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.Credential], error) {
		return controlplane.Page[controlplane.Credential]{Data: []controlplane.Credential{{ID: providerStatusTestCredential, TenantID: testOperatorTenant, ChannelID: testOperatorChannel, Status: "DISABLED", ConfigVersion: 8, KeyVersion: &keyVersion}}}, nil
	}}}
	handler := newTestHandler(t, catalog, simulatorStub{}, Options{})
	for _, test := range []struct{ path, version string }{
		{"/operator/v1/tenants/" + testOperatorTenant + "/channels", "7"},
		{"/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/credentials", "8"},
	} {
		response := performAuthorized(handler, http.MethodGet, test.path, nil)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"config_version":`+test.version) {
			t.Fatalf("catalog response = %d %s", response.Code, response.Body.String())
		}
		if test.version == "8" && !strings.Contains(response.Body.String(), `"key_version":"encryption-v31"`) {
			t.Fatalf("Credential metadata = %s", response.Body.String())
		}
		if test.version == "8" {
			for _, forbidden := range []string{`"priority"`, `"weight"`} {
				if strings.Contains(response.Body.String(), forbidden) {
					t.Fatalf("Credential response exposed legacy scheduling field %s: %s", forbidden, response.Body.String())
				}
			}
		}
	}
}

type providerStatusCatalogStub struct{ catalogStub }

func (providerStatusCatalogStub) ListChannels(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.Channel], error) {
	return controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{{ID: testOperatorChannel, TenantID: testOperatorTenant, Status: "DISABLED", ConfigVersion: 7}}}, nil
}
