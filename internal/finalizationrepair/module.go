package finalizationrepair

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
)

const (
	defaultDiscoveryGrace = time.Minute
	maxErrorMessage       = 2048
)

type Config struct {
	Owner            string
	BatchSize        int
	Concurrency      int
	Lease            time.Duration
	OperationTimeout time.Duration
	PollInterval     time.Duration
	MinimumBackoff   time.Duration
	MaximumBackoff   time.Duration
	DiscoveryGrace   time.Duration
}

func (config Config) withDefaults() Config {
	if config.DiscoveryGrace == 0 {
		config.DiscoveryGrace = defaultDiscoveryGrace
	}
	return config
}

func (config Config) Validate() error {
	if err := validateOwner(config.Owner); err != nil {
		return err
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return fmt.Errorf("finalization repair batch size must be between 1 and 1000")
	}
	if config.Concurrency < 1 || config.Concurrency > config.BatchSize {
		return fmt.Errorf("finalization repair concurrency must be between 1 and the batch size")
	}
	if config.Lease < time.Millisecond || config.OperationTimeout < time.Millisecond || config.OperationTimeout >= config.Lease {
		return fmt.Errorf("finalization repair lease and operation timeout are invalid")
	}
	waves := (config.BatchSize + config.Concurrency - 1) / config.Concurrency
	// A failed or deferred repair is followed by a bounded Retry operation.
	// Reserve lease time for both operations in every possible worker wave.
	if config.OperationTimeout >= config.Lease/time.Duration(1+2*waves) {
		return fmt.Errorf("finalization repair lease must cover the claim and two bounded operations for every batch wave")
	}
	if config.PollInterval < time.Millisecond {
		return fmt.Errorf("finalization repair poll interval must be at least one millisecond")
	}
	if config.MinimumBackoff < time.Millisecond || config.MaximumBackoff < config.MinimumBackoff {
		return fmt.Errorf("finalization repair retry backoff bounds are invalid")
	}
	if config.DiscoveryGrace < 0 {
		return fmt.Errorf("finalization repair discovery grace cannot be negative")
	}
	return nil
}

type Module struct {
	config     Config
	repository Repository
	ids        idgen.Generator
	clock      clock.Clock
	logger     *slog.Logger
}

func NewModule(config Config, repository Repository, ids idgen.Generator, source clock.Clock, logger *slog.Logger) (*Module, error) {
	config = config.withDefaults()
	if repository == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Finalization Repair Repository, ID generator, and clock are required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{config: config, repository: repository, ids: ids, clock: source, logger: logger}, nil
}

func (module *Module) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			stats, err := module.RunOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				module.logger.Error("Finalization repair cycle failed", "error", err)
			} else if stats.Claimed != 0 || stats.Enqueued != 0 {
				module.logger.Debug("Finalization repair cycle completed", "discovered", stats.Discovered,
					"enqueued", stats.Enqueued, "claimed", stats.Claimed, "completed", stats.Completed,
					"retried", stats.Retried, "reviewed", stats.Reviewed, "deferred", stats.Deferred)
			}
			delay := module.config.PollInterval
			if err == nil && stats.Claimed == module.config.BatchSize {
				delay = 0
			}
			timer.Reset(delay)
		}
	}
}

