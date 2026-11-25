package scheduling

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
)

func TestRebuildCoordinatorPublishesOnlyAfterEveryProjection(t *testing.T) {
	t.Parallel()
	first := validWorkItem()
	second := validWorkItem()
	second.JobID = nextULID(first.JobID)
	second.OutboxID = nextULID(first.OutboxID)
	firstPermit := validPermitRequest()
	secondPermit := firstPermit
	secondPermit.AttemptID = nextULID(firstPermit.AttemptID)
	restorer := &fakePermitRestorer{}
	epochs := &fakeEpochStore{beforePublish: func() error {
		if len(restorer.restored) != 2 {
			return errors.New("published before every remote permit was restored")
		}
		return nil
	}}
	source := &fakeRebuildSource{envelopes: []OutboxEnvelope{
		envelopeForTest(t, first, 0),
		envelopeForTest(t, second, 0),
	}, permits: []PermitRequest{firstPermit, secondPermit}}
	projector := &fakeProjector{outcomes: []ProjectionOutcome{{Code: ProjectionEnqueuedReady}}}
	coordinator := newTestRebuildCoordinator(t, epochs, source, projector, restorer)

	ready, err := coordinator.EnsureReady(context.Background())
	if err != nil {
		t.Fatalf("EnsureReady() error = %v", err)
	}
	if !ready || epochs.epoch.State != EpochReady || epochs.beginCalls != 1 || epochs.publishCalls != 1 || source.listCalls != 3 || source.permitListCalls != 3 || len(projector.projected) != 2 || restorer.resetCalls != 1 || len(restorer.restored) != 2 || source.lock.releases != 1 {
		t.Fatalf("rebuild state = ready %t epoch %+v begin %d publish %d pages %d permit pages %d projected %d reset %d restored %d releases %d", ready, epochs.epoch, epochs.beginCalls, epochs.publishCalls, source.listCalls, source.permitListCalls, len(projector.projected), restorer.resetCalls, len(restorer.restored), source.lock.releases)
	}

	ready, err = coordinator.EnsureReady(context.Background())
	if err != nil || !ready || source.acquireCalls != 1 {
		t.Fatalf("second EnsureReady() = ready %t error %v acquire calls %d", ready, err, source.acquireCalls)
	}
}

