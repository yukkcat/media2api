package redis

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestRedisReadPermitCountsUsesOneBoundedPipeline(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	ctx := context.Background()
	channelIDs := make([]string, 100)
	for index := range channelIDs {
		channelIDs[index] = ulid.Make().String()
	}
	if err := client.SAdd(ctx, domain.PermitKey(scheduling.PermitScopeChannel, channelIDs[0]), ulid.Make().String(), ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed channel permits: %v", err)
	}
	if err := client.SAdd(ctx, domain.PermitKey(scheduling.PermitScopePublicModel, channelIDs[0]), ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed another scope: %v", err)
	}
	hook := &permitCountsHook{}
	client.AddHook(hook)
	counts, capturedAt, err := store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, channelIDs)
	if err != nil || len(counts) != len(channelIDs) || counts[channelIDs[0]] != 2 || capturedAt.IsZero() || capturedAt.Location() != time.UTC {
		t.Fatalf("ReadPermitCounts() = %v, %v, %v", counts, capturedAt, err)
	}
	for _, channelID := range channelIDs[1:] {
		if counts[channelID] != 0 {
			t.Fatalf("missing permit set count = %d; want 0", counts[channelID])
		}
	}
	if hook.pipelines != 1 || hook.scardCommands != 100 || hook.timeCommands != 1 || hook.epochReads != 2 {
		t.Fatalf("Redis read commands = %+v; want one pipeline with 100 SCARDs, one TIME, and two epoch reads", hook)
	}
	count, singleCapturedAt, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopeChannel, channelIDs[0])
	if err != nil || count != 2 || singleCapturedAt.IsZero() {
		t.Fatalf("ReadPermitCount() = %d, %v, %v", count, singleCapturedAt, err)
	}
}

func TestRedisReadPermitCountsRequiresReadyEpoch(t *testing.T) {
	_, store, domain := newRedisFixture(t)
	ctx := context.Background()
	scopeIDs := []string{ulid.Make().String()}
	assertNotReady := func() {
		t.Helper()
		counts, capturedAt, err := store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, scopeIDs)
		if !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || counts != nil || !capturedAt.IsZero() {
			t.Fatalf("ReadPermitCounts() = %v, %v, %v; want no snapshot while not ready", counts, capturedAt, err)
		}
	}
	assertNotReady()
	if err := store.BeginRebuild(ctx, domain.String(), "counts-rebuilding"); err != nil {
		t.Fatalf("BeginRebuild() error = %v", err)
	}
	assertNotReady()
}

func TestRedisReadPermitCountsRejectsEpochChangeDuringRead(t *testing.T) {
	for _, readyAfter := range []bool{false, true} {
		t.Run(map[bool]string{false: "rebuilding", true: "different ready generation"}[readyAfter], func(t *testing.T) {
			client, store, domain := readyRedisFixture(t)
			ctx := context.Background()
			client.AddHook(&permitCountsHook{afterPipeline: func() {
				if err := store.BeginRebuild(ctx, domain.String(), "counts-next-generation"); err != nil {
					t.Fatalf("BeginRebuild() error = %v", err)
				}
				if readyAfter {
					if err := store.PublishReady(ctx, domain.String(), "counts-next-generation"); err != nil {
						t.Fatalf("PublishReady() error = %v", err)
					}
				}
			}})
			counts, capturedAt, err := store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, []string{ulid.Make().String()})
			if !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || counts != nil || !capturedAt.IsZero() {
				t.Fatalf("ReadPermitCounts() = %v, %v, %v; want no mixed-generation snapshot", counts, capturedAt, err)
			}
		})
	}
}

func TestRedisReadPermitCountsReturnsNoPartialSnapshotOnFailure(t *testing.T) {
	client, store, domain := readyRedisFixture(t)
	ctx := context.Background()
	channelIDs := []string{ulid.Make().String(), ulid.Make().String()}
	if err := client.SAdd(ctx, domain.PermitKey(scheduling.PermitScopePublicModel, channelIDs[0]), ulid.Make().String()).Err(); err != nil {
		t.Fatalf("seed channel permits: %v", err)
	}
	if err := client.Set(ctx, domain.PermitKey(scheduling.PermitScopeChannel, channelIDs[1]), "wrong-type", 0).Err(); err != nil {
		t.Fatalf("seed corrupt permit set: %v", err)
	}
	counts, capturedAt, err := store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, channelIDs)
	if !errors.Is(err, scheduling.ErrRemotePermitStateCorrupt) || counts != nil || !capturedAt.IsZero() {
		t.Fatalf("ReadPermitCounts() = %v, %v, %v; want no partial snapshot", counts, capturedAt, err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	counts, capturedAt, err = store.ReadPermitCounts(canceledCtx, domain.String(), scheduling.PermitScopeChannel, channelIDs)
	if !errors.Is(err, context.Canceled) || counts != nil || !capturedAt.IsZero() {
		t.Fatalf("ReadPermitCounts(canceled) = %v, %v, %v; want no snapshot", counts, capturedAt, err)
	}
}

type permitCountsHook struct {
	pipelines     int
	scardCommands int
	timeCommands  int
	epochReads    int
	afterPipeline func()
}

func (hook *permitCountsHook) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (hook *permitCountsHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, command goredis.Cmder) error {
		if command.Name() == "hgetall" {
			hook.epochReads++
		}
		return next(ctx, command)
	}
}

func (hook *permitCountsHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, commands []goredis.Cmder) error {
		permitRead := false
		for _, command := range commands {
			switch command.Name() {
			case "scard":
				permitRead = true
				hook.scardCommands++
			case "time":
				hook.timeCommands++
			}
		}
		if permitRead {
			hook.pipelines++
		}
		err := next(ctx, commands)
		if permitRead && err == nil && hook.afterPipeline != nil {
			after := hook.afterPipeline
			hook.afterPipeline = nil
			after()
		}
		return err
	}
}
