package redis

import (
	"context"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestProgressCacheBoundedAndTenantIsolated(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 120)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	snapshot := provider.ExecutionSnapshot{TenantID: ulid.Make().String(), JobID: ulid.Make().String()}
	key, _ := progressKey(snapshot.TenantID, snapshot.JobID)
	t.Cleanup(func() { client.Del(ctx, key, key+":bytes") })
	event := provider.StreamEvent{Event: "partial", Data: []byte(`{"image":"test"}`)}
	if err := store.Publish(ctx, snapshot, event); err != nil {
		t.Fatal(err)
	}
	events, err := store.ReadProgress(ctx, "ten_"+snapshot.TenantID, "job_"+snapshot.JobID, "")
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	if ttl := client.TTL(ctx, key).Val(); ttl <= 0 {
		t.Fatal("progress does not expire")
	}
	other, err := store.ReadProgress(ctx, ulid.Make().String(), snapshot.JobID, "")
	if err != nil || len(other) != 0 {
		t.Fatal("cross tenant progress")
	}
	next, err := store.ReadProgress(ctx, snapshot.TenantID, snapshot.JobID, events[0].Cursor)
	if err != nil || len(next) != 0 {
		t.Fatal("cursor replayed an event")
	}
	if err := store.Publish(ctx, snapshot, event); err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, snapshot, event); err == nil {
		t.Fatal("byte budget did not stop growth")
	}
}
