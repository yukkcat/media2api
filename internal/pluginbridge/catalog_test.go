package pluginbridge

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/sdk/plugin"
)

func TestNewTrustedRevisionRegistersExactPublicProviderIdentity(t *testing.T) {
	public := &catalogProvider{}
	revision, err := NewTrustedRevision(TrustedProviderRegistration{
		Provider: public,
		Config:   ProviderConfig{MaxOutputBytes: 7},
		Authenticate: func(apiKey string, headers http.Header) bool {
			return apiKey != "" || headers.Get("Authorization") != ""
		},
	})
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	if revision.Protocol != "CUSTOM" || revision.AdapterRevision != "plugin/example/1.0.0" || revision.TemplateRevision != "" {
		t.Fatalf("revision identity = %q/%q/%q", revision.Protocol, revision.AdapterRevision, revision.TemplateRevision)
	}
	catalog, err := providerbuiltin.NewCatalogWithTrustedRevisions(revision)
	if err != nil {
		t.Fatalf("NewCatalogWithTrustedRevisions() error = %v", err)
	}
	snapshot := provider.ExecutionSnapshot{
		ChannelID:       "channel",
		Protocol:        "CUSTOM",
		AdapterRevision: "plugin/example/1.0.0",
		UpstreamModelID: "model",
		Request:         internalRequest(),
	}
	resolved, ok := catalog.Resolve(snapshot)
	if !ok {
		t.Fatal("catalog did not resolve trusted public Provider")
	}
	if resolved.Planner == nil || resolved.Factory == nil || resolved.Authenticate == nil {
		t.Fatalf("resolved revision lost executable seams: %+v", resolved)
	}
	executor, err := resolved.NewExecutor(providerbuiltin.ExecutorConfig{})
	if err != nil {
		t.Fatalf("NewExecutor() error = %v", err)
	}
	bridge, ok := executor.(*Provider)
	if !ok {
		t.Fatalf("executor type = %T, want *pluginbridge.Provider", executor)
	}
	if bridge.config.MaxOutputBytes != 7 {
		t.Fatalf("bridge max output bytes = %d, want registration config", bridge.config.MaxOutputBytes)
	}
	decision := resolved.Planner.PlanSubmission(snapshot.Capability())
	if !decision.IsLossless() {
		t.Fatalf("trusted public planner decision = disposition=%s issue=%+v, want lossless", decision.Disposition, decision.Issue)
	}
}

