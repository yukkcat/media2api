package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

const pluginCatalogPath = "/operator/v1/plugins"

type pluginCatalogReaderFunc func(context.Context, controlplane.PluginCatalogRequest) (controlplane.PluginCatalogPage, error)

func (read pluginCatalogReaderFunc) ListPlugins(ctx context.Context, request controlplane.PluginCatalogRequest) (controlplane.PluginCatalogPage, error) {
	return read(ctx, request)
}

func TestPluginCatalogHTTPListsRealSnapshotWithPaginationAndDirectionFilter(t *testing.T) {
	t.Parallel()
	descriptors := pluginCatalogHTTPDescriptors()
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, descriptors)})
	first := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?limit=2", nil))
	if len(first.Data) != 2 || first.NextAfter == nil || len(first.SnapshotId) != 64 || first.Scope != "operator_process" {
		t.Fatalf("first page = %+v", first)
	}
	if first.Data[0].Manifest.Key.Id != "async" || first.Data[1].Manifest.Key.Id != "openai" || first.Data[0].Manifest.Key.Kind != "client" {
		t.Fatalf("first page identities = %+v", first.Data)
	}
	client := first.Data[0]
	if client.Origin != "builtin" || client.Manifest.ApiVersion != "v1" || client.Manifest.SchemaVersion != "v1" || client.Manifest.Lifecycle != "published" || client.Manifest.Name != "Async image jobs" || len(client.Manifest.Capabilities) != 1 || client.Manifest.Capabilities[0] != "image.generate" || len(client.Routes) != 1 || client.Routes[0] != "POST /v1/images/jobs" || client.ProviderBinding != nil {
		t.Fatalf("client metadata = %+v", client)
	}
	second := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?limit=2&after="+url.QueryEscape(*first.NextAfter), nil))
	if len(second.Data) != 2 || second.NextAfter != nil || second.SnapshotId != first.SnapshotId {
		t.Fatalf("second page = %+v", second)
	}
	provider := second.Data[0]
	if provider.Manifest.Key.Kind != "provider" || provider.Manifest.Key.Id != "gemini" || provider.Manifest.Description == nil || *provider.Manifest.Description != "Gemini native image protocol" || provider.ProviderBinding == nil || provider.ProviderBinding.Protocol != "GEMINI" || provider.ProviderBinding.AdapterRevision != "gemini-generate-content-v1" || provider.Routes == nil || len(provider.Routes) != 0 {
		t.Fatalf("provider metadata = %+v", provider)
	}
	if second.Data[1].Origin != "trusted" || second.Data[1].Manifest.Capabilities == nil || len(second.Data[1].Manifest.Capabilities) != 0 {
		t.Fatalf("trusted metadata = %+v", second.Data[1])
	}
	for _, kind := range []string{"client", "provider"} {
		filtered := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?kind="+kind, nil))
		if len(filtered.Data) != 2 || filtered.NextAfter != nil || filtered.SnapshotId != first.SnapshotId {
			t.Fatalf("%s page = %+v", kind, filtered)
		}
		for _, descriptor := range filtered.Data {
			if string(descriptor.Manifest.Key.Kind) != kind {
				t.Fatalf("%s filter returned %+v", kind, descriptor)
			}
		}
	}
}

func TestPluginCatalogHTTPDefaultPageIsBoundedAndEmptyPagesAreArrays(t *testing.T) {
	t.Parallel()
	descriptors := make([]controlplane.PluginDescriptor, 52)
	for i := range descriptors {
		descriptors[i] = pluginCatalogHTTPDescriptors()[1]
		descriptors[i].Manifest.Key.ID = fmt.Sprintf("client-%03d", i)
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, descriptors)})
	page := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil))
	if len(page.Data) != 50 || page.NextAfter == nil {
		t.Fatalf("default page = %d items, cursor = %v", len(page.Data), page.NextAfter)
	}
	maximum := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?limit=100", nil))
	if len(maximum.Data) != 52 || maximum.NextAfter != nil {
		t.Fatalf("maximum page = %d items, cursor = %v", len(maximum.Data), maximum.NextAfter)
	}
	empty := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?kind=provider", nil))
	if empty.Data == nil || len(empty.Data) != 0 || empty.NextAfter != nil {
		t.Fatalf("empty page = %+v", empty)
	}
}

