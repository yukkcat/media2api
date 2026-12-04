// Package worker contains the execution runtime. A Worker owns only
// local scheduling leases; PostgreSQL remains the authority for every Job and
// Attempt transition and the provider adapter remains responsible for
// classifying remote outcomes.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/scheduling"
)

var (
	// ErrLeaseLost aliases the scheduling sentinel so callers can handle a
	// lost local lease consistently whether it came from Reserve, Renew, ACK,
	// or Delay.
	ErrLeaseLost       = scheduling.ErrActionLeaseLost
	ErrInvalidPlan     = errors.New("worker received an invalid execution plan")
	ErrUnsupportedWork = errors.New("worker received an unsupported Work Item action")
)

const (
	defaultReservePoll             = 250 * time.Millisecond
	defaultActionTimeout           = 30 * time.Second
	defaultInputPreparationTimeout = 2 * time.Minute
	defaultRetryDelay              = time.Second
	defaultLeaseRenewFraction      = 3
)

// Config controls one independently scalable scheduling-domain Worker.
// Concurrency and the action-specific concurrency values are optional explicit
// limits. Zero means no process-local action-count limit. Run still uses one
// reservation loop when Concurrency is zero; it dispatches each reservation
// asynchronously so that one loop can feed any number of active actions.
type Config struct {
	Domain                          string
	Concurrency                     int
	InputPreparationConcurrency     int
	SubmitConcurrency               int
	PollCancelConcurrency           int
	ArtifactTransferConcurrency     int
	ReconciliationConcurrency       int
	FinalizationConcurrency         int
	ReservePolicy                   scheduling.ReservationPolicy
	ReservePollInterval             time.Duration
	LeaseRenewInterval              time.Duration
	ActionTimeout                   time.Duration
	ActionTimeoutResolver           func(context.Context) time.Duration
	InputPreparationTimeout         time.Duration
	InputPreparationTimeoutResolver func(context.Context) time.Duration
	RetryDelay                      time.Duration
}

func DefaultConfig(domain string) Config {
	policy := scheduling.DefaultReservationPolicy()
	return Config{
		Domain:                  domain,
		ReservePolicy:           policy,
		ReservePollInterval:     defaultReservePoll,
		LeaseRenewInterval:      policy.LeaseDuration / defaultLeaseRenewFraction,
		ActionTimeout:           defaultActionTimeout,
		InputPreparationTimeout: defaultInputPreparationTimeout,
		RetryDelay:              defaultRetryDelay,
	}
}

func (config Config) Validate() error {
	if _, err := scheduling.ParseDomain(config.Domain); err != nil {
		return err
	}
	if config.Concurrency < 0 {
		return fmt.Errorf("worker concurrency must not be negative")
	}
	if config.InputPreparationConcurrency < 0 || (config.Concurrency > 0 && config.InputPreparationConcurrency > config.Concurrency) {
		return fmt.Errorf("worker Input preparation concurrency must not be negative or exceed the configured total concurrency")
	}
	for name, limit := range map[string]int{
		"Submit concurrency":            config.SubmitConcurrency,
		"Poll/Cancel concurrency":       config.PollCancelConcurrency,
		"Artifact Transfer concurrency": config.ArtifactTransferConcurrency,
		"Reconciliation concurrency":    config.ReconciliationConcurrency,
		"Finalization concurrency":      config.FinalizationConcurrency,
	} {
		if limit < 0 || (config.Concurrency > 0 && limit > config.Concurrency) {
			return fmt.Errorf("worker %s must not be negative or exceed the configured total concurrency", name)
		}
	}
	if err := config.ReservePolicy.Validate(); err != nil {
		return fmt.Errorf("worker reservation policy: %w", err)
	}
	if config.ReservePollInterval < time.Millisecond {
		return fmt.Errorf("worker reserve poll interval must be at least one millisecond")
	}
	if config.LeaseRenewInterval < time.Millisecond || config.LeaseRenewInterval >= config.ReservePolicy.LeaseDuration {
		return fmt.Errorf("worker lease renew interval must be at least one millisecond and shorter than the lease")
	}
	if config.ActionTimeout < time.Millisecond {
		return fmt.Errorf("worker action timeout must be at least one millisecond")
	}
	if config.InputPreparationTimeout < time.Millisecond {
		return fmt.Errorf("worker Input preparation timeout must be at least one millisecond")
	}
	if config.RetryDelay < time.Millisecond {
		return fmt.Errorf("worker retry delay must be at least one millisecond")
	}
	return nil
}

