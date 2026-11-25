package providertemplatecatalog

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type loaderFunc func(context.Context) (*providerbuiltin.Catalog, error)

func (function loaderFunc) LoadCatalog(ctx context.Context) (*providerbuiltin.Catalog, error) {
	return function(ctx)
}

func TestRefreshAtomicallyReplacesTheCompleteCatalog(t *testing.T) {
	t.Parallel()

	oldTemplate := testTemplate(t, "old-v1")
	newTemplate := testTemplate(t, "new-v1")
	retiredTemplate := testTemplate(t, "retired-v1")
	initial := testCatalog(t, oldTemplate)
	next := testCatalog(t, newTemplate, retiredTemplate)
	module := testModule(t, initial, loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		return next, nil
	}))

	if err := module.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if _, found := module.Resolve(testSnapshot(oldTemplate.Revision())); found {
		t.Fatal("old revision remained after complete snapshot replacement")
	}
	for _, revision := range []string{newTemplate.Revision(), retiredTemplate.Revision()} {
		resolved, found := module.Resolve(testSnapshot(revision))
		if !found || resolved.TemplateRevision != revision || resolved.Template == nil {
			t.Fatalf("Resolve(%q) = %+v, %t", revision, resolved, found)
		}
		planner, plannerFound := module.ResolveCapabilityPlanner(testSnapshot(revision).Capability())
		if !plannerFound || planner == nil {
			t.Fatalf("ResolveCapabilityPlanner(%q) did not return the exact planner", revision)
		}
	}
	if revision, found := module.Resolve(provider.ExecutionSnapshot{Protocol: "FAKE", AdapterRevision: providerfake.AdapterRevision}); !found || revision.Implementation != providerbuiltin.ImplementationFake {
		t.Fatalf("built-in revision after refresh = %+v, %t", revision, found)
	}
	entries, err := module.RuntimeEntries()
	if err != nil {
		t.Fatal(err)
	}
	templates := 0
	for _, entry := range entries {
		if entry.Revision == "" {
			continue
		}
		templates++
		resolved, found := module.Resolve(testSnapshot(entry.Revision))
		if !found {
			t.Fatalf("reported unavailable template: %+v", entry)
		}
		digest, err := resolved.Template.Checksum()
		if err != nil || entry.Checksum != hex.EncodeToString(digest[:]) {
			t.Fatalf("runtime digest diverged: %+v %v", entry, err)
		}
	}
	if templates != 2 {
		t.Fatalf("reported %d templates", templates)
	}
}

func TestRefreshRetainsTrustedProviderRevisions(t *testing.T) {
	t.Parallel()

	trusted := providerbuiltin.Revision{
		Protocol:        "CUSTOM",
		AdapterRevision: "plugin/echo/1",
		Implementation:  providerbuiltin.Implementation("plugin/echo/1"),
		Planner: provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}),
		Factory: func(providerbuiltin.ExecutorConfig) (provider.Executor, error) {
			return &providerfake.Executor{}, nil
		},
		Authenticate: func(string, http.Header) bool { return true },
	}
	initial := testCatalog(t, testTemplate(t, "initial-v1"))
	next := testCatalog(t, testTemplate(t, "next-v1"))
	module, err := New(Config{
		RefreshInterval:  time.Minute,
		RefreshTimeout:   10 * time.Second,
		TrustedRevisions: []providerbuiltin.Revision{trusted},
	}, initial, loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		return next, nil
	}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: "plugin/echo/1"}
	if _, found := module.Resolve(snapshot); !found {
		t.Fatal("trusted Provider was not present in the initial snapshot")
	}
	if err := module.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if revision, found := module.Resolve(snapshot); !found || revision.Implementation != trusted.Implementation {
		t.Fatalf("trusted Provider after refresh = %+v, %t", revision, found)
	}
}

