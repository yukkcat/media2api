package redis

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/scheduling"
)

const testRedisEnvironment = "MEDIA2API_TEST_REDIS_URL"

var redisFixtureSequence atomic.Uint64

func TestRedisEnqueueIsVersionedIdempotentAndBounded(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))

	outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionEnqueuedReady {
		t.Fatalf("first projection = %+v", outcome)
	}
	assertProjectionFields(t, client, domain, item, "1")
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 1)
	assertZSetCardinality(t, client, domain.ReadyTenantsKey(item.Priority), 1)
	assertZSetCardinality(t, client, domain.DelayedKey(), 0)

	outcome = store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionDuplicate {
		t.Fatalf("duplicate projection = %+v", outcome)
	}
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 1)

	newer := item
	newer.JobVersion = 2
	newer.OutboxID = ulid.Make().String()
	newer.Priority = 2
	outcome = store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: newer}})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionEnqueuedReady {
		t.Fatalf("newer projection = %+v", outcome)
	}
	assertProjectionFields(t, client, domain, newer, "2")
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 0)
	assertZSetCardinality(t, client, domain.ReadyTenantsKey(item.Priority), 0)
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, newer.Priority), 1)

	outcome = store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionStale {
		t.Fatalf("stale projection = %+v", outcome)
	}
	assertProjectionFields(t, client, domain, newer, "2")
}

func TestRedisEnqueueUsesDelayedProjectionAndRedisTime(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(time.Hour))
	outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionEnqueuedDelayed {
		t.Fatalf("delayed projection = %+v", outcome)
	}
	assertZSetCardinality(t, client, domain.DelayedKey(), 1)
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 0)
	score, err := client.ZScore(context.Background(), domain.DelayedKey(), item.JobID).Result()
	if err != nil {
		t.Fatalf("ZScore(delayed) error = %v", err)
	}
	if int64(score) != item.AvailableAt.UnixMilli() {
		t.Fatalf("delayed score = %.0f, want %d", score, item.AvailableAt.UnixMilli())
	}
}

func TestRedisDuplicateRepairsIndexesAndExactHash(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	projection := scheduling.Projection{Domain: domain.String(), Item: item}
	if outcome := store.Project(context.Background(), []scheduling.Projection{projection})[0]; outcome.Err != nil {
		t.Fatalf("initial projection = %+v", outcome)
	}
	if err := client.Del(context.Background(), domain.ReadyTenantKey(item.TenantID, item.Priority), domain.ReadyTenantsKey(item.Priority)).Err(); err != nil {
		t.Fatalf("delete Ready indexes: %v", err)
	}
	if err := client.HSet(context.Background(), domain.WorkKey(item.JobID), "unexpected", "must-not-survive").Err(); err != nil {
		t.Fatalf("add unexpected Work Item field: %v", err)
	}

	outcome := store.Project(context.Background(), []scheduling.Projection{projection})[0]
	if outcome.Err != nil || outcome.Code != scheduling.ProjectionDuplicate {
		t.Fatalf("duplicate repair = %+v", outcome)
	}
	assertProjectionFields(t, client, domain, item, "1")
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 1)
	assertZSetCardinality(t, client, domain.ReadyTenantsKey(item.Priority), 1)
}

func TestRedisEnqueueFailsClosedOnCorruptProjection(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if err := client.HSet(context.Background(), domain.WorkKey(item.JobID), "job_version", "1").Err(); err != nil {
		t.Fatalf("seed corrupt projection: %v", err)
	}
	outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]
	if outcome.Err == nil || !outcome.Terminal {
		t.Fatalf("corrupt projection outcome = %+v", outcome)
	}
	assertZSetCardinality(t, client, domain.ReadyTenantKey(item.TenantID, item.Priority), 0)
}