// ExecutionEngine is the part of execution.Module used by the runtime. The
// interface keeps the Worker independently testable and allows future
// recovery engines without changing the scheduling contract.
type ExecutionEngine interface {
	Prepare(context.Context, scheduling.WorkItem) (execution.Plan, error)
	Submit(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.SubmitResult, error)
	Poll(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.PollResult, error)
	Cancel(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.CancelResult, error)
	Finalize(context.Context, execution.Plan) (execution.FinalizeResult, error)
}

// InputPreparationEngine owns the durable, Job-scoped work required to turn
// request-local URL descriptors into real Input Artifacts. It is deliberately
// separate from ExecutionEngine: preparation has no Attempt or provider
// operation and must never enter the normal execution state machine.
type InputPreparationEngine interface {
	PrepareInputs(context.Context, scheduling.Reservation) error
}

// ReconciliationEngine is optional so older embeddings keep their Work Item
// visible until they adopt evidence-based recovery.
type ReconciliationEngine interface {
	Reconcile(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.ReconcileResult, error)
}

type ArtifactTransferEngine interface {
	Transfer(context.Context, execution.Plan, scheduling.RemotePermitStore) (execution.CompletionProcessingResult, error)
}

type Dependencies struct {
	Queue            scheduling.ActionQueue
	Permits          scheduling.RemotePermitStore
	Execution        ExecutionEngine
	InputPreparation InputPreparationEngine
	Providers        provider.ExecutorResolver
	Clock            clock.Clock
	Logger           *slog.Logger
}

type Worker struct {
	config                Config
	queue                 scheduling.ActionQueue
	permits               scheduling.RemotePermitStore
	execution             ExecutionEngine
	inputPreparation      InputPreparationEngine
	providers             provider.ExecutorResolver
	clock                 clock.Clock
	logger                *slog.Logger
	actionSlots           chan struct{}
	inputPreparationSlots chan struct{}
	submitSlots           chan struct{}
	pollCancelSlots       chan struct{}
	artifactTransferSlots chan struct{}
	reconciliationSlots   chan struct{}
	finalizationSlots     chan struct{}
}

