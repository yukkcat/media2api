package reconciliation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestReconcileOnceReleasesAndCompletesTerminalPermitClaim(t *testing.T) {
	t.Parallel()

	claim := testPermitReleaseClaim(1)
	var released, completed atomic.Int32
	repository := repositoryStub{
		claim: func(context.Context, ClaimRequest) ([]PermitReleaseClaim, error) {
			return []PermitReleaseClaim{claim}, nil
		},
		complete: func(_ context.Context, got PermitReleaseClaim) error {
			if got.Permit.AttemptID != claim.Permit.AttemptID || got.Owner != claim.Owner {
				t.Errorf("completed claim = %+v, want %+v", got, claim)
			}
			completed.Add(1)
			return nil
		},
	}
	permits := permitReleaserFunc(func(_ context.Context, got scheduling.PermitRequest) error {
		if got.AttemptID != claim.Permit.AttemptID {
			t.Errorf("released Permit request = %+v, want Attempt %s", got, claim.Permit.AttemptID)
		}
		released.Add(1)
		return nil
	})
	module := newTestModule(t, repository, permits, testModuleConfig())

	stats, err := module.ReconcileOnce(context.Background())
	if err != nil {
		t.Fatalf("ReconcileOnce() error = %v", err)
	}
	if stats != (Stats{Claimed: 1, Completed: 1}) {
		t.Fatalf("ReconcileOnce() stats = %+v", stats)
	}
	if released.Load() != 1 || completed.Load() != 1 {
		t.Fatalf("calls = release:%d complete:%d, want one each", released.Load(), completed.Load())
	}
}

func TestReconcileOnceSchedulesPermitReleaseFailuresWithBackoff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		release   error
		errorCode string
	}{
		{name: "Redis failure", release: errors.New("Redis unavailable"), errorCode: "remote_permit_release_failed"},
		{name: "epoch rebuilding", release: scheduling.ErrSchedulerEpochNotReady, errorCode: "scheduler_epoch_not_ready"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			claim := testPermitReleaseClaim(3)
			var retry RetryRequest
			repository := repositoryStub{
				claim: func(context.Context, ClaimRequest) ([]PermitReleaseClaim, error) {
					return []PermitReleaseClaim{claim}, nil
				},
				retry: func(_ context.Context, got RetryRequest) error {
					retry = got
					return nil
				},
			}
			module := newTestModule(t, repository, permitReleaserFunc(func(context.Context, scheduling.PermitRequest) error {
				return test.release
			}), testModuleConfig())

			stats, err := module.ReconcileOnce(context.Background())
			if err != nil {
				t.Fatalf("ReconcileOnce() error = %v", err)
			}
			if stats != (Stats{Claimed: 1, Retried: 1}) {
				t.Fatalf("ReconcileOnce() stats = %+v", stats)
			}
			if retry.ErrorCode != test.errorCode || retry.AttemptID != claim.Permit.AttemptID || retry.Owner != claim.Owner {
				t.Fatalf("RetryPermitRelease() request = %+v", retry)
			}
			wantRetryAfter := module.retryBackoff(claim.Permit.AttemptID, claim.Attempt)
			if retry.RetryAfter != wantRetryAfter {
				t.Fatalf("retry delay = %s, want %s", retry.RetryAfter, wantRetryAfter)
			}
		})
	}
}

func TestReconcileOnceBoundsClaimOperation(t *testing.T) {
	t.Parallel()

	config := testModuleConfig()
	claimErr := errors.New("claim failed")
	repository := repositoryStub{
		claim: func(ctx context.Context, _ ClaimRequest) ([]PermitReleaseClaim, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("claim context has no deadline")
			} else if remaining := time.Until(deadline); remaining <= 0 || remaining > config.OperationTimeout {
				t.Errorf("claim deadline remaining = %s, want within %s", remaining, config.OperationTimeout)
			}
			return nil, claimErr
		},
	}
	module := newTestModule(t, repository, permitReleaserFunc(func(context.Context, scheduling.PermitRequest) error {
		return nil
	}), config)

	_, err := module.ReconcileOnce(context.Background())
	if !errors.Is(err, claimErr) {
		t.Fatalf("ReconcileOnce() error = %v, want claim failure", err)
	}
}

func TestReconcileOnceRepeatsIdempotentReleaseAfterCompletionLeaseFailure(t *testing.T) {
	t.Parallel()

	claim := testPermitReleaseClaim(1)
	var releaseCalls, completeCalls atomic.Int32
	repository := repositoryStub{
		claim: func(_ context.Context, request ClaimRequest) ([]PermitReleaseClaim, error) {
			owned := claim
			owned.Owner = request.Owner
			return []PermitReleaseClaim{owned}, nil
		},
		complete: func(context.Context, PermitReleaseClaim) error {
			if completeCalls.Add(1) == 1 {
				return ErrPermitReleaseLeaseLost
			}
			return nil
		},
	}
	permits := permitReleaserFunc(func(context.Context, scheduling.PermitRequest) error {
		releaseCalls.Add(1)
		return nil
	})
	firstConfig := testModuleConfig()
	firstConfig.Owner = "reconciler-first"
	firstModule := newTestModule(t, repository, permits, firstConfig)

	first, err := firstModule.ReconcileOnce(context.Background())
	if !errors.Is(err, ErrPermitReleaseLeaseLost) {
		t.Fatalf("first ReconcileOnce() error = %v, want lease lost", err)
	}
	if first != (Stats{Claimed: 1}) {
		t.Fatalf("first ReconcileOnce() stats = %+v", first)
	}
	secondConfig := testModuleConfig()
	secondConfig.Owner = "reconciler-takeover"
	secondModule := newTestModule(t, repository, permits, secondConfig)
	second, err := secondModule.ReconcileOnce(context.Background())
	if err != nil {
		t.Fatalf("second ReconcileOnce() error = %v", err)
	}
	if second != (Stats{Claimed: 1, Completed: 1}) {
		t.Fatalf("second ReconcileOnce() stats = %+v", second)
	}
	if releaseCalls.Load() != 2 || completeCalls.Load() != 2 {
		t.Fatalf("calls = release:%d complete:%d, want two each", releaseCalls.Load(), completeCalls.Load())
	}
}