func TestRedisEpochRequiresMatchingRebuildGeneration(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	if _, exists, err := store.ReadEpoch(context.Background(), domain.String()); err != nil || exists {
		t.Fatalf("initial ReadEpoch() = exists %t error %v", exists, err)
	}
	started := time.Now().Add(-time.Second)
	if err := store.BeginRebuild(context.Background(), domain.String(), "epoch_first"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if fields, err := client.HLen(context.Background(), domain.EpochKey()).Result(); err != nil || fields != 4 {
		t.Fatalf("epoch field count = %d, error %v", fields, err)
	}
	epoch, exists, err := store.ReadEpoch(context.Background(), domain.String())
	if err != nil || !exists || epoch.State != scheduling.EpochRebuilding || epoch.Generation != "epoch_first" || epoch.ChangedAt.Before(started) {
		t.Fatalf("rebuilding epoch = %+v exists %t error %v", epoch, exists, err)
	}
	if err := store.PublishReady(context.Background(), domain.String(), "epoch_stale"); err == nil {
		t.Fatal("PublishReady() accepted another generation")
	}
	if err := store.PublishReady(context.Background(), domain.String(), "epoch_first"); err != nil {
		t.Fatalf("PublishReady() error = %v", err)
	}
	epoch, exists, err = store.ReadEpoch(context.Background(), domain.String())
	if err != nil || !exists || !epoch.Ready() {
		t.Fatalf("ready epoch = %+v exists %t error %v", epoch, exists, err)
	}
}

func TestRedisEpochRebuildRepairsUnexpectedFields(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	if err := client.HSet(context.Background(), domain.EpochKey(), "unexpected", "must-not-survive").Err(); err != nil {
		t.Fatalf("seed invalid epoch: %v", err)
	}
	if err := store.BeginRebuild(context.Background(), domain.String(), "epoch_repair"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := client.HSet(context.Background(), domain.EpochKey(), "unexpected", "blocks-publish").Err(); err != nil {
		t.Fatalf("corrupt rebuilding epoch: %v", err)
	}
	if err := store.PublishReady(context.Background(), domain.String(), "epoch_repair"); err == nil {
		t.Fatal("PublishReady() accepted an epoch with unexpected fields")
	}
	if err := store.BeginRebuild(context.Background(), domain.String(), "epoch_repaired"); err != nil {
		t.Fatalf("second BeginRebuild() error = %v", err)
	}
	if err := store.PublishReady(context.Background(), domain.String(), "epoch_repaired"); err != nil {
		t.Fatalf("PublishReady() after repair error = %v", err)
	}
	if epoch, exists, err := store.ReadEpoch(context.Background(), domain.String()); err != nil || !exists || !epoch.Ready() {
		t.Fatalf("repaired epoch = %+v, exists %t, error %v", epoch, exists, err)
	}
}

func TestRedisReserveRequiresReadyEpoch(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("project Work Item = %+v", outcome)
	}
	_, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: scheduling.DefaultReservationPolicy()})
	if reserved {
		t.Fatal("Reserve() returned a reservation before the epoch was ready")
	}
	if !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("Reserve() error = %v, want ErrSchedulerEpochNotReady", err)
	}
	if active, activeErr := client.ZCard(context.Background(), domain.ActiveKey()).Result(); activeErr != nil || active != 0 {
		t.Fatalf("active lease index = %d, error %v; want empty", active, activeErr)
	}
}

func TestRedisPermitAcquisitionRequiresReadyEpoch(t *testing.T) {
	_, store, domain := newRedisFixture(t)
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{{
			Scope:   scheduling.PermitScopeChannel,
			ScopeID: ulid.Make().String(),
			Limit:   1,
		}},
	}
	result, err := store.AcquirePermits(context.Background(), request)
	if result.Acquired || !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("AcquirePermits() = %+v, error %v; want ErrSchedulerEpochNotReady", result, err)
	}
}

func TestRedisPermitReleaseRequiresReadyEpoch(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{{
			Scope:   scheduling.PermitScopeChannel,
			ScopeID: ulid.Make().String(),
			Limit:   1,
		}},
	}
	acquired, err := store.AcquirePermits(context.Background(), request)
	if err != nil || !acquired.Acquired {
		t.Fatalf("AcquirePermits() = %+v, error %v", acquired, err)
	}
	if err := store.BeginRebuild(context.Background(), domain.String(), "release-fence"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := store.ReleasePermits(context.Background(), request); !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("ReleasePermits() error = %v, want ErrSchedulerEpochNotReady", err)
	}
	key := domain.PermitKey(request.Permits[0].Scope, request.Permits[0].ScopeID)
	held, err := client.SIsMember(context.Background(), key, request.AttemptID).Result()
	if err != nil || !held {
		t.Fatalf("permit held during rebuild = %t, error %v; want retained", held, err)
	}
}

