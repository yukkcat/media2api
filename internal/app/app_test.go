package app

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	clientplugin "github.com/yukkcat/media2api/internal/protocol/inbound/clientplugin"
	"github.com/yukkcat/media2api/internal/provider"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestAPIRunRequiresRedisBeforeOpeningDatabase(t *testing.T) {
	for _, role := range []Role{RoleAPI, RoleAll} {
		application := New(Config{Role: role, DatabaseURL: "postgres://unused.invalid/media2api"}, slog.Default(), "test")
		err := application.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "REDIS_URL is required for the API role") {
			t.Fatalf("role %s startup error = %v", role, err)
		}
	}
}

func TestIngressContentBodyLimitSaturatesInsteadOfOverflowing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		maxObjectBytes int64
		want           int64
	}{
		{maxObjectBytes: 1, want: 2},
		{maxObjectBytes: math.MaxInt64 / 2, want: math.MaxInt64 - 1},
		{maxObjectBytes: math.MaxInt64/2 + 1, want: math.MaxInt64},
		{maxObjectBytes: math.MaxInt64, want: math.MaxInt64},
	}
	for _, test := range tests {
		if got := ingressContentBodyLimit(test.maxObjectBytes); got != test.want {
			t.Errorf("ingressContentBodyLimit(%d) = %d, want %d", test.maxObjectBytes, got, test.want)
		}
	}
}

func TestMountClientProtocolsRoutesNativeAndUnifiedEndpointsIndependently(t *testing.T) {
	t.Parallel()

	unified := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "unified-async")
		writer.WriteHeader(http.StatusAccepted)
	})
	openAI := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "openai-images")
		writer.WriteHeader(http.StatusOK)
	})
	gemini := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "gemini-images")
		writer.WriteHeader(http.StatusOK)
	})
	custom := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "custom-client")
		writer.WriteHeader(http.StatusAccepted)
	})
	platform := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "platform-images")
		writer.WriteHeader(http.StatusOK)
	})
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		protocol := "OPENAI"
		if token == "platform" {
			protocol = "MEDIA2API"
		}
		return intake.AuthenticatedClient{ProtocolMode: "SELECTED", AllowedProtocols: []string{protocol}, TenantID: "tenant", ClientKeyID: token}, nil
	})
	shared, err := newImageProtocolRouter(openAI, platform, authenticator, nil)
	if err != nil {
		t.Fatalf("newImageProtocolRouter() error = %v", err)
	}
	ingress := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Test-Adapter", "artifact-ingress")
		writer.WriteHeader(http.StatusCreated)
	})
	handler, err := mountClientProtocolsWithPlatform(ingress, unified, shared, gemini, nil, []http.Handler{custom}, nil)
	if err != nil {
		t.Fatalf("mountClientProtocols() error = %v", err)
	}

	tests := []struct {
		path    string
		token   string
		adapter string
		status  int
	}{
		{path: "/v1/images/generations", adapter: "openai-images", status: http.StatusOK},
		{path: "/v1/images/edits", adapter: "openai-images", status: http.StatusOK},
		{path: "/v1/images/generations", token: "platform", adapter: "platform-images", status: http.StatusOK},
		{path: "/v1/artifacts/ingress", adapter: "artifact-ingress", status: http.StatusCreated},
		{path: "/v1/artifacts/ingress/ing_test", adapter: "artifact-ingress", status: http.StatusCreated},
		{path: "/v1beta/models/image-pro:generateContent", adapter: "gemini-images", status: http.StatusOK},
		{path: "/v1/images/jobs/job_test", token: "platform", adapter: "platform-images", status: http.StatusOK},
		{path: "/v1/custom/example-v1/jobs", adapter: "custom-client", status: http.StatusAccepted},
		{path: "/v1/jobs", adapter: "unified-async", status: http.StatusAccepted},
		{path: "/v1/jobs/job_test", adapter: "unified-async", status: http.StatusAccepted},
	}
	for _, test := range tests {
		test := test
		t.Run(test.path+"/"+test.token, func(t *testing.T) {
			t.Parallel()
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, test.path, nil)
			if test.token != "" {
				request.Header.Set("Authorization", "Bearer "+test.token)
			}
			handler.ServeHTTP(response, request)
			if response.Code != test.status || response.Header().Get("X-Test-Adapter") != test.adapter {
				t.Fatalf("route %q = status %d adapter %q", test.path, response.Code, response.Header().Get("X-Test-Adapter"))
			}
		})
	}
}

