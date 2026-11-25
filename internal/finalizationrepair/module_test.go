package finalizationrepair

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/testkit"
)

var finalizationRepairTestNow = time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)

func TestRunOnceRepairsClaimedTask(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(finalizationRepairTestNow)
	candidate := finalizationRepairCandidate()
	repository := &finalizationRepairRepositoryStub{candidates: []Candidate{candidate}}
	repository.claim = func(_ context.Context, request ClaimRequest) ([]Task, error) {
		repository.mu.Lock()
		defer repository.mu.Unlock()
		if len(repository.enqueued) != 1 {
			return nil, errors.New("task was not enqueued before claim")
		}
		task := repository.enqueued[0]
		task.Status = TaskStatusRepairing
		task.LeaseOwner = request.Owner
		task.LeaseExpiresAt = finalizationRepairTestNow.Add(request.Lease)
		return []Task{task}, nil
	}
	repository.repair = func(_ context.Context, request RepairRequest) (RepairOutcome, error) {
		if request.Task.TenantID != candidate.TenantID || request.Task.JobVersion != candidate.JobVersion || request.Task.AttemptVersion != candidate.AttemptVersion {
			t.Errorf("Repair() task = %+v, want candidate versions and tenant", request.Task)
		}
		return RepairOutcomeCompleted, nil
	}
	module := newFinalizationRepairTestModule(t, repository, clock)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Discovered: 1, Enqueued: 1, Claimed: 1, Completed: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	if repository.retryRequest() != nil {
		t.Fatalf("unexpected retry request = %+v", repository.retryRequest())
	}
}

func TestRunOnceRetriesRepairFailureWithFrozenTenant(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(finalizationRepairTestNow)
	candidate := finalizationRepairCandidate()
	repository := &finalizationRepairRepositoryStub{candidates: []Candidate{candidate}}
	repository.claim = func(_ context.Context, request ClaimRequest) ([]Task, error) {
		repository.mu.Lock()
		defer repository.mu.Unlock()
		task := repository.enqueued[0]
		task.Status = TaskStatusRepairing
		task.LeaseOwner = request.Owner
		task.LeaseExpiresAt = finalizationRepairTestNow.Add(request.Lease)
		return []Task{task}, nil
	}
	repairErr := errors.New("database temporarily unavailable")
	repository.repair = func(context.Context, RepairRequest) (RepairOutcome, error) {
		return "", repairErr
	}
	module := newFinalizationRepairTestModule(t, repository, clock)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Discovered: 1, Enqueued: 1, Claimed: 1, Retried: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	retry := repository.retryRequest()
	if retry == nil {
		t.Fatal("Retry() was not called")
	}
	if retry.TenantID != candidate.TenantID || retry.ErrorCode != "finalization_repair_failed" || retry.ErrorMessage != repairErr.Error() {
		t.Fatalf("Retry() request = %+v", *retry)
	}
	if retry.RetryAfter != module.retryBackoff(retry.TaskID, 1) {
		t.Fatalf("Retry() delay = %s, want deterministic backoff %s", retry.RetryAfter, module.retryBackoff(retry.TaskID, 1))
	}
}

func TestRunOnceDefersActiveOutbox(t *testing.T) {
	t.Parallel()

	clock := testkit.NewManualClock(finalizationRepairTestNow)
	repository := &finalizationRepairRepositoryStub{candidates: []Candidate{finalizationRepairCandidate()}}
	repository.claim = func(_ context.Context, request ClaimRequest) ([]Task, error) {
		repository.mu.Lock()
		defer repository.mu.Unlock()
		task := repository.enqueued[0]
		task.Status = TaskStatusRepairing
		task.LeaseOwner = request.Owner
		task.LeaseExpiresAt = finalizationRepairTestNow.Add(request.Lease)
		return []Task{task}, nil
	}
	repository.repair = func(context.Context, RepairRequest) (RepairOutcome, error) {
		return RepairOutcomeDeferred, nil
	}
	module := newFinalizationRepairTestModule(t, repository, clock)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Discovered: 1, Enqueued: 1, Claimed: 1, Retried: 1, Deferred: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	retry := repository.retryRequest()
	if retry == nil || retry.ErrorCode != "execute_outbox_active" || retry.TenantID == "" {
		t.Fatalf("deferred Retry() request = %+v", retry)
	}
}