func TestRedisPermitRestoreRepairsPartialMembershipDuringRebuild(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	staleScopeID := ulid.Make().String()
	staleKey := domain.PermitKey(scheduling.PermitScopeChannel, staleScopeID)
	if err := client.SAdd(context.Background(), staleKey, ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed stale permit membership: %v", err)
	}
	const generation = "permit-restore"
	if err := store.BeginRebuild(context.Background(), domain.String(), generation); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := store.ResetPermits(context.Background(), domain.String(), generation); err != nil {
		t.Fatalf("ResetPermits() error = %v", err)
	}
	if exists, err := client.Exists(context.Background(), staleKey).Result(); err != nil || exists != 0 {
		t.Fatalf("stale permit key exists = %d, error %v", exists, err)
	}
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 1},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 1},
		},
	}
	permits := request.CanonicalPermits()
	if err := client.SAdd(context.Background(), domain.PermitKey(permits[0].Scope, permits[0].ScopeID), request.AttemptID).Err(); err != nil {
		t.Fatalf("seed partial permit membership: %v", err)
	}
	outcomes := store.RestorePermits(context.Background(), generation, []scheduling.PermitRequest{request})
	if len(outcomes) != 1 || outcomes[0] != nil {
		t.Fatalf("RestorePermits() outcomes = %v", outcomes)
	}
	for _, permit := range permits {
		held, err := client.SIsMember(context.Background(), domain.PermitKey(permit.Scope, permit.ScopeID), request.AttemptID).Result()
		if err != nil || !held {
			t.Fatalf("restored permit %s held = %t, error %v", permit.Scope, held, err)
		}
	}
	if err := store.PublishReady(context.Background(), domain.String(), generation); err != nil {
		t.Fatalf("PublishReady() after permit restore error = %v", err)
	}
}

func TestRedisPermitRestoreRejectsChangedGenerationAndExpiringState(t *testing.T) {
	client, store, domain := newRedisFixture(t)
	if err := store.BeginRebuild(context.Background(), domain.String(), "current-generation"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := store.ResetPermits(context.Background(), domain.String(), "current-generation"); err != nil {
		t.Fatalf("ResetPermits() error = %v", err)
	}
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{{
			Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 1,
		}},
	}
	outcomes := store.RestorePermits(context.Background(), "stale-generation", []scheduling.PermitRequest{request})
	if len(outcomes) != 1 || !errors.Is(outcomes[0], scheduling.ErrSchedulerEpochNotReady) {
		t.Fatalf("stale RestorePermits() outcomes = %v", outcomes)
	}
	key := domain.PermitKey(request.Permits[0].Scope, request.Permits[0].ScopeID)
	if err := client.SAdd(context.Background(), key, ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed expiring permit: %v", err)
	}
	if err := client.Expire(context.Background(), key, time.Minute).Err(); err != nil {
		t.Fatalf("expire permit: %v", err)
	}
	outcomes = store.RestorePermits(context.Background(), "current-generation", []scheduling.PermitRequest{request})
	if len(outcomes) != 1 || !errors.Is(outcomes[0], scheduling.ErrRemotePermitStateCorrupt) {
		t.Fatalf("expiring RestorePermits() outcomes = %v", outcomes)
	}
}

