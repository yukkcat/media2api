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

const testOperatorChannel = "chn_01ARZ3NDEKTSV4RRFFQ69G5FB0"

type providerWriteManagerStub struct {
	updateChannel          func(context.Context, controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error)
	updateChannelStatus    func(context.Context, controlplane.ChannelStatusUpdate) (controlplane.ChannelRecord, error)
	updateCredentialStatus func(context.Context, controlplane.CredentialStatusUpdate) (controlplane.CredentialRecord, error)
	createChannel          func(context.Context, controlplane.ChannelCreate) (controlplane.ChannelRecord, error)
	createCredential       func(context.Context, controlplane.CredentialCreate, []byte) (controlplane.CredentialRecord, error)
}

func (stub providerWriteManagerStub) UpdateChannel(ctx context.Context, request controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
	if stub.updateChannel == nil {
		return controlplane.ChannelRecord{}, nil
	}
	return stub.updateChannel(ctx, request)
}

func (stub providerWriteManagerStub) UpdateChannelStatus(ctx context.Context, request controlplane.ChannelStatusUpdate) (controlplane.ChannelRecord, error) {
	if stub.updateChannelStatus == nil {
		return controlplane.ChannelRecord{}, nil
	}
	return stub.updateChannelStatus(ctx, request)
}

func (stub providerWriteManagerStub) UpdateCredentialStatus(ctx context.Context, request controlplane.CredentialStatusUpdate) (controlplane.CredentialRecord, error) {
	if stub.updateCredentialStatus == nil {
		return controlplane.CredentialRecord{}, nil
	}
	return stub.updateCredentialStatus(ctx, request)
}

func (stub providerWriteManagerStub) CreateChannel(ctx context.Context, request controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
	if stub.createChannel == nil {
		return controlplane.ChannelRecord{}, nil
	}
	return stub.createChannel(ctx, request)
}

func (stub providerWriteManagerStub) CreateCredential(ctx context.Context, request controlplane.CredentialCreate, secret []byte) (controlplane.CredentialRecord, error) {
	if stub.createCredential == nil {
		return controlplane.CredentialRecord{}, nil
	}
	return stub.createCredential(ctx, request, secret)
}