func TestNewTrustedRevisionUsesFrozenManifestSnapshot(t *testing.T) {
	first := plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "stable", Version: "1"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Stable Provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
	second := first
	second.Key.Version = "attacker"
	second.Name = "Changed Provider"
	public := &driftingCatalogProvider{first: first, second: second}
	_, err := NewTrustedRevision(TrustedProviderRegistration{
		Provider: public,
		Authenticate: func(string, http.Header) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	if public.calls != 1 {
		t.Fatalf("Manifest() calls = %d, want one frozen snapshot", public.calls)
	}
}

func TestNewTrustedRevisionPassesBridgeConfig(t *testing.T) {
	revision, err := NewTrustedRevision(TrustedProviderRegistration{
		Provider: &catalogProvider{},
		Config:   ProviderConfig{MaxOutputBytes: 11},
		Authenticate: func(string, http.Header) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	executor, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{})
	if err != nil {
		t.Fatalf("NewExecutor() error = %v", err)
	}
	bridge, ok := executor.(*Provider)
	if !ok {
		t.Fatalf("executor type = %T, want *Provider", executor)
	}
	if bridge.config.MaxOutputBytes != 11 {
		t.Fatalf("bridge max output bytes = %d, want 11", bridge.config.MaxOutputBytes)
	}
}

func TestNewTrustedRevisionConfiguredFactoryReceivesPerResolutionConfig(t *testing.T) {
	var (
		mu       sync.Mutex
		received []providerbuiltin.ExecutorConfig
	)
	registration := TrustedProviderRegistration{
		Provider: &catalogProvider{},
		NewProvider: func(config providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
			mu.Lock()
			received = append(received, config)
			mu.Unlock()
			return &configuredCatalogProvider{marker: config.BaseURL}, nil
		},
		Config: ProviderConfig{MaxOutputBytes: 23},
		Authenticate: func(string, http.Header) bool {
			return true
		},
	}
	revision, err := NewTrustedRevision(registration)
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	resolverOne := &catalogInputResolver{marker: "one"}
	resolverTwo := &catalogInputResolver{marker: "two"}
	httpOne := &httpx.Client{}
	httpTwo := &httpx.Client{}
	headersOne := http.Header{"X-Route": []string{"one"}}
	headersTwo := http.Header{"X-Route": []string{"two"}}
	configOne := providerbuiltin.ExecutorConfig{
		BaseURL:          "https://one.example",
		APIKey:           "key-one",
		Headers:          headersOne,
		APIVersion:       "v-one",
		PollPathTemplate: "/one/{id}",
		PollMethod:       http.MethodGet,
		CancelPath:       "/one/cancel/{id}",
		CancelMethod:     http.MethodPost,
		HTTP:             httpOne,
		InputResolver:    resolverOne,
		MaxInputBytes:    101,
		MaxOutputBytes:   202,
	}
	configTwo := providerbuiltin.ExecutorConfig{
		BaseURL:          "https://two.example",
		APIKey:           "key-two",
		Headers:          headersTwo,
		APIVersion:       "v-two",
		PollPathTemplate: "/two/{id}",
		PollMethod:       http.MethodPut,
		CancelPath:       "/two/cancel/{id}",
		CancelMethod:     http.MethodDelete,
		HTTP:             httpTwo,
		InputResolver:    resolverTwo,
		MaxInputBytes:    303,
		MaxOutputBytes:   404,
	}
	first, err := revision.NewExecutor(configOne)
	if err != nil {
		t.Fatalf("first NewExecutor() error = %v", err)
	}
	second, err := revision.NewExecutor(configTwo)
	if err != nil {
		t.Fatalf("second NewExecutor() error = %v", err)
	}
	firstBridge, ok := first.(*Provider)
	if !ok {
		t.Fatalf("first executor type = %T, want *Provider", first)
	}
	secondBridge, ok := second.(*Provider)
	if !ok {
		t.Fatalf("second executor type = %T, want *Provider", second)
	}
	if firstBridge == secondBridge {
		t.Fatal("configured factory reused the bridge instance")
	}
	if firstBridge.Delegate() == secondBridge.Delegate() {
		t.Fatal("configured factory reused the Provider delegate")
	}

	mu.Lock()
	got := append([]providerbuiltin.ExecutorConfig(nil), received...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("configured factory calls = %d, want 2", len(got))
	}
	assertExecutorConfigEqual(t, got[0], configOne)
	assertExecutorConfigEqual(t, got[1], configTwo)
	// The constructor receives an isolated Header map, so mutating the caller's
	// map after resolution cannot rewrite the captured per-resolution config.
	headersOne.Set("X-Route", "caller-mutated")
	if got[0].Headers.Get("X-Route") != "one" {
		t.Fatalf("configured factory received caller-owned headers: %q", got[0].Headers.Get("X-Route"))
	}
	if firstBridge.config.MaxOutputBytes != 23 || secondBridge.config.MaxOutputBytes != 23 {
		t.Fatalf("registration bridge config was not applied: %d/%d", firstBridge.config.MaxOutputBytes, secondBridge.config.MaxOutputBytes)
	}
}

func TestNewTrustedRevisionConfiguredFactoryIsolatesConcurrentResolutions(t *testing.T) {
	registration := TrustedProviderRegistration{
		Provider: &catalogProvider{},
		NewProvider: func(config providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
			return &configuredCatalogProvider{marker: config.BaseURL}, nil
		},
		Authenticate: func(string, http.Header) bool { return true },
	}
	revision, err := NewTrustedRevision(registration)
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	const count = 16
	results := make(chan provider.Executor, count)
	errorsCh := make(chan error, count)
	var wg sync.WaitGroup
	for index := 0; index < count; index++ {
		index := index
		wg.Add(1)
		go func() {
			defer wg.Done()
			executor, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{BaseURL: "https://route-" + string(rune('a'+index)) + ".example"})
			if err != nil {
				errorsCh <- err
				return
			}
			results <- executor
		}()
	}
	wg.Wait()
	close(results)
	close(errorsCh)
	for err := range errorsCh {
		t.Fatalf("concurrent NewExecutor() error = %v", err)
	}
	seen := make(map[string]struct{}, count)
	for executor := range results {
		bridge, ok := executor.(*Provider)
		if !ok {
			t.Fatalf("executor type = %T, want *Provider", executor)
		}
		delegate, ok := bridge.Delegate().(*configuredCatalogProvider)
		if !ok {
			t.Fatalf("delegate type = %T, want *configuredCatalogProvider", bridge.Delegate())
		}
		if _, exists := seen[delegate.marker]; exists {
			t.Fatalf("duplicate configured delegate marker %q", delegate.marker)
		}
		seen[delegate.marker] = struct{}{}
	}
	if len(seen) != count {
		t.Fatalf("isolated delegate count = %d, want %d", len(seen), count)
	}
}

func TestNewTrustedRevisionConfiguredFactoryPropagatesError(t *testing.T) {
	sentinel := errors.New("constructor failed")
	revision, err := NewTrustedRevision(TrustedProviderRegistration{
		Provider: &catalogProvider{},
		NewProvider: func(providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
			return nil, sentinel
		},
		Authenticate: func(string, http.Header) bool { return true },
	})
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	if _, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{}); !errors.Is(err, sentinel) {
		t.Fatalf("NewExecutor() error = %v, want wrapped constructor error", err)
	}
}

func TestNewTrustedRevisionConfiguredFactoryRejectsNilProvider(t *testing.T) {
	var typedNil *catalogProvider
	revision, err := NewTrustedRevision(TrustedProviderRegistration{
		Provider: &catalogProvider{},
		NewProvider: func(providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
			return typedNil, nil
		},
		Authenticate: func(string, http.Header) bool { return true },
	})
	if err != nil {
		t.Fatalf("NewTrustedRevision() error = %v", err)
	}
	if _, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{}); !errors.Is(err, ErrNilProvider) {
		t.Fatalf("NewExecutor() error = %v, want ErrNilProvider", err)
	}
}

