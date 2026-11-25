package redis

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/scheduling"
)

// This test models a complete loss of one scheduling domain's Redis keys. The
// durable source is represented by the rebuild source fake; the Redis store is
// real Valkey, so the epoch fence and Lua protocols are exercised together.
func TestRedisLossBlocksUntilEpochRebuildConverges(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	ctx := context.Background()
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	permitRequest := redisLossPermitRequest(domain.String(), item.TenantID)

	if err := store.BeginRebuild(ctx, domain.String(), "seed-generation"); err != nil {
		t.Fatalf("BeginRebuild(seed) error = %v", err)
	}
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal rebuild Work Item: %v", err)
	}
	envelope := scheduling.OutboxEnvelope{
		OutboxID:         item.OutboxID,
		TenantID:         item.TenantID,
		JobID:            item.JobID,
		JobVersion:       item.JobVersion,
		SchedulingDomain: domain.String(),
		Action:           item.Action,
		Payload:          payload,
		AttemptCount:     1,
	}
	if outcome := store.Project(ctx, []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("seed Work Item projection = %+v", outcome)
	}
	if err := store.PublishReady(ctx, domain.String(), "seed-generation"); err != nil {
		t.Fatalf("PublishReady(seed) error = %v", err)
	}
	acquired, err := store.AcquirePermits(ctx, permitRequest)
	if err != nil || !acquired.Acquired {
		t.Fatalf("seed AcquirePermits() = %+v, error %v", acquired, err)
	}

	if err := deleteRedisDomain(ctx, client, domain); err != nil {
		t.Fatalf("simulate Redis loss: %v", err)
	}
	if _, exists, err := store.ReadEpoch(ctx, domain.String()); err != nil || exists {
		t.Fatalf("epoch after Redis loss = exists %t, error %v; want absent", exists, err)
	}
	if _, found, err := store.Reserve(ctx, scheduling.ReservationRequest{
		Domain: domain.String(),
		Policy: scheduling.DefaultReservationPolicy(),
	}); found || !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("Reserve() during Redis loss = found %t, error %v; want epoch fence", found, err)
	}
	if result, err := store.AcquirePermits(ctx, permitRequest); result.Acquired || !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("AcquirePermits() during Redis loss = %+v, error %v; want epoch fence", result, err)
	}

	source := &redisLossRebuildSource{
		domain:   domain.String(),
		envelope: envelope,
		permit:   permitRequest,
	}
	coordinator, err := scheduling.NewRebuildCoordinator(
		scheduling.RebuildCoordinatorConfig{
			Domain:         domain.String(),
			BatchSize:      16,
			ReleaseTimeout: time.Second,
		},
		store,
		source,
		store,
		store,
		redisLossGeneration{},
	)
	if err != nil {
		t.Fatalf("NewRebuildCoordinator() error = %v", err)
	}
	ready, err := coordinator.EnsureReady(ctx)
	if err != nil || !ready {
		t.Fatalf("EnsureReady() = ready %t, error %v", ready, err)
	}
	epoch, exists, err := store.ReadEpoch(ctx, domain.String())
	if err != nil || !exists || !epoch.Ready() {
		t.Fatalf("rebuilt epoch = %+v, exists %t, error %v", epoch, exists, err)
	}
	if source.lock.releases != 1 {
		t.Fatalf("rebuild lock releases = %d, want 1", source.lock.releases)
	}

	restored, err := store.AcquirePermits(ctx, permitRequest)
	if err != nil || !restored.Acquired || restored.NewlyAdded {
		t.Fatalf("AcquirePermits() after rebuild = %+v, error %v; want existing restored membership", restored, err)
	}
	reservation, found, err := store.Reserve(ctx, scheduling.ReservationRequest{
		Domain: domain.String(),
		Policy: scheduling.DefaultReservationPolicy(),
	})
	if err != nil || !found || reservation.Item.JobID != item.JobID {
		t.Fatalf("Reserve() after rebuild = %+v, found %t, error %v", reservation, found, err)
	}
	if _, err := store.Acknowledge(ctx, reservation); err != nil {
		t.Fatalf("Acknowledge() after rebuild error = %v", err)
	}
}

func redisLossPermitRequest(domain, tenantID string) scheduling.PermitRequest {
	return scheduling.PermitRequest{
		Domain:    domain,
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{
			{Scope: scheduling.PermitScopeChannel, ScopeID: tenantID, Limit: 4},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 4},
			{Scope: scheduling.PermitScopePublicModel, ScopeID: ulid.Make().String(), Limit: 0},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 4},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 4},
		},
	}
}

func deleteRedisDomain(ctx context.Context, client *goredis.Client, domain scheduling.Domain) error {
	var cursor uint64
	for {
		keys, next, err := client.Scan(ctx, cursor, domain.String()+":*", 256).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := client.Del(ctx, keys...).Err(); err != nil {
				return err
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	// SCAN is allowed to miss keys that are deleted during iteration. The
	// domain is isolated for this test, so a final bounded check is sufficient.
	remaining, err := client.Keys(ctx, domain.String()+":*").Result()
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return client.Del(ctx, remaining...).Err()
	}
	return nil
}

type redisLossRebuildSource struct {
	domain   string
	envelope scheduling.OutboxEnvelope
	permit   scheduling.PermitRequest
	lock     redisLossRebuildLock
}

func (source *redisLossRebuildSource) AcquireRebuildLock(context.Context, string) (scheduling.RebuildLock, bool, error) {
	return &source.lock, true, nil
}

func (source *redisLossRebuildSource) ListRebuildPage(_ context.Context, domain, cursor string, _ int) ([]scheduling.OutboxEnvelope, error) {
	if domain != source.domain {
		return nil, errors.New("unexpected rebuild domain")
	}
	if cursor != "" {
		return nil, nil
	}
	return []scheduling.OutboxEnvelope{source.envelope}, nil
}

func (source *redisLossRebuildSource) ListRemotePermitRebuildPage(_ context.Context, domain, cursor string, _ int) ([]scheduling.PermitRequest, error) {
	if domain != source.domain {
		return nil, errors.New("unexpected permit rebuild domain")
	}
	if cursor != "" {
		return nil, nil
	}
	return []scheduling.PermitRequest{source.permit}, nil
}

type redisLossRebuildLock struct{ releases int }

func (lock *redisLossRebuildLock) Release(context.Context) error {
	lock.releases++
	return nil
}

type redisLossGeneration struct{}

func (redisLossGeneration) New(string) (string, error) { return "redis-loss-rebuilt", nil }

var _ scheduling.RebuildSource = (*redisLossRebuildSource)(nil)
var _ scheduling.RebuildLock = (*redisLossRebuildLock)(nil)
var _ scheduling.GenerationSource = (redisLossGeneration{})
