package providerhealth

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"time"
)

type ClaimRequest struct {
	Owner       string
	BatchSize   int
	Lease       time.Duration
	MaxAttempts int
}

type RejectRequest struct {
	Owner       string
	Sequence    int64
	ErrorCode   string
	RetryAfter  time.Duration
	MaxAttempts int
	Terminal    bool
}

type ObservationStore interface {
	Claim(context.Context, ClaimRequest) ([]Observation, error)
	Acknowledge(context.Context, string, []int64) error
	Reject(context.Context, RejectRequest) error
}

type Projector interface {
	Apply(context.Context, []Observation) []error
}

type EpochCoordinator interface {
	EnsureReady(context.Context) (bool, error)
}

type DispatcherConfig struct {
	Owner          string
	BatchSize      int
	Lease          time.Duration
	MaxAttempts    int
	PollInterval   time.Duration
	MinimumBackoff time.Duration
	MaximumBackoff time.Duration
}

func DefaultDispatcherConfig(owner string) DispatcherConfig {
	return DispatcherConfig{
		Owner:          owner,
		BatchSize:      128,
		Lease:          30 * time.Second,
		MaxAttempts:    20,
		PollInterval:   250 * time.Millisecond,
		MinimumBackoff: 250 * time.Millisecond,
		MaximumBackoff: 30 * time.Second,
	}
}

type Dispatcher struct {
	config    DispatcherConfig
	store     ObservationStore
	projector Projector
	epoch     EpochCoordinator
	logger    *slog.Logger
}

type DispatchStats struct {
	Claimed        int
	Acknowledged   int
	RetryScheduled int
	Failed         int
}

func NewDispatcher(config DispatcherConfig, store ObservationStore, projector Projector, epoch EpochCoordinator, logger *slog.Logger) (*Dispatcher, error) {
	if config.Owner == "" || len(config.Owner) > 128 {
		return nil, fmt.Errorf("Provider Health dispatcher owner is invalid")
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return nil, fmt.Errorf("Provider Health batch size must be between 1 and 1000")
	}
	if config.Lease <= 0 || config.PollInterval <= 0 || config.MaxAttempts < 1 {
		return nil, fmt.Errorf("Provider Health dispatcher timing and attempts must be positive")
	}
	if config.MinimumBackoff <= 0 || config.MaximumBackoff < config.MinimumBackoff {
		return nil, fmt.Errorf("Provider Health dispatcher backoff bounds are invalid")
	}
	if store == nil || projector == nil || epoch == nil {
		return nil, fmt.Errorf("Provider Health dispatcher dependencies are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{config: config, store: store, projector: projector, epoch: epoch, logger: logger}, nil
}

func (dispatcher *Dispatcher) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			stats, ready, err := dispatcher.DispatchOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				dispatcher.logger.Error("Provider Health projection cycle failed", "error", err)
			} else if ready && stats.Claimed > 0 {
				dispatcher.logger.Debug("Provider Health batch projected", "claimed", stats.Claimed, "acknowledged", stats.Acknowledged, "retry_scheduled", stats.RetryScheduled, "failed", stats.Failed)
			}
			timer.Reset(dispatcher.config.PollInterval)
		}
	}
}

func (dispatcher *Dispatcher) DispatchOnce(ctx context.Context) (DispatchStats, bool, error) {
	ready, err := dispatcher.epoch.EnsureReady(ctx)
	if err != nil || !ready {
		return DispatchStats{}, ready, err
	}
	observations, err := dispatcher.store.Claim(ctx, ClaimRequest{
		Owner: dispatcher.config.Owner, BatchSize: dispatcher.config.BatchSize,
		Lease: dispatcher.config.Lease, MaxAttempts: dispatcher.config.MaxAttempts,
	})
	if err != nil {
		return DispatchStats{}, true, fmt.Errorf("claim Provider Health Observations: %w", err)
	}
	stats := DispatchStats{Claimed: len(observations)}
	if len(observations) == 0 {
		return stats, true, nil
	}
	outcomes := dispatcher.projector.Apply(ctx, observations)
	if len(outcomes) != len(observations) {
		return stats, true, fmt.Errorf("Provider Health projector returned %d outcomes for %d Observations", len(outcomes), len(observations))
	}
	acknowledge := make([]int64, 0, len(observations))
	var operationErrors []error
	for index, outcome := range outcomes {
		observation := observations[index]
		if outcome == nil {
			acknowledge = append(acknowledge, observation.Sequence)
			continue
		}
		terminal := errors.Is(outcome, ErrProjectionCorrupt)
		if terminal {
			stats.Failed++
		} else {
			stats.RetryScheduled++
		}
		operationErrors = append(operationErrors, dispatcher.reject(ctx, observation, terminal))
	}
	if len(acknowledge) != 0 {
		if err := dispatcher.store.Acknowledge(ctx, dispatcher.config.Owner, acknowledge); err != nil {
			operationErrors = append(operationErrors, fmt.Errorf("acknowledge Provider Health Observations: %w", err))
		} else {
			stats.Acknowledged = len(acknowledge)
		}
	}
	return stats, true, errors.Join(operationErrors...)
}

func (dispatcher *Dispatcher) reject(ctx context.Context, observation Observation, terminal bool) error {
	errorCode := "redis_projection_failed"
	if terminal {
		errorCode = "corrupt_projection"
	}
	if err := dispatcher.store.Reject(ctx, RejectRequest{
		Owner: dispatcher.config.Owner, Sequence: observation.Sequence, ErrorCode: errorCode,
		RetryAfter:  dispatcher.retryBackoff(observation.Sequence, observation.AttemptCount),
		MaxAttempts: dispatcher.config.MaxAttempts, Terminal: terminal,
	}); err != nil {
		return fmt.Errorf("reject Provider Health Observation %d: %w", observation.Sequence, err)
	}
	return nil
}

func (dispatcher *Dispatcher) retryBackoff(sequence int64, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := dispatcher.config.MinimumBackoff
	for count := 1; count < attempt && delay < dispatcher.config.MaximumBackoff; count++ {
		if delay > dispatcher.config.MaximumBackoff/2 {
			delay = dispatcher.config.MaximumBackoff
			break
		}
		delay *= 2
	}
	if delay > dispatcher.config.MaximumBackoff {
		delay = dispatcher.config.MaximumBackoff
	}
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "%d", sequence)
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) / 100 * percent)
	if jittered > dispatcher.config.MaximumBackoff {
		return dispatcher.config.MaximumBackoff
	}
	return jittered
}