func New(config Config, dependencies Dependencies) (*Worker, error) {
	if config.Domain == "" {
		return nil, fmt.Errorf("worker domain is required")
	}
	// A zero Config is useful for callers that only need to select a domain;
	// all operational defaults are still explicit and validated below.
	defaults := DefaultConfig(config.Domain)
	if config.ReservePolicy == (scheduling.ReservationPolicy{}) {
		config.ReservePolicy = defaults.ReservePolicy
	}
	if config.ReservePollInterval == 0 {
		config.ReservePollInterval = defaults.ReservePollInterval
	}
	if config.LeaseRenewInterval == 0 {
		config.LeaseRenewInterval = config.ReservePolicy.LeaseDuration / defaultLeaseRenewFraction
	}
	if config.ActionTimeout == 0 {
		config.ActionTimeout = defaults.ActionTimeout
	}
	if config.InputPreparationTimeout == 0 {
		config.InputPreparationTimeout = defaults.InputPreparationTimeout
	}
	if config.RetryDelay == 0 {
		config.RetryDelay = defaults.RetryDelay
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("worker configuration: %w", err)
	}
	if dependencies.Queue == nil || dependencies.Permits == nil || dependencies.Execution == nil || dependencies.Providers == nil {
		return nil, fmt.Errorf("worker Queue, Remote Permit Store, Execution Engine, and Provider Resolver are required")
	}
	if dependencies.Clock == nil {
		return nil, fmt.Errorf("worker clock is required")
	}
	if dependencies.Logger == nil {
		dependencies.Logger = slog.Default()
	}
	// Missing optional engines keep their Work Items delayed indefinitely.
	// Surface that once at startup instead of on every retry.
	engineType := fmt.Sprintf("%T", dependencies.Execution)
	if _, ok := dependencies.Execution.(ReconciliationEngine); !ok {
		dependencies.Logger.Warn("Worker Execution Engine does not support reconciliation; reconcile Work Items will stay delayed", "domain", config.Domain, "engine", engineType)
	}
	if _, ok := dependencies.Execution.(ArtifactTransferEngine); !ok {
		dependencies.Logger.Warn("Worker Execution Engine does not support artifact transfer; transfer Work Items will stay delayed", "domain", config.Domain, "engine", engineType)
	}
	return &Worker{
		config:                config,
		queue:                 dependencies.Queue,
		permits:               dependencies.Permits,
		execution:             dependencies.Execution,
		inputPreparation:      dependencies.InputPreparation,
		providers:             dependencies.Providers,
		clock:                 dependencies.Clock,
		logger:                dependencies.Logger,
		actionSlots:           makeSlots(config.Concurrency),
		inputPreparationSlots: makeSlots(config.InputPreparationConcurrency),
		submitSlots:           makeSlots(config.SubmitConcurrency),
		pollCancelSlots:       makeSlots(config.PollCancelConcurrency),
		artifactTransferSlots: makeSlots(config.ArtifactTransferConcurrency),
		reconciliationSlots:   makeSlots(config.ReconciliationConcurrency),
		finalizationSlots:     makeSlots(config.FinalizationConcurrency),
	}, nil
}

// Run starts Config.Concurrency reservation loops, or one asynchronous
// dispatcher when it is zero, and returns after the parent context is canceled.
// A transient scheduling or provider error is isolated to its Work Item and
// retried through the durable projection.
func (worker *Worker) Run(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("worker context is required")
	}
	loops := worker.config.Concurrency
	if loops == 0 {
		loops = 1
	}
	var reservations sync.WaitGroup
	var actions sync.WaitGroup
	reservations.Add(loops)
	for index := 0; index < loops; index++ {
		go func(workerIndex int) {
			defer reservations.Done()
			worker.runLoop(ctx, workerIndex, func(reservation scheduling.Reservation) {
				actions.Add(1)
				go func() {
					defer actions.Done()
					if err := worker.processReservation(ctx, reservation); err != nil {
						worker.logActionError(workerIndex, reservation, err)
					}
				}()
			})
		}(index)
	}
	reservations.Wait()
	actions.Wait()
	return nil
}

// RunOnce reserves and processes at most one Work Item. The bool reports
// whether a reservation was obtained, which lets embedding runtimes choose
// their own idle policy.
func (worker *Worker) RunOnce(ctx context.Context) (bool, error) {
	if ctx == nil {
		return false, fmt.Errorf("worker context is required")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	reservation, found, err := worker.reserve(ctx)
	if err != nil || !found {
		return found, err
	}
	return true, worker.processReservation(ctx, reservation)
}

func (worker *Worker) reserve(ctx context.Context) (scheduling.Reservation, bool, error) {
	if ctx == nil {
		return scheduling.Reservation{}, false, fmt.Errorf("worker context is required")
	}
	if err := ctx.Err(); err != nil {
		return scheduling.Reservation{}, false, err
	}
	reservation, found, err := worker.queue.Reserve(ctx, scheduling.ReservationRequest{
		Domain: worker.config.Domain,
		Policy: worker.config.ReservePolicy,
	})
	if err != nil {
		return scheduling.Reservation{}, false, fmt.Errorf("reserve Work Item: %w", err)
	}
	if !found {
		return scheduling.Reservation{}, false, nil
	}
	if err := reservation.Validate(); err != nil {
		return scheduling.Reservation{}, true, fmt.Errorf("validate reservation: %w", err)
	}
	worker.logger.Debug("Worker reserved action", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "job_version", reservation.Item.JobVersion, "action", reservation.Item.Action)
	return reservation, true, nil
}

func (worker *Worker) runLoop(ctx context.Context, workerIndex int, dispatch func(scheduling.Reservation)) {
	for {
		reservation, found, err := worker.reserve(ctx)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return
		}
		if err != nil {
			worker.logCycleError(workerIndex, err)
			if !worker.wait(ctx, worker.config.RetryDelay) {
				return
			}
			continue
		}
		if found {
			dispatch(reservation)
			continue
		}
		if !worker.wait(ctx, worker.config.ReservePollInterval) {
			return
		}
	}
}

