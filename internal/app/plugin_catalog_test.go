package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestAppPluginCatalogUsesBuiltinAndTrustedRegistrations(t *testing.T) {
	application := pluginCatalogTestApp(t)
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 40 || page.NextAfter != "" {
		t.Fatalf("expected four public builtin Clients, four builtin Providers and thirty-two trusted plugins: %+v", page)
	}
	want := map[string]string{
		"client/unified-async": "builtin",
		"client/openai-images": "builtin", "client/gemini-images": "builtin",
		"client/platform-images": "builtin", "client/app-test-client": "trusted",
		"provider/openai-images": "builtin", "provider/gemini-images": "builtin",
		"provider/media2api-images": "builtin", "provider/unified-async": "builtin",
		"provider/app-test":  "trusted",
		"client/qwen-images": "trusted", "client/seedream-images": "trusted", "client/grok-images": "trusted",
		"provider/qwen-images": "trusted", "provider/seedream-images": "trusted", "provider/grok-images": "trusted",
	}
	for _, id := range []string{"qwen-native-images", "wan-images", "imagen-images", "ideogram-v4-images", "jimeng-images", "flux-images", "stability-images", "hunyuan-images", "zhipu-images", "minimax-images", "recraft-images", "firefly-images"} {
		want["client/"+id] = "trusted"
		want["provider/"+id] = "trusted"
	}
	for _, descriptor := range page.Data {
		key := descriptor.Manifest.Key
		identity := string(key.Kind) + "/" + key.ID
		if origin, ok := want[identity]; !ok || descriptor.Origin != origin {
			t.Fatalf("unexpected plugin/origin: %+v", descriptor)
		}
		delete(want, identity)
		if identity == "client/unified-async" && (descriptor.ClientPermission != "UNIFIED_ASYNC" || !reflect.DeepEqual(descriptor.Routes, []string{"/v1/jobs", "/v1/jobs/"})) {
			t.Fatalf("async protocol is not discoverable: %+v", descriptor)
		}
		if identity == "client/openai-images" && (key.Version != providerbuiltin.PluginVersion || !reflect.DeepEqual(descriptor.Routes, []string{"/v1/images/edits", "/v1/images/generations", "/v1/images/variations"})) {
			t.Fatalf("native Client declaration changed: %+v", descriptor)
		}
		if identity == "client/app-test-client" && !reflect.DeepEqual(descriptor.Routes, []string{"/v1/app-test/"}) {
			t.Fatalf("trusted Client route missing: %+v", descriptor)
		}
		if identity == "provider/app-test" && (descriptor.ProviderBinding == nil || *descriptor.ProviderBinding != (controlplane.PluginProviderBinding{Protocol: "CUSTOM", AdapterRevision: "plugin/app-test/1"})) {
			t.Fatalf("trusted Provider route binding changed: %+v", descriptor)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing plugins: %v", want)
	}
}

func TestAppPluginCatalogHidesRuntimeOnlyClientProtocols(t *testing.T) {
	application := pluginCatalogTestApp(t)
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{Kind: "client"})
	if err != nil {
		t.Fatal(err)
	}
	for _, descriptor := range page.Data {
		switch descriptor.Manifest.Key.ID {
		case "artifact-ingress", "custom":
			t.Fatalf("runtime-only protocol leaked into public catalog: %s", descriptor.Manifest.Key.ID)
		}
	}
}

