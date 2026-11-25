package worker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

// This is deliberately a one-Worker test. It exercises the process-local
// execution pools with one thousand distinct reservations and makes the fake
// upstream hold every Submit open until all calls have arrived. A passing test
// proves that the Worker itself is not capped at the small development default.
func TestWorkerCanSubmitOneThousandActionsOnOneProcess(t *testing.T) {
	const actionCount = 1000
	domain := "m2a:{img:000}"
	queue := newBulkQueue(actionCount, domain)
	entered := make(chan struct{}, actionCount)
	release := make(chan struct{})
	var active atomic.Int32
	var peak atomic.Int32

	engine := &fakeEngine{plan: validPlan(execution.PlanSubmit)}
	engine.submit = func(ctx context.Context, _ execution.Plan, _ provider.Executor, _ scheduling.RemotePermitStore) (execution.SubmitResult, error) {
		current := active.Add(1)
		for {
			previous := peak.Load()
			if current <= previous || peak.CompareAndSwap(previous, current) {
				break
			}
		}
		entered <- struct{}{}
		select {
		case <-release:
			active.Add(-1)
			return execution.SubmitResult{}, nil
		case <-ctx.Done():
			active.Add(-1)
			return execution.SubmitResult{}, ctx.Err()
		}
	}

	// Exercise the production defaults. Zero means the Worker does not apply a
	// process-local action-count limit; it is not a small hidden pool size.
	config := DefaultConfig(domain)
	config.ReservePollInterval = time.Millisecond
	config.ReservePolicy.LeaseDuration = time.Minute
	config.LeaseRenewInterval = 10 * time.Second
	config.ActionTimeout = 20 * time.Second
	config.RetryDelay = time.Millisecond

	worker, err := New(config, Dependencies{
		Queue:     queue,
		Permits:   &fakePermits{},
		Execution: engine,
		Providers: provider.ExecutorResolverFunc(func(context.Context, provider.ExecutionSnapshot) (provider.Executor, error) {
			return &providerfake.Executor{}, nil
		}),
		Clock: testkit.NewManualClock(workerNow),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- worker.Run(ctx) }()

	waitFor := func(condition func() bool, timeout time.Duration) bool {
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			if condition() {
				return true
			}
			select {
			case <-deadline.C:
				return false
			case <-ticker.C:
			}
		}
	}

	if !waitFor(func() bool { return len(entered) == actionCount }, 15*time.Second) {
		close(release)
		cancel()
		<-runDone
		t.Fatalf("one Worker only reached %d/%d simultaneous Submit calls", len(entered), actionCount)
	}
	if got := int(peak.Load()); got != actionCount {
		close(release)
		cancel()
		<-runDone
		t.Fatalf("one Worker peak Submit concurrency = %d, want %d", got, actionCount)
	}

	close(release)
	if !waitFor(func() bool { return queue.ackCount() == actionCount }, 15*time.Second) {
		cancel()
		<-runDone
		t.Fatalf("one Worker acknowledged %d/%d completed actions", queue.ackCount(), actionCount)
	}
	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Worker.Run() error = %v", err)
	}
}

type bulkQueue struct {
	mu           sync.Mutex
	reservations []scheduling.Reservation
	next         int
	acks         int
}

func newBulkQueue(count int, domain string) *bulkQueue {
	queue := &bulkQueue{reservations: make([]scheduling.Reservation, count)}
	for index := range queue.reservations {
		outboxID := ulid.Make().String()
		jobID := ulid.Make().String()
		tenantID := ulid.Make().String()
		queue.reservations[index] = scheduling.Reservation{
			Item: scheduling.WorkItem{
				SchemaVersion: scheduling.WorkItemSchemaVersion,
				OutboxID:      outboxID,
				JobID:         jobID,
				JobVersion:    1,
				TenantID:      tenantID,
				Action:        scheduling.ActionExecute,
				Priority:      1,
				AvailableAt:   workerNow,
			},
			Lease: scheduling.ActionLease{
				Domain:     domain,
				JobID:      jobID,
				OutboxID:   outboxID,
				JobVersion: 1,
				Token:      "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
				ExpiresAt:  workerNow.Add(time.Minute),
			},
			ReservedAt: workerNow,
		}
	}
	return queue
}

func (queue *bulkQueue) Reserve(context.Context, scheduling.ReservationRequest) (scheduling.Reservation, bool, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.next >= len(queue.reservations) {
		return scheduling.Reservation{}, false, nil
	}
	reservation := queue.reservations[queue.next]
	queue.next++
	return reservation, true, nil
}

func (queue *bulkQueue) Renew(_ context.Context, request scheduling.LeaseRenewalRequest) (scheduling.ActionLease, error) {
	return request.Lease, nil
}

func (queue *bulkQueue) Acknowledge(context.Context, scheduling.Reservation) (scheduling.AcknowledgementCode, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.acks++
	return scheduling.AcknowledgementConsumed, nil
}

func (queue *bulkQueue) Delay(context.Context, scheduling.DelayRequest) (scheduling.DelayCode, error) {
	return scheduling.DelayScheduled, nil
}

func (queue *bulkQueue) ackCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return queue.acks
}
