package redis

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/scheduling"
)

// Different upstream models and public aliases share the channel's one gate.
func TestRedisChannelConcurrencySharedByModelsAndAliases(t *testing.T) {
	for _, limited := range []bool{false, true} {
		name := "1000 simultaneous unlimited requests"
		if limited {
			name = "independent channel caps shared by all models"
		}
		t.Run(name, func(t *testing.T) {
			_, store, domain := readyRedisFixture(t)
			ctx := context.Background()
			channels := []string{ulid.Make().String(), ulid.Make().String()}
			aliases := []string{ulid.Make().String(), ulid.Make().String(), ulid.Make().String(), ulid.Make().String()}
			upstream := []string{"image-a", "image-b"}
			limits := []int{0, 0}
			if limited {
				limits = []int{17, 31}
			}
			const total = 1000
			requests := make([]scheduling.PermitRequest, total)
			acquired := make([]bool, total)
			failures := make([]error, total)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range total {
				channel := i % 2
				requests[i] = scheduling.PermitRequest{Domain: domain.String(), AttemptID: ulid.Make().String(), Permits: scheduling.ChannelPermits(channels[channel], aliases[(i/2)%4], upstream[(i/4)%2], limits[channel])}
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					result, err := store.AcquirePermits(ctx, requests[i])
					acquired[i], failures[i] = result.Acquired, err
				}(i)
			}
			close(start)
			wg.Wait()
			want := []int{500, 500}
			if limited {
				want = limits
			}
			counts := []int{0, 0}
			expectedModels := map[string]int{}
			expectedResources := map[string]int{}
			for i, err := range failures {
				if err != nil && !errors.Is(err, scheduling.ErrRemotePermitCapacity) {
					t.Fatalf("acquire %d: %v", i, err)
				}
				if acquired[i] {
					counts[i%2]++
					expectedModels[requests[i].Permits[1].ScopeID]++
					expectedResources[requests[i].Permits[2].ScopeID]++
				}
			}
			for i := range channels {
				if counts[i] != want[i] {
					t.Fatalf("acquired=%v want=%v", counts, want)
				}
			}
			channelCounts, _, err := store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, channels)
			if err != nil || channelCounts[channels[0]] != want[0] || channelCounts[channels[1]] != want[1] {
				t.Fatalf("channel occupancy=%v %v", channelCounts, err)
			}
			for _, model := range aliases {
				count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopePublicModel, model)
				if err != nil || count != expectedModels[model] {
					t.Fatalf("alias occupancy=%d want=%d err=%v", count, expectedModels[model], err)
				}
			}
			for _, channel := range channels {
				for _, model := range upstream {
					id := scheduling.ChannelModelScopeID(channel, model)
					count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopeChannelModel, id)
					if err != nil || count != expectedResources[id] {
						t.Fatalf("resource occupancy=%d want=%d err=%v", count, expectedResources[id], err)
					}
				}
			}
			// Enabling a channel cap includes operations admitted while unlimited.
			// A new model cannot evade the cap or leak observation counters on rejection.
			freshModel := ulid.Make().String()
			next := scheduling.PermitRequest{Domain: domain.String(), AttemptID: ulid.Make().String(), Permits: scheduling.ChannelPermits(channels[0], freshModel, "another-model", want[0])}
			if result, err := store.AcquirePermits(ctx, next); result.Acquired || !errors.Is(err, scheduling.ErrRemotePermitCapacity) {
				t.Fatalf("channel cap bypass: %+v %v", result, err)
			}
			count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopePublicModel, freshModel)
			if err != nil || count != 0 {
				t.Fatalf("rejected work leaked occupancy: %d %v", count, err)
			}
			for i, held := range acquired {
				if held {
					if err := store.ReleasePermits(ctx, requests[i]); err != nil {
						t.Fatal(err)
					}
				}
			}
			channelCounts, _, err = store.ReadPermitCounts(ctx, domain.String(), scheduling.PermitScopeChannel, channels)
			if err != nil || channelCounts[channels[0]] != 0 || channelCounts[channels[1]] != 0 {
				t.Fatalf("channel permit leak: %v %v", channelCounts, err)
			}
			for _, model := range aliases {
				count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopePublicModel, model)
				if err != nil || count != 0 {
					t.Fatalf("model permit leak: %d %v", count, err)
				}
			}
			for _, channel := range channels {
				for _, model := range upstream {
					count, _, err := store.ReadPermitCount(ctx, domain.String(), scheduling.PermitScopeChannelModel, scheduling.ChannelModelScopeID(channel, model))
					if err != nil || count != 0 {
						t.Fatalf("resource permit leak: %d %v", count, err)
					}
				}
			}
			if result, err := store.AcquirePermits(ctx, next); err != nil || !result.Acquired {
				t.Fatalf("capacity not released: %+v %v", result, err)
			}
			if err := store.ReleasePermits(ctx, next); err != nil {
				t.Fatal(err)
			}
		})
	}
}