func TestRedisReserveRenewAcknowledgeAndRejectStaleToken(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("project Work Item = %+v", outcome)
	}
	reservation, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: scheduling.DefaultReservationPolicy()})
	if err != nil || !reserved {
		t.Fatalf("Reserve() = %+v, reserved %t, error %v", reservation, reserved, err)
	}
	if tokenTTL, ttlErr := client.PTTL(context.Background(), domain.LeaseKey(item.JobID)).Result(); ttlErr != nil || tokenTTL <= 0 {
		t.Fatalf("lease TTL = %s, error %v; want positive", tokenTTL, ttlErr)
	}
	renewed, err := store.Renew(context.Background(), scheduling.LeaseRenewalRequest{Lease: reservation.Lease, Duration: time.Minute})
	if err != nil {
		t.Fatalf("Renew() error = %v", err)
	}
	if !renewed.ExpiresAt.After(reservation.Lease.ExpiresAt) {
		t.Fatalf("renewed expiration %s did not advance past %s", renewed.ExpiresAt, reservation.Lease.ExpiresAt)
	}
	wrong := reservation
	wrong.Lease.Token = strings.Repeat("B", 43)
	if _, err := store.Acknowledge(context.Background(), wrong); !errors.Is(err, scheduling.ErrActionLeaseLost) {
		t.Fatalf("Acknowledge(wrong token) error = %v, want ErrActionLeaseLost", err)
	}
	acknowledged, err := store.Acknowledge(context.Background(), reservation)
	if err != nil || acknowledged != scheduling.AcknowledgementConsumed {
		t.Fatalf("Acknowledge() = %q, error %v", acknowledged, err)
	}
	if exists, existsErr := client.Exists(context.Background(), domain.WorkKey(item.JobID)).Result(); existsErr != nil || exists != 0 {
		t.Fatalf("Work Hash exists = %d, error %v; want deleted", exists, existsErr)
	}
}

func TestRedisLeaseExpiryMakesWorkReservableAgain(t *testing.T) {
	_, store, domain := readyRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("project Work Item = %+v", outcome)
	}
	policy := scheduling.DefaultReservationPolicy()
	policy.LeaseDuration = 50 * time.Millisecond
	first, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: policy})
	if err != nil || !reserved {
		t.Fatalf("first Reserve() = %+v, reserved %t, error %v", first, reserved, err)
	}
	time.Sleep(100 * time.Millisecond)
	second, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: policy})
	if err != nil || !reserved {
		t.Fatalf("second Reserve() = %+v, reserved %t, error %v", second, reserved, err)
	}
	if second.Item != item || second.Lease.Token == first.Lease.Token {
		t.Fatalf("recovered reservation = %+v, want same Work Item and a new token", second)
	}
}

func TestRedisDelayReleasesActionLeaseAndRetainsWork(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("project Work Item = %+v", outcome)
	}
	reservation, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: scheduling.DefaultReservationPolicy()})
	if err != nil || !reserved {
		t.Fatalf("Reserve() = %+v, reserved %t, error %v", reservation, reserved, err)
	}
	availableAt := time.Now().Add(250 * time.Millisecond).UTC().Truncate(time.Millisecond)
	code, err := store.Delay(context.Background(), scheduling.DelayRequest{Reservation: reservation, AvailableAt: availableAt})
	if err != nil || code != scheduling.DelayScheduled {
		t.Fatalf("Delay() = %q, error %v", code, err)
	}
	if exists, existsErr := client.Exists(context.Background(), domain.LeaseKey(item.JobID)).Result(); existsErr != nil || exists != 0 {
		t.Fatalf("lease exists = %d, error %v; want released", exists, existsErr)
	}
	if delayed, delayedErr := client.ZScore(context.Background(), domain.DelayedKey(), item.JobID).Result(); delayedErr != nil || int64(delayed) != availableAt.UnixMilli() {
		t.Fatalf("delayed score = %.0f, error %v; want %d", delayed, delayedErr, availableAt.UnixMilli())
	}
}

