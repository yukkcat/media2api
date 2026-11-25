package clienttemplatecatalog

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

type loaderFunc func(context.Context) (*customin.MemoryCatalog, error)

func (function loaderFunc) LoadCatalog(ctx context.Context) (*customin.MemoryCatalog, error) {
	return function(ctx)
}

func TestRefreshAtomicallyReplacesTheCompleteCatalog(t *testing.T) {
	t.Parallel()

	oldTemplate := testTemplate(t, "old-v1")
	newTemplate := testTemplate(t, "new-v1")
	retiredTemplate := testTemplate(t, "retired-v1")
	initial := testCatalog(t, oldTemplate)
	next, err := customin.NewMemoryCatalog(newTemplate)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.RegisterRetired(retiredTemplate); err != nil {
		t.Fatal(err)
	}
	module := testModule(t, initial, loaderFunc(func(context.Context) (*customin.MemoryCatalog, error) {
		return next, nil
	}))

	if err := module.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if _, found := module.Resolve(oldTemplate.Revision()); found {
		t.Fatal("old revision remained after complete snapshot replacement")
	}
	if _, found := module.ResolveForCreate(newTemplate.Revision()); !found {
		t.Fatal("published revision is unavailable for create")
	}
	if _, found := module.ResolveForCreate(retiredTemplate.Revision()); found {
		t.Fatal("retired revision is available for create")
	}
	if resolved, createAllowed, found := module.ResolveForIntake(retiredTemplate.Revision()); !found || createAllowed || resolved != retiredTemplate {
		t.Fatalf("retired intake resolution = template:%p create:%t found:%t", resolved, createAllowed, found)
	}
	if _, found := module.Resolve(retiredTemplate.Revision()); !found {
		t.Fatal("retired revision is unavailable for an existing Job read")
	}
	entries, err := module.RuntimeEntries()
	if err != nil || len(entries) != 2 {
		t.Fatalf("runtime entries = %+v %v", entries, err)
	}
	for _, entry := range entries {
		template, active, found := module.ResolveForIntake(entry.Revision)
		if !found || entry.AcceptsNew == nil || *entry.AcceptsNew != active {
			t.Fatalf("runtime lifecycle diverged: %+v", entry)
		}
		digest, err := template.Checksum()
		if err != nil || entry.Checksum != hex.EncodeToString(digest[:]) {
			t.Fatalf("runtime digest diverged: %+v %v", entry, err)
		}
	}
}

func TestRefreshFailureRetainsTheLastValidSnapshot(t *testing.T) {
	t.Parallel()

	initialTemplate := testTemplate(t, "stable-v1")
	loadError := errors.New("database unavailable")
	module := testModule(t, testCatalog(t, initialTemplate), loaderFunc(func(context.Context) (*customin.MemoryCatalog, error) {
		return nil, loadError
	}))

	before, err := module.RuntimeEntries()
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Refresh(context.Background()); !errors.Is(err, loadError) {
		t.Fatalf("Refresh() error = %v, want %v", err, loadError)
	}
	if resolved, found := module.ResolveForCreate(initialTemplate.Revision()); !found || resolved != initialTemplate {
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
	module, err := New(Config{RefreshInterval: 50 * time.Millisecond, RefreshTimeout: 5 * time.Millisecond}, initial, loaderFunc(func(ctx context.Context) (*customin.MemoryCatalog, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Refresh(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Refresh() error = %v, want deadline exceeded", err)
	}
	if resolved, found := module.Resolve(initialTemplate.Revision()); !found || resolved != initialTemplate {
		t.Fatal("timed-out refresh replaced the last valid snapshot")
	}
}

func TestRefreshIsSerializedAndHonorsCallerCancellation(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	next := testCatalog(t, testTemplate(t, "next-v1"))
	module := testModule(t, testCatalog(t, testTemplate(t, "initial-v1")), loaderFunc(func(ctx context.Context) (*customin.MemoryCatalog, error) {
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
	module, err := New(Config{RefreshInterval: 2 * time.Millisecond, RefreshTimeout: time.Millisecond}, testCatalog(t), loaderFunc(func(context.Context) (*customin.MemoryCatalog, error) {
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
	loader := loaderFunc(func(context.Context) (*customin.MemoryCatalog, error) { return catalog, nil })
	for _, test := range []struct {
		name    string
		config  Config
		initial *customin.MemoryCatalog
		loader  Loader
	}{
		{name: "initial", config: Config{RefreshInterval: time.Second, RefreshTimeout: time.Second}, loader: loader},
		{name: "loader", config: Config{RefreshInterval: time.Second, RefreshTimeout: time.Second}, initial: catalog},
		{name: "interval", config: Config{RefreshTimeout: time.Second}, initial: catalog, loader: loader},
		{name: "timeout", config: Config{RefreshInterval: time.Second}, initial: catalog, loader: loader},
		{name: "timeout after interval", config: Config{RefreshInterval: time.Second, RefreshTimeout: 2 * time.Second}, initial: catalog, loader: loader},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(test.config, test.initial, test.loader, nil); err == nil {
				t.Fatal("New() accepted invalid configuration")
			}
		})
	}
	module := testModule(t, catalog, loader)
	var nilContext context.Context
	if err := module.Refresh(nilContext); err == nil {
		t.Fatal("Refresh() accepted nil context")
	}
	if err := module.Run(nilContext); err == nil {
		t.Fatal("Run() accepted nil context")
	}
}

func testModule(t *testing.T, initial *customin.MemoryCatalog, loader Loader) *Module {
	t.Helper()
	module, err := New(Config{RefreshInterval: time.Second, RefreshTimeout: time.Second}, initial, loader, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return module
}

func testCatalog(t *testing.T, templates ...*customin.Template) *customin.MemoryCatalog {
	t.Helper()
	catalog, err := customin.NewMemoryCatalog(templates...)
	if err != nil {
		t.Fatalf("NewMemoryCatalog() error = %v", err)
	}
	return catalog
}

func testTemplate(t *testing.T, revision string) *customin.Template {
	t.Helper()
	template, err := customin.Compile(customin.Definition{
		Revision: revision,
		Mode:     customin.ModeAsync,
		Request: customin.RequestMapping{
			Kind: media.KindImage, Operation: media.OperationGenerate,
			ModelPath: "model", PromptPath: "prompt",
		},
		Response: customin.ResponseMapping{
			Projection: customin.ProjectionMetadata,
			Accepted:   json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Pending:    json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Succeeded:  json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Failed:     json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Canceled:   json.RawMessage(`{"id":{"$ref":"job.id"}}`),
		},
	})
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	return template
}
