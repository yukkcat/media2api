package providerhealth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type EpochState string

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
	return epoch.SchemaVersion == SchemaVersion && epoch.State == EpochReady && epoch.Generation != "" && !epoch.ChangedAt.IsZero()
}

type EpochStore interface {
	ReadEpoch(context.Context) (Epoch, bool, error)
	BeginRebuild(context.Context, string) error
	Reset(context.Context, string) error
	Restore(context.Context, string, []Observation) []error
	PublishReady(context.Context, string) error
}

type RebuildLock interface {
	Release(context.Context) error
}

type RebuildSource interface {
	AcquireRebuildLock(context.Context) (RebuildLock, bool, error)
	ListRebuildPage(context.Context, int64, time.Time, int) ([]Observation, error)
}

type GenerationSource interface {
	New(string) (string, error)
}

type Clock interface {
	Now() time.Time
}

type RebuildCoordinatorConfig struct {
	BatchSize      int
	Lookback       time.Duration
	ReleaseTimeout time.Duration
}

func DefaultRebuildCoordinatorConfig(policy Policy) RebuildCoordinatorConfig {
	return RebuildCoordinatorConfig{
		BatchSize:      256,
		Lookback:       policy.RebuildLookback,
		ReleaseTimeout: 5 * time.Second,
	}
}

type RebuildCoordinator struct {
	config     RebuildCoordinatorConfig
	store      EpochStore
	source     RebuildSource
	generation GenerationSource
	clock      Clock
}

func NewRebuildCoordinator(config RebuildCoordinatorConfig, store EpochStore, source RebuildSource, generation GenerationSource, clock Clock) (*RebuildCoordinator, error) {
	if config.BatchSize < 1 || config.BatchSize > 1000 || config.Lookback <= 0 || config.ReleaseTimeout <= 0 {
		return nil, fmt.Errorf("Provider Health rebuild configuration is invalid")
	}
	if store == nil || source == nil || generation == nil || clock == nil {
		return nil, fmt.Errorf("Provider Health rebuild dependencies are required")
	}
	return &RebuildCoordinator{config: config, store: store, source: source, generation: generation, clock: clock}, nil
}

func (coordinator *RebuildCoordinator) EnsureReady(ctx context.Context) (bool, error) {
	ready, err := coordinator.epochReady(ctx)
	if err != nil && !errors.Is(err, ErrProjectionCorrupt) {
		return false, err
	}
	if ready {
		return true, nil
	}
	lock, acquired, err := coordinator.source.AcquireRebuildLock(ctx)
	if err != nil || !acquired {
		return false, err
	}
	rebuilt, rebuildErr := coordinator.rebuildUnderLock(ctx)
	releaseCtx, cancel := context.WithTimeout(context.Background(), coordinator.config.ReleaseTimeout)
	releaseErr := lock.Release(releaseCtx)
	cancel()
	if releaseErr != nil {
		releaseErr = fmt.Errorf("release Provider Health rebuild lock: %w", releaseErr)
	}
	return rebuilt, errors.Join(rebuildErr, releaseErr)
}

func (coordinator *RebuildCoordinator) epochReady(ctx context.Context) (bool, error) {
	epoch, exists, err := coordinator.store.ReadEpoch(ctx)
	if err != nil || !exists {
		return false, err
	}
	return epoch.Ready(), nil
}

func (coordinator *RebuildCoordinator) rebuildUnderLock(ctx context.Context) (bool, error) {
	ready, err := coordinator.epochReady(ctx)
	if err != nil && !errors.Is(err, ErrProjectionCorrupt) {
		return false, err
	}
	if ready {
		return true, nil
	}
	generation, err := coordinator.generation.New("health-epoch")
	if err != nil {
		return false, fmt.Errorf("create Provider Health generation: %w", err)
	}
	if err := coordinator.store.BeginRebuild(ctx, generation); err != nil {
		return false, fmt.Errorf("begin Provider Health rebuild: %w", err)
	}
	if err := coordinator.store.Reset(ctx, generation); err != nil {
		return false, fmt.Errorf("reset Provider Health Projection: %w", err)
	}
	since := coordinator.clock.Now().UTC().Add(-coordinator.config.Lookback)
	var cursor int64
	for {
		observations, err := coordinator.source.ListRebuildPage(ctx, cursor, since, coordinator.config.BatchSize)
		if err != nil {
			return false, fmt.Errorf("list Provider Health rebuild page: %w", err)
		}
		if len(observations) == 0 {
			break
		}
		for index, observation := range observations {
			if err := observation.Validate(); err != nil {
				return false, fmt.Errorf("validate Provider Health rebuild Observation %d: %w", index, err)
			}
			if observation.Sequence <= cursor || (index > 0 && observation.Sequence <= observations[index-1].Sequence) {
				return false, fmt.Errorf("Provider Health rebuild page is not strictly ordered")
			}
		}
		outcomes := coordinator.store.Restore(ctx, generation, observations)
		if len(outcomes) != len(observations) {
			return false, fmt.Errorf("Provider Health restorer returned %d outcomes for %d Observations", len(outcomes), len(observations))
		}
		for index, outcome := range outcomes {
			if outcome != nil {
				return false, fmt.Errorf("restore Provider Health Observation %d: %w", observations[index].Sequence, outcome)
			}
		}
		cursor = observations[len(observations)-1].Sequence
		if len(observations) < coordinator.config.BatchSize {
			break
		}
	}
	if err := coordinator.store.PublishReady(ctx, generation); err != nil {
		return false, fmt.Errorf("publish Provider Health Projection: %w", err)
	}
	return true, nil
}