func (worker *Worker) logCycleError(workerIndex int, err error) {
	if errors.Is(err, scheduling.ErrActionLeaseLost) || errors.Is(err, ErrLeaseLost) {
		worker.logger.Debug("Worker action lease was lost", "worker", workerIndex, "domain", worker.config.Domain, "error", err)
		return
	}
	worker.logger.Error("Worker execution cycle failed", "worker", workerIndex, "domain", worker.config.Domain, "error", err)
}

func (worker *Worker) logActionError(workerIndex int, reservation scheduling.Reservation, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	if errors.Is(err, scheduling.ErrActionLeaseLost) || errors.Is(err, ErrLeaseLost) {
		worker.logger.Debug("Worker action lease was lost", "worker", workerIndex, "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "error", err)
		return
	}
	worker.logger.Error("Worker execution cycle failed", "worker", workerIndex, "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "action", reservation.Item.Action, "error", err)
}

func (worker *Worker) processReservation(ctx context.Context, reservation scheduling.Reservation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	guard := newLeaseGuard(reservation)
	if !tryAcquireSlotContext(ctx, worker.actionSlots) {
		// Run normally has one reservation loop per total slot, but callers may
		// invoke RunOnce concurrently. Never wait while holding a Redis lease;
		// return the item to the durable delayed projection instead.
		worker.logger.Debug("Worker action pool is full", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "action", reservation.Item.Action, "capacity", cap(worker.actionSlots), "used", len(worker.actionSlots))
		return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
	}
	defer releaseSlot(worker.actionSlots)

	// Input preparation can replay its durable source after lease loss. Stop
	// its I/O so the previous owner does not keep writing beside the next
	// Worker. Provider actions keep their own bounded context: a completed
	// provider stream may be the only remaining copy until staging finishes.
	leaseContext, cancelLease := context.WithCancelCause(ctx)
	defer cancelLease(nil)
	renewContext, stopRenew := context.WithCancel(ctx)
	renewDone := make(chan struct{})
	go worker.renewLease(renewContext, guard, renewDone, cancelLease)
	defer func() {
		stopRenew()
		<-renewDone
	}()

	if reservation.Item.Action == scheduling.ActionPrepareInputs {
		if worker.inputPreparation == nil {
			// Keep the durable Work Item visible until the preparation runtime is
			// configured. A missing engine must never acknowledge input work.
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		if !tryAcquireSlotContext(ctx, worker.inputPreparationSlots) {
			// Do not wait while owning an action lease. Releasing the reservation
			// lets another loop find provider execution work while long downloads
			// remain capped by their own process-local ceiling.
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer worker.releaseInputPreparation()
		inputTimeout := worker.config.InputPreparationTimeout
		if worker.config.InputPreparationTimeoutResolver != nil {
			if resolved := worker.config.InputPreparationTimeoutResolver(leaseContext); resolved >= time.Millisecond {
				inputTimeout = resolved
			}
		}
		actionContext, cancelAction := context.WithTimeout(leaseContext, inputTimeout)
		defer cancelAction()
		if err := worker.inputPreparation.PrepareInputs(actionContext, reservation); err != nil {
			return worker.handleExecutionError(ctx, guard, err)
		}
		return worker.acknowledge(ctx, guard)
	}
	execTimeout := worker.config.ActionTimeout
	if worker.config.ActionTimeoutResolver != nil {
		if resolved := worker.config.ActionTimeoutResolver(ctx); resolved >= time.Millisecond {
			execTimeout = resolved
		}
	}
	actionContext, cancelAction := context.WithTimeout(ctx, execTimeout)
	defer cancelAction()
	plan, err := worker.execution.Prepare(actionContext, reservation.Item)
	if err != nil {
		return worker.handleExecutionError(ctx, guard, err)
	}
	if err := plan.Validate(); err != nil {
		return worker.handleExecutionError(ctx, guard, fmt.Errorf("%w: %w", ErrInvalidPlan, err))
	}
	worker.logger.Debug("Worker prepared execution action", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "action", plan.Action)

	switch plan.Action {
	case execution.PlanConsumed:
		return worker.acknowledge(ctx, guard)
	case execution.PlanWait:
		if plan.Attempt.NextActionAt.IsZero() {
			return worker.acknowledge(ctx, guard)
		}
		return worker.delay(ctx, guard, plan.Attempt.NextActionAt)
	case execution.PlanSubmit:
		if !tryAcquireSlotContext(ctx, worker.submitSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.submitSlots)
		snapshot, snapshotErr := plan.ProviderExecution()
		if snapshotErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("build provider execution snapshot: %w", snapshotErr))
		}
		executor, resolveErr := provider.ResolveExecutor(actionContext, worker.providers, provider.ResolutionRequest{
			Purpose:   provider.ResolutionSubmit,
			Execution: snapshot,
		})
		if resolveErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", resolveErr))
		}
		if executor == nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", provider.ErrExecutorUnavailable))
		}
		if _, submitErr := worker.execution.Submit(actionContext, plan, executor, worker.permits); submitErr != nil {
			return worker.handleExecutionError(ctx, guard, submitErr)
		}
		return worker.acknowledge(ctx, guard)
	case execution.PlanPoll:
		if !tryAcquireSlotContext(ctx, worker.pollCancelSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.pollCancelSlots)
		operation, operationErr := plan.ProviderOperation()
		if operationErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("build provider operation context: %w", operationErr))
		}
		executor, resolveErr := provider.ResolveExecutor(actionContext, worker.providers, provider.ResolutionRequest{
			Purpose:   provider.ResolutionPoll,
			Execution: operation.Execution,
		})
		if resolveErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", resolveErr))
		}
		if executor == nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", provider.ErrExecutorUnavailable))
		}
		if _, pollErr := worker.execution.Poll(actionContext, plan, executor, worker.permits); pollErr != nil {
			return worker.handleExecutionError(ctx, guard, pollErr)
		}
		return worker.acknowledge(ctx, guard)
	case execution.PlanCancel:
		if !tryAcquireSlotContext(ctx, worker.pollCancelSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.pollCancelSlots)
		operation, operationErr := plan.ProviderOperation()
		if operationErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("build provider cancellation context: %w", operationErr))
		}
		executor, resolveErr := provider.ResolveExecutor(actionContext, worker.providers, provider.ResolutionRequest{
			Purpose:   provider.ResolutionCancel,
			Execution: operation.Execution,
		})
		if resolveErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", resolveErr))
		}
		if executor == nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", provider.ErrExecutorUnavailable))
		}
		if _, cancelErr := worker.execution.Cancel(actionContext, plan, executor, worker.permits); cancelErr != nil {
			return worker.handleExecutionError(ctx, guard, cancelErr)
		}
		return worker.acknowledge(ctx, guard)
	case execution.PlanFinalize:
		if !tryAcquireSlotContext(ctx, worker.finalizationSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.finalizationSlots)
		if _, finalizeErr := worker.execution.Finalize(actionContext, plan); finalizeErr != nil {
			return worker.handleExecutionError(ctx, guard, finalizeErr)
		}
		return worker.acknowledge(ctx, guard)
	case execution.PlanReconcile:
		if !tryAcquireSlotContext(ctx, worker.reconciliationSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.reconciliationSlots)
		reconciler, ok := worker.execution.(ReconciliationEngine)
		if !ok {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		request, requestErr := plan.ProviderReconciliation()
		if requestErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("build provider reconciliation request: %w", requestErr))
		}
		executor, resolveErr := provider.ResolveExecutor(actionContext, worker.providers, provider.ResolutionRequest{
			Purpose:   provider.ResolutionReconcile,
			Execution: request.Execution,
		})
		if resolveErr != nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", resolveErr))
		}
		if executor == nil {
			return worker.handleExecutionError(ctx, guard, fmt.Errorf("resolve provider executor: %w", provider.ErrExecutorUnavailable))
		}
		if _, reconcileErr := reconciler.Reconcile(actionContext, plan, executor, worker.permits); reconcileErr != nil {
			return worker.handleExecutionError(ctx, guard, reconcileErr)
		}
		return worker.acknowledge(ctx, guard)
	case execution.PlanTransfer:
		if !tryAcquireSlotContext(ctx, worker.artifactTransferSlots) {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		defer releaseSlot(worker.artifactTransferSlots)
		transfer, ok := worker.execution.(ArtifactTransferEngine)
		if !ok {
			return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
		}
		if _, transferErr := transfer.Transfer(actionContext, plan, worker.permits); transferErr != nil {
			return worker.handleExecutionError(ctx, guard, transferErr)
		}
		return worker.acknowledge(ctx, guard)
	default:
		return worker.handleExecutionError(ctx, guard, fmt.Errorf("%w: %s", ErrUnsupportedWork, plan.Action))
	}
}

