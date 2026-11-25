package operatorhttp

import (
	"context"
	"errors"
	"time"
)

// ErrChannelRuntimeUnavailable indicates that the scheduling projection is
// unavailable or not ready. Runtime data is a best-effort operator view and
// must never be used to make routing decisions.
var ErrChannelRuntimeUnavailable = errors.New("channel runtime projection is unavailable")

const MaxChannelRuntimeBatch = 100

// ChannelRuntime is a point-in-time view of one Channel's upstream permit
// usage. Limit is read from durable Channel configuration; InFlight comes from
// the scheduling projection.
type ChannelRuntime struct {
	InFlight   int
	Limit      int
	Available  int
	CapturedAt time.Time
}

// ChannelRuntimeReader is implemented by the application wiring that joins
// the durable Channel catalog with the Redis permit projection.
type ChannelRuntimeReader interface {
	ReadChannelRuntime(context.Context, string, string) (ChannelRuntime, error)
	ReadChannelRuntimes(context.Context, string, []string) (map[string]ChannelRuntime, error)
}
