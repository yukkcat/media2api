package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type runtimeNodesFunc func(context.Context, string) (pluginruntime.Snapshot, error)

func (f runtimeNodesFunc) ListNodes(ctx context.Context, role string) (pluginruntime.Snapshot, error) {
	return f(ctx, role)
}

type runtimeCatalogFunc func(context.Context, PluginCatalogRequest) (PluginCatalogPage, error)

func (f runtimeCatalogFunc) ListPlugins(ctx context.Context, r PluginCatalogRequest) (PluginCatalogPage, error) {
	return f(ctx, r)
}

func TestPluginRuntimeComparesActualTemplatesAndLifecycle(t *testing.T) {
	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	active, inactive := true, false
	for _, kind := range []string{"client", "provider"} {
		for _, lifecycle := range []publicplugin.Lifecycle{publicplugin.LifecyclePublished, publicplugin.LifecycleRetired} {
			t.Run(kind+"/"+string(lifecycle), func(t *testing.T) {
				expected := catalogTestDescriptor(kind, "images", "1.0.0")
				expected.Manifest.Lifecycle = lifecycle
				expected.RuntimeRevision = "plugin-one"
				expected.Checksum = strings.Repeat("a", 64)
				entry := pluginruntime.Entry{Kind: kind, Revision: expected.RuntimeRevision, Checksum: expected.Checksum, AcceptsNew: &active}
				wrongDigest := entry
				wrongDigest.Checksum = strings.Repeat("b", 64)
				retired := entry
				retired.AcceptsNew = &inactive
				nodes := []pluginruntime.Node{
					{ID: "matching", LastSeenAt: now, Entries: []pluginruntime.Entry{entry}},
					{ID: "mismatch", LastSeenAt: now, Entries: []pluginruntime.Entry{wrongDigest}},
					{ID: "missing", LastSeenAt: now},
					{ID: "stale", LastSeenAt: now.Add(-91 * time.Second), Entries: []pluginruntime.Entry{entry}},
					{ID: "stopped", LastSeenAt: now, StoppedAt: &now, Entries: []pluginruntime.Entry{retired}},
				}
				service := NewPluginRuntimeService(runtimeCatalogFunc(func(context.Context, PluginCatalogRequest) (PluginCatalogPage, error) {
					return PluginCatalogPage{SnapshotID: "one", Data: []PluginDescriptor{expected}}, nil
				}), runtimeNodesFunc(func(_ context.Context, role string) (pluginruntime.Snapshot, error) {
					wantRole := "api"
					if kind == "provider" {
						wantRole = "worker"
					}
					if role != wantRole {
						t.Errorf("role=%s", role)
					}
					return pluginruntime.Snapshot{ObservedAt: now, Nodes: nodes}, nil
				}))
				got, err := service.PluginRuntime(context.Background(), PluginRuntimeRequest{Kind: kind, ID: "images", Version: "1.0.0"})
				if err != nil {
					t.Fatal(err)
				}
				activeState, retiredState := "loaded", "loaded"
				if kind == "client" {
					if lifecycle == publicplugin.LifecyclePublished {
						retiredState = "mismatch"
					} else {
						activeState = "mismatch"
					}
				}
				wantStates := []string{activeState, "mismatch", "missing", activeState, retiredState}
				wantLive := []string{"online", "online", "online", "stale", "stopped"}
				for i, n := range got.Nodes {
					if n.State != wantStates[i] || n.Liveness != wantLive[i] {
						t.Errorf("node %d = %+v", i, n)
					}
				}
			})
		}
	}
}

func TestPluginRuntimeCodeAndCatalogFailures(t *testing.T) {
	descriptor := catalogTestDescriptor("client", "images", "1.0.0")
	catalog, err := NewPluginCatalog([]PluginDescriptor{descriptor})
	if err != nil {
		t.Fatal(err)
	}
	nodes := runtimeNodesFunc(func(context.Context, string) (pluginruntime.Snapshot, error) {
		return pluginruntime.Snapshot{ObservedAt: time.Now(), Nodes: []pluginruntime.Node{{LastSeenAt: time.Now(), Entries: []pluginruntime.Entry{{Kind: "client", ID: "images", Version: "1.0.0"}}}}}, nil
	})
	service := NewPluginRuntimeService(catalog, nodes)
	got, err := service.PluginRuntime(context.Background(), PluginRuntimeRequest{"client", "images", "1.0.0"})
	if err != nil || got.Nodes[0].State != "loaded" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, tc := range []struct {
		request PluginRuntimeRequest
		want    error
	}{{PluginRuntimeRequest{"bad", "images", "1.0.0"}, ErrInvalidArgument}, {PluginRuntimeRequest{"client", "absent", "1.0.0"}, ErrPluginNotFound}} {
		if _, err := service.PluginRuntime(context.Background(), tc.request); !errors.Is(err, tc.want) {
			t.Fatalf("error=%v, want %v", err, tc.want)
		}
	}
	for _, mode := range []string{"repeated cursor", "changing empty pages", "mixed snapshots"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			reader := runtimeCatalogFunc(func(context.Context, PluginCatalogRequest) (PluginCatalogPage, error) {
				calls++
				if calls > 200 {
					t.Fatal("unbounded pagination")
				}
				p := PluginCatalogPage{SnapshotID: "first", NextAfter: fmt.Sprint(calls)}
				if mode == "repeated cursor" {
					p.NextAfter = "same"
				}
				if mode == "mixed snapshots" {
					p.Data = []PluginDescriptor{catalogTestDescriptor("client", "other", "1")}
					if calls > 1 {
						p.SnapshotID = "second"
						p.Data = []PluginDescriptor{descriptor}
					}
				}
				return p, nil
			})
			_, err := NewPluginRuntimeService(reader, nodes).PluginRuntime(context.Background(), PluginRuntimeRequest{"client", "images", "1.0.0"})
			if err == nil {
				t.Fatal("accepted invalid catalog pagination")
			}
		})
	}
}