func TestRedisDelayClampsPastAvailableAtToRedisNow(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	item := redisTestWorkItem(time.Now().Add(-time.Minute))
	if outcome := store.Project(context.Background(), []scheduling.Projection{{Domain: domain.String(), Item: item}})[0]; outcome.Err != nil {
		t.Fatalf("project Work Item = %+v", outcome)
	}
	reservation, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: scheduling.DefaultReservationPolicy()})
	if err != nil || !reserved {
		t.Fatalf("Reserve() = %+v, reserved %t, error %v", reservation, reserved, err)
	}
	past := time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond)
	code, err := store.Delay(context.Background(), scheduling.DelayRequest{Reservation: reservation, AvailableAt: past})
	if err != nil || code != scheduling.DelayScheduled {
		t.Fatalf("Delay(past) = %q, error %v", code, err)
	}
	score, err := client.ZScore(context.Background(), domain.DelayedKey(), item.JobID).Result()
	if err != nil {
		t.Fatalf("ZScore(delayed) error = %v", err)
	}
	if int64(score) <= past.UnixMilli() {
		t.Fatalf("delayed score = %.0f; want a Redis-now-clamped value after %d", score, past.UnixMilli())
	}
}

func TestRedisPermitAcquisitionIsAtomicNonExpiringAndIdempotent(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	attempt := ulid.Make().String()
	first := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: attempt,
		Permits: []scheduling.RemotePermit{
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 1},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 1},
		},
	}
	acquired, err := store.AcquirePermits(context.Background(), first)
	if err != nil || !acquired.Acquired || !acquired.NewlyAdded {
		t.Fatalf("AcquirePermits(first) = %+v, error %v", acquired, err)
	}
	for _, permit := range first.Permits {
		key := domain.PermitKey(permit.Scope, permit.ScopeID)
		if ttl, ttlErr := client.PTTL(context.Background(), key).Result(); ttlErr != nil || ttl != -1 {
			t.Fatalf("permit %q TTL = %d, error %v; want -1", key, ttl, ttlErr)
		}
	}
	repeated, err := store.AcquirePermits(context.Background(), first)
	if err != nil || !repeated.Acquired || repeated.NewlyAdded {
		t.Fatalf("AcquirePermits(repeat) = %+v, error %v", repeated, err)
	}
	blocked := first
	blocked.AttemptID = ulid.Make().String()
	blockedResult, err := store.AcquirePermits(context.Background(), blocked)
	if !errors.Is(err, scheduling.ErrRemotePermitCapacity) || blockedResult.Acquired || blockedResult.Blocked == nil {
		t.Fatalf("AcquirePermits(blocked) = %+v, error %v", blockedResult, err)
	}
	for _, permit := range first.Permits {
		members, membersErr := client.SMembers(context.Background(), domain.PermitKey(permit.Scope, permit.ScopeID)).Result()
		if membersErr != nil || len(members) != 1 || members[0] != attempt {
			t.Fatalf("permit members = %v, error %v; want only first Attempt", members, membersErr)
		}
	}
	if err := store.ReleasePermits(context.Background(), first); err != nil {
		t.Fatalf("ReleasePermits(first) error = %v", err)
	}
	if err := store.ReleasePermits(context.Background(), first); err != nil {
		t.Fatalf("ReleasePermits(repeat) error = %v", err)
	}
	for _, permit := range first.Permits {
		if exists, existsErr := client.Exists(context.Background(), domain.PermitKey(permit.Scope, permit.ScopeID)).Result(); existsErr != nil || exists != 0 {
			t.Fatalf("permit key exists = %d, error %v; want deleted", exists, existsErr)
		}
	}
}

func TestRedisPermitAcquisitionFailsClosedOnPartialOwnership(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	attemptID := ulid.Make().String()
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: attemptID,
		Permits: []scheduling.RemotePermit{
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 2},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 2},
		},
	}
	heldKey := domain.PermitKey(request.Permits[0].Scope, request.Permits[0].ScopeID)
	missingKey := domain.PermitKey(request.Permits[1].Scope, request.Permits[1].ScopeID)
	if err := client.SAdd(context.Background(), heldKey, attemptID).Err(); err != nil {
		t.Fatalf("seed partial permit ownership: %v", err)
	}

	result, err := store.AcquirePermits(context.Background(), request)
	if result.Acquired || !errors.Is(err, scheduling.ErrRemotePermitStateCorrupt) {
		t.Fatalf("AcquirePermits(partial) = %+v, error %v; want corrupt state", result, err)
	}
	if member, memberErr := client.SIsMember(context.Background(), missingKey, attemptID).Result(); memberErr != nil || member {
		t.Fatalf("missing permit membership = %t, error %v; want unchanged", member, memberErr)
	}
}

