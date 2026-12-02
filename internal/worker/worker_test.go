package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestRunOnceConsumedAcknowledges(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	worker := newTestWorker(t, queue, engine, clock, nil)

	found, err := worker.RunOnce(context.Background())
	if err != nil || !found {
		t.Fatalf("RunOnce() = found:%t err:%v", found, err)
	}
	if queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceTransferUsesDurableEngineWithoutResolvingProvider(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanTransfer)
	plan.Job.Status = job.StatusStoringArtifacts
	plan.Attempt.Status = attempt.StatusCompletionPending
	engine := &fakeEngine{plan: plan}
	worker := newTestWorker(t, queue, engine, clock, provider.UnavailableResolver{})

	found, err := worker.RunOnce(context.Background())
	if err != nil || !found {
		t.Fatalf("RunOnce() = found:%t err:%v", found, err)
	}
	if engine.transferCalls != 1 || engine.submitCalls != 0 || engine.pollCalls != 0 {
		t.Fatalf("execution calls = transfer:%d submit:%d poll:%d", engine.transferCalls, engine.submitCalls, engine.pollCalls)
	}
	if queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestActionPoolSaturationDelaysWithoutCallingAction(t *testing.T) {
	tests := []struct {
		name   string
		action execution.PlanAction
		pool   func(*Worker) chan struct{}
		calls  func(ExecutionEngine, *fakeEngine) int
	}{
		{name: "submit", action: execution.PlanSubmit, pool: func(worker *Worker) chan struct{} { return worker.submitSlots }, calls: func(_ ExecutionEngine, engine *fakeEngine) int { return engine.submitCalls }},
		{name: "poll", action: execution.PlanPoll, pool: func(worker *Worker) chan struct{} { return worker.pollCancelSlots }, calls: func(_ ExecutionEngine, engine *fakeEngine) int { return engine.pollCalls }},
		{name: "cancel", action: execution.PlanCancel, pool: func(worker *Worker) chan struct{} { return worker.pollCancelSlots }, calls: func(_ ExecutionEngine, engine *fakeEngine) int { return engine.cancelCalls }},
		{name: "transfer", action: execution.PlanTransfer, pool: func(worker *Worker) chan struct{} { return worker.artifactTransferSlots }, calls: func(_ ExecutionEngine, engine *fakeEngine) int { return engine.transferCalls }},
		{name: "reconcile", action: execution.PlanReconcile, pool: func(worker *Worker) chan struct{} { return worker.reconciliationSlots }, calls: func(executionEngine ExecutionEngine, _ *fakeEngine) int {
			return executionEngine.(*fakeReconciliationEngine).reconcileCalls
		}},
		{name: "finalize", action: execution.PlanFinalize, pool: func(worker *Worker) chan struct{} { return worker.finalizationSlots }, calls: func(executionEngine ExecutionEngine, _ *fakeEngine) int {
			return executionEngine.(*fakeFinalizationEngine).finalizeCalls
		}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			clock := testkit.NewManualClock(workerNow)
			queue := newQueue(validReservation())
			base := &fakeEngine{plan: validPlan(test.action)}
			var engine ExecutionEngine = base
			switch test.action {
			case execution.PlanReconcile:
				engine = &fakeReconciliationEngine{fakeEngine: base}
			case execution.PlanFinalize:
				engine = &fakeFinalizationEngine{fakeEngine: base}
			}
			worker := newTestWorker(t, queue, engine, clock, provider.UnavailableResolver{})
			if !tryAcquireSlot(test.pool(worker)) {
				t.Fatal("failed to occupy action pool")
			}
			started := time.Now()
			found, err := worker.RunOnce(context.Background())
			if err != nil || !found {
				t.Fatalf("RunOnce() = found:%t err:%v", found, err)
			}
			if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
				t.Fatalf("pool saturation blocked for %s", elapsed)
			}
			if got := test.calls(engine, base); got != 0 {
				t.Fatalf("action calls = %d, want 0 while pool is full", got)
			}
			if queue.ackCount() != 0 || queue.delayCount() != 1 {
				t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
			}
			releaseSlot(test.pool(worker))
		})
	}
}

func TestTotalActionPoolSaturationDelaysBeforePlanning(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanSubmit)}
	worker := newTestWorker(t, queue, engine, clock, provider.UnavailableResolver{})
	if !tryAcquireSlot(worker.actionSlots) {
		t.Fatal("failed to occupy total action pool")
	}
	started := time.Now()
	found, err := worker.RunOnce(context.Background())
	if err != nil || !found {
		t.Fatalf("RunOnce() = found:%t err:%v", found, err)
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("total pool saturation blocked for %s", elapsed)
	}
	if engine.prepareCalls != 0 {
		t.Fatalf("execution Prepare calls = %d, want 0 while total pool is full", engine.prepareCalls)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 1 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
	releaseSlot(worker.actionSlots)
}

func TestCanceledReservationDoesNotAcknowledgeOrDelay(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	worker := newTestWorker(t, queue, engine, clock, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := worker.processReservation(ctx, validReservation())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("processReservation() error = %v, want context cancellation", err)
	}
	if engine.prepareCalls != 0 || queue.ackCount() != 0 || queue.delayCount() != 0 {
		t.Fatalf("canceled reservation performed work: prepare:%d ack:%d delay:%d", engine.prepareCalls, queue.ackCount(), queue.delayCount())
	}
	if len(worker.actionSlots) != 0 || len(worker.submitSlots) != 0 {
		t.Fatalf("canceled reservation leaked local slots: action:%d submit:%d", len(worker.actionSlots), len(worker.submitSlots))
	}
}