func TestCodePluginDescriptorsFollowCurrentSnapshotAndRetainTrustedMetadata(t *testing.T) {
	t.Parallel()
	trusted := providerbuiltin.Revision{
		Protocol: "CUSTOM", AdapterRevision: "plugin/descriptor-test/1",
		Implementation: providerbuiltin.Implementation("PUBLIC_PLUGIN_V1"),
		PluginManifest: publicplugin.Manifest{
			Key:        publicplugin.PluginKey{Kind: publicplugin.PluginKindProvider, ID: "descriptor-test", Version: "1"},
			APIVersion: publicplugin.APIVersionV1, SchemaVersion: publicplugin.SchemaVersionV1,
			Name: "Descriptor Test", Capabilities: []string{"image.generate"}, Lifecycle: publicplugin.LifecyclePublished,
		},
		Planner: provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			panic("metadata reads must not plan an upstream request")
		}),
		Factory: func(providerbuiltin.ExecutorConfig) (provider.Executor, error) {
			panic("metadata reads must not construct an executor")
		},
		Authenticate: func(string, http.Header) bool { panic("metadata reads must not authenticate") },
	}
	initial := testCatalog(t)
	// Deliberately change descriptive metadata in the loader's replacement
	// snapshot so the test detects an accessor accidentally frozen at startup.
	revisions := make([]providerbuiltin.Revision, 0, 3)
	for _, descriptor := range initial.CodePluginDescriptors() {
		revision, found := initial.Resolve(provider.ExecutionSnapshot{Protocol: descriptor.Protocol, AdapterRevision: descriptor.AdapterRevision})
		if !found {
			t.Fatal("initial descriptor did not resolve")
		}
		revision.PluginManifest.Description = "replacement snapshot"
		revisions = append(revisions, revision)
	}
	fakeRevision, _ := initial.Resolve(provider.ExecutionSnapshot{Protocol: "FAKE", AdapterRevision: providerfake.AdapterRevision})
	revisions = append(revisions, fakeRevision)
	next, err := providerbuiltin.NewCatalog(revisions...)
	if err != nil {
		t.Fatal(err)
	}
	var loadError error
	module, err := New(Config{
		RefreshInterval: time.Minute, RefreshTimeout: 10 * time.Second,
		TrustedRevisions: []providerbuiltin.Revision{trusted},
	}, initial, loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		return next, loadError
	}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	before := module.CodePluginDescriptors()
	if len(before) != len(initial.CodePluginDescriptors())+1 {
		t.Fatalf("unexpected initial descriptor count = %d", len(before))
	}
	if err := module.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	after := module.CodePluginDescriptors()
	if reflect.DeepEqual(before, after) {
		t.Fatal("metadata accessor remained on the initial snapshot")
	}
	if len(after) != len(before) {
		t.Fatalf("unexpected refreshed descriptor count = %d", len(after))
	}
	for _, descriptor := range after {
		if descriptor.Manifest.Key == trusted.PluginManifest.Key {
			if !reflect.DeepEqual(descriptor.Manifest, trusted.PluginManifest) {
				t.Fatal("refresh changed the startup-registered trusted manifest")
			}
		} else if descriptor.Manifest.Description != "replacement snapshot" {
			t.Fatal("refreshed descriptors mixed old and replacement snapshots")
		}
	}
	loadError = errors.New("catalog refresh failed")
	if err := module.Refresh(context.Background()); !errors.Is(err, loadError) {
		t.Fatalf("Refresh() error = %v, want %v", err, loadError)
	}
	if !reflect.DeepEqual(after, module.CodePluginDescriptors()) {
		t.Fatal("failed refresh discarded last-valid metadata")
	}
	after[0].Manifest.Capabilities[0] = "mutated"
	if module.CodePluginDescriptors()[0].Manifest.Capabilities[0] == "mutated" {
		t.Fatal("metadata mutation reached the runtime snapshot")
	}
	for _, empty := range []*Module{nil, {}} {
		if len(empty.CodePluginDescriptors()) != 0 {
			t.Fatal("uninitialized module exposed metadata")
		}
	}
}

func TestRefreshFailureRetainsTheLastValidSnapshot(t *testing.T) {
	t.Parallel()

	initialTemplate := testTemplate(t, "stable-v1")
	loadError := errors.New("database unavailable")
	module := testModule(t, testCatalog(t, initialTemplate), loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		return nil, loadError
	}))
	before, err := module.RuntimeEntries()
	if err != nil {
		t.Fatal(err)
	}

	if err := module.Refresh(context.Background()); !errors.Is(err, loadError) {
		t.Fatalf("Refresh() error = %v, want %v", err, loadError)
	}
	if resolved, found := module.Resolve(testSnapshot(initialTemplate.Revision())); !found || resolved.Template != initialTemplate {
		t.Fatal("failed refresh replaced the last valid snapshot")
	}
	after, err := module.RuntimeEntries()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("failed refresh changed reported snapshot: %v", err)
	}
}

