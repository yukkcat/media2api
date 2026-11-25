package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/scheduling"
)

type Config struct {
	Owner            string
	Domain           string
	BatchSize        int
	Concurrency      int
	Lease            time.Duration
	OperationTimeout time.Duration
	PollInterval     time.Duration
	MinimumBackoff   time.Duration
	MaximumBackoff   time.Duration
}

type Module struct {
	config     Config
	repository Repository
	permits    scheduling.RemotePermitReleaser
	logger     *slog.Logger
}

func NewModule(config Config, repository Repository, permits scheduling.RemotePermitReleaser, logger *slog.Logger) (*Module, error) {
	claim := ClaimRequest{Owner: config.Owner, Domain: config.Domain, BatchSize: config.BatchSize, Lease: config.Lease}
	if err := claim.Validate(); err != nil {
		return nil, err
	}
	if config.Concurrency < 1 || config.Concurrency > config.BatchSize {
		return nil, fmt.Errorf("Reconciliation concurrency must be between 1 and the batch size")
	}
	if config.OperationTimeout < time.Millisecond || config.OperationTimeout >= config.Lease {
		return nil, fmt.Errorf("Reconciliation operation timeout must be positive and shorter than the lease")
	}
	waves := (config.BatchSize + config.Concurrency - 1) / config.Concurrency
	if config.OperationTimeout >= config.Lease/time.Duration(1+2*waves) {
		return nil, fmt.Errorf("Reconciliation lease must cover the claim and two bounded operations for every concurrent batch wave")
	}
	if config.PollInterval < time.Millisecond {
		return nil, fmt.Errorf("Reconciliation poll interval must be at least one millisecond")
	}
	if config.MinimumBackoff < time.Millisecond || config.MaximumBackoff < config.MinimumBackoff {
		return nil, fmt.Errorf("Reconciliation retry backoff bounds are invalid")
	}
	if repository == nil || permits == nil {
		return nil, fmt.Errorf("Reconciliation Repository and Remote Permit Releaser are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{config: config, repository: repository, permits: permits, logger: logger}, nil
}

func (module *Module) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			stats, err := module.ReconcileOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				module.logger.Error("Reconciliation cycle failed", "domain", module.config.Domain, "error", err)
			} else if stats.Claimed != 0 {
				module.logger.Debug("Remote permits reconciled", "domain", module.config.Domain, "claimed", stats.Claimed, "completed", stats.Completed, "retried", stats.Retried)
			}
			delay := module.config.PollInterval
			if err == nil && stats.Claimed == module.config.BatchSize {
				delay = 0
			}
			timer.Reset(delay)
		}
	}
}

func (module *Module) ReconcileOnce(ctx context.Context) (Stats, error) {
	claimContext, claimCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	claims, err := module.repository.ClaimPermitReleases(claimContext, ClaimRequest{
		Owner:     module.config.Owner,
		Domain:    module.config.Domain,
		BatchSize: module.config.BatchSize,
		Lease:     module.config.Lease,
	})
	claimCancel()
	if err != nil {
		return Stats{}, fmt.Errorf("claim remote permit releases: %w", err)
	}
	stats := Stats{Claimed: len(claims)}
	if len(claims) == 0 {
		return stats, nil
	}

	jobs := make(chan PermitReleaseClaim)
	var group sync.WaitGroup
	var resultMu sync.Mutex
	var operationErrors []error
	workers := min(module.config.Concurrency, len(claims))
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for claim := range jobs {
				completed, retried, claimErr := module.reconcileClaim(ctx, claim)
				resultMu.Lock()
				if completed {
					stats.Completed++
				}
				if retried {
					stats.Retried++
				}
				if claimErr != nil {
					operationErrors = append(operationErrors, claimErr)
				}
				resultMu.Unlock()
			}
		}()
	}
	for _, claim := range claims {
		select {
		case jobs <- claim:
		case <-ctx.Done():
			close(jobs)
			group.Wait()
			return stats, errors.Join(ctx.Err(), errors.Join(operationErrors...))
		}
	}
	close(jobs)
	group.Wait()
	return stats, errors.Join(operationErrors...)
}

func (module *Module) reconcileClaim(ctx context.Context, claim PermitReleaseClaim) (bool, bool, error) {
	if err := claim.Validate(); err != nil {
		return false, false, fmt.Errorf("invalid remote permit release claim: %w", err)
	}
	if claim.Owner != module.config.Owner || claim.Permit.Domain != module.config.Domain {
		return false, false, fmt.Errorf("remote permit release claim ownership or Scheduling Domain changed")
	}

	releaseContext, cancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	releaseErr := module.permits.ReleasePermits(releaseContext, claim.Permit)
	cancel()
	if releaseErr != nil {
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		retry := RetryRequest{
			TenantID:   claim.TenantID,
			JobID:      claim.JobID,
			AttemptID:  claim.Permit.AttemptID,
			Owner:      claim.Owner,
			ErrorCode:  permitReleaseErrorCode(releaseErr),
			RetryAfter: module.retryBackoff(claim.Permit.AttemptID, claim.Attempt),
		}
		retryContext, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
		err := module.repository.RetryPermitRelease(retryContext, retry)
		retryCancel()
		if err != nil {
			return false, false, errors.Join(fmt.Errorf("release remote permits for Attempt %s: %w", claim.Permit.AttemptID, releaseErr), fmt.Errorf("schedule remote permit release retry: %w", err))
		}
		module.logger.Warn("Remote permit release delayed", "domain", claim.Permit.Domain, "attempt_id", claim.Permit.AttemptID, "error_code", retry.ErrorCode)
		return false, true, nil
	}

	completeContext, completeCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
	err := module.repository.CompletePermitRelease(completeContext, claim)
	completeCancel()
	if err != nil {
		return false, false, fmt.Errorf("complete remote permit release for Attempt %s: %w", claim.Permit.AttemptID, err)
	}
	return true, false, nil
}

func permitReleaseErrorCode(err error) string {
	switch {
	case errors.Is(err, scheduling.ErrSchedulerEpochNotReady):
		return "scheduler_epoch_not_ready"
	case errors.Is(err, scheduling.ErrRemotePermitStateCorrupt):
		return "remote_permit_state_corrupt"
	case errors.Is(err, context.DeadlineExceeded):
		return "remote_permit_release_timeout"
	case errors.Is(err, context.Canceled):
		return "remote_permit_release_canceled"
	default:
		return "remote_permit_release_failed"
	}
}

func (module *Module) retryBackoff(attemptID string, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := module.config.MinimumBackoff
	for count := 1; count < attempt && delay < module.config.MaximumBackoff; count++ {
		if delay > module.config.MaximumBackoff/2 {
			delay = module.config.MaximumBackoff
			break
		}
		delay *= 2
	}
	if delay > module.config.MaximumBackoff {
		delay = module.config.MaximumBackoff
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(attemptID))
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) / 100 * percent)
	if jittered > module.config.MaximumBackoff {
		return module.config.MaximumBackoff
	}
	return jittered
}