func TestRedisPermitAcquisitionFailsClosedOnExpiringState(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: ulid.Make().String(),
		Permits: []scheduling.RemotePermit{{
			Scope:   scheduling.PermitScopeChannel,
			ScopeID: ulid.Make().String(),
			Limit:   2,
		}},
	}
	key := domain.PermitKey(request.Permits[0].Scope, request.Permits[0].ScopeID)
	if err := client.SAdd(context.Background(), key, ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed permit set: %v", err)
	}
	if err := client.Expire(context.Background(), key, time.Minute).Err(); err != nil {
		t.Fatalf("expire permit set: %v", err)
	}
	result, err := store.AcquirePermits(context.Background(), request)
	if result.Acquired || !errors.Is(err, scheduling.ErrRemotePermitStateCorrupt) {
		t.Fatalf("AcquirePermits() = %+v, error %v; want corrupt state", result, err)
	}
}

func TestRedisPermitReleaseValidatesEveryDimensionBeforeMutation(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	attemptID := ulid.Make().String()
	request := scheduling.PermitRequest{
		Domain:    domain.String(),
		AttemptID: attemptID,
		Permits: []scheduling.RemotePermit{
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 2},
			{Scope: scheduling.PermitScopeChannel, ScopeID: ulid.Make().String(), Limit: 2},
		},
	}
	acquired, err := store.AcquirePermits(context.Background(), request)
	if err != nil || !acquired.Acquired {
		t.Fatalf("AcquirePermits() = %+v, error %v", acquired, err)
	}
	permits := request.CanonicalPermits()
	firstKey := domain.PermitKey(permits[0].Scope, permits[0].ScopeID)
	corruptKey := domain.PermitKey(permits[1].Scope, permits[1].ScopeID)
	if err := client.Del(context.Background(), corruptKey).Err(); err != nil {
		t.Fatalf("delete permit before corruption: %v", err)
	}
	if err := client.Set(context.Background(), corruptKey, "not-a-set", 0).Err(); err != nil {
		t.Fatalf("corrupt permit type: %v", err)
	}

	if err := store.ReleasePermits(context.Background(), request); !errors.Is(err, scheduling.ErrRemotePermitStateCorrupt) {
		t.Fatalf("ReleasePermits() error = %v, want ErrRemotePermitStateCorrupt", err)
	}
	held, err := client.SIsMember(context.Background(), firstKey, attemptID).Result()
	if err != nil || !held {
		t.Fatalf("first permit retained = %t, error %v; release must be all-or-nothing", held, err)
	}
	value, err := client.Get(context.Background(), corruptKey).Result()
	if err != nil || value != "not-a-set" {
		t.Fatalf("corrupt permit value = %q, error %v; want unchanged", value, err)
	}
}

func TestRedisReservationBoundsOneStaleScan(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	tenantID := ulid.Make().String()
	queueKey := domain.ReadyTenantKey(tenantID, scheduling.MinimumPriority)
	for index := 0; index < 5; index++ {
		jobID := ulid.Make().String()
		if err := client.ZAdd(context.Background(), queueKey, goredis.Z{Score: float64(index), Member: jobID}).Err(); err != nil {
			t.Fatalf("seed stale Work Item %d: %v", index, err)
		}
	}
	if err := client.ZAdd(context.Background(), domain.ReadyTenantsKey(scheduling.MinimumPriority), goredis.Z{Score: 0, Member: tenantID}).Err(); err != nil {
		t.Fatalf("seed Tenant index: %v", err)
	}
	policy := scheduling.DefaultReservationPolicy()
	policy.MaximumStaleItems = 2
	_, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: policy})
	if err != nil || reserved {
		t.Fatalf("Reserve() = reserved %t, error %v; want bounded empty result", reserved, err)
	}
	if remaining, remainingErr := client.ZCard(context.Background(), queueKey).Result(); remainingErr != nil || remaining != 3 {
		t.Fatalf("remaining stale items = %d, error %v; want 3", remaining, remainingErr)
	}
}

