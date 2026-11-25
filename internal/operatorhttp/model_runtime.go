package operatorhttp

import (
	"context"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type ModelRuntimeCounts struct {
	Models        map[string]int
	ChannelModels map[string]int
	CapturedAt    time.Time
}

type ModelRuntimeReader interface {
	ReadModelRuntimes(context.Context, []controlplane.ModelRoutingRecord) (ModelRuntimeCounts, error)
}

// ModelRuntimeBatchReader reads only the public-model permit projection for a
// bounded set of tenant-scoped model IDs. It is deliberately separate from
// ModelRuntimeReader: model configuration pages may join route candidates,
// while runtime polling must not reread that configuration.
type ModelRuntimeBatchReader interface {
	ReadModelRuntimesByIDs(context.Context, string, []string) (map[string]int, time.Time, error)
}

const MaxModelRuntimeBatch = 100

func ChannelModelRuntimeKey(channel, upstream string) string { return channel + "\x00" + upstream }