func TestConfigRejectsLeaseThatCannotCoverRepairAndRetryWaves(t *testing.T) {
	config := finalizationRepairTestConfig()
	config.BatchSize = 8
	config.Concurrency = 2
	config.Lease = 8 * time.Second
	config.OperationTimeout = time.Second
	if err := config.Validate(); err == nil {
		t.Fatal("Config.Validate() accepted a lease shorter than claim plus repair/retry waves")
	}
}

func TestCandidateRejectsVersionsThatDoNotFitPostgreSQLBigint(t *testing.T) {
	candidate := finalizationRepairCandidate()
	candidate.AttemptVersion = uint64(math.MaxInt64) + 1
	if err := candidate.Validate(); err == nil {
		t.Fatal("Candidate.Validate() accepted an Attempt version larger than bigint")
	}
	candidate = finalizationRepairCandidate()
	candidate.JobVersion = uint64(math.MaxInt64) + 1
	if err := candidate.Validate(); err == nil {
		t.Fatal("Candidate.Validate() accepted a Job version larger than bigint")
	}
}

func newFinalizationRepairTestModule(t *testing.T, repository Repository, clock *testkit.ManualClock) *Module {
	t.Helper()
	module, err := NewModule(
		finalizationRepairTestConfig(),
		repository,
		idgen.NewULIDGenerator(clock),
		clock,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func finalizationRepairTestConfig() Config {
	return Config{
		Owner:            "finalization-repair-test",
		BatchSize:        4,
		Concurrency:      2,
		Lease:            time.Minute,
		OperationTimeout: time.Second,
		PollInterval:     10 * time.Millisecond,
		MinimumBackoff:   time.Second,
		MaximumBackoff:   time.Minute,
		DiscoveryGrace:   time.Minute,
	}
}

func finalizationRepairCandidate() Candidate {
	return Candidate{
		TenantID:       ulid.Make().String(),
		JobID:          ulid.Make().String(),
		AttemptID:      ulid.Make().String(),
		JobVersion:     3,
		AttemptVersion: 2,
		Reason:         "finalizing_terminal_attempt",
	}
}

type finalizationRepairRepositoryStub struct {
	mu         sync.Mutex
	candidates []Candidate
	enqueued   []Task
	claim      func(context.Context, ClaimRequest) ([]Task, error)
	repair     func(context.Context, RepairRequest) (RepairOutcome, error)
	retry      *RetryRequest
}

func (stub *finalizationRepairRepositoryStub) Discover(context.Context, DiscoverRequest) ([]Candidate, error) {
	return append([]Candidate(nil), stub.candidates...), nil
}

func (stub *finalizationRepairRepositoryStub) Enqueue(_ context.Context, tasks []Task) error {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	stub.enqueued = append(stub.enqueued, tasks...)
	return nil
}

func (stub *finalizationRepairRepositoryStub) Claim(ctx context.Context, request ClaimRequest) ([]Task, error) {
	if stub.claim == nil {
		return nil, nil
	}
	return stub.claim(ctx, request)
}

func (stub *finalizationRepairRepositoryStub) Repair(ctx context.Context, request RepairRequest) (RepairOutcome, error) {
	if stub.repair == nil {
		return RepairOutcomeCompleted, nil
	}
	return stub.repair(ctx, request)
}

func (stub *finalizationRepairRepositoryStub) Retry(_ context.Context, request RetryRequest) error {
	copy := request
	stub.mu.Lock()
	stub.retry = &copy
	stub.mu.Unlock()
	return nil
}

func (stub *finalizationRepairRepositoryStub) retryRequest() *RetryRequest {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.retry == nil {
		return nil
	}
	copy := *stub.retry
	return &copy
}

var _ Repository = (*finalizationRepairRepositoryStub)(nil)