func TestReconcileOnceBoundsConcurrentPermitReleases(t *testing.T) {
	t.Parallel()

	config := testModuleConfig()
	config.BatchSize = 10
	config.Concurrency = 3
	claims := make([]PermitReleaseClaim, config.BatchSize)
	for index := range claims {
		claims[index] = testPermitReleaseClaim(1)
	}
	repository := repositoryStub{
		claim: func(context.Context, ClaimRequest) ([]PermitReleaseClaim, error) {
			return claims, nil
		},
	}
	started := make(chan struct{}, len(claims))
	unblock := make(chan struct{})
	var active, maximum atomic.Int32
	permits := permitReleaserFunc(func(ctx context.Context, _ scheduling.PermitRequest) error {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		started <- struct{}{}
		select {
		case <-unblock:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	module := newTestModule(t, repository, permits, config)
	type result struct {
		stats Stats
		err   error
	}
	resultChannel := make(chan result, 1)
	go func() {
		stats, err := module.ReconcileOnce(context.Background())
		resultChannel <- result{stats: stats, err: err}
	}()

	for range config.Concurrency {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for configured Reconciliation concurrency")
		}
	}
	select {
	case <-started:
		t.Fatal("permit releases exceeded configured concurrency")
	case <-time.After(25 * time.Millisecond):
	}
	close(unblock)
	select {
	case got := <-resultChannel:
		if got.err != nil {
			t.Fatalf("ReconcileOnce() error = %v", got.err)
		}
		if got.stats != (Stats{Claimed: len(claims), Completed: len(claims)}) {
			t.Fatalf("ReconcileOnce() stats = %+v", got.stats)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Reconciliation batch")
	}
	if maximum.Load() != int32(config.Concurrency) {
		t.Fatalf("maximum concurrent releases = %d, want %d", maximum.Load(), config.Concurrency)
	}
}

func TestNewModuleRejectsLeaseThatExpiresBeforeBatchCanFinish(t *testing.T) {
	t.Parallel()

	config := testModuleConfig()
	config.BatchSize = 8
	config.Concurrency = 2
	config.OperationTimeout = time.Second
	config.Lease = 8 * time.Second
	_, err := NewModule(
		config,
		repositoryStub{},
		permitReleaserFunc(func(context.Context, scheduling.PermitRequest) error { return nil }),
		nil,
	)
	if err == nil {
		t.Fatal("NewModule() accepted a lease with no time for the claim and every batch wave")
	}
}

func newTestModule(t *testing.T, repository Repository, permits scheduling.RemotePermitReleaser, config Config) *Module {
	t.Helper()
	module, err := NewModule(
		config,
		repository,
		permits,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func testModuleConfig() Config {
	return Config{
		Owner:            "reconciler-test",
		Domain:           "m2a:{img:000}",
		BatchSize:        8,
		Concurrency:      2,
		Lease:            time.Minute,
		OperationTimeout: time.Second,
		PollInterval:     10 * time.Millisecond,
		MinimumBackoff:   time.Second,
		MaximumBackoff:   time.Minute,
	}
}

func testPermitReleaseClaim(attempt int) PermitReleaseClaim {
	return PermitReleaseClaim{
		TenantID:   ulid.Make().String(),
		JobID:      ulid.Make().String(),
		Owner:      "reconciler-test",
		Attempt:    attempt,
		LeaseUntil: time.Now().UTC().Add(time.Minute),
		Permit: scheduling.PermitRequest{
			Domain:    "m2a:{img:000}",
			AttemptID: ulid.Make().String(),
			Permits: []scheduling.RemotePermit{{
				Scope:   scheduling.PermitScopeChannel,
				ScopeID: ulid.Make().String(),
				Limit:   10,
			}},
		},
	}
}

type repositoryStub struct {
	claim    func(context.Context, ClaimRequest) ([]PermitReleaseClaim, error)
	complete func(context.Context, PermitReleaseClaim) error
	retry    func(context.Context, RetryRequest) error
}

func (stub repositoryStub) ClaimPermitReleases(ctx context.Context, request ClaimRequest) ([]PermitReleaseClaim, error) {
	if stub.claim == nil {
		return nil, nil
	}
	return stub.claim(ctx, request)
}

func (stub repositoryStub) CompletePermitRelease(ctx context.Context, claim PermitReleaseClaim) error {
	if stub.complete == nil {
		return nil
	}
	return stub.complete(ctx, claim)
}

func (stub repositoryStub) RetryPermitRelease(ctx context.Context, request RetryRequest) error {
	if stub.retry == nil {
		return nil
	}
	return stub.retry(ctx, request)
}

type permitReleaserFunc func(context.Context, scheduling.PermitRequest) error

func (release permitReleaserFunc) ReleasePermits(ctx context.Context, request scheduling.PermitRequest) error {
	return release(ctx, request)
}

var (
	_ Repository                      = repositoryStub{}
	_ scheduling.RemotePermitReleaser = permitReleaserFunc(nil)
)
