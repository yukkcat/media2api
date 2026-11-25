package redis

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestReadPermitCountsRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	channelID := ulid.Make().String()
	tooMany := make([]string, 101)
	for index := range tooMany {
		tooMany[index] = ulid.Make().String()
	}
	tests := []struct {
		name     string
		domain   string
		scope    scheduling.PermitScope
		scopeIDs []string
	}{
		{"invalid domain", "invalid", scheduling.PermitScopeChannel, []string{channelID}},
		{"invalid scope", "m2a:{img:000}", "invalid", []string{channelID}},
		{"empty batch", "m2a:{img:000}", scheduling.PermitScopeChannel, nil},
		{"too many IDs", "m2a:{img:000}", scheduling.PermitScopeChannel, tooMany},
		{"invalid ID", "m2a:{img:000}", scheduling.PermitScopeChannel, []string{"invalid"}},
		{"public ID", "m2a:{img:000}", scheduling.PermitScopeChannel, []string{"chn_" + channelID}},
		{"lowercase ID", "m2a:{img:000}", scheduling.PermitScopeChannel, []string{strings.ToLower(channelID)}},
		{"duplicate IDs", "m2a:{img:000}", scheduling.PermitScopeChannel, []string{channelID, channelID}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			client := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:1"})
			t.Cleanup(func() {
				if err := client.Close(); err != nil {
					t.Errorf("close Redis client: %v", err)
				}
			})
			store := &ProjectionStore{client: client}
			counts, capturedAt, err := store.ReadPermitCounts(context.Background(), test.domain, test.scope, test.scopeIDs)
			if err == nil || counts != nil || !capturedAt.IsZero() {
				t.Fatalf("ReadPermitCounts() = %v, %v, %v; want no snapshot and input error", counts, capturedAt, err)
			}
		})
	}
}

func TestReadPermitCountsRequiresConfiguredProjection(t *testing.T) {
	t.Parallel()
	for _, store := range []*ProjectionStore{nil, {}} {
		counts, capturedAt, err := store.ReadPermitCounts(context.Background(), "m2a:{img:000}", scheduling.PermitScopeChannel, []string{ulid.Make().String()})
		if !errors.Is(err, scheduling.ErrSchedulerEpochNotReady) || counts != nil || !capturedAt.IsZero() {
			t.Fatalf("ReadPermitCounts() = %v, %v, %v; want no snapshot and ErrSchedulerEpochNotReady", counts, capturedAt, err)
		}
	}
}