func TestNewTrustedRevisionConfiguredFactoryRejectsManifestDrift(t *testing.T) {
	prototype := plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "drift", Version: "1"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Drift Provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
	variants := map[string]plugin.Manifest{
		"kind": func() plugin.Manifest {
			manifest := prototype
			manifest.Key.Kind = plugin.PluginKindClient
			return manifest
		}(),
		"id": func() plugin.Manifest {
			manifest := prototype
			manifest.Key.ID = "other"
			return manifest
		}(),
		"version": func() plugin.Manifest {
			manifest := prototype
			manifest.Key.Version = "2"
			return manifest
		}(),
		"api": func() plugin.Manifest {
			manifest := prototype
			manifest.APIVersion = "v2"
			return manifest
		}(),
		"schema": func() plugin.Manifest {
			manifest := prototype
			manifest.SchemaVersion = "v2"
			return manifest
		}(),
		"lifecycle": func() plugin.Manifest {
			manifest := prototype
			manifest.Lifecycle = plugin.LifecycleRetired
			return manifest
		}(),
	}
	for name, drift := range variants {
		t.Run(name, func(t *testing.T) {
			revision, err := NewTrustedRevision(TrustedProviderRegistration{
				Provider: &catalogProvider{manifest: prototype},
				NewProvider: func(providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
					return &catalogProvider{manifest: drift}, nil
				},
				Authenticate: func(string, http.Header) bool { return true },
			})
			if err != nil {
				t.Fatalf("NewTrustedRevision() error = %v", err)
			}
			if _, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{}); err == nil {
				t.Fatal("NewExecutor() accepted manifest drift")
			}
		})
	}
}

func TestNewTrustedRevisionRejectsDraftAndMissingAuthenticator(t *testing.T) {
	for name, registration := range map[string]TrustedProviderRegistration{
		"draft": {
			Provider: &catalogProvider{manifest: plugin.Manifest{
				Key:        plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "draft", Version: "1"},
				APIVersion: plugin.APIVersionV1, SchemaVersion: plugin.SchemaVersionV1,
				Name: "Draft", Lifecycle: plugin.LifecycleDraft,
			}},
			Authenticate: func(string, http.Header) bool { return true },
		},
		"missing authenticator": {Provider: &catalogProvider{}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewTrustedRevision(registration); err == nil {
				t.Fatal("NewTrustedRevision() accepted unsafe registration")
			}
		})
	}
}

