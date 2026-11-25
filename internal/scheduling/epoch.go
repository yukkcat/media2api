package scheduling

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrInvalidEpoch = errors.New("scheduler epoch is invalid")

type EpochState string

// EpochSchemaVersion uses one channel capacity gate and model observation counters. It is
// independent of the durable Work Item wire format, which remains v1.
const EpochSchemaVersion = 3

const (
	EpochRebuilding EpochState = "REBUILDING"
	EpochReady      EpochState = "READY"
)

type Epoch struct {
	SchemaVersion int
	State         EpochState
	Generation    string
	ChangedAt     time.Time
}

func (epoch Epoch) Ready() bool {
	return epoch.SchemaVersion == EpochSchemaVersion && epoch.State == EpochReady && epoch.Generation != "" && !epoch.ChangedAt.IsZero()
}

type EpochStore interface {
	ReadEpoch(context.Context, string) (Epoch, bool, error)
	BeginRebuild(context.Context, string, string) error
	PublishReady(context.Context, string, string) error
}

type RebuildLock interface {
	Release(context.Context) error
}

type RebuildSource interface {
	AcquireRebuildLock(context.Context, string) (RebuildLock, bool, error)
	ListRebuildPage(context.Context, string, string, int) ([]OutboxEnvelope, error)
	ListRemotePermitRebuildPage(context.Context, string, string, int) ([]PermitRequest, error)
}

// RemotePermitRestorer is the privileged recovery seam used while an epoch is
// closed. It restores durable active Attempt membership without applying new
// submission capacity checks; ordinary Workers must use RemotePermitStore.
type RemotePermitRestorer interface {
	ResetPermits(context.Context, string, string) error
	RestorePermits(context.Context, string, []PermitRequest) []error
}

type GenerationSource interface {
	New(string) (string, error)
}

type RebuildCoordinatorConfig struct {
	Domain         string
	BatchSize      int
	ReleaseTimeout time.Duration
}

type RebuildCoordinator struct {
	config     RebuildCoordinatorConfig
	epochs     EpochStore
	source     RebuildSource
	projector  BatchProjector
	permits    RemotePermitRestorer
	generation GenerationSource
}

func NewRebuildCoordinator(config RebuildCoordinatorConfig, epochs EpochStore, source RebuildSource, projector BatchProjector, permits RemotePermitRestorer, generation GenerationSource) (*RebuildCoordinator, error) {
	if _, err := ParseDomain(config.Domain); err != nil {
		return nil, err
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return nil, fmt.Errorf("rebuild batch size must be between 1 and 1000")
	}
	if config.ReleaseTimeout <= 0 {
		return nil, fmt.Errorf("rebuild lock release timeout must be positive")
	}
	if epochs == nil || source == nil || projector == nil || permits == nil || generation == nil {
		return nil, fmt.Errorf("rebuild coordinator dependencies are required")
	}
	return &RebuildCoordinator{config: config, epochs: epochs, source: source, projector: projector, permits: permits, generation: generation}, nil
}

func (coordinator *RebuildCoordinator) EnsureReady(ctx context.Context) (bool, error) {
	ready, err := coordinator.epochReady(ctx)
	if err != nil && !errors.Is(err, ErrInvalidEpoch) {
		return false, err
	}
	if ready {
		return true, nil
	}

	lock, acquired, err := coordinator.source.AcquireRebuildLock(ctx, coordinator.config.Domain)
	if err != nil || !acquired {
		return false, err
	}
	rebuilt, rebuildErr := coordinator.rebuildUnderLock(ctx)
	releaseCtx, cancel := context.WithTimeout(context.Background(), coordinator.config.ReleaseTimeout)
	releaseErr := lock.Release(releaseCtx)
	cancel()
	if releaseErr != nil {
		releaseErr = fmt.Errorf("release scheduler rebuild lock: %w", releaseErr)
	}
	return rebuilt, errors.Join(rebuildErr, releaseErr)
}

func (coordinator *RebuildCoordinator) epochReady(ctx context.Context) (bool, error) {
	epoch, exists, err := coordinator.epochs.ReadEpoch(ctx, coordinator.config.Domain)
	if err != nil || !exists {
		return false, err
	}
	if !epoch.Ready() {
		return false, nil
	}
	return true, nil
}