func TestOperatorPluginCatalogStartupIsLazyAndStoreFailureIsUnavailable(t *testing.T) {
	application := pluginCatalogTestApp(t)
	config, err := pgxpool.ParseConfig("postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	config.MinConns, config.MinIdleConns, config.MaxConns = 0, 0, 1
	var dials atomic.Int32
	config.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("database I/O is forbidden in the plugin catalog test")
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	handler, err := application.buildOperator(t.Context(), pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dials.Load() != 0 {
		t.Fatalf("operator startup attempted database I/O %d times", dials.Load())
	}
	for _, query := range []string{"", "?kind=client", "?kind=provider"} {
		request := httptest.NewRequest(http.MethodGet, "/operator/v1/plugins"+query, nil)
		request.Header.Set("Authorization", "Bearer "+application.config.OperatorToken)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusServiceUnavailable || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Retry-After") != "1" {
			t.Fatalf("plugin request %s: status=%d headers=%v body=%s", query, response.Code, response.Header(), response.Body.String())
		}
		var body struct {
			Data  json.RawMessage `json:"data"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Data) != 0 || body.Error.Code != "operator_unavailable" || body.Error.Message != "Plugin catalog is temporarily unavailable" {
			t.Fatalf("must return a safe error without a partial builtin snapshot: %s", response.Body.String())
		}
	}
	if dials.Load() == 0 {
		t.Fatal("catalog did not consult the durable plugin store")
	}
}

func TestAppPluginCatalogFailsOnMissingMetadataSeam(t *testing.T) {
	application := New(Config{}, nil, "test")
	application.providerCatalog = struct {
		providerbuiltin.RevisionCatalog
	}{providerbuiltin.DefaultCatalog()}
	if _, err := application.buildPluginCatalog(); err == nil {
		t.Fatal("Operator must not silently invent a default catalog for unknown registrations")
	}
}

func TestAppPluginCatalogPreservesExistingRegistrationLimits(t *testing.T) {
	application := New(Config{}, nil, "test")
	client, err := pluginbridge.NewClient(&catalogTestClient{})
	if err != nil {
		t.Fatal(err)
	}
	prefix := "/v1/" + strings.Repeat("a", 507) + "/"
	if err := application.RegisterTrustedClient(TrustedClientRegistration{Client: client, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	if err := application.RegisterTrustedProvider(pluginbridge.TrustedProviderRegistration{
		Provider: &catalogLongIdentityProvider{}, Authenticate: func(string, http.Header) bool { return true },
	}); err != nil {
		t.Fatal(err)
	}
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatalf("valid startup registration must remain discoverable: %v", err)
	}
	page, err := catalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var clientFound, providerFound bool
	for _, descriptor := range page.Data {
		if descriptor.Origin != "trusted" {
			continue
		}
		if descriptor.Manifest.Key.Kind == publicplugin.PluginKindClient {
			clientFound = clientFound || reflect.DeepEqual(descriptor.Routes, []string{prefix})
		} else {
			providerFound = providerFound || (descriptor.ProviderBinding != nil && len(descriptor.ProviderBinding.AdapterRevision) == 256)
		}
	}
	if !clientFound || !providerFound {
		t.Fatalf("long registered metadata was lost: client=%t provider=%t", clientFound, providerFound)
	}
}

type catalogLongIdentityProvider struct{ appTestProvider }

func (*catalogLongIdentityProvider) Manifest() publicplugin.Manifest {
	manifest := (&appTestProvider{}).Manifest()
	manifest.Key.ID, manifest.Key.Version = strings.Repeat("a", 120), strings.Repeat("v", 128)
	return manifest
}

func pluginCatalogTestApp(t *testing.T) *Application {
	t.Helper()
	application := New(Config{
		OperatorToken: strings.Repeat("operator-test-", 3), ProviderKeyVersion: "v1",
		ClientKeyPepper: []byte(strings.Repeat("p", 32)),
	}, nil, "test")
	if err := application.RegisterTrustedProvider(pluginbridge.TrustedProviderRegistration{
		Provider:     &appTestProvider{},
		Authenticate: func(string, http.Header) bool { panic("catalog must not authenticate a Provider request") },
	}); err != nil {
		t.Fatal(err)
	}
	client, err := pluginbridge.NewClient(&catalogTestClient{})
	if err != nil {
		t.Fatal(err)
	}
	if err := application.RegisterTrustedClient(TrustedClientRegistration{Client: client, Prefix: "/v1/app-test/"}); err != nil {
		t.Fatal(err)
	}
	return application
}

type catalogTestClient struct{}

func (*catalogTestClient) Manifest() publicplugin.Manifest {
	return clientRouteManifest("app-test-client", "1", "Application test Client", "metadata only", "image.generate")
}
func (*catalogTestClient) IsClientPlugin() {}
func (*catalogTestClient) Decode(context.Context, publicplugin.InboundRequest) (publicplugin.DecodedRequest, error) {
	panic("catalog must not decode a Client request")
}
func (*catalogTestClient) Render(context.Context, publicplugin.RenderInput) (publicplugin.OutboundResponse, error) {
	panic("catalog must not render a Client response")
}