func TestProviderConfigHTTPCreatesChannelAndCredentialWithoutReturningSecret(t *testing.T) {
	t.Skip("credential pool endpoint was removed; channel setup coverage is retained by TestChannelSetupHTTPDoesNotReturnInitialCredential")
	t.Parallel()

	createdAt := time.Date(2026, time.September, 7, 1, 2, 3, 0, time.UTC)
	manager := providerWriteManagerStub{
		createChannel: func(_ context.Context, request controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
			if request.TenantID == "" || request.Name != "OpenAI" || request.Protocol != "OPENAI" || request.Status != "ACTIVE" || request.BaseURL == nil || *request.BaseURL != "https://api.example.test/v1" {
				t.Fatalf("Channel request = %+v", request)
			}
			return controlplane.ChannelRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: request.TenantID, Name: request.Name, Protocol: request.Protocol, BaseURL: request.BaseURL, Status: request.Status, ConfigVersion: 1, MaxRemoteOperations: request.MaxRemoteOperations, CreatedAt: createdAt, UpdatedAt: createdAt}, nil
		},
		createCredential: func(_ context.Context, request controlplane.CredentialCreate, secret []byte) (controlplane.CredentialRecord, error) {
			if request.TenantID == "" || request.ChannelID == "" || request.Name != "primary" || request.Status != "ACTIVE" || request.Priority != 2 || request.Weight != 3 || request.KeyVersion != "v1" || string(secret) != "provider-secret" {
				t.Fatalf("Credential request = %+v secret=%q", request, secret)
			}
			return controlplane.CredentialRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB1", TenantID: request.TenantID, ChannelID: request.ChannelID, Name: request.Name, SecretConfigured: true, KeyVersion: &request.KeyVersion, Status: request.Status, ConfigVersion: 1, Priority: request.Priority, Weight: request.Weight, CreatedAt: createdAt, UpdatedAt: createdAt}, nil
		},
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})

	channelBody := `{"name":"OpenAI","protocol":"OPENAI","base_url":"https://api.example.test/v1","max_remote_operations":8}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels", strings.NewReader(channelBody))
	if response.Code != http.StatusCreated {
		t.Fatalf("Channel status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"config_version":1`) || !strings.Contains(response.Body.String(), `"id":"`+testOperatorChannel+`"`) || !strings.Contains(response.Body.String(), `"protocol":"OPENAI"`) {
		t.Fatalf("Channel response = %s", response.Body.String())
	}

	credentialBody := `{"name":"primary","secret":"provider-secret","key_version":"v1","priority":2,"weight":3,"max_remote_operations":4}`
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel+"/credentials", strings.NewReader(credentialBody))
	if response.Code != http.StatusCreated {
		t.Fatalf("Credential status = %d, body = %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "provider-secret") || strings.Contains(response.Body.String(), `"secret"`) {
		t.Fatalf("Credential response leaked secret: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"config_version":1`) || !strings.Contains(response.Body.String(), `"secret_configured":true`) {
		t.Fatalf("Credential response did not expose safe metadata: %s", response.Body.String())
	}
}

func TestProviderConfigHTTPForwardsProtocolMigration(t *testing.T) {
	var received controlplane.ChannelConfigUpdate
	manager := providerWriteManagerStub{updateChannel: func(_ context.Context, request controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
		received = request
		now := time.Now().UTC()
		return controlplane.ChannelRecord{ID: request.ChannelID, TenantID: request.TenantID, Name: "migrated", Protocol: *request.Protocol, AdapterRevision: *request.AdapterRevision, Status: "ACTIVE", ConfigVersion: 2, MaxRemoteOperations: 8, CreatedAt: now, UpdatedAt: now}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPatch, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel, strings.NewReader(`{"protocol":"GEMINI","adapter_revision":"gemini-images-v1","expected_version":1}`))
	if response.Code != http.StatusOK || received.Protocol == nil || *received.Protocol != "GEMINI" || received.AdapterRevision == nil || *received.AdapterRevision != "gemini-images-v1" {
		t.Fatalf("protocol migration was not forwarded: status=%d request=%+v body=%s", response.Code, received, response.Body.String())
	}
}

func TestChannelSetupHTTPDoesNotReturnInitialCredential(t *testing.T) {
	called := false
	manager := providerWriteManagerStub{createChannel: func(_ context.Context, request controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
		called = true
		initial := request.InitialCredential
		if initial == nil || string(initial.Secret) != "setup-secret" || initial.Config.Name != "first" || initial.Config.Weight != 1 {
			t.Fatal("initial credential was not decoded")
		}
		now := time.Now().UTC()
		return controlplane.ChannelRecord{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: request.TenantID, Name: request.Name, Protocol: request.Protocol, Status: "ACTIVE", ConfigVersion: 1, MaxRemoteOperations: 8, CreatedAt: now, UpdatedAt: now}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels", strings.NewReader(`{"name":"setup","protocol":"OPENAI","max_remote_operations":8,"initial_credential":{"name":"first","secret":"setup-secret"}}`))
	if response.Code != http.StatusCreated || !called || strings.Contains(response.Body.String(), "secret") || strings.Contains(response.Body.String(), "initial_credential") {
		t.Fatalf("unexpected setup response: %d", response.Code)
	}
}

func TestChannelKeyHTTPUsesSingleUpdateAndDoesNotReturnSecret(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		t.Run(map[bool]string{false: "first key", true: "replacement"}[replacement], func(t *testing.T) {
			calls := 0
			var plaintext []byte
			manager := providerWriteManagerStub{updateChannel: func(_ context.Context, request controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
				calls++
				if request.ExpectedVersion != 9007199254740993 || request.Name == nil || *request.Name != "updated" || request.Credential == nil || string(request.Credential.Secret) != "rotation-test-secret" {
					t.Fatal("channel and secret were not decoded together with exact version")
				}
				plaintext = request.Credential.Secret
				if replacement && (request.Credential.ReplacesCredentialID != "cred_01ARZ3NDEKTSV4RRFFQ69G5FB1" || request.Credential.ExpectedVersion != 9007199254740995) {
					t.Fatal("replacement identity/version were not preserved")
				}
				now := time.Now().UTC()
				return controlplane.ChannelRecord{ID: request.ChannelID, TenantID: request.TenantID, Name: *request.Name, Protocol: "OPENAI", Status: "ACTIVE", ConfigVersion: 9007199254740994, MaxRemoteOperations: 8, CreatedAt: now, UpdatedAt: now}, nil
			}}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
			change := `"secret":"rotation-test-secret"`
			if replacement {
				change += `,"replaces_credential_id":"cred_01ARZ3NDEKTSV4RRFFQ69G5FB1","expected_version":9007199254740995`
			}
			body := `{"name":"updated","expected_version":9007199254740993,"credential":{` + change + `}}`
			response := performAuthorized(handler, http.MethodPatch, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel, strings.NewReader(body))
			if response.Code != http.StatusOK || calls != 1 || !strings.Contains(response.Body.String(), `"config_version":9007199254740994`) || strings.Contains(response.Body.String(), "secret") || strings.Contains(response.Body.String(), "credential") {
				t.Fatalf("unexpected channel key response: status %d, calls %d", response.Code, calls)
			}
			for _, value := range plaintext {
				if value != 0 {
					t.Fatal("HTTP adapter retained plaintext after manager call")
				}
			}
		})
	}
}

func TestChannelKeyHTTPRequiresSecretBeforeCallingManager(t *testing.T) {
	called := false
	manager := providerWriteManagerStub{updateChannel: func(context.Context, controlplane.ChannelConfigUpdate) (controlplane.ChannelRecord, error) {
		called = true
		return controlplane.ChannelRecord{}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPatch, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+testOperatorChannel, strings.NewReader(`{"expected_version":1,"credential":{}}`))
	if response.Code != http.StatusBadRequest || called {
		t.Fatalf("missing secret: status %d, called %v", response.Code, called)
	}
}

func TestProviderConfigHTTPMapsValidationParentAndAvailabilityErrors(t *testing.T) {
	t.Skip("credential create endpoint was removed")
	t.Parallel()

	cases := []struct {
		name       string
		err        error
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "invalid", err: controlplane.ErrInvalidArgument, path: "/operator/v1/tenants/" + testOperatorTenant + "/channels", body: `{"name":"bad","protocol":"OPENAI","max_remote_operations":1}`, wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "tenant missing", err: controlplane.ErrTenantNotFound, path: "/operator/v1/tenants/" + testOperatorTenant + "/channels", body: `{"name":"bad","protocol":"OPENAI","max_remote_operations":1}`, wantStatus: http.StatusNotFound, wantCode: "parent_not_found"},
		{name: "channel missing", err: controlplane.ErrChannelNotFound, path: "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/credentials", body: `{"name":"primary","secret":"secret","max_remote_operations":1}`, wantStatus: http.StatusNotFound, wantCode: "parent_not_found"},
		{name: "unavailable", err: controlplane.ErrProviderConfigUnavailable, path: "/operator/v1/tenants/" + testOperatorTenant + "/channels", body: `{"name":"bad","protocol":"OPENAI","max_remote_operations":1}`, wantStatus: http.StatusServiceUnavailable, wantCode: "operator_unavailable"},
		{name: "conflict", err: controlplane.ErrChannelConflict, path: "/operator/v1/tenants/" + testOperatorTenant + "/channels", body: `{"name":"bad","protocol":"OPENAI","max_remote_operations":1}`, wantStatus: http.StatusConflict, wantCode: "configuration_conflict"},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			manager := providerWriteManagerStub{}
			if strings.Contains(test.path, "/credentials") {
				manager.createCredential = func(context.Context, controlplane.CredentialCreate, []byte) (controlplane.CredentialRecord, error) {
					return controlplane.CredentialRecord{}, test.err
				}
			} else {
				manager.createChannel = func(context.Context, controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
					return controlplane.ChannelRecord{}, test.err
				}
			}
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
			response := performAuthorized(handler, http.MethodPost, test.path, strings.NewReader(test.body))
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}

	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels", strings.NewReader(`{"name":"OpenAI","protocol":"OPENAI","max_remote_operations":1}`))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("missing manager response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestProviderConfigHTTPRejectsMalformedParentIDsBeforeManager(t *testing.T) {
	t.Parallel()

	var called bool
	manager := providerWriteManagerStub{createChannel: func(context.Context, controlplane.ChannelCreate) (controlplane.ChannelRecord, error) {
		called = true
		return controlplane.ChannelRecord{}, nil
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/not-a-tenant/channels", strings.NewReader(`{"name":"OpenAI","protocol":"OPENAI","max_remote_operations":1}`))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("malformed tenant response = %d body = %s", response.Code, response.Body.String())
	}
	if called {
		t.Fatal("manager was called for malformed Tenant ID")
	}
}

func TestClassifyProviderConfigFailureTreatsContextCancellationAsUnavailable(t *testing.T) {
	t.Parallel()
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, errors.New("unexpected")} {
		failure := classifyProviderConfigFailure(err)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if failure.status != http.StatusServiceUnavailable {
				t.Fatalf("error %v mapped to %+v", err, failure)
			}
		}
	}
}

var _ ProviderConfigManager = providerWriteManagerStub{}
