package pluginruntime

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type runtimeStoreStub struct {
	heartbeat func(context.Context, Node) error
	stop      func(context.Context, string) error
}

func (s runtimeStoreStub) Heartbeat(ctx context.Context, n Node) error { return s.heartbeat(ctx, n) }
func (s runtimeStoreStub) Stop(ctx context.Context, id string) error   { return s.stop(ctx, id) }

func TestRuntimeCatalogValidation(t *testing.T) {
	code := Entry{Kind: "client", ID: "images", Version: "1.0.0"}
	template := Entry{Kind: "provider", Revision: "plugin-one", Checksum: strings.Repeat("a", 64)}
	for _, entries := range [][]Entry{nil, {code, template}} {
		if _, err := EncodeEntries(entries); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := EncodeEntries(nil)
	if string(raw) != "[]" {
		t.Fatalf("nil catalog = %s", raw)
	}
	for name, entries := range map[string][]Entry{
		"duplicate": {code, code}, "unknown kind": {{Kind: "video", ID: "a", Version: "1"}},
		"code checksum":    {{Kind: "client", ID: "a", Version: "1", Checksum: template.Checksum}},
		"missing digest":   {{Kind: "client", Revision: "rev"}},
		"mixed identity":   {{Kind: "client", ID: "a", Revision: "rev", Checksum: template.Checksum}},
		"uppercase digest": {{Kind: "client", Revision: "rev", Checksum: strings.Repeat("A", 64)}},
		"over budget":      make([]Entry, MaxEntries+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeEntries(entries); err == nil {
				t.Fatal("accepted invalid catalog")
			}
		})
	}
}

func TestReporterImmediatelyReportsAndStopsWithIndependentContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reported Node
	stopped := false
	store := runtimeStoreStub{heartbeat: func(ctx context.Context, n Node) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("heartbeat has no timeout")
		}
		reported = n
		cancel()
		return errors.New("temporary DB error")
	}, stop: func(ctx context.Context, id string) error {
		stopped = true
		if ctx.Err() != nil || id != reported.ID {
			t.Errorf("invalid stop context or identity")
		}
		return nil
	}}
	roles := []string{"api", "worker"}
	reporter, err := NewReporter(store, roles, "test-build", func() ([]Entry, error) { return []Entry{{Kind: "client", ID: "images", Version: "1.0.0"}}, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	roles[0] = "mutated"
	started := time.Now()
	if err := reporter.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second || !stopped || len(reported.ID) != 32 || reported.Host == "" || reported.Roles[0] != "api" || len(reported.Entries) != 1 {
		t.Fatalf("unexpected report: %+v, stopped=%v", reported, stopped)
	}
}

func TestReporterDoesNotPublishFailedOrInvalidSnapshots(t *testing.T) {
	calls := 0
	store := runtimeStoreStub{heartbeat: func(context.Context, Node) error { calls++; return nil }, stop: func(context.Context, string) error { return nil }}
	for _, snapshot := range []func() ([]Entry, error){func() ([]Entry, error) { return nil, errors.New("refresh failure") }, func() ([]Entry, error) { return []Entry{{Kind: "invalid"}}, nil }} {
		reporter, err := NewReporter(store, []string{"api"}, "test", snapshot, nil)
		if err != nil {
			t.Fatal(err)
		}
		if reporter.report(context.Background()) == nil {
			t.Fatal("snapshot failure disappeared")
		}
	}
	if calls != 0 {
		t.Fatalf("published %d invalid snapshots", calls)
	}
}
