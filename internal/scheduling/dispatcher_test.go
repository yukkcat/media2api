package scheduling

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestDispatcherProjectsAndAcknowledgesOneBatch(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	store := &fakeOutboxStore{claimed: []OutboxEnvelope{envelopeForTest(t, item, 1)}}
	projector := &fakeProjector{outcomes: []ProjectionOutcome{{Code: ProjectionEnqueuedReady}}}
	dispatcher := newTestDispatcher(t, store, projector, readyCoordinator{ready: true})
	stats, ready, err := dispatcher.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("DispatchOnce() error = %v", err)
	}
	if !ready || stats.Claimed != 1 || stats.Acknowledged != 1 || len(store.acknowledged) != 1 || len(store.rejected) != 0 {
		t.Fatalf("dispatch result = stats %+v ready %t store %+v", stats, ready, store)
	}
	if store.lastClaim.RecoveryDelay != 10*time.Second {
		t.Fatalf("Claim() recovery delay = %s, want dispatcher maximum backoff", store.lastClaim.RecoveryDelay)
	}
}

func TestDispatcherFailsInvalidEnvelopeWithoutProjecting(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	envelope := envelopeForTest(t, item, 1)
	envelope.Payload = []byte(`{"schema_version":1,"prompt":"secret"}`)
	store := &fakeOutboxStore{claimed: []OutboxEnvelope{envelope}}
	projector := &fakeProjector{}
	dispatcher := newTestDispatcher(t, store, projector, readyCoordinator{ready: true})
	stats, _, err := dispatcher.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("DispatchOnce() error = %v", err)
	}
	if stats.Failed != 1 || len(projector.projected) != 0 || len(store.rejected) != 1 || !store.rejected[0].Terminal {
		t.Fatalf("invalid envelope result = stats %+v projected %d rejected %+v", stats, len(projector.projected), store.rejected)
	}
}

func TestDispatcherRejectsEnvelopeFromAnotherDomain(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	envelope := envelopeForTest(t, item, 1)
	envelope.SchedulingDomain = "m2a:{vid:000}"
	store := &fakeOutboxStore{claimed: []OutboxEnvelope{envelope}}
	projector := &fakeProjector{}
	dispatcher := newTestDispatcher(t, store, projector, readyCoordinator{ready: true})
	stats, _, err := dispatcher.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("DispatchOnce() error = %v", err)
	}
	if stats.Failed != 1 || len(projector.projected) != 0 || len(store.rejected) != 1 || !store.rejected[0].Terminal {
		t.Fatalf("cross-domain envelope result = stats %+v projected %d rejected %+v", stats, len(projector.projected), store.rejected)
	}
}

func TestDispatcherRetriesProjectionFailure(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	store := &fakeOutboxStore{claimed: []OutboxEnvelope{envelopeForTest(t, item, 3)}}
	projector := &fakeProjector{outcomes: []ProjectionOutcome{{Err: errors.New("Redis unavailable")}}}
	dispatcher := newTestDispatcher(t, store, projector, readyCoordinator{ready: true})
	stats, _, err := dispatcher.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("DispatchOnce() error = %v", err)
	}
	if stats.RetryScheduled != 1 || len(store.rejected) != 1 || store.rejected[0].Terminal || store.rejected[0].RetryAfter <= 0 {
		t.Fatalf("projection failure result = stats %+v rejected %+v", stats, store.rejected)
	}
}

func TestDispatcherDoesNotClaimBeforeEpochIsReady(t *testing.T) {
	t.Parallel()
	store := &fakeOutboxStore{}
	dispatcher := newTestDispatcher(t, store, &fakeProjector{}, readyCoordinator{ready: false})
	stats, ready, err := dispatcher.DispatchOnce(context.Background())
	if err != nil || ready || stats != (DispatchStats{}) || store.claimCalls != 0 {
		t.Fatalf("DispatchOnce() = stats %+v ready %t error %v claim calls %d", stats, ready, err, store.claimCalls)
	}
}

func newTestDispatcher(t *testing.T, store OutboxStore, projector BatchProjector, epoch EpochCoordinator) *Dispatcher {
	t.Helper()
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Owner:          "scheduler-test",
		Domain:         "m2a:{img:000}",
		BatchSize:      10,
		Lease:          30 * time.Second,
		MaxAttempts:    10,
		PollInterval:   time.Second,
		MinimumBackoff: 100 * time.Millisecond,
		MaximumBackoff: 10 * time.Second,
	}, store, projector, epoch, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewDispatcher() error = %v", err)
	}
	return dispatcher
}

type fakeOutboxStore struct {
	claimed      []OutboxEnvelope
	lastClaim    ClaimRequest
	acknowledged []string
	rejected     []RejectRequest
	claimCalls   int
}

func (store *fakeOutboxStore) Claim(_ context.Context, request ClaimRequest) ([]OutboxEnvelope, error) {
	store.claimCalls++
	store.lastClaim = request
	return store.claimed, nil
}

func (store *fakeOutboxStore) Acknowledge(_ context.Context, _ string, ids []string) error {
	store.acknowledged = append(store.acknowledged, ids...)
	return nil
}

func (store *fakeOutboxStore) Reject(_ context.Context, request RejectRequest) error {
	store.rejected = append(store.rejected, request)
	return nil
}

type fakeProjector struct {
	outcomes  []ProjectionOutcome
	projected []Projection
}

func (projector *fakeProjector) Project(_ context.Context, projections []Projection) []ProjectionOutcome {
	projector.projected = append(projector.projected, projections...)
	if projector.outcomes != nil {
		return projector.outcomes
	}
	return make([]ProjectionOutcome, len(projections))
}

type readyCoordinator struct{ ready bool }

func (coordinator readyCoordinator) EnsureReady(context.Context) (bool, error) {
	if !coordinator.ready {
		return false, nil
	}
	return true, nil
}

func envelopeForTest(t *testing.T, item WorkItem, attempt int) OutboxEnvelope {
	t.Helper()
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	return OutboxEnvelope{
		OutboxID:         item.OutboxID,
		TenantID:         item.TenantID,
		JobID:            item.JobID,
		JobVersion:       item.JobVersion,
		SchedulingDomain: "m2a:{img:000}",
		Action:           item.Action,
		Payload:          payload,
		AttemptCount:     attempt,
	}
}