func TestRedisReservationLimitsHighPriorityBurst(t *testing.T) {
	_, store, domain := readyRedisFixture(t)
	projections := make([]scheduling.Projection, 0, 4)
	for index := 0; index < 3; index++ {
		item := redisTestWorkItem(time.Now().Add(-time.Minute))
		item.Priority = scheduling.MaximumPriority
		projections = append(projections, scheduling.Projection{Domain: domain.String(), Item: item})
	}
	lower := redisTestWorkItem(time.Now().Add(-time.Minute))
	lower.Priority = scheduling.MinimumPriority
	projections = append(projections, scheduling.Projection{Domain: domain.String(), Item: lower})
	for index, outcome := range store.Project(context.Background(), projections) {
		if outcome.Err != nil {
			t.Fatalf("projection %d = %+v", index, outcome)
		}
	}
	policy := scheduling.DefaultReservationPolicy()
	policy.MaximumHighPriorityRun = 2
	priorities := make([]int, 0, 3)
	for index := 0; index < 3; index++ {
		reservation, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: policy})
		if err != nil || !reserved {
			t.Fatalf("Reserve(%d) = %+v, reserved %t, error %v", index, reservation, reserved, err)
		}
		priorities = append(priorities, reservation.Item.Priority)
		if _, err := store.Acknowledge(context.Background(), reservation); err != nil {
			t.Fatalf("Acknowledge(%d) error = %v", index, err)
		}
	}
	want := []int{scheduling.MaximumPriority, scheduling.MaximumPriority, scheduling.MinimumPriority}
	if fmt.Sprint(priorities) != fmt.Sprint(want) {
		t.Fatalf("reserved priorities = %v, want %v", priorities, want)
	}
}

func TestRedisReservationRemovesDamagedDueIndex(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	jobID := ulid.Make().String()
	if err := client.ZAdd(context.Background(), domain.DelayedKey(), goredis.Z{Score: 1, Member: jobID}).Err(); err != nil {
		t.Fatalf("seed damaged delayed index: %v", err)
	}
	_, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: scheduling.DefaultReservationPolicy()})
	if err != nil || reserved {
		t.Fatalf("Reserve() = reserved %t, error %v; want empty", reserved, err)
	}
	if remaining, remainingErr := client.ZCard(context.Background(), domain.DelayedKey()).Result(); remainingErr != nil || remaining != 0 {
		t.Fatalf("damaged delayed members = %d, error %v; want removed", remaining, remainingErr)
	}
}

func TestRedisReservationDoesNotStarveTenants(t *testing.T) {
	_, store, domain := readyRedisFixture(t)
	tenantA := ulid.Make().String()
	tenantB := ulid.Make().String()
	projections := make([]scheduling.Projection, 0, 8)
	for index := 0; index < 4; index++ {
		for _, tenant := range []string{tenantA, tenantB} {
			item := redisTestWorkItem(time.Now().Add(-time.Minute))
			item.TenantID = tenant
			item.JobID = ulid.Make().String()
			item.OutboxID = ulid.Make().String()
			projections = append(projections, scheduling.Projection{Domain: domain.String(), Item: item})
		}
	}
	outcomes := store.Project(context.Background(), projections)
	for index, outcome := range outcomes {
		if outcome.Err != nil {
			t.Fatalf("projection %d = %+v", index, outcome)
		}
	}
	seen := make(map[string]int)
	policy := scheduling.DefaultReservationPolicy()
	for index := 0; index < 4; index++ {
		reservation, reserved, err := store.Reserve(context.Background(), scheduling.ReservationRequest{Domain: domain.String(), Policy: policy})
		if err != nil || !reserved {
			t.Fatalf("Reserve(%d) = %+v, reserved %t, error %v", index, reservation, reserved, err)
		}
		seen[reservation.Item.TenantID]++
		if _, err := store.Acknowledge(context.Background(), reservation); err != nil {
			t.Fatalf("Acknowledge(%d) error = %v", index, err)
		}
	}
	if seen[tenantA] == 0 || seen[tenantB] == 0 {
		t.Fatalf("tenant reservation counts = %v; want both tenants scheduled", seen)
	}
}