func TestTotalActionPoolBoundsConcurrentActions(t *testing.T) {
	const actionCount = 6
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{}
	var active, maximumActive int32
	started := make(chan struct{}, actionCount)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	engine.prepare = func(context.Context, scheduling.WorkItem) (execution.Plan, error) {
		current := atomic.AddInt32(&active, 1)
		for {
			maximum := atomic.LoadInt32(&maximumActive)
			if current <= maximum || atomic.CompareAndSwapInt32(&maximumActive, maximum, current) {
				break
			}
		}
		started <- struct{}{}
		<-release
		atomic.AddInt32(&active, -1)
		return validPlan(execution.PlanConsumed), nil
	}
	config := testWorkerConfig()
	config.Concurrency = 2
	config.InputPreparationConcurrency = 1
	config.SubmitConcurrency = 2
	config.PollCancelConcurrency = 2
	config.ArtifactTransferConcurrency = 2
	config.ReconciliationConcurrency = 2
	config.FinalizationConcurrency = 2
	config.ReservePolicy.LeaseDuration = 5 * time.Second
	config.LeaseRenewInterval = time.Second
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		return &providerfake.Executor{}, nil
	})
	worker, err := New(config, Dependencies{
		Queue:     queue,
		Permits:   &fakePermits{},
		Execution: engine,
		Providers: resolver,
		Clock:     clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	done := make(chan error, actionCount)
	for index := 0; index < actionCount; index++ {
		go func() { done <- worker.processReservation(context.Background(), validReservation()) }()
	}
	for index := 0; index < config.Concurrency; index++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			// The explicit delay check below reports a useful failure while the
			// deferred close still releases any blocked fake actions.
			releaseAll()
			t.Fatal("total action pool did not start its bounded actions")
		}
	}
	deadline := time.NewTimer(time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for queue.delayCount() < actionCount-config.Concurrency {
		select {
		case <-deadline.C:
			releaseAll()
			t.Fatalf("total action pool did not delay saturated work: delays=%d", queue.delayCount())
		case <-ticker.C:
		}
	}
	releaseAll()
	for index := 0; index < actionCount; index++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("processReservation() error = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("bounded actions did not finish")
		}
	}
	if maximum := atomic.LoadInt32(&maximumActive); maximum > int32(config.Concurrency) {
		t.Fatalf("maximum concurrent actions = %d, want <= %d", maximum, config.Concurrency)
	}
	if queue.ackCount() != config.Concurrency || queue.delayCount() != actionCount-config.Concurrency {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestDefaultPoolsAllowPollingAlongsideSubmit(t *testing.T) {
	config := DefaultConfig("m2a:{img:000}")
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	engine.prepare = func(_ context.Context, item scheduling.WorkItem) (execution.Plan, error) {
		if item.JobVersion == 2 {
			plan := validPlan(execution.PlanPoll)
			plan.Job.Status = job.StatusRunning
			plan.Attempt.RemoteOperationID = "remote-task-1"
			return plan, nil
		}
		return validPlan(execution.PlanSubmit), nil
	}
	engine.submit = func(ctx context.Context, _ execution.Plan, _ provider.Executor, _ scheduling.RemotePermitStore) (execution.SubmitResult, error) {
		started <- struct{}{}
		select {
		case <-release:
			return execution.SubmitResult{}, nil
		case <-ctx.Done():
			return execution.SubmitResult{}, ctx.Err()
		}
	}
	runtime, err := New(config, Dependencies{
		Queue: queue, Permits: &fakePermits{}, Execution: engine, Clock: clock,
		Providers: provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
			return &providerfake.Executor{}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runtime.processReservation(ctx, validReservation()) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("default Submit action did not start")
	}
	// A long-running Submit must not prevent a separate Poll action from
	// progressing when the default action pools have no count ceiling.
	poll := validReservation()
	poll.Item.JobVersion = 2
	if err := runtime.processReservation(ctx, poll); err != nil {
		t.Fatal(err)
	}
	engine.mu.Lock()
	polls, submits := engine.pollCalls, engine.submitCalls
	engine.mu.Unlock()
	if polls != 1 || submits != 1 || queue.delayCount() != 0 {
		t.Fatalf("default pools submits=%d polls=%d delayed=%d", submits, polls, queue.delayCount())
	}
	releaseAll()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestActionPoolSlotIsReleasedForNextAction(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanSubmit)}
	submitStarted := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	engine.submit = func(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.SubmitResult, error) {
		startedOnce.Do(func() { close(submitStarted) })
		<-release
		return execution.SubmitResult{}, nil
	}
	config := testWorkerConfig()
	config.Concurrency = 2
	config.SubmitConcurrency = 1
	config.ReservePolicy.LeaseDuration = 5 * time.Second
	config.LeaseRenewInterval = time.Second
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		return &providerfake.Executor{}, nil
	})
	worker, err := New(config, Dependencies{
		Queue:     queue,
		Permits:   &fakePermits{},
		Execution: engine,
		Providers: resolver,
		Clock:     clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	firstDone := make(chan error, 1)
	go func() { firstDone <- worker.processReservation(context.Background(), validReservation()) }()
	select {
	case <-submitStarted:
	case <-time.After(time.Second):
		t.Fatal("first Submit did not start")
	}
	if err := worker.processReservation(context.Background(), validReservation()); err != nil {
		t.Fatalf("saturated Submit processReservation() error = %v", err)
	}
	if engine.submitCalls != 1 || queue.delayCount() != 1 {
		t.Fatalf("saturated Submit calls = %d, delays = %d; want one call and one delay", engine.submitCalls, queue.delayCount())
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Submit processReservation() error = %v", err)
	}
	if err := worker.processReservation(context.Background(), validReservation()); err != nil {
		t.Fatalf("next Submit processReservation() error = %v", err)
	}
	if engine.submitCalls != 2 || queue.ackCount() != 2 || queue.delayCount() != 1 {
		t.Fatalf("released Submit calls = %d ack:%d delay:%d; want two calls, two acks, one delay", engine.submitCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOncePrepareInputsUsesDedicatedEngineAndAcknowledges(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	executionEngine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	preparation := &fakeInputPreparationEngine{}
	worker := newTestWorkerWithPreparation(t, queue, executionEngine, preparation, clock)

	found, err := worker.RunOnce(context.Background())
	if err != nil || !found {
		t.Fatalf("RunOnce() = found:%t err:%v", found, err)
	}
	if preparation.calls != 1 {
		t.Fatalf("preparation calls = %d, want 1", preparation.calls)
	}
	if executionEngine.prepareCalls != 0 {
		t.Fatalf("execution Prepare calls = %d, want 0", executionEngine.prepareCalls)
	}
	if queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestRunOncePrepareInputsUsesIndependentTimeout(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	var remaining time.Duration
	preparation := &fakeInputPreparationEngine{
		prepare: func(ctx context.Context, _ scheduling.Reservation) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("Input preparation context has no deadline")
			}
			remaining = time.Until(deadline)
			return nil
		},
	}
	config := testWorkerConfig()
	config.ActionTimeout = 20 * time.Millisecond
	config.InputPreparationTimeout = 5 * time.Second
	worker, err := New(config, Dependencies{
		Queue:            queue,
		Permits:          &fakePermits{},
		Execution:        &fakeEngine{},
		InputPreparation: preparation,
		Providers:        provider.UnavailableResolver{},
		Clock:            clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if remaining < 4*time.Second {
		t.Fatalf("Input preparation deadline remaining = %s, want independent 5s timeout", remaining)
	}
	if queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestInputPreparationLimitDelaysExcessWithoutBlockingExecution(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	preparation := &fakeInputPreparationEngine{
		prepare: func(context.Context, scheduling.Reservation) error {
			startedOnce.Do(func() { close(started) })
			<-release
			return nil
		},
	}
	executionEngine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	config := testWorkerConfig()
	config.Concurrency = 2
	config.InputPreparationConcurrency = 1
	worker, err := New(config, Dependencies{
		Queue:            queue,
		Permits:          &fakePermits{},
		Execution:        executionEngine,
		InputPreparation: preparation,
		Providers:        provider.UnavailableResolver{},
		Clock:            clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	input := validReservation()
	input.Item.Action = scheduling.ActionPrepareInputs
	firstDone := make(chan error, 1)
	go func() { firstDone <- worker.processReservation(context.Background(), input) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first Input preparation did not start")
	}

	secondDone := make(chan error, 1)
	go func() { secondDone <- worker.processReservation(context.Background(), input) }()
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("excess Input preparation error = %v", err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("excess Input preparation waited while the local slot was full")
	}

	if err := worker.processReservation(context.Background(), validReservation()); err != nil {
		close(release)
		t.Fatalf("execution action error = %v", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Input preparation error = %v", err)
	}
	if preparation.callCount() != 1 || executionEngine.prepareCalls != 1 || queue.delayCount() != 1 || queue.ackCount() != 2 {
		t.Fatalf("Input calls=%d execution calls=%d delays=%d acknowledgements=%d", preparation.callCount(), executionEngine.prepareCalls, queue.delayCount(), queue.ackCount())
	}
}

func TestWorkerConfigRejectsInputPreparationLimitAboveTotalConcurrency(t *testing.T) {
	config := DefaultConfig("m2a:{img:000}")
	config.Concurrency = 1
	config.InputPreparationConcurrency = 2
	if err := config.Validate(); err == nil {
		t.Fatal("Validate() accepted Input preparation concurrency above the total Worker bound")
	}
}

func TestWorkerConfigRejectsActionPoolLimitAboveTotalConcurrency(t *testing.T) {
	setters := []struct {
		name string
		set  func(*Config)
	}{
		{name: "submit", set: func(config *Config) { config.SubmitConcurrency = 3 }},
		{name: "poll-cancel", set: func(config *Config) { config.PollCancelConcurrency = 3 }},
		{name: "artifact-transfer", set: func(config *Config) { config.ArtifactTransferConcurrency = 3 }},
		{name: "reconciliation", set: func(config *Config) { config.ReconciliationConcurrency = 3 }},
		{name: "finalization", set: func(config *Config) { config.FinalizationConcurrency = 3 }},
	}
	for _, setter := range setters {
		setter := setter
		t.Run(setter.name, func(t *testing.T) {
			config := DefaultConfig("m2a:{img:000}")
			config.Concurrency = 2
			config.InputPreparationConcurrency = 1
			config.SubmitConcurrency = 1
			config.PollCancelConcurrency = 1
			config.ArtifactTransferConcurrency = 1
			config.ReconciliationConcurrency = 1
			config.FinalizationConcurrency = 1
			setter.set(&config)
			if err := config.Validate(); err == nil {
				t.Fatal("Validate() accepted action pool above total Worker bound")
			}
		})
	}
}

func TestRunOncePrepareInputsErrorDelays(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	executionEngine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	preparation := &fakeInputPreparationEngine{err: errors.New("source temporarily unavailable")}
	worker := newTestWorkerWithPreparation(t, queue, executionEngine, preparation, clock)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if preparation.calls != 1 || executionEngine.prepareCalls != 0 {
		t.Fatalf("preparation:%d execution Prepare:%d", preparation.calls, executionEngine.prepareCalls)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 1 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestRunOncePrepareInputsHonorsDurableRetrySchedule(t *testing.T) {
	for _, test := range []struct {
		name    string
		retryAt time.Time
		wantAt  time.Time
	}{
		{name: "future due time", retryAt: workerNow.Add(37 * time.Second), wantAt: workerNow.Add(37 * time.Second)},
		{name: "pending unknown schedule", wantAt: workerNow.Add(20 * time.Millisecond)},
		{name: "past due time", retryAt: workerNow.Add(-time.Second), wantAt: workerNow.Add(20 * time.Millisecond)},
		{name: "minimum queue delay", retryAt: workerNow.Add(time.Millisecond), wantAt: workerNow.Add(20 * time.Millisecond)},
	} {
		t.Run(test.name, func(t *testing.T) {
			clock := testkit.NewManualClock(workerNow)
			reservation := validReservation()
			reservation.Item.Action = scheduling.ActionPrepareInputs
			queue := newQueue(reservation)
			engine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
			preparation := &fakeInputPreparationEngine{err: fmt.Errorf("claim Input preparation: %w", &inputprep.RetryError{RetryAt: test.retryAt, Cause: inputprep.ErrMoreWork})}
			worker := newTestWorkerWithPreparation(t, queue, engine, preparation, clock)
			if _, err := worker.RunOnce(context.Background()); err != nil {
				t.Fatalf("RunOnce() = %v", err)
			}
			if queue.ackCount() != 0 || queue.delayCount() != 1 || !queue.lastDelay().Equal(test.wantAt) || preparation.calls != 1 || engine.prepareCalls != 0 {
				t.Fatalf("ack=%d delays=%d at=%s want=%s preparation=%d execution=%d", queue.ackCount(), queue.delayCount(), queue.lastDelay(), test.wantAt, preparation.calls, engine.prepareCalls)
			}
		})
	}
}

func TestRunOncePreparationRetryDoesNotExposeSourceOrAcknowledge(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	retryAt := workerNow.Add(3 * time.Second)
	cause := errors.Join(execution.ErrStateConflict, errors.New("download https://cdn.example/image?signature=private-source-secret"))
	preparation := &fakeInputPreparationEngine{err: &inputprep.RetryError{RetryAt: retryAt, Cause: cause}}
	worker := newTestWorkerWithPreparation(t, queue, &fakeEngine{}, preparation, clock)
	var output bytes.Buffer
	worker.logger = slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() = %v", err)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 1 || !queue.lastDelay().Equal(retryAt) {
		t.Fatalf("ack=%d delays=%d at=%s", queue.ackCount(), queue.delayCount(), queue.lastDelay())
	}
	if log := output.String(); strings.Contains(log, "private-source-secret") || strings.Contains(log, "cdn.example") || !strings.Contains(log, "retry_at=") {
		t.Fatalf("unsafe or missing retry log: %s", log)
	}
}

func TestRunOncePrepareInputsWithoutEngineDelays(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	executionEngine := &fakeEngine{plan: validPlan(execution.PlanConsumed)}
	worker := newTestWorker(t, queue, executionEngine, clock, nil)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if executionEngine.prepareCalls != 0 || queue.ackCount() != 0 || queue.delayCount() != 1 {
		t.Fatalf("execution Prepare:%d ack:%d delay:%d", executionEngine.prepareCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOncePrepareInputsLeaseLossPreventsFinish(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	queue.renewErr = errors.New("redis unavailable")
	started := make(chan struct{})
	release := make(chan struct{})
	preparation := &fakeInputPreparationEngine{
		prepare: func(context.Context, scheduling.Reservation) error {
			close(started)
			<-release
			return nil
		},
	}
	config := testWorkerConfig()
	config.LeaseRenewInterval = 5 * time.Millisecond
	worker, err := New(config, Dependencies{
		Queue:            queue,
		Permits:          &fakePermits{},
		Execution:        &fakeEngine{},
		InputPreparation: preparation,
		Providers:        provider.UnavailableResolver{},
		Clock:            clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result := make(chan error, 1)
	go func() {
		_, runErr := worker.RunOnce(context.Background())
		result <- runErr
	}()
	<-started
	select {
	case <-queue.renewed:
	case <-time.After(time.Second):
		t.Fatal("worker did not attempt lease renewal")
	}
	close(release)
	if err := <-result; !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("RunOnce() error = %v, want lease loss", err)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 0 {
		t.Fatalf("lease loss finished work: ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestLeaseLossCancelsInFlightInputPreparation(t *testing.T) {
	reservation := validReservation()
	reservation.Item.Action = scheduling.ActionPrepareInputs
	queue := newQueue(reservation)
	renewErr := errors.New("redis unavailable")
	queue.renewErr = renewErr
	canceled := make(chan error, 1)
	preparation := &fakeInputPreparationEngine{prepare: func(ctx context.Context, _ scheduling.Reservation) error {
		<-ctx.Done()
		canceled <- context.Cause(ctx)
		return ctx.Err()
	}}
	config := testWorkerConfig()
	config.LeaseRenewInterval = 5 * time.Millisecond
	worker, err := New(config, Dependencies{
		Queue: queue, Permits: &fakePermits{}, Execution: &fakeEngine{}, InputPreparation: preparation,
		Providers: provider.UnavailableResolver{}, Clock: testkit.NewManualClock(workerNow),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := worker.RunOnce(ctx); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("RunOnce() error = %v, want lease loss", err)
	}
	select {
	case cause := <-canceled:
		if !errors.Is(cause, ErrLeaseLost) || !errors.Is(cause, renewErr) {
			t.Fatalf("action cancellation cause = %v, want lease loss and renewal cause", cause)
		}
	default:
		t.Fatal("input preparation returned without observing lease cancellation")
	}
	if queue.ackCount() != 0 || queue.delayCount() != 0 {
		t.Fatalf("lease loss finished work: ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
	if len(worker.actionSlots) != 0 || len(worker.inputPreparationSlots) != 0 {
		t.Fatal("canceled action leaked concurrency slots")
	}
}

func TestRunOnceWaitDelaysUntilNextAction(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanWait)
	plan.Attempt.NextActionAt = workerNow.Add(5 * time.Second)
	engine := &fakeEngine{plan: plan}
	worker := newTestWorker(t, queue, engine, clock, nil)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if queue.delayCount() != 1 || !queue.lastDelay().Equal(plan.Attempt.NextActionAt) {
		t.Fatalf("delay calls = %d at %s, want %s", queue.delayCount(), queue.lastDelay(), plan.Attempt.NextActionAt)
	}
}

func TestRunOncePrepareCooldownDelaysUntilExactRetryDeadline(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	retryAt := workerNow.Add(37*time.Second + 123*time.Millisecond)
	engine := &fakeEngine{prepareErr: fmt.Errorf("capture provider health: %w", execution.NewRouteCooldownError(retryAt))}
	worker := newTestWorker(t, queue, engine, clock, nil)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 1 || !queue.lastDelay().Equal(retryAt) {
		t.Fatalf("finish calls = ack:%d delay:%d at %s, want one delay at %s", queue.ackCount(), queue.delayCount(), queue.lastDelay(), retryAt)
	}
}

func TestRunOnceAcknowledgesParkedProviderReview(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanWait)
	plan.Job.Status = job.StatusReviewRequired
	plan.Attempt.Status = attempt.StatusReviewRequired
	plan.Attempt.NextActionAt = time.Time{}
	worker := newTestWorker(t, queue, &fakeEngine{plan: plan}, clock, nil)

	found, err := worker.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if !found || queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("parked review queue effects: found=%v ack=%d delay=%d", found, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOncePermitCapacityDelaysWithoutProviderCall(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanSubmit), submitErr: scheduling.ErrRemotePermitCapacity}
	resolverCalls := 0
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		resolverCalls++
		return &providerfake.Executor{}, nil
	})
	worker := newTestWorker(t, queue, engine, clock, resolver)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if resolverCalls != 1 || engine.submitCalls != 1 || queue.delayCount() != 1 || queue.ackCount() != 0 {
		t.Fatalf("resolver:%d submit:%d ack:%d delay:%d", resolverCalls, engine.submitCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceStateConflictAcknowledgesStaleProjection(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	engine := &fakeEngine{plan: validPlan(execution.PlanSubmit), submitErr: execution.ErrStateConflict}
	worker := newTestWorker(t, queue, engine, clock, nil)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceCancelCallsProviderAndAcknowledges(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanCancel)
	plan.Job.Status = job.StatusCancelRequested
	plan.Job.CancelRequested = true
	plan.Attempt.Status = attempt.StatusCancelRequested
	plan.Attempt.RemoteOperationID = "remote-task-1"
	engine := &fakeEngine{plan: plan}
	resolverCalls := 0
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		resolverCalls++
		return &providerfake.Executor{}, nil
	})
	worker := newTestWorker(t, queue, engine, clock, resolver)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if resolverCalls != 1 || engine.cancelCalls != 1 || queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("resolver:%d cancel:%d ack:%d delay:%d", resolverCalls, engine.cancelCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceReconcileCallsOptionalEngineAndAcknowledges(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanReconcile)
	plan.Job.Status = job.StatusReconciling
	plan.Attempt.Status = attempt.StatusAmbiguous
	plan.Attempt.RemoteOperationID = "remote-task-1"
	base := &fakeEngine{plan: plan}
	engine := &fakeReconciliationEngine{fakeEngine: base}
	resolverCalls := 0
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		resolverCalls++
		return &providerfake.Executor{}, nil
	})
	worker := newTestWorker(t, queue, engine, clock, resolver)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if resolverCalls != 1 || engine.reconcileCalls != 1 || base.submitCalls != 0 || queue.ackCount() != 1 || queue.delayCount() != 0 {
		t.Fatalf("resolver:%d reconcile:%d submit:%d ack:%d delay:%d", resolverCalls, engine.reconcileCalls, base.submitCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceReconcileWithLegacyEngineRemainsVisible(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	plan := validPlan(execution.PlanReconcile)
	plan.Job.Status = job.StatusReconciling
	plan.Attempt.Status = attempt.StatusAmbiguous
	engine := &fakeEngine{plan: plan}
	resolverCalls := 0
	resolver := provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
		resolverCalls++
		return &providerfake.Executor{}, nil
	})
	worker := newTestWorker(t, queue, engine, clock, resolver)

	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if resolverCalls != 0 || queue.ackCount() != 0 || queue.delayCount() != 1 {
		t.Fatalf("resolver:%d ack:%d delay:%d", resolverCalls, queue.ackCount(), queue.delayCount())
	}
}

func TestRunOnceResolvesProviderWithExplicitPlanPurpose(t *testing.T) {
	tests := []struct {
		name    string
		action  execution.PlanAction
		purpose provider.ResolutionPurpose
		prepare func(execution.Plan) execution.Plan
	}{
		{name: "submit", action: execution.PlanSubmit, purpose: provider.ResolutionSubmit},
		{name: "poll", action: execution.PlanPoll, purpose: provider.ResolutionPoll, prepare: func(plan execution.Plan) execution.Plan {
			plan.Job.Status = job.StatusProviderPending
			plan.Attempt.Status = attempt.StatusAccepted
			plan.Attempt.RemoteOperationID = "remote-task-1"
			return plan
		}},
		{name: "cancel", action: execution.PlanCancel, purpose: provider.ResolutionCancel, prepare: func(plan execution.Plan) execution.Plan {
			plan.Job.Status = job.StatusCancelRequested
			plan.Job.CancelRequested = true
			plan.Attempt.Status = attempt.StatusCancelRequested
			plan.Attempt.RemoteOperationID = "remote-task-1"
			return plan
		}},
		{name: "reconcile", action: execution.PlanReconcile, purpose: provider.ResolutionReconcile, prepare: func(plan execution.Plan) execution.Plan {
			plan.Job.Status = job.StatusReconciling
			plan.Attempt.Status = attempt.StatusAmbiguous
			return plan
		}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			clock := testkit.NewManualClock(workerNow)
			queue := newQueue(validReservation())
			plan := validPlan(test.action)
			if test.prepare != nil {
				plan = test.prepare(plan)
			}
			base := &fakeEngine{plan: plan}
			var engine ExecutionEngine = base
			if test.action == execution.PlanReconcile {
				engine = &fakeReconciliationEngine{fakeEngine: base}
			}
			var received provider.ResolutionRequest
			resolver := provider.PurposeAwareExecutorResolverFunc(func(_ context.Context, request provider.ResolutionRequest) (provider.Executor, error) {
				received = request
				return &providerfake.Executor{}, nil
			})
			worker := newTestWorker(t, queue, engine, clock, resolver)

			if _, err := worker.RunOnce(context.Background()); err != nil {
				t.Fatalf("RunOnce() error = %v", err)
			}
			if received.Purpose != test.purpose {
				t.Fatalf("resolution purpose = %q, want %q", received.Purpose, test.purpose)
			}
			if received.Execution.AttemptID != plan.Attempt.ID {
				t.Fatalf("resolved Attempt = %q, want %q", received.Execution.AttemptID, plan.Attempt.ID)
			}
			if queue.ackCount() != 1 || queue.delayCount() != 0 {
				t.Fatalf("finish calls = ack:%d delay:%d", queue.ackCount(), queue.delayCount())
			}
		})
	}
}

func TestLeaseLossPreventsAcknowledgementAndDelay(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(validReservation())
	queue.renewErr = errors.New("redis unavailable")
	started := make(chan struct{})
	release := make(chan struct{})
	engine := &fakeEngine{
		plan: validPlan(execution.PlanConsumed),
		prepare: func(context.Context, scheduling.WorkItem) (execution.Plan, error) {
			close(started)
			<-release
			return validPlan(execution.PlanConsumed), nil
		},
	}
	config := testWorkerConfig()
	config.LeaseRenewInterval = 5 * time.Millisecond
	worker, err := New(config, Dependencies{
		Queue:     queue,
		Permits:   &fakePermits{},
		Execution: engine,
		Providers: provider.UnavailableResolver{},
		Clock:     clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result := make(chan error, 1)
	go func() {
		_, runErr := worker.RunOnce(context.Background())
		result <- runErr
	}()
	<-started
	select {
	case <-queue.renewed:
	case <-time.After(time.Second):
		t.Fatal("worker did not attempt lease renewal")
	}
	close(release)
	if err := <-result; !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("RunOnce() error = %v, want lease loss", err)
	}
	if queue.ackCount() != 0 || queue.delayCount() != 0 {
		t.Fatalf("lease loss finished work: ack:%d delay:%d", queue.ackCount(), queue.delayCount())
	}
}

func TestLeaseLossReleasesEveryWorkerActionPool(t *testing.T) {
	tests := []struct {
		name      string
		input     bool
		action    execution.PlanAction
		configure func(*execution.Plan)
		wrap      func(*fakeEngine) ExecutionEngine
	}{
		{
			name:  "prepare-inputs",
			input: true,
		},
		{name: "submit", action: execution.PlanSubmit},
		{
			name:   "poll",
			action: execution.PlanPoll,
			configure: func(plan *execution.Plan) {
				plan.Job.Status = job.StatusProviderPending
				plan.Attempt.Status = attempt.StatusAccepted
				plan.Attempt.RemoteOperationID = "remote-task-1"
			},
		},
		{
			name:   "cancel",
			action: execution.PlanCancel,
			configure: func(plan *execution.Plan) {
				plan.Job.Status = job.StatusCancelRequested
				plan.Job.CancelRequested = true
				plan.Attempt.Status = attempt.StatusCancelRequested
				plan.Attempt.RemoteOperationID = "remote-task-1"
			},
		},
		{
			name:   "transfer",
			action: execution.PlanTransfer,
			configure: func(plan *execution.Plan) {
				plan.Job.Status = job.StatusFinalizing
				plan.Attempt.Status = attempt.StatusCompletionPending
			},
		},
		{
			name:   "reconcile",
			action: execution.PlanReconcile,
			configure: func(plan *execution.Plan) {
				plan.Job.Status = job.StatusReconciling
				plan.Attempt.Status = attempt.StatusAmbiguous
				plan.Attempt.RemoteOperationID = "remote-task-1"
			},
			wrap: func(engine *fakeEngine) ExecutionEngine {
				return &fakeReconciliationEngine{fakeEngine: engine}
			},
		},
		{
			name:   "finalize",
			action: execution.PlanFinalize,
			configure: func(plan *execution.Plan) {
				plan.Job.Status = job.StatusFinalizing
				plan.Attempt.Status = attempt.StatusSucceeded
				plan.Attempt.TerminalAt = workerNow
			},
			wrap: func(engine *fakeEngine) ExecutionEngine {
				return &fakeFinalizationEngine{fakeEngine: engine}
			},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			clock := testkit.NewManualClock(workerNow)
			reservation := validReservation()
			engine := &fakeEngine{}
			var preparation InputPreparationEngine
			if test.input {
				reservation.Item.Action = scheduling.ActionPrepareInputs
				queue := newQueue(reservation)
				preparation = &fakeInputPreparationEngine{prepare: func(_ context.Context, _ scheduling.Reservation) error {
					<-queue.renewed
					return nil
				}}
				worker := newLeaseLossTestWorker(t, queue, engine, preparation, clock)
				assertLeaseLossReleasesPools(t, worker)
				return
			}

			queue := newQueue(reservation)
			queue.renewErr = errors.New("redis unavailable")
			plan := validPlan(test.action)
			if test.configure != nil {
				test.configure(&plan)
			}
			engine.plan = plan
			engine.prepare = func(ctx context.Context, _ scheduling.WorkItem) (execution.Plan, error) {
				select {
				case <-queue.renewed:
					return plan, nil
				case <-ctx.Done():
					return execution.Plan{}, ctx.Err()
				}
			}
			selected := ExecutionEngine(engine)
			if test.wrap != nil {
				selected = test.wrap(engine)
			}
			worker := newLeaseLossTestWorker(t, queue, selected, nil, clock)
			assertLeaseLossReleasesPools(t, worker)
		})
	}
}

func newLeaseLossTestWorker(t *testing.T, queue *fakeQueue, engine ExecutionEngine, preparation InputPreparationEngine, clock *testkit.ManualClock) *Worker {
	t.Helper()
	queue.renewErr = errors.New("redis unavailable")
	config := testWorkerConfig()
	config.LeaseRenewInterval = 5 * time.Millisecond
	worker, err := New(config, Dependencies{
		Queue:            queue,
		Permits:          &fakePermits{},
		Execution:        engine,
		InputPreparation: preparation,
		Providers: provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
			return &providerfake.Executor{}, nil
		}),
		Clock: clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return worker
}

func assertLeaseLossReleasesPools(t *testing.T, worker *Worker) {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := worker.RunOnce(context.Background())
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("RunOnce() error = %v, want lease loss", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunOnce() did not finish after lease loss")
	}
	if len(worker.actionSlots) != 0 || len(worker.inputPreparationSlots) != 0 || len(worker.submitSlots) != 0 || len(worker.pollCancelSlots) != 0 || len(worker.artifactTransferSlots) != 0 || len(worker.reconciliationSlots) != 0 || len(worker.finalizationSlots) != 0 {
		t.Fatalf("lease loss leaked worker slots: action:%d input:%d submit:%d poll:%d transfer:%d reconcile:%d finalize:%d", len(worker.actionSlots), len(worker.inputPreparationSlots), len(worker.submitSlots), len(worker.pollCancelSlots), len(worker.artifactTransferSlots), len(worker.reconciliationSlots), len(worker.finalizationSlots))
	}
	if workerQueue := worker.queue.(*fakeQueue); workerQueue.ackCount() != 0 || workerQueue.delayCount() != 0 {
		t.Fatalf("lease loss finished work: ack:%d delay:%d", workerQueue.ackCount(), workerQueue.delayCount())
	}
}

func TestRunOnceEmptyQueueReportsNoWork(t *testing.T) {
	clock := testkit.NewManualClock(workerNow)
	queue := newQueue(scheduling.Reservation{})
	queue.found = false
	worker := newTestWorker(t, queue, &fakeEngine{}, clock, nil)
	found, err := worker.RunOnce(context.Background())
	if err != nil || found {
		t.Fatalf("RunOnce() = found:%t err:%v", found, err)
	}
}

func newTestWorker(t *testing.T, queue *fakeQueue, engine ExecutionEngine, clock *testkit.ManualClock, resolver provider.ExecutorResolver) *Worker {
	return newTestWorkerWithPreparation(t, queue, engine, nil, clock, resolver)
}

func newTestWorkerWithPreparation(t *testing.T, queue *fakeQueue, engine ExecutionEngine, preparation InputPreparationEngine, clock *testkit.ManualClock, resolver ...provider.ExecutorResolver) *Worker {
	t.Helper()
	var selectedResolver provider.ExecutorResolver
	if len(resolver) > 0 {
		selectedResolver = resolver[0]
	}
	if selectedResolver == nil {
		selectedResolver = provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
			return &providerfake.Executor{}, nil
		})
	}
	worker, err := New(testWorkerConfig(), Dependencies{
		Queue:            queue,
		Permits:          &fakePermits{},
		Execution:        engine,
		InputPreparation: preparation,
		Providers:        selectedResolver,
		Clock:            clock,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return worker
}

func testWorkerConfig() Config {
	config := DefaultConfig("m2a:{img:000}")
	config.Concurrency = 1
	config.InputPreparationConcurrency = 1
	config.SubmitConcurrency = 1
	config.PollCancelConcurrency = 1
	config.ArtifactTransferConcurrency = 1
	config.ReconciliationConcurrency = 1
	config.FinalizationConcurrency = 1
	config.ReservePolicy.LeaseDuration = 100 * time.Millisecond
	config.LeaseRenewInterval = 30 * time.Millisecond
	config.ActionTimeout = time.Second
	config.RetryDelay = 20 * time.Millisecond
	return config
}

var workerNow = time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)

var workerIDs = [...]string{
	"01J6FH8K9M7N2Q4R6S8T0V1W3X",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Y",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	"01J6FH8K9M7N2Q4R6S8T0V1W30",
	"01J6FH8K9M7N2Q4R6S8T0V1W31",
	"01J6FH8K9M7N2Q4R6S8T0V1W32",
	"01J6FH8K9M7N2Q4R6S8T0V1W33",
	"01J6FH8K9M7N2Q4R6S8T0V1W34",
}

func validReservation() scheduling.Reservation {
	return scheduling.Reservation{
		Item: scheduling.WorkItem{
			SchemaVersion: scheduling.WorkItemSchemaVersion,
			OutboxID:      workerIDs[0],
			JobID:         workerIDs[1],
			JobVersion:    1,
			TenantID:      workerIDs[2],
			Action:        scheduling.ActionExecute,
			Priority:      1,
			AvailableAt:   workerNow,
		},
		Lease: scheduling.ActionLease{
			Domain:     "m2a:{img:000}",
			JobID:      workerIDs[1],
			OutboxID:   workerIDs[0],
			JobVersion: 1,
			Token:      "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
			ExpiresAt:  workerNow.Add(time.Minute),
		},
		ReservedAt: workerNow,
	}
}

func validPlan(action execution.PlanAction) execution.Plan {
	now := workerNow
	retentionHours := 0
	plan := execution.Plan{
		Action:   action,
		Priority: 1,
		Job: execution.JobSnapshot{
			ID:          workerIDs[1],
			TenantID:    workerIDs[2],
			ClientKeyID: workerIDs[3],

			PublicModelID:      workerIDs[4],
			ModelRevisionID:    workerIDs[5],
			SchedulingDomainID: "m2a:{img:000}",
			Request:            media.Request{RequestID: "req_worker", Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-v1", Prompt: "test", Output: media.OutputOptions{Count: 1}},
			Status:             job.StatusRunning,
			Version:            2,

			PartialOutputPolicy: media.PartialRequireAll,
			ExpectedOutputs:     1,
			CreatedAt:           now,
			UpdatedAt:           now,
		},
		Attempt: &execution.AttemptSnapshot{
			ID:                     workerIDs[6],
			JobID:                  workerIDs[1],
			Sequence:               1,
			Status:                 attempt.StatusCreated,
			Version:                1,
			ProviderIdempotencyKey: "m2a-attempt-" + workerIDs[6],
			NextActionAt:           now,
			CreatedAt:              now,
			UpdatedAt:              now,
			Route: execution.RouteSnapshot{
				Protocol:        "FAKE",
				ChannelID:       workerIDs[7],
				CredentialID:    workerIDs[0],
				UpstreamModelID: "fake-image-v1",
				AdapterRevision: "fake/v1",
				ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{
					ReferenceTransport: "AUTO", Delivery: "FORCE_URL", OutputFormat: "NONE",
					Storage: "LOCAL", UploadTimeoutSeconds: 30,
					OutputSaveMode: channelpolicy.SaveManaged, OutputRetentionHours: &retentionHours, ArtifactURLTTLSeconds: 900,
				}},

				MaxChannelRemoteOperations: 10,
			},
		},
	}
	if action == execution.PlanConsumed {
		plan.Attempt = nil
	}
	return plan
}

type fakeEngine struct {
	mu            sync.Mutex
	plan          execution.Plan
	prepareErr    error
	submitErr     error
	pollErr       error
	cancelErr     error
	transferErr   error
	prepare       func(context.Context, scheduling.WorkItem) (execution.Plan, error)
	submit        func(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.SubmitResult, error)
	prepareCalls  int
	submitCalls   int
	pollCalls     int
	cancelCalls   int
	transferCalls int
}

type fakeReconciliationEngine struct {
	*fakeEngine
	reconcileErr   error
	reconcileCalls int
}

type fakeFinalizationEngine struct {
	*fakeEngine
	finalizeErr   error
	finalizeCalls int
}

func (engine *fakeEngine) Finalize(context.Context, execution.Plan) (execution.FinalizeResult, error) {
	return execution.FinalizeResult{}, errors.New("unexpected finalization in test engine")
}

func (engine *fakeReconciliationEngine) Reconcile(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.ReconcileResult, error) {
	engine.mu.Lock()
	engine.reconcileCalls++
	engine.mu.Unlock()
	return execution.ReconcileResult{}, engine.reconcileErr
}

func (engine *fakeFinalizationEngine) Finalize(context.Context, execution.Plan) (execution.FinalizeResult, error) {
	engine.mu.Lock()
	engine.finalizeCalls++
	engine.mu.Unlock()
	return execution.FinalizeResult{}, engine.finalizeErr
}

func (engine *fakeEngine) Prepare(ctx context.Context, work scheduling.WorkItem) (execution.Plan, error) {
	engine.mu.Lock()
	engine.prepareCalls++
	engine.mu.Unlock()
	if engine.prepare != nil {
		return engine.prepare(ctx, work)
	}
	return engine.plan, engine.prepareErr
}

type fakeInputPreparationEngine struct {
	mu      sync.Mutex
	calls   int
	err     error
	prepare func(context.Context, scheduling.Reservation) error
}

func (engine *fakeInputPreparationEngine) PrepareInputs(ctx context.Context, reservation scheduling.Reservation) error {
	engine.mu.Lock()
	engine.calls++
	prepare := engine.prepare
	err := engine.err
	engine.mu.Unlock()
	if prepare != nil {
		return prepare(ctx, reservation)
	}
	return err
}

func (engine *fakeInputPreparationEngine) callCount() int {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.calls
}

func (engine *fakeEngine) Submit(ctx context.Context, plan execution.Plan, executor provider.Executor, permits scheduling.RemotePermitStore) (execution.SubmitResult, error) {
	engine.mu.Lock()
	engine.submitCalls++
	submit := engine.submit
	err := engine.submitErr
	engine.mu.Unlock()
	if submit != nil {
		return submit(ctx, plan, executor, permits)
	}
	return execution.SubmitResult{}, err
}

func (engine *fakeEngine) Poll(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.PollResult, error) {
	engine.mu.Lock()
	engine.pollCalls++
	engine.mu.Unlock()
	return execution.PollResult{}, engine.pollErr
}

func (engine *fakeEngine) Cancel(context.Context, execution.Plan, provider.Executor, scheduling.RemotePermitStore) (execution.CancelResult, error) {
	engine.mu.Lock()
	engine.cancelCalls++
	engine.mu.Unlock()
	return execution.CancelResult{}, engine.cancelErr
}

func (engine *fakeEngine) Transfer(context.Context, execution.Plan, scheduling.RemotePermitStore) (execution.CompletionProcessingResult, error) {
	engine.mu.Lock()
	engine.transferCalls++
	engine.mu.Unlock()
	return execution.CompletionProcessingResult{}, engine.transferErr
}

type fakePermits struct{}

func (fakePermits) AcquirePermits(context.Context, scheduling.PermitRequest) (scheduling.PermitAcquisition, error) {
	return scheduling.PermitAcquisition{Acquired: true}, nil
}

func (fakePermits) ReleasePermits(context.Context, scheduling.PermitRequest) error { return nil }

type fakeQueue struct {
	mu        sync.Mutex
	item      scheduling.Reservation
	found     bool
	acks      int
	delays    []time.Time
	renewErr  error
	renewed   chan struct{}
	leaseLost bool
}

func newQueue(reservation scheduling.Reservation) *fakeQueue {
	return &fakeQueue{item: reservation, found: true, renewed: make(chan struct{}, 1)}
}

func (queue *fakeQueue) Reserve(context.Context, scheduling.ReservationRequest) (scheduling.Reservation, bool, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if !queue.found {
		return scheduling.Reservation{}, false, nil
	}
	queue.found = false
	return queue.item, true, nil
}

func (queue *fakeQueue) Renew(ctx context.Context, request scheduling.LeaseRenewalRequest) (scheduling.ActionLease, error) {
	queue.mu.Lock()
	renewErr := queue.renewErr
	if renewErr != nil {
		queue.leaseLost = true
	}
	queue.mu.Unlock()
	select {
	case queue.renewed <- struct{}{}:
	default:
	}
	if renewErr != nil {
		return scheduling.ActionLease{}, renewErr
	}
	return request.Lease, nil
}

func (queue *fakeQueue) Acknowledge(context.Context, scheduling.Reservation) (scheduling.AcknowledgementCode, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.leaseLost {
		return "", scheduling.ErrActionLeaseLost
	}
	queue.acks++
	return scheduling.AcknowledgementConsumed, nil
}

func (queue *fakeQueue) Delay(_ context.Context, request scheduling.DelayRequest) (scheduling.DelayCode, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.leaseLost {
		return "", scheduling.ErrActionLeaseLost
	}
	queue.delays = append(queue.delays, request.AvailableAt)
	return scheduling.DelayScheduled, nil
}

func (queue *fakeQueue) ackCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return queue.acks
}

func (queue *fakeQueue) delayCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return len(queue.delays)
}

func (queue *fakeQueue) lastDelay() time.Time {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return queue.delays[len(queue.delays)-1]
}
