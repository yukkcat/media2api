package providerhealth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
)

func TestDispatcherProjectsAndAcknowledgesObservationBatch(t *testing.T) {
	t.Parallel()
	store := &dispatcherStoreStub{observations: []Observation{healthObservation(1), healthObservation(2)}}
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Owner: "scheduler_test", BatchSize: 10, Lease: time.Second, MaxAttempts: 5,
		PollInterval: time.Second, MinimumBackoff: time.Second, MaximumBackoff: time.Minute,
	}, store, projectorStub{}, epochCoordinatorStub{ready: true}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher() error = %v", err)
	}
	stats, ready, err := dispatcher.DispatchOnce(context.Background())
	if err != nil || !ready || stats.Acknowledged != 2 || len(store.acknowledged) != 2 {
		t.Fatalf("DispatchOnce() stats = %+v ready = %t error = %v", stats, ready, err)
	}
}

func TestDispatcherDoesNotClaimBeforeProjectionEpochIsReady(t *testing.T) {
	t.Parallel()
	store := &dispatcherStoreStub{observations: []Observation{healthObservation(1)}}
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Owner: "scheduler_test", BatchSize: 10, Lease: time.Second, MaxAttempts: 5,
		PollInterval: time.Second, MinimumBackoff: time.Second, MaximumBackoff: time.Minute,
	}, store, projectorStub{}, epochCoordinatorStub{}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher() error = %v", err)
	}
	stats, ready, err := dispatcher.DispatchOnce(context.Background())
	if err != nil || ready || stats.Claimed != 0 || store.claimed {
		t.Fatalf("DispatchOnce() stats = %+v ready = %t error = %v", stats, ready, err)
	}
}

type dispatcherStoreStub struct {
	observations []Observation
	acknowledged []int64
	claimed      bool
}

func (store *dispatcherStoreStub) Claim(context.Context, ClaimRequest) ([]Observation, error) {
	store.claimed = true
	return append([]Observation(nil), store.observations...), nil
}

func (store *dispatcherStoreStub) Acknowledge(_ context.Context, _ string, sequences []int64) error {
	store.acknowledged = append([]int64(nil), sequences...)
	return nil
}

func (*dispatcherStoreStub) Reject(context.Context, RejectRequest) error { return nil }

type projectorStub struct{ err error }

func (projector projectorStub) Apply(_ context.Context, observations []Observation) []error {
	result := make([]error, len(observations))
	for index := range result {
		result[index] = projector.err
	}
	return result
}

type epochCoordinatorStub struct {
	ready bool
	err   error
}

func (coordinator epochCoordinatorStub) EnsureReady(context.Context) (bool, error) {
	return coordinator.ready, coordinator.err
}

func healthObservation(sequence int64) Observation {
	return Observation{Sequence: sequence, Record: Record{
		SourceAttemptEventID: ulid.Make().String(), TenantID: ulid.Make().String(),
		JobID: ulid.Make().String(), AttemptID: ulid.Make().String(),
		ChannelID: ulid.Make().String(), CredentialID: ulid.Make().String(),
		Scope: ScopeRoute, Signal: SignalRecovered, OccurredAt: time.Now().UTC(),
	}, AttemptCount: 1}
}

var _ ObservationStore = (*dispatcherStoreStub)(nil)
var _ Projector = projectorStub{}
var _ EpochCoordinator = epochCoordinatorStub{}

func TestProjectionErrorsAreRetryableUnlessStateIsCorrupt(t *testing.T) {
	t.Parallel()
	for _, projectionErr := range []error{errors.New("Redis unavailable"), ErrProjectionCorrupt} {
		store := &dispatcherStoreStub{observations: []Observation{healthObservation(1)}}
		dispatcher, err := NewDispatcher(DispatcherConfig{
			Owner: "scheduler_test", BatchSize: 10, Lease: time.Second, MaxAttempts: 5,
			PollInterval: time.Second, MinimumBackoff: time.Second, MaximumBackoff: time.Minute,
		}, store, projectorStub{err: projectionErr}, epochCoordinatorStub{ready: true}, nil)
		if err != nil {
			t.Fatalf("NewDispatcher() error = %v", err)
		}
		stats, _, err := dispatcher.DispatchOnce(context.Background())
		if err != nil {
			t.Fatalf("DispatchOnce() rejection error = %v", err)
		}
		if errors.Is(projectionErr, ErrProjectionCorrupt) && stats.Failed != 1 {
			t.Fatalf("corrupt projection stats = %+v", stats)
		}
		if !errors.Is(projectionErr, ErrProjectionCorrupt) && stats.RetryScheduled != 1 {
			t.Fatalf("retryable projection stats = %+v", stats)
		}
	}
}