func (module *Module) RunOnce(ctx context.Context) (Stats, error) {
	if ctx == nil {
		return Stats{}, fmt.Errorf("Finalization Repair context is required")
	}
	if err := ctx.Err(); err != nil {
		return Stats{}, err
	}
	now := module.clock.Now().UTC()
	stats, discoveryErr := module.discoverAndEnqueue(ctx, now)
	claimContext, claimCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	claims, claimErr := module.repository.Claim(claimContext, ClaimRequest{
		Owner: module.config.Owner, BatchSize: module.config.BatchSize, Lease: module.config.Lease,
	})
	claimCancel()
	if claimErr != nil {
		return stats, errors.Join(discoveryErr, fmt.Errorf("claim finalization repair tasks: %w", claimErr))
	}
	stats.Claimed = len(claims)
	if len(claims) == 0 {
		return stats, discoveryErr
	}

	tasks := make(chan Task)
	var group sync.WaitGroup
	var resultMu sync.Mutex
	var operationErrors []error
	workers := minInt(module.config.Concurrency, len(claims))
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for task := range tasks {
				completed, retried, reviewed, deferred, err := module.processTask(ctx, task)
				resultMu.Lock()
				if completed {
					stats.Completed++
				}
				if retried {
					stats.Retried++
				}
				if reviewed {
					stats.Reviewed++
				}
				if deferred {
					stats.Deferred++
				}
				if err != nil {
					operationErrors = append(operationErrors, err)
				}
				resultMu.Unlock()
			}
		}()
	}
	for _, task := range claims {
		select {
		case tasks <- task:
		case <-ctx.Done():
			close(tasks)
			group.Wait()
			return stats, errors.Join(discoveryErr, ctx.Err(), errors.Join(operationErrors...))
		}
	}
	close(tasks)
	group.Wait()
	return stats, errors.Join(discoveryErr, errors.Join(operationErrors...))
}