func TestNewTrustedRevisionUsesReservedCustomPluginIdentity(t *testing.T) {
	valid := TrustedProviderRegistration{
		Provider: &catalogProvider{},
		Authenticate: func(string, http.Header) bool {
			return true
		},
	}
	custom, err := NewTrustedRevision(valid)
	if err != nil {
		t.Fatalf("NewTrustedRevision() rejected trusted Provider: %v", err)
	}
	if custom.Protocol != "CUSTOM" || custom.AdapterRevision != "plugin/example/1.0.0" || custom.TemplateRevision != "" {
		t.Fatalf("trusted CUSTOM revision identity = %q/%q/%q", custom.Protocol, custom.AdapterRevision, custom.TemplateRevision)
	}

	invalidCustom := valid
	invalidCustom.AdapterRevision = "custom-json/v1"
	if _, err := NewTrustedRevision(invalidCustom); err == nil {
		t.Fatal("NewTrustedRevision() accepted a declarative adapter identity for trusted CUSTOM Provider")
	}
}

type catalogProvider struct {
	manifest plugin.Manifest
}

type configuredCatalogProvider struct {
	catalogProvider
	marker string
}

type catalogInputResolver struct{ marker string }

func (*catalogInputResolver) Open(context.Context, provider.ExecutionSnapshot, coremedia.ArtifactReference) (provider.Input, error) {
	return provider.Input{}, nil
}

func assertExecutorConfigEqual(t *testing.T, got, want providerbuiltin.ExecutorConfig) {
	t.Helper()
	if got.BaseURL != want.BaseURL || got.APIKey != want.APIKey || got.APIVersion != want.APIVersion ||
		got.PollPathTemplate != want.PollPathTemplate || got.PollMethod != want.PollMethod ||
		got.CancelPath != want.CancelPath || got.CancelMethod != want.CancelMethod ||
		got.HTTP != want.HTTP || got.InputResolver != want.InputResolver ||
		got.MaxInputBytes != want.MaxInputBytes || got.MaxOutputBytes != want.MaxOutputBytes {
		t.Fatalf("ExecutorConfig scalar/pointer fields = %#v, want %#v", got, want)
	}
	if got.Headers.Get("X-Route") != want.Headers.Get("X-Route") {
		t.Fatalf("ExecutorConfig headers = %#v, want %#v", got.Headers, want.Headers)
	}
}

type driftingCatalogProvider struct {
	catalogProvider
	first  plugin.Manifest
	second plugin.Manifest
	calls  int
}

func (p *driftingCatalogProvider) Manifest() plugin.Manifest {
	p.calls++
	if p.calls == 1 {
		return p.first
	}
	return p.second
}

func (p *catalogProvider) Manifest() plugin.Manifest {
	if p.manifest.Key.ID != "" {
		return p.manifest
	}
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "example", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Example Provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func (*catalogProvider) IsProviderPlugin() {}

func (*catalogProvider) Plan(plugin.PlanInput) plugin.CapabilityDecision {
	return plugin.LosslessCapability()
}

func (*catalogProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	return plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{ID: "remote"}}
}

func (*catalogProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	return plugin.PollResult{Disposition: plugin.PollPending}
}

func (*catalogProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	return plugin.Cancellation{Disposition: plugin.CancellationNotSupported}
}

func (*catalogProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	return plugin.Reconciliation{Disposition: plugin.ReconciliationPending, Remote: &plugin.RemoteOperation{ID: "remote"}}
}

func internalRequest() coremedia.Request {
	return coremedia.Request{
		Kind:          coremedia.KindImage,
		Operation:     coremedia.OperationGenerate,
		PublicModelID: "model",
		Prompt:        "draw a line",
		Output:        coremedia.OutputOptions{Count: 1},
	}
}

var _ plugin.Provider = (*catalogProvider)(nil)
