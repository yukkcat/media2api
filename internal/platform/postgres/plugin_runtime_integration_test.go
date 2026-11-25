package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
)

func TestPostgresPluginRuntimeHeartbeatAndStop(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repo := NewPluginRuntimeRepository(fixture.pool)
	empty, err := repo.ListNodes(ctx, "api")
	if err != nil || empty.ObservedAt.IsZero() || empty.Nodes == nil || len(empty.Nodes) != 0 {
		t.Fatalf("empty=%+v %v", empty, err)
	}
	api := pluginruntime.Node{ID: strings.Repeat("a", 32), Host: "api-1", Roles: []string{"api"}, Build: "build", LastSeenAt: time.Now().Add(24 * time.Hour), Entries: []pluginruntime.Entry{{Kind: "client", ID: "images", Version: "1.0.0"}}}
	worker := pluginruntime.Node{ID: strings.Repeat("b", 32), Host: "worker-1", Roles: []string{"worker"}, Build: "build"}
	for _, n := range []pluginruntime.Node{api, worker} {
		if err := repo.Heartbeat(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.ListNodes(ctx, "api")
	if err != nil || len(got.Nodes) != 1 {
		t.Fatalf("nodes=%+v %v", got, err)
	}
	first := got.Nodes[0]
	if first.ID != api.ID || first.LastSeenAt.After(got.ObservedAt) || first.StartedAt.IsZero() {
		t.Fatalf("DB timestamps/roles=%+v", got)
	}
	api.Entries[0].Version = "2.0.0"
	if err := repo.Heartbeat(ctx, api); err != nil {
		t.Fatal(err)
	}
	got, err = repo.ListNodes(ctx, "api")
	if err != nil || got.Nodes[0].Entries[0].Version != "2.0.0" || !got.Nodes[0].StartedAt.Equal(first.StartedAt) {
		t.Fatalf("updated=%+v %v", got, err)
	}
	if err := repo.Stop(ctx, api.ID); err != nil {
		t.Fatal(err)
	}
	api.Entries[0].Version = "3.0.0"
	if err := repo.Heartbeat(ctx, api); err != nil {
		t.Fatal(err)
	}
	got, err = repo.ListNodes(ctx, "api")
	if err != nil || got.Nodes[0].StoppedAt == nil || got.Nodes[0].Entries[0].Version != "2.0.0" {
		t.Fatalf("stopped node resurrected: %+v %v", got, err)
	}
	workers, err := repo.ListNodes(ctx, "worker")
	if err != nil || len(workers.Nodes) != 1 || workers.Nodes[0].ID != worker.ID {
		t.Fatalf("workers=%+v %v", workers, err)
	}
	if _, err = fixture.pool.Exec(ctx, `UPDATE plugin_runtime_nodes SET last_seen_at=now()-interval '25 hours' WHERE id=$1`, api.ID); err != nil {
		t.Fatal(err)
	}
	if err = repo.Heartbeat(ctx, worker); err != nil {
		t.Fatal(err)
	}
	got, err = repo.ListNodes(ctx, "api")
	if err != nil || len(got.Nodes) != 0 {
		t.Fatalf("prune=%+v %v", got, err)
	}
	if _, err = repo.ListNodes(ctx, "invalid"); err == nil {
		t.Fatal("invalid role accepted")
	}
}

func TestPostgresPluginRuntimeRejectsCorruptionAndNodeOverflow(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repo := NewPluginRuntimeRepository(fixture.pool)
	node := pluginruntime.Node{ID: fmt.Sprintf("%032x", 0), Host: "api", Roles: []string{"api"}, Build: "test"}
	if err := repo.Heartbeat(ctx, node); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE plugin_runtime_nodes SET catalog='[{"kind":"unsupported"}]'::jsonb`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListNodes(ctx, "api"); err == nil {
		t.Fatal("accepted corrupt persisted catalog")
	}
	if err := repo.Heartbeat(ctx, node); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= pluginruntime.MaxNodes; i++ {
		node.ID = fmt.Sprintf("%032x", i)
		if err := repo.Heartbeat(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ListNodes(ctx, "api"); err == nil {
		t.Fatal("silently returned truncated node status")
	}
}