func (coordinator *RebuildCoordinator) rebuildUnderLock(ctx context.Context) (bool, error) {
	ready, err := coordinator.epochReady(ctx)
	if err != nil && !errors.Is(err, ErrInvalidEpoch) {
		return false, err
	}
	if ready {
		return true, nil
	}
	generation, err := coordinator.generation.New("epoch")
	if err != nil {
		return false, fmt.Errorf("create scheduler epoch generation: %w", err)
	}
	if err := coordinator.epochs.BeginRebuild(ctx, coordinator.config.Domain, generation); err != nil {
		return false, fmt.Errorf("begin scheduler rebuild: %w", err)
	}
	if err := coordinator.permits.ResetPermits(ctx, coordinator.config.Domain, generation); err != nil {
		return false, fmt.Errorf("reset remote permit projection: %w", err)
	}

	cursor := ""
	for {
		envelopes, err := coordinator.source.ListRebuildPage(ctx, coordinator.config.Domain, cursor, coordinator.config.BatchSize)
		if err != nil {
			return false, fmt.Errorf("list scheduler rebuild page: %w", err)
		}
		if len(envelopes) == 0 {
			break
		}
		projections := make([]Projection, len(envelopes))
		for index, envelope := range envelopes {
			if envelope.SchedulingDomain != coordinator.config.Domain {
				return false, fmt.Errorf("rebuild Outbox envelope %s belongs to scheduling domain %q", envelope.OutboxID, envelope.SchedulingDomain)
			}
			item, err := envelope.WorkItem()
			if err != nil {
				return false, fmt.Errorf("decode rebuild Outbox envelope %s: %w", envelope.OutboxID, err)
			}
			if index > 0 && envelope.JobID <= envelopes[index-1].JobID {
				return false, fmt.Errorf("scheduler rebuild page is not strictly ordered")
			}
			projections[index] = Projection{Domain: envelope.SchedulingDomain, Item: item}
		}
		nextCursor := envelopes[len(envelopes)-1].JobID
		if nextCursor <= cursor {
			return false, fmt.Errorf("scheduler rebuild cursor did not advance")
		}
		outcomes := coordinator.projector.Project(ctx, projections)
		if len(outcomes) != len(projections) {
			return false, fmt.Errorf("projector returned %d outcomes for %d rebuild Work Items", len(outcomes), len(projections))
		}
		for index, outcome := range outcomes {
			if outcome.Err != nil {
				return false, fmt.Errorf("project rebuild Work Item %s: %w", envelopes[index].JobID, outcome.Err)
			}
			if !outcome.Code.Successful() {
				return false, fmt.Errorf("project rebuild Work Item %s: unexpected result %q", envelopes[index].JobID, outcome.Code)
			}
		}
		cursor = nextCursor
		if len(envelopes) < coordinator.config.BatchSize {
			break
		}
	}

	permitCursor := ""
	for {
		requests, err := coordinator.source.ListRemotePermitRebuildPage(ctx, coordinator.config.Domain, permitCursor, coordinator.config.BatchSize)
		if err != nil {
			return false, fmt.Errorf("list remote permit rebuild page: %w", err)
		}
		if len(requests) == 0 {
			break
		}
		for index, request := range requests {
			if err := request.Validate(); err != nil {
				return false, fmt.Errorf("validate remote permit rebuild request %d: %w", index, err)
			}
			if request.Domain != coordinator.config.Domain {
				return false, fmt.Errorf("remote permit rebuild Attempt %s belongs to scheduling domain %q", request.AttemptID, request.Domain)
			}
			if index > 0 && request.AttemptID <= requests[index-1].AttemptID {
				return false, fmt.Errorf("remote permit rebuild page is not strictly ordered")
			}
		}
		nextCursor := requests[len(requests)-1].AttemptID
		if nextCursor <= permitCursor {
			return false, fmt.Errorf("remote permit rebuild cursor did not advance")
		}
		outcomes := coordinator.permits.RestorePermits(ctx, generation, requests)
		if len(outcomes) != len(requests) {
			return false, fmt.Errorf("remote permit restorer returned %d outcomes for %d Attempts", len(outcomes), len(requests))
		}
		for index, outcome := range outcomes {
			if outcome != nil {
				return false, fmt.Errorf("restore remote permits for Attempt %s: %w", requests[index].AttemptID, outcome)
			}
		}
		permitCursor = nextCursor
		if len(requests) < coordinator.config.BatchSize {
			break
		}
	}
	if err := coordinator.epochs.PublishReady(ctx, coordinator.config.Domain, generation); err != nil {
		return false, fmt.Errorf("publish scheduler epoch: %w", err)
	}
	return true, nil
}
