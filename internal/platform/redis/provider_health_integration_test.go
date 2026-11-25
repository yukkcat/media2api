package redis

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/providerhealth"
)

func TestRedisProviderHealthProjectionIsOrderedAndRebuildable(t *testing.T) {
	client, _, domain := newRedisFixture(t)
	_ = domain
	clearProviderHealthTestKeys(t, client)
	policy := providerhealth.DefaultPolicy()
	store, err := NewProviderHealthStore(client, policy)
	if err != nil {
		t.Fatalf("NewProviderHealthStore() error = %v", err)
	}
	ctx := context.Background()
	if _, err := store.Read(ctx, nil); !errors.Is(err, providerhealth.ErrProjectionNotReady) {
		t.Fatalf("Read(before epoch) error = %v", err)
	}
	if err := store.BeginRebuild(ctx, "health_test"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := store.Reset(ctx, "health_test"); err != nil {
		t.Fatalf("Reset() error = %v", err)
	}
	if err := store.PublishReady(ctx, "health_test"); err != nil {
		t.Fatalf("PublishReady() error = %v", err)
	}

	tenant, channel, credential := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	now := time.Now().UTC().Truncate(time.Millisecond)
	failure := providerhealth.Observation{Sequence: 2, Record: providerhealth.Record{
		SourceAttemptEventID: ulid.Make().String(), TenantID: tenant, JobID: ulid.Make().String(), AttemptID: ulid.Make().String(),
		ChannelID: channel, CredentialID: credential, Scope: providerhealth.ScopeCredential,
		Signal: providerhealth.SignalRateLimited, RetryAfter: 20 * time.Second, OccurredAt: now,
	}}
	if outcome := store.Apply(ctx, []providerhealth.Observation{failure})[0]; outcome != nil {
		t.Fatalf("Apply(failure) error = %v", outcome)
	}
	targets := []providerhealth.Target{
		providerhealth.ChannelTarget(tenant, channel),
		providerhealth.CredentialTarget(tenant, channel, credential),
	}
	snapshot, err := store.Read(ctx, targets)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	credentialState, err := snapshot.Lookup(targets[1])
	if err != nil || !credentialState.CoolingAt(snapshot.CapturedAt()) || credentialState.LastSequence != 2 {
		t.Fatalf("Credential state = %+v, error = %v", credentialState, err)
	}
	channelState, err := snapshot.Lookup(targets[0])
	if err != nil || channelState.Exists() {
		t.Fatalf("Channel state = %+v, error = %v", channelState, err)
	}

	stale := failure
	stale.Sequence = 1
	stale.Signal = providerhealth.SignalAuthentication
	if outcome := store.Apply(ctx, []providerhealth.Observation{stale})[0]; outcome != nil {
		t.Fatalf("Apply(stale) error = %v", outcome)
	}
	recovered := failure
	recovered.Sequence = 3
	recovered.Scope = providerhealth.ScopeRoute
	recovered.Signal = providerhealth.SignalRecovered
	recovered.RetryAfter = 0
	if outcome := store.Apply(ctx, []providerhealth.Observation{recovered})[0]; outcome != nil {
		t.Fatalf("Apply(recovered) error = %v", outcome)
	}
	snapshot, err = store.Read(ctx, targets)
	if err != nil {
		t.Fatalf("Read(recovered) error = %v", err)
	}
	for _, target := range targets {
		state, lookupErr := snapshot.Lookup(target)
		if lookupErr != nil || state.Signal != providerhealth.SignalRecovered || state.CoolingAt(snapshot.CapturedAt()) {
			t.Fatalf("recovered state = %+v, error = %v", state, lookupErr)
		}
	}

	if err := store.BeginRebuild(ctx, "health_rebuild"); err != nil {
		t.Fatalf("BeginRebuild(second) error = %v", err)
	}
	if err := store.Reset(ctx, "health_rebuild"); err != nil {
		t.Fatalf("Reset(second) error = %v", err)
	}
	if _, err := store.Read(ctx, targets); !errors.Is(err, providerhealth.ErrProjectionNotReady) {
		t.Fatalf("Read(during rebuild) error = %v", err)
	}
	if outcome := store.Restore(ctx, "health_rebuild", []providerhealth.Observation{failure, recovered}); outcome[0] != nil || outcome[1] != nil {
		t.Fatalf("Restore() outcomes = %v", outcome)
	}
	if err := store.PublishReady(ctx, "health_rebuild"); err != nil {
		t.Fatalf("PublishReady(second) error = %v", err)
	}
}

func clearProviderHealthTestKeys(t *testing.T, client *goredis.Client) {
	t.Helper()
	clear := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var cursor uint64
		for {
			keys, next, err := client.Scan(ctx, cursor, providerHealthPrefix+"*", 100).Result()
			if err != nil {
				return
			}
			if len(keys) != 0 {
				_ = client.Del(ctx, keys...).Err()
			}
			cursor = next
			if cursor == 0 {
				return
			}
		}
	}
	clear()
	t.Cleanup(clear)
}
