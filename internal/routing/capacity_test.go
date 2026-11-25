package routing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestRoutingCapacityFallsBackToAvailableChannel(t *testing.T) {
	first, backup := routeCandidate(0, 1), routeCandidate(1, 1)
	snapshot := &CapacitySnapshot{Channels: map[string]int{first.ChannelID: first.MaxChannelRemoteOperations, backup.ChannelID: 0}}
	repository := &candidateRepositoryStub{channels: []ChannelCandidate{first, backup}, credentials: map[string][]CredentialCandidate{backup.ChannelID: {credentialCandidate(0, 1)}}}
	request := simulationRequest()
	request.Capacity = snapshot
	module := newRoutingModule(t, losslessResolver(), ModuleConfig{})
	result, err := module.Simulate(context.Background(), repository, request)
	if err != nil || result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != backup.ChannelID {
		t.Fatalf("full first channel must fall back: %+v %v", result, err)
	}
	if len(repository.credentialReads) != 1 || repository.credentialReads[0] != backup.ChannelID || result.Evaluations[0].Outcome != EvaluationCapacityExhausted {
		t.Fatalf("invalid capacity evidence: %+v reads=%v", result, repository.credentialReads)
	}
	snapshot.Channels[backup.ChannelID] = backup.MaxChannelRemoteOperations
	result, err = module.Simulate(context.Background(), repository, request)
	if err != nil || result.Outcome != SimulationUnavailable || result.Route != nil {
		t.Fatalf("all full must wait: %+v %v", result, err)
	}
}

func TestCapacitySnapshotRequiresCountsOnlyForConfiguredLimits(t *testing.T) {
	candidate := routeCandidate(0, 1)
	snapshot := &CapacitySnapshot{}
	if _, err := snapshot.full(candidate); !errors.Is(err, ErrCapacitySnapshotStale) {
		t.Fatalf("missing count: %v", err)
	}
	candidate.MaxChannelRemoteOperations = 0
	if full, err := snapshot.full(candidate); err != nil || full {
		t.Fatalf("unlimited: %v %v", full, err)
	}
	candidate.MaxChannelRemoteOperations = 1
	snapshot.Channels = map[string]int{candidate.ChannelID: -1}
	if _, err := snapshot.full(candidate); !errors.Is(err, ErrCapacitySnapshotStale) {
		t.Fatalf("invalid count: %v", err)
	}
}

type capacityReaderStub struct {
	calls    int
	maxBatch int
}

func (r *capacityReaderStub) ReadPermitCounts(_ context.Context, _ string, _ scheduling.PermitScope, ids []string) (map[string]int, time.Time, error) {
	r.calls++
	r.maxBatch = max(r.maxBatch, len(ids))
	counts := map[string]int{}
	for _, id := range ids {
		counts[id] = 0
	}
	return counts, time.Now(), nil
}

func TestCaptureCapacitySkipsUnlimitedResources(t *testing.T) {
	channel := routeCandidate(0, 1)
	channel.MaxChannelRemoteOperations = 0
	repository := &candidateRepositoryStub{channels: []ChannelCandidate{channel}}
	reader := &capacityReaderStub{}
	module := newRoutingModule(t, losslessResolver(), ModuleConfig{})
	if _, err := module.CaptureCapacity(context.Background(), repository, reader, "m2a:{img:000}", simulationRequest()); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 0 {
		t.Fatalf("unlimited route made %d Redis reads", reader.calls)
	}
	channel.MaxChannelRemoteOperations = 4
	repository.channels[0] = channel
	snapshot, err := module.CaptureCapacity(context.Background(), repository, reader, "m2a:{img:000}", simulationRequest())
	if err != nil || reader.calls != 1 || len(snapshot.Channels) != 1 {
		t.Fatalf("resource capture: %+v %v calls=%d", snapshot, err, reader.calls)
	}
}

func TestCapacityFallbackConsidersEveryManagedChannel(t *testing.T) {
	// Model management can save 100 associations. A free tail route must remain
	// usable when the preceding routes are full, including beyond the old 16.
	const configuredChannels = 100
	repository := &candidateRepositoryStub{credentials: map[string][]CredentialCandidate{}}
	counts := map[string]int{}
	for i := range configuredChannels {
		candidate := routeCandidate(i, 1)
		repository.channels = append(repository.channels, candidate)
		counts[candidate.ChannelID] = candidate.MaxChannelRemoteOperations
	}
	last := repository.channels[configuredChannels-1]
	counts[last.ChannelID] = 0
	repository.credentials[last.ChannelID] = []CredentialCandidate{credentialCandidate(0, 1)}
	request := simulationRequest()
	request.Capacity = &CapacitySnapshot{Channels: counts}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil || result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != last.ChannelID || result.ChannelCandidatesTruncated {
		t.Fatalf("tail channel was skipped: result=%+v err=%v", result, err)
	}
	if len(result.Evaluations) != configuredChannels || len(repository.credentialReads) != 1 {
		t.Fatalf("unexpected candidate evaluation=%d credential reads=%d", len(result.Evaluations), len(repository.credentialReads))
	}
}