func (worker *Worker) releaseInputPreparation() {
	releaseSlot(worker.inputPreparationSlots)
}

func tryAcquireSlot(slots chan struct{}) bool {
	if slots == nil {
		return true
	}
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func tryAcquireSlotContext(ctx context.Context, slots chan struct{}) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	return tryAcquireSlot(slots)
}

func releaseSlot(slots chan struct{}) {
	if slots == nil {
		return
	}
	<-slots
}

func makeSlots(limit int) chan struct{} {
	if limit == 0 {
		return nil
	}
	return make(chan struct{}, limit)
}

func (worker *Worker) handleExecutionError(ctx context.Context, guard *leaseGuard, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, owned := guard.snapshot(); !owned {
		return ErrLeaseLost
	}
	var preparationRetry *inputprep.RetryError
	if errors.As(cause, &preparationRetry) {
		if reservation, ok := guard.snapshot(); ok {
			worker.logger.Debug("Worker Input preparation waiting for retry", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "action", reservation.Item.Action, "retry_at", preparationRetry.RetryAt)
		}
		return worker.delay(ctx, guard, preparationRetry.RetryAt)
	}
	// These errors mean another actor already advanced or superseded the
	// durable work item.  They are expected convergence outcomes, not retryable
	// execution failures: acknowledge the leased item and let the authoritative
	// state win.  Classify them before logging so operators are not told that a
	// work item will be retried when it is actually being discarded.
	if errors.Is(cause, execution.ErrWorkSuperseded) || errors.Is(cause, execution.ErrStateConflict) {
		if reservation, ok := guard.snapshot(); ok {
			worker.logger.Debug("Worker execution action superseded; acknowledging", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "job_version", reservation.Item.JobVersion, "action", reservation.Item.Action, "error", cause)
		}
		return worker.acknowledge(ctx, guard)
	}
	retryAt, cooling := execution.RouteCooldownRetryAt(cause)
	if reservation, ok := guard.snapshot(); ok {
		// Route cooldown is expected back-pressure while upstreams are rate
		// limited; keep it out of Warn so real retry failures stay visible.
		level := slog.LevelWarn
		if cooling {
			level = slog.LevelDebug
		}
		worker.logger.Log(ctx, level, "Worker execution action will be retried", "domain", worker.config.Domain, "job_id", reservation.Item.JobID, "job_version", reservation.Item.JobVersion, "action", reservation.Item.Action, "route_cooldown", cooling, "error", cause)
	}
	if cooling {
		return worker.delay(ctx, guard, retryAt)
	}
	return worker.delay(ctx, guard, worker.clock.Now().UTC().Add(worker.config.RetryDelay))
}