func TestPluginCatalogHTTPRejectsInvalidQueryAndOpaqueCursors(t *testing.T) {
	t.Parallel()
	catalog := newPluginCatalogHTTPFixture(t, pluginCatalogHTTPDescriptors())
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: catalog})
	queries := []string{
		"kind=video", "kind=CLIENT", "kind=", "limit=0", "limit=-1", "limit=101", "limit=1.5", "limit=no", "limit=9223372036854775808",
		"after=", "after=invalid-cursor", "after=" + strings.Repeat("a", controlplane.MaxPluginCatalogCursorBytes+1),
	}
	for index, query := range queries {
		t.Run(fmt.Sprintf("invalid-%d", index), func(t *testing.T) {
			response := performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?"+query, nil)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
	page := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?kind=client&limit=1", nil))
	response := performAuthorized(handler, http.MethodGet, pluginCatalogPath+"?kind=provider&after="+url.QueryEscape(*page.NextAfter), nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("filter-mismatched cursor = %d %s", response.Code, response.Body.String())
	}
	spec, err := generated.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	for _, parameter := range spec.Paths.Value(pluginCatalogPath).Get.Parameters {
		if parameter.Value.Name == "after" {
			maximum := parameter.Value.Schema.Value.MaxLength
			if maximum == nil || *maximum != controlplane.MaxPluginCatalogCursorBytes {
				t.Fatalf("OpenAPI cursor limit does not match core: %v", maximum)
			}
			return
		}
	}
	t.Fatal("OpenAPI plugin cursor parameter is missing")
}

func TestPluginCatalogHTTPRejectsCursorFromPreviousSnapshot(t *testing.T) {
	t.Parallel()
	descriptors := pluginCatalogHTTPDescriptors()
	oldHandler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, descriptors)})
	oldPage := readPluginCatalogHTTPPage(t, performAuthorized(oldHandler, http.MethodGet, pluginCatalogPath+"?limit=1", nil))
	descriptors[0].Manifest.Description = "new process build metadata"
	newHandler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, descriptors)})
	response := performAuthorized(newHandler, http.MethodGet, pluginCatalogPath+"?after="+url.QueryEscape(*oldPage.NextAfter), nil)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"plugin_catalog_changed"`) {
		t.Fatalf("stale cursor = %d %s", response.Code, response.Body.String())
	}
	freshPage := readPluginCatalogHTTPPage(t, performAuthorized(newHandler, http.MethodGet, pluginCatalogPath, nil))
	if freshPage.SnapshotId == oldPage.SnapshotId || len(freshPage.Data) != len(descriptors) {
		t.Fatalf("refreshed page = %+v", freshPage)
	}
}

func TestPluginCatalogHTTPRequiresOperatorAuthenticationAndNoStore(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	reader := pluginCatalogReaderFunc(func(context.Context, controlplane.PluginCatalogRequest) (controlplane.PluginCatalogPage, error) {
		calls.Add(1)
		return controlplane.PluginCatalogPage{}, nil
	})
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: reader})
	for _, token := range []string{"", "Bearer client-key-is-not-an-operator-token"} {
		request := httptest.NewRequest(http.MethodGet, pluginCatalogPath, nil)
		if token != "" {
			request.Header.Set("Authorization", token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Request-ID") == "" || calls.Load() != 0 {
			t.Fatalf("unauthorized response = %d %s, calls = %d", response.Code, response.Body.String(), calls.Load())
		}
	}
}

func TestPluginCatalogHTTPMapsFailuresWithoutExposingDetails(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid", controlplane.ErrInvalidArgument, 400, "invalid_request"},
		{"changed", controlplane.ErrPluginCatalogChanged, 409, "plugin_catalog_changed"},
		{"unavailable", controlplane.ErrPluginCatalogUnavailable, 503, "operator_unavailable"},
		{"canceled", context.Canceled, 503, "operator_unavailable"},
		{"deadline", context.DeadlineExceeded, 503, "operator_unavailable"},
		{"unexpected", errors.New("unexpected storage error"), 500, "internal_error"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := pluginCatalogReaderFunc(func(context.Context, controlplane.PluginCatalogRequest) (controlplane.PluginCatalogPage, error) {
				return controlplane.PluginCatalogPage{}, fmt.Errorf("private-provider-credential: %w", test.err)
			})
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: reader})
			response := performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
			if response.Code != test.status || !strings.Contains(response.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(response.Body.String(), "private-provider-credential") {
				t.Fatalf("failure = %d %s", response.Code, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "no-store" || test.status == 503 && response.Header().Get("Retry-After") != "1" {
				t.Fatalf("failure headers = %v", response.Header())
			}
		})
	}
	missing := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(missing, http.MethodGet, pluginCatalogPath, nil)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), `"data"`) {
		t.Fatalf("unconfigured catalog must not pretend to be empty: %d %s", response.Code, response.Body.String())
	}
}

func TestPluginCatalogHTTPUsesSharedBoundedOperatorAdmission(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	catalog := newPluginCatalogHTTPFixture(t, pluginCatalogHTTPDescriptors())
	reader := pluginCatalogReaderFunc(func(ctx context.Context, request controlplane.PluginCatalogRequest) (controlplane.PluginCatalogPage, error) {
		close(started)
		<-release
		return catalog.ListPlugins(ctx, request)
	})
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{MaxConcurrentRequests: 1, PluginCatalog: reader})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil)
	}()
	<-started
	// A plugin read occupies the same gate as existing tenant/configuration APIs.
	second := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants", nil)
	close(release)
	first := <-done
	if second.Code != http.StatusServiceUnavailable || second.Header().Get("Retry-After") != "1" || !strings.Contains(second.Body.String(), `"operator_capacity_exhausted"`) {
		t.Fatalf("shared admission = %d %s", second.Code, second.Body.String())
	}
	readPluginCatalogHTTPPage(t, first)
}

func newPluginCatalogHTTPFixture(t *testing.T, descriptors []controlplane.PluginDescriptor) *controlplane.PluginCatalog {
	t.Helper()
	catalog, err := controlplane.NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func readPluginCatalogHTTPPage(t *testing.T, response *httptest.ResponseRecorder) generated.PluginCatalogPage {
	t.Helper()
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Request-ID") == "" {
		t.Fatalf("plugin page = %d %s, headers = %v", response.Code, response.Body.String(), response.Header())
	}
	for _, forbidden := range []string{`"handler"`, `"factory"`, `"credential"`, `"secret"`, `"template_definition"`} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("unexpected executable or secret field %s", forbidden)
		}
	}
	var page generated.PluginCatalogPage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func pluginCatalogHTTPDescriptors() []controlplane.PluginDescriptor {
	manifest := func(kind publicplugin.PluginKind, id, name string) publicplugin.Manifest {
		return publicplugin.Manifest{Key: publicplugin.PluginKey{Kind: kind, ID: id, Version: "v1"}, APIVersion: "v1", SchemaVersion: "v1", Name: name, Capabilities: []string{"image.generate"}, Lifecycle: publicplugin.LifecyclePublished}
	}
	gemini := manifest(publicplugin.PluginKindProvider, "gemini", "Gemini image provider")
	gemini.Description = "Gemini native image protocol"
	trusted := manifest(publicplugin.PluginKindProvider, "trusted-example", "Trusted compiled provider")
	trusted.Capabilities = nil
	return []controlplane.PluginDescriptor{
		{Manifest: gemini, Origin: "builtin", ProviderBinding: &controlplane.PluginProviderBinding{Protocol: "GEMINI", AdapterRevision: "gemini-generate-content-v1"}},
		{Manifest: manifest(publicplugin.PluginKindClient, "openai", "OpenAI images"), Origin: "builtin", Routes: []string{"POST /v1/images/generations"}},
		{Manifest: manifest(publicplugin.PluginKindClient, "async", "Async image jobs"), Origin: "builtin", Routes: []string{"POST /v1/images/jobs"}},
		{Manifest: trusted, Origin: "trusted", ProviderBinding: &controlplane.PluginProviderBinding{Protocol: "CUSTOM", AdapterRevision: "plugin/trusted-example/v1"}},
	}
}

func TestPluginCatalogHTTPPreservesPackageAndExecutionIdentity(t *testing.T) {
	descriptor := pluginCatalogHTTPDescriptors()[1]
	executionKey := descriptor.Manifest.Key
	descriptor.PackageID = "cloud-openai"
	descriptor.ExecutionKey = &executionKey
	descriptor.Manifest.Key.Version = "2.1.0"
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{PluginCatalog: newPluginCatalogHTTPFixture(t, []controlplane.PluginDescriptor{descriptor})})
	page := readPluginCatalogHTTPPage(t, performAuthorized(handler, http.MethodGet, pluginCatalogPath, nil))
	if len(page.Data) != 1 || page.Data[0].PackageId == nil || *page.Data[0].PackageId != "cloud-openai" || page.Data[0].ExecutionKey == nil ||
		page.Data[0].ExecutionKey.Id != executionKey.ID || page.Data[0].ExecutionKey.Version != executionKey.Version || page.Data[0].Manifest.Key.Version != "2.1.0" {
		t.Fatalf("package and executor identities were mixed: %+v", page.Data)
	}
}