func TestRefreshTimeoutRetainsTheLastValidSnapshot(t *testing.T) {
	t.Parallel()

	initialTemplate := testTemplate(t, "stable-timeout-v1")
	initial := testCatalog(t, initialTemplate)
	module, err := New(Config{RefreshInterval: 50 * time.Millisecond, RefreshTimeout: 5 * time.Millisecond}, initial, loaderFunc(func(ctx context.Context) (*providerbuiltin.Catalog, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Refresh(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Refresh() error = %v, want deadline exceeded", err)
	}
	if resolved, found := module.Resolve(testSnapshot(initialTemplate.Revision())); !found || resolved.Template != initialTemplate {
		t.Fatal("timed-out refresh replaced the last valid snapshot")
	}
}

func TestRefreshIsSerializedAndHonorsCallerCancellation(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	next := testCatalog(t, testTemplate(t, "next-v1"))
	module := testModule(t, testCatalog(t, testTemplate(t, "initial-v1")), loaderFunc(func(ctx context.Context) (*providerbuiltin.Catalog, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return next, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}))

	firstDone := make(chan error, 1)
	go func() { firstDone <- module.Refresh(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first refresh did not enter loader")
	}
	secondContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := module.Refresh(secondContext); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second Refresh() error = %v, want deadline exceeded", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("loader calls = %d, want one serialized call", calls.Load())
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Refresh() error = %v", err)
	}
}

func TestRunRefreshesAndStopsWithItsContext(t *testing.T) {
	t.Parallel()

	refreshed := make(chan struct{}, 1)
	next := testCatalog(t, testTemplate(t, "next-v1"))
	var calls atomic.Int32
	module, err := New(Config{RefreshInterval: 2 * time.Millisecond, RefreshTimeout: time.Millisecond}, testCatalog(t), loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("temporary load failure")
		}
		select {
		case refreshed <- struct{}{}:
		default:
		}
		return next, nil
	}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- module.Run(ctx) }()
	select {
	case <-refreshed:
	case <-time.After(time.Second):
		t.Fatal("Run() did not continue after a failed refresh")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not stop after cancellation")
	}
}

func TestModuleRejectsInvalidConfiguration(t *testing.T) {
	t.Parallel()

	catalog := testCatalog(t)
	loader := loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) { return catalog, nil })
	for _, test := range []struct {
		name    string
		config  Config
		initial *providerbuiltin.Catalog
		loader  Loader
	}{
		{name: "initial", config: Config{RefreshInterval: time.Second, RefreshTimeout: time.Second}, loader: loader},
		{name: "loader", config: Config{RefreshInterval: time.Second, RefreshTimeout: time.Second}, initial: catalog},
		{name: "interval", config: Config{RefreshTimeout: time.Second}, initial: catalog, loader: loader},
		{name: "timeout", config: Config{RefreshInterval: time.Second}, initial: catalog, loader: loader},
		{name: "timeout larger", config: Config{RefreshInterval: time.Second, RefreshTimeout: 2 * time.Second}, initial: catalog, loader: loader},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(test.config, test.initial, test.loader, nil); err == nil {
				t.Fatal("New() accepted invalid configuration")
			}
		})
	}
}

func TestConcurrentResolveAndRefreshAlwaysSeeACompleteCatalog(t *testing.T) {
	t.Parallel()

	first := testTemplate(t, "first-v1")
	second := testTemplate(t, "second-v1")
	firstCatalog := testCatalog(t, first)
	secondCatalog := testCatalog(t, second)
	var next atomic.Bool
	module := testModule(t, firstCatalog, loaderFunc(func(context.Context) (*providerbuiltin.Catalog, error) {
		if next.Load() {
			return secondCatalog, nil
		}
		return firstCatalog, nil
	}))

	errorsChannel := make(chan error, 1)
	finished := make(chan struct{})
	for worker := 0; worker < 16; worker++ {
		go func() {
			for index := 0; index < 1_000; index++ {
				for _, revision := range []string{first.Revision(), second.Revision()} {
					resolved, found := module.Resolve(testSnapshot(revision))
					if found && (resolved.Template == nil || resolved.TemplateRevision != revision) {
						select {
						case errorsChannel <- errors.New("Resolve returned a partial Provider Template Catalog Snapshot"):
						default:
						}
						return
					}
				}
				resolved, found := module.Resolve(provider.ExecutionSnapshot{Protocol: "FAKE", AdapterRevision: providerfake.AdapterRevision})
				if !found || resolved.Implementation != providerbuiltin.ImplementationFake {
					select {
					case errorsChannel <- errors.New("Resolve lost a built-in Provider Adapter revision"):
					default:
					}
					return
				}
			}
			finished <- struct{}{}
		}()
	}
	for index := 0; index < 32; index++ {
		next.Store(index%2 == 0)
		if err := module.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for worker := 0; worker < 16; worker++ {
		select {
		case <-finished:
		case err := <-errorsChannel:
			t.Fatal(err)
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent readers did not finish")
		}
	}
	select {
	case err := <-errorsChannel:
		t.Fatal(err)
	default:
	}
}

func testModule(t *testing.T, initial *providerbuiltin.Catalog, loader Loader) *Module {
	t.Helper()
	module, err := New(Config{RefreshInterval: time.Second, RefreshTimeout: 100 * time.Millisecond}, initial, loader, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return module
}

func testCatalog(t *testing.T, templates ...*providertemplate.Template) *providerbuiltin.Catalog {
	t.Helper()
	catalog, err := providerbuiltin.NewCatalogWithCustomTemplates(templates...)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func testTemplate(t *testing.T, revision string) *providertemplate.Template {
	t.Helper()
	definition := []byte(`{
		"revision":"` + revision + `",
		"protocol":"CUSTOM",
		"capability":{"kinds":["image"],"operations":{"generate":{"maximum_inputs":0}}},
		"submit":{"method":"POST","path":"/generate/{model}","body":{"prompt":{"$ref":"request.prompt"}},"response":{"outputs":{"items_path":"data","data_path":"value","encoding":"base64"}}}
	}`)
	template, err := providertemplate.CompileJSON(definition)
	if err != nil {
		t.Fatal(err)
	}
	return template
}

func testSnapshot(revision string) provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		Protocol:         "CUSTOM",
		AdapterRevision:  providertemplate.AdapterRevision,
		TemplateRevision: revision,
		Request: media.Request{
			Kind:      media.KindImage,
			Operation: media.OperationGenerate,
			Prompt:    "draw",
			Output:    media.OutputOptions{Count: 1},
		},
	}
}