func (worker *Worker) acknowledge(ctx context.Context, guard *leaseGuard) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reservation, ok := guard.snapshot()
	if !ok {
		return ErrLeaseLost
	}
	finishContext, cancel := context.WithTimeout(ctx, worker.config.ActionTimeout)
	defer cancel()
	if _, err := worker.queue.Acknowledge(finishContext, reservation); err != nil {
		if errors.Is(err, scheduling.ErrActionLeaseLost) {
			guard.markLost(err)
		}
		return fmt.Errorf("acknowledge Work Item: %w", err)
	}
	return nil
}

func (worker *Worker) delay(ctx context.Context, guard *leaseGuard, availableAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reservation, ok := guard.snapshot()
	if !ok {
		return ErrLeaseLost
	}
	now := worker.clock.Now().UTC()
	floor := now.Add(worker.config.RetryDelay)
	if availableAt.IsZero() || availableAt.Before(floor) {
		availableAt = floor
	}
	finishContext, cancel := context.WithTimeout(ctx, worker.config.ActionTimeout)
	defer cancel()
	if _, err := worker.queue.Delay(finishContext, scheduling.DelayRequest{
		Reservation: reservation,
		AvailableAt: availableAt.UTC(),
	}); err != nil {
		if errors.Is(err, scheduling.ErrActionLeaseLost) {
			guard.markLost(err)
		}
		return fmt.Errorf("delay Work Item: %w", err)
	}
	return nil
}