func (module *Module) discoverAndEnqueue(ctx context.Context, now time.Time) (Stats, error) {
	discoverContext, discoverCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	candidates, discoverErr := module.repository.Discover(discoverContext, DiscoverRequest{
		EligibleBefore: now.Add(-module.config.DiscoveryGrace), Limit: module.config.BatchSize,
	})
	discoverCancel()
	stats := Stats{Discovered: len(candidates)}
	if len(candidates) == 0 {
		return stats, discoverErr
	}
	tasks := make([]Task, 0, len(candidates))
	var validationErrors []error
	for index, candidate := range candidates {
		if err := candidate.Validate(); err != nil {
			validationErrors = append(validationErrors, fmt.Errorf("validate finalization repair candidate %d: %w", index, err))
			continue
		}
		task, err := module.newTask(candidate, now)
		if err != nil {
			validationErrors = append(validationErrors, fmt.Errorf("create finalization repair task: %w", err))
			continue
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		return stats, errors.Join(discoverErr, errors.Join(validationErrors...))
	}
	enqueueContext, enqueueCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	enqueueErr := module.repository.Enqueue(enqueueContext, tasks)
	enqueueCancel()
	if enqueueErr == nil {
		stats.Enqueued = len(tasks)
	}
	return stats, errors.Join(discoverErr, errors.Join(validationErrors...), enqueueErr)
}

func (module *Module) newTask(candidate Candidate, now time.Time) (Task, error) {
	value, err := module.ids.New("srep")
	if err != nil {
		return Task{}, fmt.Errorf("generate finalization repair task identity: %w", err)
	}
	raw, found := strings.CutPrefix(value, "srep_")
	if !found {
		return Task{}, fmt.Errorf("ID generator returned an invalid finalization repair task identity")
	}
	if parsed, parseErr := ulid.ParseStrict(raw); parseErr != nil || parsed.String() != raw {
		return Task{}, fmt.Errorf("ID generator returned an invalid finalization repair task identity")
	}
	task := Task{ID: raw, TenantID: candidate.TenantID, JobID: candidate.JobID, AttemptID: candidate.AttemptID,
		JobVersion: candidate.JobVersion, AttemptVersion: candidate.AttemptVersion,
		Reason: candidate.Reason, Status: TaskStatusPending,
		NextAttemptAt: now.UTC(), CreatedAt: now.UTC(), UpdatedAt: now.UTC()}
	if err := task.Validate(); err != nil {
		return Task{}, err
	}
	return task, nil
}

func (module *Module) processTask(ctx context.Context, task Task) (bool, bool, bool, bool, error) {
	if err := task.Validate(); err != nil {
		return false, false, false, false, fmt.Errorf("invalid claimed finalization repair task: %w", err)
	}
	if task.Status != TaskStatusRepairing || task.LeaseOwner != module.config.Owner {
		return false, false, false, false, fmt.Errorf("claimed finalization repair task %s has an unexpected lease", task.ID)
	}
	outboxID, err := module.newRawID("out")
	if err != nil {
		return false, false, false, false, err
	}
	repairContext, repairCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	outcome, repairErr := module.repository.Repair(repairContext, RepairRequest{
		Task: task, Owner: module.config.Owner, OutboxID: outboxID, Now: module.clock.Now().UTC(),
	})
	repairCancel()
	if repairErr == nil {
		switch outcome {
		case RepairOutcomeCompleted:
			return true, false, false, false, nil
		case RepairOutcomeReviewRequired:
			return false, false, true, false, nil
		case RepairOutcomeDeferred:
			if err := module.retryTask(ctx, task, "execute_outbox_active", ErrDeferred); err != nil {
				return false, false, false, true, err
			}
			return false, true, false, true, nil
		default:
			return false, false, false, false, fmt.Errorf("finalization repair task %s returned invalid outcome %q", task.ID, outcome)
		}
	}
	if ctx.Err() != nil {
		return false, false, false, false, ctx.Err()
	}
	if errors.Is(repairErr, ErrLeaseLost) {
		return false, false, false, false, fmt.Errorf("repair finalization task %s: %w", task.ID, repairErr)
	}
	if errors.Is(repairErr, ErrDeferred) {
		if err := module.retryTask(ctx, task, "execute_outbox_active", repairErr); err != nil {
			return false, false, false, true, err
		}
		return false, true, false, true, nil
	}
	if err := module.retryTask(ctx, task, repairErrorCode(repairErr), repairErr); err != nil {
		return false, false, false, false, errors.Join(fmt.Errorf("repair finalization task %s: %w", task.ID, repairErr), err)
	}
	return false, true, false, false, nil
}

func (module *Module) retryTask(ctx context.Context, task Task, code string, cause error) error {
	if len(code) > 128 {
		code = code[:128]
	}
	message := ""
	if cause != nil {
		message = cause.Error()
		if len(message) > maxErrorMessage {
			message = message[:maxErrorMessage]
		}
	}
	retryContext, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
	err := module.repository.Retry(retryContext, RetryRequest{TaskID: task.ID, TenantID: task.TenantID, Owner: module.config.Owner,
		ErrorCode: code, ErrorMessage: message, RetryAfter: module.retryBackoff(task.ID, task.AttemptCount)})
	retryCancel()
	if err != nil {
		return fmt.Errorf("schedule finalization repair retry: %w", err)
	}
	return nil
}

func (module *Module) newRawID(prefix string) (string, error) {
	value, err := module.ids.New(prefix)
	if err != nil {
		return "", fmt.Errorf("generate finalization repair %s identity: %w", prefix, err)
	}
	raw, found := strings.CutPrefix(value, prefix+"_")
	if !found || raw == "" {
		return "", fmt.Errorf("ID generator returned an invalid finalization repair %s identity", prefix)
	}
	if parsed, parseErr := ulid.ParseStrict(raw); parseErr != nil || parsed.String() != raw {
		return "", fmt.Errorf("ID generator returned an invalid finalization repair %s identity", prefix)
	}
	return raw, nil
}

func repairErrorCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "finalization_repair_timeout"
	case errors.Is(err, context.Canceled):
		return "finalization_repair_canceled"
	case errors.Is(err, ErrDeferred):
		return "execute_outbox_active"
	default:
		return "finalization_repair_failed"
	}
}

func (module *Module) retryBackoff(taskID string, attempt int) time.Duration {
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
	_, _ = hash.Write([]byte(taskID))
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) / 100 * percent)
	if jittered > module.config.MaximumBackoff {
		return module.config.MaximumBackoff
	}
	return jittered
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}