func TestRebuildCoordinatorLeavesEpochClosedWhenPermitResetFails(t *testing.T) {
	t.Parallel()
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{}
	restorer := &fakePermitRestorer{resetErr: errors.New("Redis reset failed")}
	coordinator := newTestRebuildCoordinator(t, epochs, source, &fakeProjector{}, restorer)

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || restorer.resetCalls != 1 || source.listCalls != 0 || source.permitListCalls != 0 || source.lock.releases != 1 {
		t.Fatalf("failed reset = ready %t error %v epoch %+v publish %d reset %d pages %d permit pages %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, restorer.resetCalls, source.listCalls, source.permitListCalls, source.lock.releases)
	}
}

func TestRebuildCoordinatorLeavesEpochClosedWhenPermitRestoreFails(t *testing.T) {
	t.Parallel()
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{permits: []PermitRequest{validPermitRequest()}}
	restorer := &fakePermitRestorer{restoreErr: errors.New("Redis restore failed")}
	coordinator := newTestRebuildCoordinator(t, epochs, source, &fakeProjector{}, restorer)

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || restorer.resetCalls != 1 || len(restorer.restored) != 1 || source.lock.releases != 1 {
		t.Fatalf("failed restore = ready %t error %v epoch %+v publish %d reset %d restored %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, restorer.resetCalls, len(restorer.restored), source.lock.releases)
	}
}

func TestRebuildCoordinatorRejectsUnorderedPermitPage(t *testing.T) {
	t.Parallel()
	first := validPermitRequest()
	second := first
	second.AttemptID = nextULID(first.AttemptID)
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{permitPage: func(string, int) ([]PermitRequest, error) {
		return []PermitRequest{second, first}, nil
	}}
	restorer := &fakePermitRestorer{}
	coordinator := newTestRebuildCoordinatorWithBatchSize(t, 2, epochs, source, &fakeProjector{}, restorer)

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || len(restorer.restored) != 0 || source.lock.releases != 1 {
		t.Fatalf("unordered permit page = ready %t error %v epoch %+v publish %d restored %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, len(restorer.restored), source.lock.releases)
	}
}

func TestRebuildCoordinatorRejectsPermitCursorThatDoesNotAdvance(t *testing.T) {
	t.Parallel()
	request := validPermitRequest()
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{permitPage: func(string, int) ([]PermitRequest, error) {
		return []PermitRequest{request}, nil
	}}
	restorer := &fakePermitRestorer{}
	coordinator := newTestRebuildCoordinator(t, epochs, source, &fakeProjector{}, restorer)

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || source.permitListCalls != 2 || len(restorer.restored) != 1 || source.lock.releases != 1 {
		t.Fatalf("stalled permit cursor = ready %t error %v epoch %+v publish %d pages %d restored %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, source.permitListCalls, len(restorer.restored), source.lock.releases)
	}
}

func TestRebuildCoordinatorLeavesEpochClosedOnProjectionFailure(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{envelopes: []OutboxEnvelope{envelopeForTest(t, item, 0)}}
	projector := &fakeProjector{outcomes: []ProjectionOutcome{{Err: errors.New("Redis write failed")}}}
	coordinator := newTestRebuildCoordinator(t, epochs, source, projector, &fakePermitRestorer{})

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || source.lock.releases != 1 {
		t.Fatalf("failed rebuild = ready %t error %v epoch %+v publish %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, source.lock.releases)
	}
}

func TestRebuildCoordinatorRejectsEnvelopeFromAnotherDomain(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	envelope := envelopeForTest(t, item, 0)
	envelope.SchedulingDomain = "m2a:{vid:000}"
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{envelopes: []OutboxEnvelope{envelope}}
	projector := &fakeProjector{}
	coordinator := newTestRebuildCoordinator(t, epochs, source, projector, &fakePermitRestorer{})

	ready, err := coordinator.EnsureReady(context.Background())
	if err == nil || ready || epochs.epoch.State != EpochRebuilding || epochs.publishCalls != 0 || len(projector.projected) != 0 || source.lock.releases != 1 {
		t.Fatalf("cross-domain rebuild = ready %t error %v epoch %+v publish %d projected %d releases %d", ready, err, epochs.epoch, epochs.publishCalls, len(projector.projected), source.lock.releases)
	}
}

func TestRebuildCoordinatorWaitsWhenAnotherSchedulerOwnsLock(t *testing.T) {
	t.Parallel()
	epochs := &fakeEpochStore{}
	source := &fakeRebuildSource{denyLock: true}
	coordinator := newTestRebuildCoordinator(t, epochs, source, &fakeProjector{}, &fakePermitRestorer{})
	ready, err := coordinator.EnsureReady(context.Background())
	if err != nil || ready || epochs.beginCalls != 0 || source.listCalls != 0 {
		t.Fatalf("EnsureReady() = ready %t error %v begin %d pages %d", ready, err, epochs.beginCalls, source.listCalls)
	}
}

func newTestRebuildCoordinator(t *testing.T, epochs EpochStore, source RebuildSource, projector BatchProjector, permits RemotePermitRestorer) *RebuildCoordinator {
	t.Helper()
	return newTestRebuildCoordinatorWithBatchSize(t, 1, epochs, source, projector, permits)
}

func newTestRebuildCoordinatorWithBatchSize(t *testing.T, batchSize int, epochs EpochStore, source RebuildSource, projector BatchProjector, permits RemotePermitRestorer) *RebuildCoordinator {
	t.Helper()
	coordinator, err := NewRebuildCoordinator(RebuildCoordinatorConfig{
		Domain:         "m2a:{img:000}",
		BatchSize:      batchSize,
		ReleaseTimeout: time.Second,
	}, epochs, source, projector, permits, fixedGeneration{})
	if err != nil {
		t.Fatalf("NewRebuildCoordinator() error = %v", err)
	}
	return coordinator
}

type fakeEpochStore struct {
	epoch         Epoch
	exists        bool
	beginCalls    int
	publishCalls  int
	beforePublish func() error
}

func (store *fakeEpochStore) ReadEpoch(context.Context, string) (Epoch, bool, error) {
	return store.epoch, store.exists, nil
}

func (store *fakeEpochStore) BeginRebuild(_ context.Context, _ string, generation string) error {
	store.beginCalls++
	store.exists = true
	store.epoch = Epoch{SchemaVersion: EpochSchemaVersion, State: EpochRebuilding, Generation: generation, ChangedAt: time.Now().UTC()}
	return nil
}

func (store *fakeEpochStore) PublishReady(_ context.Context, _ string, generation string) error {
	store.publishCalls++
	if store.beforePublish != nil {
		if err := store.beforePublish(); err != nil {
			return err
		}
	}
	if store.epoch.Generation != generation || store.epoch.State != EpochRebuilding {
		return errors.New("generation mismatch")
	}
	store.epoch.State = EpochReady
	return nil
}

type fakeRebuildSource struct {
	envelopes       []OutboxEnvelope
	denyLock        bool
	acquireCalls    int
	listCalls       int
	permitListCalls int
	permits         []PermitRequest
	permitPage      func(string, int) ([]PermitRequest, error)
	lock            fakeRebuildLock
}

func (source *fakeRebuildSource) ListRemotePermitRebuildPage(_ context.Context, _ string, cursor string, size int) ([]PermitRequest, error) {
	source.permitListCalls++
	if source.permitPage != nil {
		return source.permitPage(cursor, size)
	}
	for index, request := range source.permits {
		if request.AttemptID > cursor {
			end := min(index+size, len(source.permits))
			return append([]PermitRequest(nil), source.permits[index:end]...), nil
		}
	}
	return nil, nil
}

type fakePermitRestorer struct {
	restored   []PermitRequest
	resetErr   error
	restoreErr error
	resetCalls int
}

func (restorer *fakePermitRestorer) ResetPermits(context.Context, string, string) error {
	restorer.resetCalls++
	return restorer.resetErr
}

func (restorer *fakePermitRestorer) RestorePermits(_ context.Context, _ string, requests []PermitRequest) []error {
	restorer.restored = append(restorer.restored, requests...)
	outcomes := make([]error, len(requests))
	if restorer.restoreErr != nil && len(outcomes) != 0 {
		outcomes[0] = restorer.restoreErr
	}
	return outcomes
}

func (source *fakeRebuildSource) AcquireRebuildLock(context.Context, string) (RebuildLock, bool, error) {
	source.acquireCalls++
	if source.denyLock {
		return nil, false, nil
	}
	return &source.lock, true, nil
}

func (source *fakeRebuildSource) ListRebuildPage(_ context.Context, _ string, cursor string, size int) ([]OutboxEnvelope, error) {
	source.listCalls++
	for index, envelope := range source.envelopes {
		if envelope.JobID > cursor {
			end := min(index+size, len(source.envelopes))
			return append([]OutboxEnvelope(nil), source.envelopes[index:end]...), nil
		}
	}
	return nil, nil
}

type fakeRebuildLock struct{ releases int }

func (lock *fakeRebuildLock) Release(context.Context) error {
	lock.releases++
	return nil
}

type fixedGeneration struct{}

func (fixedGeneration) New(string) (string, error) { return "epoch_test_generation", nil }

func nextULID(value string) string {
	parsed := ulid.MustParse(value)
	parsed[15]++
	return parsed.String()
}

func TestRebuildCoordinatorUpgradesOldPermitProjection(t *testing.T) {
	epochs := &fakeEpochStore{epoch: Epoch{SchemaVersion: EpochSchemaVersion - 1, State: EpochReady, Generation: "old", ChangedAt: time.Now()}, exists: true}
	source := &fakeRebuildSource{permits: []PermitRequest{validPermitRequest()}}
	restorer := &fakePermitRestorer{}
	coordinator := newTestRebuildCoordinator(t, epochs, source, &fakeProjector{}, restorer)
	ready, err := coordinator.EnsureReady(context.Background())
	if err != nil || !ready || epochs.epoch.SchemaVersion != EpochSchemaVersion || restorer.resetCalls != 1 || len(restorer.restored) != 1 {
		t.Fatalf("upgrade: ready=%v epoch=%+v restored=%d error=%v", ready, epochs.epoch, len(restorer.restored), err)
	}
}