func (worker *Worker) renewLease(ctx context.Context, guard *leaseGuard, done chan<- struct{}, cancelAction context.CancelCauseFunc) {
	defer close(done)
	ticker := time.NewTicker(worker.config.LeaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			lease, ok := guard.lease()
			if !ok {
				return
			}
			renewContext, cancel := context.WithTimeout(ctx, worker.config.LeaseRenewInterval)
			renewed, err := worker.queue.Renew(renewContext, scheduling.LeaseRenewalRequest{
				Lease:    lease,
				Duration: worker.config.ReservePolicy.LeaseDuration,
			})
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					guard.markLost(err)
					cancelAction(errors.Join(ErrLeaseLost, err))
					worker.logger.Warn("Worker action lease renewal failed", "domain", worker.config.Domain, "job_id", lease.JobID, "error", err)
				}
				return
			}
			if err := guard.update(renewed); err != nil {
				guard.markLost(err)
				cancelAction(errors.Join(ErrLeaseLost, err))
				worker.logger.Error("Worker received an invalid renewed action lease", "domain", worker.config.Domain, "job_id", lease.JobID, "error", err)
				return
			}
		}
	}
}

func (worker *Worker) wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type leaseGuard struct {
	mu          sync.RWMutex
	reservation scheduling.Reservation
	lost        bool
	lossCause   error
}

func newLeaseGuard(reservation scheduling.Reservation) *leaseGuard {
	return &leaseGuard{reservation: reservation}
}

func (guard *leaseGuard) snapshot() (scheduling.Reservation, bool) {
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	if guard.lost {
		return scheduling.Reservation{}, false
	}
	return guard.reservation, true
}

func (guard *leaseGuard) lease() (scheduling.ActionLease, bool) {
	reservation, ok := guard.snapshot()
	return reservation.Lease, ok
}

func (guard *leaseGuard) update(renewed scheduling.ActionLease) error {
	if err := renewed.Validate(); err != nil {
		return err
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	current := guard.reservation.Lease
	if renewed.Domain != current.Domain || renewed.JobID != current.JobID || renewed.OutboxID != current.OutboxID ||
		renewed.JobVersion != current.JobVersion || renewed.Token != current.Token {
		return fmt.Errorf("renewed action lease identity changed")
	}
	guard.reservation.Lease = renewed
	return nil
}

func (guard *leaseGuard) markLost(cause error) {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	guard.lost = true
	guard.lossCause = cause
}
