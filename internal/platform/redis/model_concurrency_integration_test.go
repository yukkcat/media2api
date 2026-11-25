package redis

import (
	"context"
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestRedisModelOccupancyAggregatesIndependentChannels(t *testing.T) {
	_, store, domain := readyRedisFixture(t)
	ctx := context.Background()
	model := ulid.Make().String()
	channels := []string{ulid.Make().String(), ulid.Make().String()}
	const limit = 17
	var held []scheduling.PermitRequest
	for _, channel := range channels {
		for range limit {
			request := scheduling.PermitRequest{Domain: domain.String(), AttemptID: ulid.Make().String(), Permits: scheduling.ChannelPermits(channel, model, "image", limit)}
			if result, err := store.AcquirePermits(ctx, request); err != nil || !result.Acquired {
				t.Fatalf("independent channel rejected: %+v %v", result, err)
			}
			held = append(held, request)
		}
		full := scheduling.PermitRequest{Domain: domain.String(), AttemptID: ulid.Make().String(), Permits: scheduling.ChannelPermits(channel, model, "image", limit)}
		if result, err := store.AcquirePermits(ctx, full); result.Acquired || !errors.Is(err, scheduling.ErrRemotePermitCapacity) {
			t.Fatalf("channel cap bypass: %+v %v", result, err)
		}
	}
	count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopePublicModel, model)
	if err != nil || count != 2*limit {
		t.Fatalf("model observation=%d want=%d err=%v", count, 2*limit, err)
	}
	for _, request := range held {
		if err := store.ReleasePermits(ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	count, _, err = store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopePublicModel, model)
	if err != nil || count != 0 {
		t.Fatalf("model observation not released: %d %v", count, err)
	}
}
