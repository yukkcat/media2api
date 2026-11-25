package artifactcleanup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/testkit"
)

var cleanupTestNow = time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)

const (
	cleanupTestOwner  = "cleanup-test-owner"
	cleanupTestStore  = "local"
	cleanupTestTenant = "01K3KGR6A00000000000000000"
)

func TestConfigRejectsLeaseThatCannotCoverAllCleanupOperations(t *testing.T) {
	config := Config{
		Owner: cleanupTestOwner, StoreName: cleanupTestStore,
		BatchSize: 2, Concurrency: 1,
		Lease: 15 * time.Second, OperationTimeout: 2200 * time.Millisecond,
		PollInterval: time.Second, MinimumBackoff: time.Second, MaximumBackoff: time.Minute,
	}
	if err := config.Validate(); err == nil {
		t.Fatal("Config.Validate() accepted a lease shorter than claim plus three operations per wave")
	}
}

func TestModulePreparesBeforeDeletingAndCompleting(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{recorder: recorder, claimBatches: [][]Task{{task}}}
	store := &recordingCleanupStore{recorder: recorder}
	module := newCleanupTestModule(t, repository, store, 1)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Claimed != 1 || stats.Completed != 1 || stats.Retried != 0 {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	want := []string{"prepare:" + task.ID, "delete:" + task.ObjectKey, "complete:" + task.ID}
	assertCleanupCalls(t, recorder.snapshot(), want)
}

func TestModuleTreatsMissingObjectAsIdempotentSuccess(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{recorder: recorder, claimBatches: [][]Task{{task}}}
	store := &recordingCleanupStore{
		recorder: recorder,
		deleteFunc: func(context.Context, string) error {
			return artifact.ErrObjectNotFound
		},
	}
	module := newCleanupTestModule(t, repository, store, 1)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Completed != 1 || stats.Retried != 0 {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	want := []string{"prepare:" + task.ID, "delete:" + task.ObjectKey, "complete:" + task.ID}
	assertCleanupCalls(t, recorder.snapshot(), want)
}

func TestModuleNeverDeletesWhenPreparationIsRejected(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{
		recorder: recorder, claimBatches: [][]Task{{task}}, prepareErr: ErrNotEligible,
	}
	store := &recordingCleanupStore{recorder: recorder}
	module := newCleanupTestModule(t, repository, store, 1)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Completed != 0 || stats.Retried != 1 || store.deleteCount.Load() != 0 {
		t.Fatalf("RunOnce() stats = %+v, deletes = %d", stats, store.deleteCount.Load())
	}
	assertCleanupCalls(t, recorder.snapshot(), []string{"prepare:" + task.ID, "defer:" + task.ID})
	retries := repository.retrySnapshot()
	if len(retries) != 0 {
		t.Fatalf("Retry requests = %+v, want none for a deferred candidate", retries)
	}
	if len(repository.deferSnapshot()) != 1 {
		t.Fatalf("Defer requests = %+v, want one", repository.deferSnapshot())
	}
}

func TestModuleRetriesPreparedArtifactWhenObjectDeletionFails(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{recorder: recorder, claimBatches: [][]Task{{task}}}
	deleteFailure := errors.New("object store unavailable")
	store := &recordingCleanupStore{
		recorder: recorder,
		deleteFunc: func(context.Context, string) error {
			return deleteFailure
		},
	}
	module := newCleanupTestModule(t, repository, store, 1)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Completed != 0 || stats.Retried != 1 {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	assertCleanupCalls(t, recorder.snapshot(), []string{
		"prepare:" + task.ID, "delete:" + task.ObjectKey, "retry:" + task.ID,
	})
	retries := repository.retrySnapshot()
	if len(retries) != 1 || retries[0].ErrorCode != "object_delete_failed" || retries[0].ErrorMessage != deleteFailure.Error() {
		t.Fatalf("Retry requests = %+v", retries)
	}
}

func TestModuleDefersWhenCompletionEligibilityChanges(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{
		recorder:       recorder,
		claimBatches:   [][]Task{{task}},
		completeErrors: []error{ErrNotEligible},
	}
	store := &recordingCleanupStore{recorder: recorder}
	module := newCleanupTestModule(t, repository, store, 1)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Completed != 0 || stats.Retried != 1 || len(repository.retrySnapshot()) != 0 {
		t.Fatalf("RunOnce() stats = %+v, retries = %+v", stats, repository.retrySnapshot())
	}
	assertCleanupCalls(t, recorder.snapshot(), []string{
		"prepare:" + task.ID, "delete:" + task.ObjectKey, "complete:" + task.ID, "defer:" + task.ID,
	})
}

func TestModuleRepeatsIdempotentDeleteWhenCompletionPersistenceFails(t *testing.T) {
	task := newClaimedCleanupTask(ObjectKindArtifact)
	recorder := &cleanupCallRecorder{}
	repository := &recordingCleanupRepository{
		recorder:       recorder,
		claimBatches:   [][]Task{{task}, {task}},
		completeErrors: []error{errors.New("database unavailable"), nil},
	}
	var deletes atomic.Int32
	store := &recordingCleanupStore{
		recorder: recorder,
		deleteFunc: func(context.Context, string) error {
			if deletes.Add(1) == 2 {
				return artifact.ErrObjectNotFound
			}
			return nil
		},
	}
	module := newCleanupTestModule(t, repository, store, 1)

	first, err := module.RunOnce(context.Background())
	if err == nil || first.Completed != 0 || first.Retried != 0 {
		t.Fatalf("first RunOnce() stats = %+v, error = %v", first, err)
	}
	second, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("second RunOnce() error = %v", err)
	}
	if second.Completed != 1 || deletes.Load() != 2 {
		t.Fatalf("second RunOnce() stats = %+v, deletes = %d", second, deletes.Load())
	}
	assertCleanupCalls(t, recorder.snapshot(), []string{
		"prepare:" + task.ID, "delete:" + task.ObjectKey, "complete:" + task.ID,
		"prepare:" + task.ID, "delete:" + task.ObjectKey, "complete:" + task.ID,
	})
}

func TestModuleBoundsConcurrentObjectDeletions(t *testing.T) {
	const concurrency = 3
	tasks := make([]Task, 9)
	for index := range tasks {
		tasks[index] = newClaimedCleanupTask(ObjectKindArtifact)
	}
	repository := &recordingCleanupRepository{claimBatches: [][]Task{tasks}}
	gate := make(chan struct{})
	var gateOnce sync.Once
	var active atomic.Int32
	var maximum atomic.Int32
	store := &recordingCleanupStore{
		deleteFunc: func(ctx context.Context, _ string) error {
			current := active.Add(1)
			for observed := maximum.Load(); current > observed && !maximum.CompareAndSwap(observed, current); observed = maximum.Load() {
			}
			if current == concurrency {
				gateOnce.Do(func() { close(gate) })
			}
			select {
			case <-gate:
			case <-ctx.Done():
				active.Add(-1)
				return ctx.Err()
			}
			time.Sleep(10 * time.Millisecond)
			active.Add(-1)
			return nil
		},
	}
	module := newCleanupTestModule(t, repository, store, concurrency)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Completed != len(tasks) || maximum.Load() != concurrency {
		t.Fatalf("RunOnce() stats = %+v, maximum concurrency = %d", stats, maximum.Load())
	}
}

func TestModuleDiscoversStagingObjectsAndMultipartUploads(t *testing.T) {
	rawTenant := cleanupTestTenant
	publicTenant := "ten_" + rawTenant
	jobID := ulid.Make().String()
	attemptID := ulid.Make().String()
	artifactID := ulid.Make().String()
	old := cleanupTestNow.Add(-20 * time.Minute)
	recent := cleanupTestNow.Add(-time.Minute)
	inputKey := "tenants/" + publicTenant + "/input-staging/" + artifactID
	preparationKey := "tenants/" + publicTenant + "/input-preparation-staging/" + jobID + "/" + artifactID
	completionKey := "staging/provider-completions/tenants/" + rawTenant + "/jobs/" + jobID +
		"/attempts/" + attemptID + "/outputs/0000"
	repository := &recordingCleanupRepository{}
	store := &recordingCleanupStore{
		objects: []artifact.ObjectInfo{
			{Key: inputKey, SizeBytes: 1, LastModified: old},
			{Key: completionKey, SizeBytes: 1, LastModified: old},
			{Key: "tenants/" + publicTenant + "/input-staging/recent", SizeBytes: 1, LastModified: recent},
		},
		uploads: []artifact.MultipartUpload{
			{Key: preparationKey, UploadID: "upload-1", InitiatedAt: old},
			{Key: completionKey, UploadID: "upload-2", InitiatedAt: old},
		},
	}
	module := newCleanupTestModule(t, repository, store, 2)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Discovered != 4 || stats.Enqueued != 4 || stats.Claimed != 0 {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	tasks := repository.enqueuedSnapshot()
	identities := make(map[string]Task, len(tasks))
	for _, task := range tasks {
		identities[task.ObjectKind+"\x00"+task.ObjectKey+"\x00"+task.UploadID] = task
		if task.TenantID != rawTenant || task.Store != cleanupTestStore || task.Status != TaskStatusPending {
			t.Fatalf("discovered task = %+v", task)
		}
	}
	for _, identity := range []string{
		ObjectKindStaging + "\x00" + inputKey + "\x00",
		ObjectKindStaging + "\x00" + completionKey + "\x00",
		ObjectKindMultipart + "\x00" + preparationKey + "\x00upload-1",
		ObjectKindMultipart + "\x00" + completionKey + "\x00upload-2",
	} {
		if _, exists := identities[identity]; !exists {
			t.Errorf("missing discovered cleanup identity %q", identity)
		}
	}
}

func newCleanupTestModule(
	t *testing.T,
	repository Repository,
	store artifact.ObjectStore,
	concurrency int,
) *Module {
	t.Helper()
	clock := testkit.NewManualClock(cleanupTestNow)
	module, err := NewModule(Config{
		Owner: cleanupTestOwner, StoreName: cleanupTestStore, BatchSize: 16, Concurrency: concurrency,
		Lease: 5 * time.Minute, OperationTimeout: 2 * time.Second, PollInterval: time.Second,
		MinimumBackoff: time.Second, MaximumBackoff: time.Minute, DiscoveryGrace: 10 * time.Minute,
	}, repository, store, idgen.NewULIDGenerator(clock), clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func newClaimedCleanupTask(kind string) Task {
	id := ulid.Make().String()
	task := Task{
		ID: id, TenantID: cleanupTestTenant, Store: cleanupTestStore,
		ObjectKey:  "tenants/" + cleanupTestTenant + "/artifacts/" + id,
		ObjectKind: kind, Reason: "test_cleanup", Status: TaskStatusDeleting, AttemptCount: 1,
		NextAttemptAt: cleanupTestNow, LeaseOwner: cleanupTestOwner, LeaseExpiresAt: cleanupTestNow.Add(time.Minute),
		CreatedAt: cleanupTestNow, UpdatedAt: cleanupTestNow,
	}
	switch kind {
	case ObjectKindArtifact:
		task.ArtifactID = ulid.Make().String()
	case ObjectKindMultipart:
		task.UploadID = "upload-1"
	}
	return task
}

func assertCleanupCalls(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("cleanup calls = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("cleanup calls = %v, want %v", got, want)
		}
	}
}

type cleanupCallRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (recorder *cleanupCallRecorder) add(value string) {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	recorder.calls = append(recorder.calls, value)
	recorder.mu.Unlock()
}

func (recorder *cleanupCallRecorder) snapshot() []string {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return append([]string(nil), recorder.calls...)
}

type recordingCleanupRepository struct {
	mu             sync.Mutex
	recorder       *cleanupCallRecorder
	discovered     []Candidate
	discoverErr    error
	claimBatches   [][]Task
	claimIndex     int
	enqueued       []Task
	prepareErr     error
	completeErrors []error
	completeIndex  int
	deferred       []DeferRequest
	retries        []RetryRequest
}

func (repository *recordingCleanupRepository) Discover(context.Context, DiscoverRequest) ([]Candidate, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return append([]Candidate(nil), repository.discovered...), repository.discoverErr
}

func (repository *recordingCleanupRepository) Enqueue(_ context.Context, tasks []Task) error {
	repository.mu.Lock()
	repository.enqueued = append(repository.enqueued, tasks...)
	repository.mu.Unlock()
	return nil
}

func (repository *recordingCleanupRepository) Claim(context.Context, ClaimRequest) ([]Task, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if repository.claimIndex >= len(repository.claimBatches) {
		return nil, nil
	}
	tasks := append([]Task(nil), repository.claimBatches[repository.claimIndex]...)
	repository.claimIndex++
	return tasks, nil
}

func (repository *recordingCleanupRepository) Prepare(_ context.Context, task Task) error {
	repository.recorder.add("prepare:" + task.ID)
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.prepareErr
}

func (repository *recordingCleanupRepository) Complete(_ context.Context, task Task) error {
	repository.recorder.add("complete:" + task.ID)
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if repository.completeIndex >= len(repository.completeErrors) {
		return nil
	}
	err := repository.completeErrors[repository.completeIndex]
	repository.completeIndex++
	return err
}

func (repository *recordingCleanupRepository) Defer(_ context.Context, request DeferRequest) error {
	repository.recorder.add("defer:" + request.ID)
	repository.mu.Lock()
	repository.deferred = append(repository.deferred, request)
	repository.mu.Unlock()
	return nil
}

func (repository *recordingCleanupRepository) Retry(_ context.Context, request RetryRequest) error {
	repository.recorder.add("retry:" + request.ID)
	repository.mu.Lock()
	repository.retries = append(repository.retries, request)
	repository.mu.Unlock()
	return nil
}

func (repository *recordingCleanupRepository) retrySnapshot() []RetryRequest {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return append([]RetryRequest(nil), repository.retries...)
}

func (repository *recordingCleanupRepository) deferSnapshot() []DeferRequest {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return append([]DeferRequest(nil), repository.deferred...)
}

func (repository *recordingCleanupRepository) enqueuedSnapshot() []Task {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return append([]Task(nil), repository.enqueued...)
}

type recordingCleanupStore struct {
	recorder    *cleanupCallRecorder
	deleteFunc  func(context.Context, string) error
	abortFunc   func(context.Context, string, string) error
	objects     []artifact.ObjectInfo
	uploads     []artifact.MultipartUpload
	deleteCount atomic.Int32
}

func (*recordingCleanupStore) Put(context.Context, artifact.PutRequest) (artifact.StoredObject, error) {
	return artifact.StoredObject{}, errors.New("Put is not implemented by the cleanup test store")
}

func (*recordingCleanupStore) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, artifact.ErrObjectNotFound
}

func (store *recordingCleanupStore) Delete(ctx context.Context, key string) error {
	store.deleteCount.Add(1)
	store.recorder.add("delete:" + key)
	if store.deleteFunc != nil {
		return store.deleteFunc(ctx, key)
	}
	return nil
}

func (store *recordingCleanupStore) List(context.Context, string, int) ([]artifact.ObjectInfo, error) {
	return append([]artifact.ObjectInfo(nil), store.objects...), nil
}

func (store *recordingCleanupStore) ListIncompleteUploads(context.Context, string, int) ([]artifact.MultipartUpload, error) {
	return append([]artifact.MultipartUpload(nil), store.uploads...), nil
}

func (store *recordingCleanupStore) AbortMultipart(ctx context.Context, key, uploadID string) error {
	store.recorder.add("abort:" + key + ":" + uploadID)
	if store.abortFunc != nil {
		return store.abortFunc(ctx, key, uploadID)
	}
	return nil
}

var _ Repository = (*recordingCleanupRepository)(nil)
var _ artifact.ObjectStore = (*recordingCleanupStore)(nil)
var _ artifact.ObjectLister = (*recordingCleanupStore)(nil)
var _ artifact.MultipartLister = (*recordingCleanupStore)(nil)
var _ artifact.MultipartAborter = (*recordingCleanupStore)(nil)