func readyRedisFixture(t *testing.T) (*goredis.Client, *ProjectionStore, scheduling.Domain) {
	t.Helper()
	client, store, domain := newRedisFixture(t)
	if err := store.BeginRebuild(context.Background(), domain.String(), "test-ready"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	if err := store.PublishReady(context.Background(), domain.String(), "test-ready"); err != nil {
		t.Fatalf("PublishReady() error = %v", err)
	}
	return client, store, domain
}

func newRedisFixture(t *testing.T) (*goredis.Client, *ProjectionStore, scheduling.Domain) {
	t.Helper()
	redisURL := os.Getenv(testRedisEnvironment)
	if redisURL == "" {
		t.Skipf("%s is not configured", testRedisEnvironment)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := OpenClient(ctx, redisURL, ClientConfig{
		PoolSize:         4,
		MinIdleConns:     1,
		ConnectTimeout:   3 * time.Second,
		OperationTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("OpenClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	store, err := NewProjectionStore(client)
	if err != nil {
		t.Fatalf("NewProjectionStore() error = %v", err)
	}
	tag := fmt.Sprintf("tst-%d-%d:000", os.Getpid(), redisFixtureSequence.Add(1))
	domain, err := scheduling.ParseDomain("m2a:{" + tag + "}")
	if err != nil {
		t.Fatalf("ParseDomain() error = %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		var cursor uint64
		for {
			keys, next, scanErr := client.Scan(cleanupCtx, cursor, domain.String()+":*", 100).Result()
			if scanErr != nil {
				return
			}
			if len(keys) != 0 {
				_ = client.Del(cleanupCtx, keys...).Err()
			}
			cursor = next
			if cursor == 0 {
				return
			}
		}
	})
	return client, store, domain
}

func redisTestWorkItem(availableAt time.Time) scheduling.WorkItem {
	return scheduling.WorkItem{
		SchemaVersion: scheduling.WorkItemSchemaVersion,
		OutboxID:      ulid.Make().String(),
		JobID:         ulid.Make().String(),
		JobVersion:    1,
		TenantID:      ulid.Make().String(),
		Action:        scheduling.ActionExecute,
		Priority:      0,
		AvailableAt:   availableAt.UTC().Truncate(time.Millisecond),
	}
}

func assertProjectionFields(t *testing.T, client *goredis.Client, domain scheduling.Domain, item scheduling.WorkItem, version string) {
	t.Helper()
	fields, err := client.HGetAll(context.Background(), domain.WorkKey(item.JobID)).Result()
	if err != nil {
		t.Fatalf("HGetAll(Work Item) error = %v", err)
	}
	wantKeys := []string{"action", "available_at", "job_id", "job_version", "outbox_id", "priority", "schema_version", "tenant_id"}
	gotKeys := make([]string, 0, len(fields))
	for key := range fields {
		gotKeys = append(gotKeys, key)
	}
	sort.Strings(gotKeys)
	if fmt.Sprint(gotKeys) != fmt.Sprint(wantKeys) {
		t.Fatalf("Work Item fields = %v, want exactly %v", gotKeys, wantKeys)
	}
	if fields["outbox_id"] != item.OutboxID || fields["job_id"] != item.JobID || fields["job_version"] != version || fields["tenant_id"] != item.TenantID || fields["action"] != string(item.Action) || fields["priority"] != strconv.Itoa(item.Priority) {
		t.Fatalf("Work Item projection = %+v, want %+v", fields, item)
	}
}

func assertZSetCardinality(t *testing.T, client *goredis.Client, key string, want int64) {
	t.Helper()
	got, err := client.ZCard(context.Background(), key).Result()
	if err != nil {
		t.Fatalf("ZCard(%q) error = %v", key, err)
	}
	if got != want {
		t.Fatalf("ZCard(%q) = %d, want %d", key, got, want)
	}
}