func TestMountClientProtocolsRequiresAllAdapters(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if _, err := mountClientProtocols(nil, handler, handler, handler); err == nil {
		t.Fatal("mountClientProtocols() accepted a nil Artifact Ingress handler")
	}
	if _, err := mountClientProtocols(handler, nil, handler, handler); err == nil {
		t.Fatal("mountClientProtocols() accepted a nil Unified Async handler")
	}
	if _, err := mountClientProtocols(handler, handler, nil, handler); err == nil {
		t.Fatal("mountClientProtocols() accepted a nil OpenAI Images handler")
	}
	if _, err := mountClientProtocols(handler, handler, handler, nil); err == nil {
		t.Fatal("mountClientProtocols() accepted a nil Gemini Images handler")
	}
	if _, err := mountClientProtocols(handler, handler, handler, handler, nil); err == nil {
		t.Fatal("mountClientProtocols() accepted a nil Custom Client Protocol handler")
	}
	if _, err := mountClientProtocols(handler, handler, handler, handler, handler, handler); err == nil {
		t.Fatal("mountClientProtocols() accepted multiple Custom Client Protocol handlers")
	}
}

func TestTrustedClientHandlerOptionsUseHostAdmission(t *testing.T) {
	pluginAdmission, err := clienthttp.NewAdmission(1)
	if err != nil {
		t.Fatal(err)
	}
	bodyAdmission, err := clienthttp.NewBodyAdmission(1024, 512)
	if err != nil {
		t.Fatal(err)
	}
	hostAdmission, err := clienthttp.NewAdmission(8)
	if err != nil {
		t.Fatal(err)
	}
	registration := trustedClientRoute{
		prefix: "/v1/example/",
		config: clientplugin.HandlerOptions{
			MaxConcurrentRequests:       3,
			MaxRequestBodyBytes:         512,
			MaxRequestBodyInFlightBytes: 1024,
			Admission:                   pluginAdmission,
			BodyAdmission:               bodyAdmission,
		},
	}
	options := trustedClientHandlerOptions(registration, hostAdmission)
	if options.Admission != hostAdmission {
		t.Fatal("trusted Client registration replaced the host admission with a plugin admission")
	}
	if options.BodyAdmission != bodyAdmission || options.MaxConcurrentRequests != 3 || options.MaxRequestBodyBytes != 512 || options.MaxRequestBodyInFlightBytes != 1024 {
		t.Fatalf("trusted Client limits were not preserved: %+v", options)
	}
}

func TestRegisterTrustedProviderUsesDatabaseCompatibleRouteIdentity(t *testing.T) {
	application := New(Config{}, nil, "test")
	registration := pluginbridge.TrustedProviderRegistration{
		Provider: &appTestProvider{},
		Authenticate: func(string, http.Header) bool {
			return true
		},
	}
	if err := application.RegisterTrustedProvider(registration); err != nil {
		t.Fatalf("RegisterTrustedProvider() error = %v", err)
	}
	if len(application.trustedProviderRevisions) != 1 {
		t.Fatalf("trusted Provider revisions = %d, want 1", len(application.trustedProviderRevisions))
	}
	revision, ok := application.providerCatalog.Resolve(provider.ExecutionSnapshot{
		Protocol:        "CUSTOM",
		AdapterRevision: "plugin/app-test/1",
	})
	if !ok || revision.TemplateRevision != "" {
		t.Fatalf("trusted Provider route identity = %+v, found=%t", revision, ok)
	}
}

type appTestProvider struct{}

func (*appTestProvider) Manifest() publicplugin.Manifest {
	return publicplugin.Manifest{
		Key:           publicplugin.PluginKey{Kind: publicplugin.PluginKindProvider, ID: "app-test", Version: "1"},
		APIVersion:    publicplugin.APIVersionV1,
		SchemaVersion: publicplugin.SchemaVersionV1,
		Name:          "Application test Provider",
		Lifecycle:     publicplugin.LifecyclePublished,
	}
}

func (*appTestProvider) IsProviderPlugin() {}

func (*appTestProvider) Plan(publicplugin.PlanInput) publicplugin.CapabilityDecision {
	return publicplugin.LosslessCapability()
}

func (*appTestProvider) Submit(context.Context, publicplugin.Attempt) publicplugin.Submission {
	return publicplugin.Submission{Disposition: publicplugin.SubmissionAccepted, Remote: &publicplugin.RemoteOperation{ID: "remote"}}
}

func (*appTestProvider) Poll(context.Context, publicplugin.RemoteOperation) publicplugin.PollResult {
	return publicplugin.PollResult{Disposition: publicplugin.PollPending}
}

func (*appTestProvider) Cancel(context.Context, publicplugin.RemoteOperation) publicplugin.Cancellation {
	return publicplugin.Cancellation{Disposition: publicplugin.CancellationNotSupported}
}

func (*appTestProvider) Reconcile(context.Context, publicplugin.ReconcileRequest) publicplugin.Reconciliation {
	return publicplugin.Reconciliation{Disposition: publicplugin.ReconciliationPending, Remote: &publicplugin.RemoteOperation{ID: "remote"}}
}

var _ publicplugin.Provider = (*appTestProvider)(nil)
