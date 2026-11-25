package scheduling

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"time"
)

var ErrDeliveryLeaseLost = errors.New("Outbox delivery lease was lost")

type ClaimRequest struct {
	Owner         string
	Domain        string
	BatchSize     int
	Lease         time.Duration
	MaxAttempts   int
	RecoveryDelay time.Duration
}

type RejectRequest struct {
	Owner       string
	OutboxID    string
	ErrorCode   string
	RetryAfter  time.Duration
	MaxAttempts int
	Terminal    bool
}

type OutboxStore interface {
	Claim(context.Context, ClaimRequest) ([]OutboxEnvelope, error)
	Acknowledge(context.Context, string, []string) error
	Reject(context.Context, RejectRequest) error
}

type Projection struct {
	Domain string
	Item   WorkItem
}

type ProjectionCode string

const (
	ProjectionEnqueuedReady   ProjectionCode = "ENQUEUED_READY"
	ProjectionEnqueuedDelayed ProjectionCode = "ENQUEUED_DELAYED"
	ProjectionDuplicate       ProjectionCode = "DUPLICATE"
	ProjectionStale           ProjectionCode = "STALE"
)

func (code ProjectionCode) Successful() bool {
	switch code {
	case ProjectionEnqueuedReady, ProjectionEnqueuedDelayed, ProjectionDuplicate, ProjectionStale:
		return true
	default:
		return false
	}
}

type ProjectionOutcome struct {
	Code     ProjectionCode
	Err      error
	Terminal bool
}

type BatchProjector interface {
	Project(context.Context, []Projection) []ProjectionOutcome
}

type EpochCoordinator interface {
	EnsureReady(context.Context) (bool, error)
}

type DispatcherConfig struct {
	Owner          string
	Domain         string
	BatchSize      int
	Lease          time.Duration
	MaxAttempts    int
	PollInterval   time.Duration
	MinimumBackoff time.Duration
	MaximumBackoff time.Duration
}

type Dispatcher struct {
	config    DispatcherConfig
	outbox    OutboxStore
	projector BatchProjector
	epoch     EpochCoordinator
	logger    *slog.Logger
}

type DispatchStats struct {
	Claimed        int
	Acknowledged   int
	RetryScheduled int
	Failed         int
}

