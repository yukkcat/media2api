package routing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/scheduling"
)

var ErrCapacitySnapshotStale = errors.New("routing capacity snapshot is stale")

type CapacityReader interface {
	ReadPermitCounts(context.Context, string, scheduling.PermitScope, []string) (map[string]int, time.Time, error)
}

// CapacitySnapshot guides selection; atomic permit acquisition remains the
// final authority when simultaneous jobs compete for the last slot.
type CapacitySnapshot struct {
	Channels map[string]int
}

func (snapshot *CapacitySnapshot) full(candidate ChannelCandidate) (bool, error) {
	if snapshot == nil {
		return false, nil
	}
	if candidate.MaxChannelRemoteOperations == 0 {
		return false, nil
	}
	count, ok := snapshot.Channels[candidate.ChannelID]
	if !ok || count < 0 {
		return false, ErrCapacitySnapshotStale
	}
	return count >= candidate.MaxChannelRemoteOperations, nil
}

// CaptureCapacity runs before the durable job lock, in bounded Redis batches.
func (module *Module) CaptureCapacity(ctx context.Context, repository CandidateRepository, reader CapacityReader, domain string, request SimulationRequest) (*CapacitySnapshot, error) {
	if reader == nil {
		return nil, fmt.Errorf("capacity reader is required")
	}
	if err := module.validateSimulation(ctx, repository, request); err != nil {
		return nil, err
	}
	channels, _, err := module.listChannels(ctx, repository, request)
	if err != nil {
		return nil, err
	}
	snapshot := &CapacitySnapshot{Channels: map[string]int{}}
	channelIDs := []string{}
	for _, weighted := range channels {
		candidate := weighted.Value
		if candidate.MaxChannelRemoteOperations > 0 {
			channelIDs = append(channelIDs, candidate.ChannelID)
		}
	}
	for offset := 0; offset < len(channelIDs); offset += 100 {
		counts, _, err := reader.ReadPermitCounts(ctx, domain, scheduling.PermitScopeChannel, channelIDs[offset:min(offset+100, len(channelIDs))])
		if err != nil {
			return nil, fmt.Errorf("read routing capacity: %w", err)
		}
		for id, count := range counts {
			snapshot.Channels[id] = count
		}
	}
	return snapshot, nil
}