func NewDispatcher(config DispatcherConfig, outbox OutboxStore, projector BatchProjector, epoch EpochCoordinator, logger *slog.Logger) (*Dispatcher, error) {
	if config.Owner == "" {
		return nil, fmt.Errorf("dispatcher owner is required")
	}
	if _, err := ParseDomain(config.Domain); err != nil {
		return nil, err
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return nil, fmt.Errorf("dispatcher batch size must be between 1 and 1000")
	}
	if config.Lease <= 0 || config.PollInterval <= 0 {
		return nil, fmt.Errorf("dispatcher lease and poll interval must be positive")
	}
	if config.MaxAttempts < 1 {
		return nil, fmt.Errorf("dispatcher maximum attempts must be positive")
	}
	if config.MinimumBackoff <= 0 || config.MaximumBackoff < config.MinimumBackoff {
		return nil, fmt.Errorf("dispatcher backoff bounds are invalid")
	}
	if outbox == nil || projector == nil || epoch == nil {
		return nil, fmt.Errorf("dispatcher dependencies are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{config: config, outbox: outbox, projector: projector, epoch: epoch, logger: logger}, nil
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
				dispatcher.logger.Error("Outbox dispatch cycle failed", "domain", dispatcher.config.Domain, "error", err)
			} else if ready && stats.Claimed > 0 {
				dispatcher.logger.Debug("Outbox batch projected", "domain", dispatcher.config.Domain, "claimed", stats.Claimed, "acknowledged", stats.Acknowledged, "retry_scheduled", stats.RetryScheduled, "failed", stats.Failed)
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
	envelopes, err := dispatcher.outbox.Claim(ctx, ClaimRequest{
		Owner:       dispatcher.config.Owner,
		Domain:      dispatcher.config.Domain,
		BatchSize:   dispatcher.config.BatchSize,
		Lease:       dispatcher.config.Lease,
		MaxAttempts: dispatcher.config.MaxAttempts,
		// Once a transient projection exhausts its delivery attempts, give the
		// durable recovery path a bounded cooling-off period before reopening it.
		RecoveryDelay: dispatcher.config.MaximumBackoff,
	})
	if err != nil {
		return DispatchStats{}, true, fmt.Errorf("claim Outbox batch: %w", err)
	}
	stats := DispatchStats{Claimed: len(envelopes)}
	if len(envelopes) == 0 {
		return stats, true, nil
	}

	projections := make([]Projection, 0, len(envelopes))
	projectionEnvelopes := make([]OutboxEnvelope, 0, len(envelopes))
	var operationErrors []error
	for _, envelope := range envelopes {
		var item WorkItem
		var decodeErr error
		if envelope.SchedulingDomain != dispatcher.config.Domain {
			decodeErr = fmt.Errorf("Outbox envelope belongs to scheduling domain %q", envelope.SchedulingDomain)
		} else {
			item, decodeErr = envelope.WorkItem()
		}
		if decodeErr == nil && envelope.AttemptCount < 1 {
			decodeErr = fmt.Errorf("Outbox delivery attempt must be positive")
		}
		if decodeErr != nil {
			stats.Failed++
			operationErrors = append(operationErrors, dispatcher.reject(ctx, envelope, true, "invalid_outbox_envelope"))
			continue
		}
		projections = append(projections, Projection{Domain: envelope.SchedulingDomain, Item: item})
		projectionEnvelopes = append(projectionEnvelopes, envelope)
	}

	outcomes := dispatcher.projector.Project(ctx, projections)
	if len(outcomes) != len(projections) {
		return stats, true, fmt.Errorf("projector returned %d outcomes for %d Work Items", len(outcomes), len(projections))
	}
	acknowledge := make([]string, 0, len(outcomes))
	for index, outcome := range outcomes {
		envelope := projectionEnvelopes[index]
		if outcome.Err != nil {
			if outcome.Terminal {
				stats.Failed++
			} else {
				stats.RetryScheduled++
			}
			errorCode := "redis_projection_retryable"
			if outcome.Terminal {
				errorCode = "redis_projection_terminal"
			}
			operationErrors = append(operationErrors, dispatcher.reject(ctx, envelope, outcome.Terminal, errorCode))
			continue
		}
		if !outcome.Code.Successful() {
			stats.Failed++
			operationErrors = append(operationErrors, dispatcher.reject(ctx, envelope, true, "invalid_projection_result"))
			continue
		}
		acknowledge = append(acknowledge, envelope.OutboxID)
	}
	if len(acknowledge) != 0 {
		if err := dispatcher.outbox.Acknowledge(ctx, dispatcher.config.Owner, acknowledge); err != nil {
			operationErrors = append(operationErrors, fmt.Errorf("acknowledge Outbox deliveries: %w", err))
		} else {
			stats.Acknowledged = len(acknowledge)
		}
	}
	return stats, true, errors.Join(operationErrors...)
}

func (dispatcher *Dispatcher) reject(ctx context.Context, envelope OutboxEnvelope, terminal bool, code string) error {
	err := dispatcher.outbox.Reject(ctx, RejectRequest{
		Owner:       dispatcher.config.Owner,
		OutboxID:    envelope.OutboxID,
		ErrorCode:   code,
		RetryAfter:  dispatcher.retryBackoff(envelope.OutboxID, envelope.AttemptCount),
		MaxAttempts: dispatcher.config.MaxAttempts,
		Terminal:    terminal,
	})
	if err != nil {
		return fmt.Errorf("reject Outbox delivery %s: %w", envelope.OutboxID, err)
	}
	return nil
}

func (dispatcher *Dispatcher) retryBackoff(outboxID string, attempt int) time.Duration {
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
	_, _ = hash.Write([]byte(outboxID))
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) / 100 * percent)
	if jittered > dispatcher.config.MaximumBackoff {
		return dispatcher.config.MaximumBackoff
	}
	return jittered
}
