package artifact

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestProcessorHandoffRecordsBeforeReadingProviderSource(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validCompletionPlan()
	content := processorTestPNG(t, 4, 3)
	readBeforeHandoff := false
	source := &handoffTrackingReader{
		reader: bytes.NewReader(content),
		onRead: func() {
			if !repository.hasDurableHandoff() {
				readBeforeHandoff = true
			}
		},
	}
	completion := provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceInline,
		MediaType: "image/png",
		Inline:    source,
	}}}

	result, err := processor.Process(context.Background(), plan, completion)
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if readBeforeHandoff {
		t.Fatal("provider source was read before the durable handoff was recorded")
	}
	if result.Plan.Action != execution.PlanFinalize || repository.handoffStatus() != CompletionHandoffCommitted {
		t.Fatalf("completion result = %+v, handoff status = %s", result, repository.handoffStatus())
	}
}

func TestProcessorHandoffRecoveryBoundaryIncludesPersistenceWindow(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 5, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validCompletionPlan()
	deadline := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()

	if _, err := processor.Process(ctx, plan, inlineCompletion(processorTestPNG(t, 2, 3))); err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	repository.handoffMu.Lock()
	request := repository.beginRequest
	repository.handoffMu.Unlock()
	want := deadline.Add(2 * processor.config.PersistenceTimeout)
	if !request.RecoveryNotBefore.Equal(want) {
		t.Fatalf("recovery cutoff = %s, want deadline plus two persistence windows %s", request.RecoveryNotBefore, want)
	}
}

func TestProcessorTransferUsesPersistedRecoveryBoundary(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 7, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected evidence failure")
	}

	boundary := repository.handoff.Plan.Attempt.NextActionAt
	transferPlan := cloneExecutionPlan(repository.plan)
	transferPlan.Attempt.NextActionAt = clock.Now().Add(-time.Second)
	readsBefore := store.openCalls
	if _, err := processor.Transfer(context.Background(), transferPlan); !errors.Is(err, ErrCompletionHandoffNotReady) {
		t.Fatalf("early Transfer() error = %v, want ErrCompletionHandoffNotReady", err)
	}
	if store.openCalls != readsBefore || repository.commitCount != 0 {
		t.Fatalf("early Transfer() side effects: staging reads %d -> %d, commits %d",
			readsBefore, store.openCalls, repository.commitCount)
	}

	clock.Advance(boundary.Sub(clock.Now()))
	transferPlan.Attempt.NextActionAt = clock.Now().Add(time.Hour)
	result, err := processor.Transfer(context.Background(), transferPlan)
	if err != nil {
		t.Fatalf("Transfer() at persisted boundary error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || repository.commitCount != 1 {
		t.Fatalf("Transfer() at boundary result = %+v, commits = %d", result, repository.commitCount)
	}
}

func TestProcessorHandoffRecoversAfterEvidenceWriteFailureWithoutProvider(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 10, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validCompletionPlan()
	content := processorTestPNG(t, 5, 2)

	if _, err := processor.Process(context.Background(), plan, inlineCompletion(content)); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected handoff evidence failure")
	}
	stagingKey := repository.handoff.Outputs[0].StagingObjectKey
	if _, err := store.Open(context.Background(), stagingKey); err != nil {
		t.Fatalf("staging object was not durable after evidence failure: %v", err)
	}
	if repository.handoffStatus() != CompletionHandoffStaging {
		t.Fatalf("handoff status = %s, want STAGING", repository.handoffStatus())
	}

	// A restarted Processor has no provider source at all. Transfer must use
	// only the persisted handoff and Object Store evidence.
	restarted := newTestProcessor(t, repository, store, clock)
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatalf("Transfer() recovery error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || result.Plan.Attempt.Status != attempt.StatusSucceeded {
		t.Fatalf("recovered result plan = %+v", result.Plan)
	}
	if repository.handoffStatus() != CompletionHandoffCommitted {
		t.Fatalf("recovered handoff status = %s, want COMMITTED", repository.handoffStatus())
	}
	if _, err := store.Open(context.Background(), stagingKey); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("staging object was not cleaned up after recovery: %v", err)
	}
}

func TestProcessorHandoffRetryDoesNotReadExistingStagingSource(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 20, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validCompletionPlan()
	content := processorTestPNG(t, 3, 2)
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(content)); err == nil {
		t.Fatal("first Process() unexpectedly succeeded")
	}

	// The source is deliberately unreadable. The deterministic object left by
	// the first attempt is sufficient to finish the handoff.
	retrySource := &handoffFailingReader{}
	retry := provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceInline,
		MediaType: "image/png",
		Inline:    retrySource,
	}}}
	result, err := processor.Process(context.Background(), plan, retry)
	if err != nil {
		t.Fatalf("retry Process() error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || retrySource.reads != 0 {
		t.Fatalf("retry result = %+v, source reads = %d", result, retrySource.reads)
	}
}

func TestProcessorHandoffMultiOutputRetryOnlyReadsMissingProviderOutput(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 30, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validMultiOutputPlan()
	firstContent := processorTestPNG(t, 4, 3)
	secondContent := processorTestPNG(t, 2, 5)
	first := &handoffTrackingReader{reader: bytes.NewReader(firstContent), onRead: func() {}}
	failedSecond := &handoffFailingReader{}
	firstAttempt := provider.Completion{Outputs: []provider.OutputSource{
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: first},
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: failedSecond},
	}}
	if _, err := processor.Process(context.Background(), plan, firstAttempt); err == nil {
		t.Fatal("first multi-output Process() unexpectedly succeeded")
	}
	if failedSecond.reads == 0 || repository.handoff.Outputs[0].Evidence == nil || repository.handoff.Outputs[1].Evidence != nil {
		t.Fatalf("partial handoff = %+v, failed second reads = %d", repository.handoff, failedSecond.reads)
	}
	firstArtifactID := repository.artifacts[0].ID
	secondArtifactID := repository.artifacts[1].ID

	// The first output's provider stream is deliberately unusable on retry.
	// Its persisted staging evidence must be enough to finish that position.
	retryFirst := &handoffFailingReader{}
	retry := provider.Completion{Outputs: []provider.OutputSource{
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: retryFirst},
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(secondContent))},
	}}
	result, err := processor.Process(context.Background(), plan, retry)
	if err != nil {
		t.Fatalf("multi-output retry Process() error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || retryFirst.reads != 0 {
		t.Fatalf("retry result = %+v, first provider reads = %d", result, retryFirst.reads)
	}
	if repository.beginCount != 1 || repository.artifacts[0].ID != firstArtifactID || repository.artifacts[1].ID != secondArtifactID {
		t.Fatalf("retry created a second Artifact identity: begins=%d artifacts=%+v", repository.beginCount, repository.artifacts)
	}
}

func TestProcessorHandoffStagesLaterImagesAfterSourceFailure(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validMultiOutputPlan()
	content := processorTestPNG(t, 4, 3)
	completion := provider.Completion{Outputs: []provider.OutputSource{
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: &handoffFailingReader{}},
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(content))},
	}}
	if _, err := processor.Process(context.Background(), plan, completion); err == nil {
		t.Fatal("incomplete source was reported as a successful completion")
	}
	if repository.handoff.Outputs[0].Evidence != nil || repository.handoff.Outputs[1].Evidence == nil {
		t.Fatalf("later valid image lost after first source failed: %+v", repository.handoff.Outputs)
	}
	savedID := repository.artifacts[1].ID
	unused := &handoffFailingReader{}
	retry := provider.Completion{Outputs: []provider.OutputSource{
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(content))},
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: unused},
	}}
	result, err := processor.Process(context.Background(), plan, retry)
	if err != nil {
		t.Fatal(err)
	}
	if unused.reads != 0 || repository.artifacts[1].ID != savedID || len(result.Result.Artifacts) != 2 {
		t.Fatal("retry did not preserve the valid second image")
	}
}

func TestProcessorHandoffStopsLaterImagesOnEvidenceFailure(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	content := processorTestPNG(t, 4, 3)
	later := &handoffFailingReader{}
	completion := inlineCompletion(content)
	completion.Outputs = append(completion.Outputs, provider.OutputSource{
		Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: later,
	})
	_, err := processor.Process(context.Background(), validMultiOutputPlan(), completion)
	if err == nil || !strings.Contains(err.Error(), "injected handoff evidence failure") {
		t.Fatalf("Process() error = %v, want persistence failure", err)
	}
	if later.reads != 0 || repository.handoff.Outputs[1].Evidence != nil {
		t.Fatal("continued consuming provider images after persistence failure")
	}
}

func TestProcessorHandoffPublishesLaterImagesAfterUploadFailure(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	store.failPublishes = 1
	clock := testkit.NewManualClock(time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validMultiOutputPlan()
	content := processorTestPNG(t, 4, 3)
	completion := inlineCompletion(content)
	completion.Outputs = append(completion.Outputs, inlineCompletion(content).Outputs...)
	if _, err := processor.Process(context.Background(), plan, completion); err == nil {
		t.Fatal("failed upload was reported as a successful completion")
	}
	if repository.artifacts[0].Status != ContentFailed || repository.artifacts[1].Status != ContentAvailable {
		t.Fatalf("valid second image was not published: %+v", repository.artifacts)
	}
	saved := repository.artifacts[1]
	restarted := newTestProcessor(t, repository, store, clock)
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Result.Artifacts) != 2 || repository.artifacts[1] != saved {
		t.Fatal("recovery changed the already available second image")
	}
}

func TestProcessorTransferRejectsStagingEvidenceDriftBeforeArtifactMutation(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 13, 35, 0, 0, time.UTC)))
	store.failPublishes = 1
	plan := validCompletionPlan()
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 3, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected publish failure")
	}
	before := repository.artifactAt(0)
	stagingKey := repository.handoff.Outputs[0].StagingObjectKey
	store.replace(stagingKey, processorTestPNG(t, 7, 1))

	_, err := transferAtRecoveryBoundary(t, context.Background(), processor, repository, cloneExecutionPlan(repository.plan))
	if err == nil || !strings.Contains(err.Error(), "changed after persistence") {
		t.Fatalf("Transfer() error = %v, want staging evidence drift", err)
	}
	after := repository.artifactAt(0)
	if after.Status != before.Status || after.Version != before.Version {
		t.Fatalf("staging drift mutated Artifact: before=%+v after=%+v", before, after)
	}
}

func TestProcessorTransferReportsMissingStagingEvidence(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 13, 40, 0, 0, time.UTC)))
	store.failPublishes = 1
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected publish failure")
	}
	store.delete(repository.handoff.Outputs[0].StagingObjectKey)

	_, err := transferAtRecoveryBoundary(t, context.Background(), processor, repository, cloneExecutionPlan(repository.plan))
	if !errors.Is(err, ErrCompletionHandoffSourceUnavailable) {
		t.Fatalf("Transfer() error = %v, want ErrCompletionHandoffSourceUnavailable", err)
	}
}

func TestProcessorTransferUsesNoProviderFetcher(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 13, 45, 0, 0, time.UTC)))
	store.failPublishes = 1
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected publish failure")
	}
	fetcher := &countingRemoteFetcher{}
	processor.remote = fetcher
	if _, err := transferAtRecoveryBoundary(t, context.Background(), processor, repository, cloneExecutionPlan(repository.plan)); err != nil {
		t.Fatalf("Transfer() error = %v", err)
	}
	if fetcher.calls != 0 {
		t.Fatalf("Transfer() called provider fetcher %d times", fetcher.calls)
	}
}

func TestProcessorConcurrentTransferKeepsOneArtifactIdentity(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 13, 50, 0, 0, time.UTC)))
	store.failPublishes = 1
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected publish failure")
	}
	transferPlan := cloneExecutionPlan(repository.plan)
	artifactID := repository.artifacts[0].ID
	advanceToRecoveryBoundary(t, processor, repository)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := processor.Transfer(context.Background(), transferPlan)
			results <- err
		}()
	}
	var successes int
	for range 2 {
		if err := <-results; err == nil {
			successes++
		}
	}
	// A worker that starts after the first commit may observe the committed
	// Handoff and return the same result successfully. The durable transition,
	// rather than the number of successful callers, must remain unique.
	if successes < 1 {
		t.Fatal("concurrent Transfer() calls both failed")
	}
	if repository.beginCount != 1 || repository.commitCount != 1 || repository.artifacts[0].ID != artifactID {
		t.Fatalf("concurrent recovery changed durable identity: begins=%d commits=%d artifact=%+v",
			repository.beginCount, repository.commitCount, repository.artifacts[0])
	}
}

func TestProcessorTransferIsIdempotentAfterStagingCleanup(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 13, 55, 0, 0, time.UTC)))
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2))); err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	transferPlan := cloneExecutionPlan(repository.plan)
	transferPlan.Action = execution.PlanTransfer
	result, err := processor.Transfer(context.Background(), transferPlan)
	if err != nil {
		t.Fatalf("idempotent Transfer() error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || repository.handoffStatus() != CompletionHandoffCommitted {
		t.Fatalf("idempotent Transfer() result = %+v, handoff = %s", result, repository.handoffStatus())
	}
	if _, err := store.Open(context.Background(), repository.handoff.Outputs[0].StagingObjectKey); err == nil {
		t.Fatal("staging object unexpectedly remained after idempotent Transfer()")
	}
}

func TestProcessorTransferScansStagingObjectOnce(t *testing.T) {
	repository := newHandoffMemoryRepository()
	store := newHandoffObjectStore()
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 14, 0, 0, 0, time.UTC)))
	store.failPublishes = 1
	if _, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 4, 2))); err == nil {
		t.Fatal("Process() unexpectedly succeeded despite injected publish failure")
	}

	// During recovery a single Open is enough to hash and validate the object.
	// A second Open is deliberately made to fail; a two-pass implementation
	// would turn an otherwise recoverable handoff into an error.
	store.failOpenKey = repository.handoff.Outputs[0].StagingObjectKey
	store.failOpenOn = 4 // initial missing probe, validation, recovery scan, then old second pass
	if _, err := transferAtRecoveryBoundary(t, context.Background(), processor, repository, cloneExecutionPlan(repository.plan)); err != nil {
		t.Fatalf("Transfer() error = %v, want single-pass recovery (opens=%d byKey=%v)", err, store.openCalls, store.openByKey)
	}
}

func TestProcessorRejectsFinalObjectChecksumDrift(t *testing.T) {
	repository := newHandoffMemoryRepository()
	base := newHandoffObjectStore()
	store := &driftAfterPublishStore{
		handoffObjectStore: base,
		replacement:        processorTestPNG(t, 7, 1),
	}
	processor := newTestProcessor(t, repository, store, testkit.NewManualClock(time.Date(2026, 8, 30, 14, 5, 0, 0, time.UTC)))
	_, err := processor.Process(context.Background(), validCompletionPlan(), inlineCompletion(processorTestPNG(t, 3, 2)))
	if err == nil || !errors.Is(err, ErrObjectEvidenceChanged) {
		t.Fatalf("Process() error = %v, want final object evidence drift", err)
	}
	if got := repository.artifactAt(0).Status; got != ContentFailed {
		t.Fatalf("final object drift left Artifact in %s, want FAILED", got)
	}
}

type handoffMemoryRepository struct {
	*memoryRepository
	handoffMu    sync.Mutex
	handoff      *CompletionHandoff
	beginRequest BeginHandoffRequest
	failRecord   bool
}

func newHandoffMemoryRepository() *handoffMemoryRepository {
	return &handoffMemoryRepository{
		memoryRepository: &memoryRepository{},
	}
}

func validMultiOutputPlan() execution.Plan {
	plan := validCompletionPlan()
	plan.Job.ExpectedOutputs = 2
	plan.Job.Request.CountExplicit = true
	plan.Job.Request.Output.Count = 2

	return plan
}

func (repository *handoffMemoryRepository) BeginCompletionHandoff(_ context.Context, request BeginHandoffRequest) (CompletionHandoff, error) {
	if err := request.Validate(); err != nil {
		return CompletionHandoff{}, err
	}
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	repository.beginRequest = request
	if repository.handoff != nil {
		if !repository.handoff.Manifest.MatchesSource(request.Manifest) {
			return CompletionHandoff{}, ErrCompletionAlreadyBegun
		}
		repository.mu.Lock()
		defer repository.mu.Unlock()
		loaded := cloneMemoryHandoff(*repository.handoff)
		// Production retries lock the durable Artifact rows again, so the
		// handoff reflects any FAILED/AVAILABLE transition from the prior
		// attempt rather than replaying the original RESERVED snapshots.
		loaded.Plan = cloneExecutionPlan(repository.plan)
		loaded.Plan.Action = execution.PlanTransfer
		loaded.Artifacts = cloneSnapshots(repository.artifacts)
		return loaded, nil
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	now := request.Now.UTC()
	plan := cloneExecutionPlan(request.Plan)
	plan.Action = execution.PlanTransfer
	plan.Job.Status = job.StatusStoringArtifacts
	plan.Job.Version++
	plan.Job.UpdatedAt = now
	plan.Attempt.Status = attempt.StatusCompletionPending
	plan.Attempt.Version++
	plan.Attempt.NextActionAt = request.RecoveryNotBefore.UTC()
	plan.Attempt.UpdatedAt = now
	repository.plan = cloneExecutionPlan(plan)
	repository.manifest = request.Manifest
	repository.begun = true
	repository.beginCount++
	repository.artifacts = make([]Snapshot, len(request.Reservations))
	repository.statusPath = nil
	outputs := make([]CompletionHandoffOutput, len(request.Reservations))
	for position, reservation := range request.Reservations {
		stagingKey, err := CompletionStagingObjectKey(plan, position)
		if err != nil {
			return CompletionHandoff{}, err
		}
		repository.artifacts[position] = Snapshot{
			ID:        reservation.ArtifactID,
			TenantID:  plan.Job.TenantID,
			JobID:     plan.Job.ID,
			AttemptID: plan.Attempt.ID,
			Position:  position,
			Status:    ContentReserved,
			Version:   1,
			Store:     reservation.Store,
			ObjectKey: reservation.ObjectKey,
			MediaType: reservation.MediaType,
			CreatedAt: now,
			UpdatedAt: now,
		}
		repository.statusPath = append(repository.statusPath, ContentReserved)
		outputs[position] = CompletionHandoffOutput{
			Position:         position,
			ArtifactID:       reservation.ArtifactID,
			Store:            reservation.Store,
			StagingObjectKey: stagingKey,
		}
	}
	repository.handoff = &CompletionHandoff{
		Plan:      cloneExecutionPlan(plan),
		Manifest:  request.Manifest,
		Outputs:   outputs,
		Artifacts: cloneSnapshots(repository.artifacts),
		Status:    CompletionHandoffStaging,
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return cloneMemoryHandoff(*repository.handoff), nil
}

func (repository *handoffMemoryRepository) RecordCompletionHandoffOutput(_ context.Context, request RecordCompletionHandoffOutputRequest) (CompletionHandoff, error) {
	if err := request.Validate(); err != nil {
		return CompletionHandoff{}, err
	}
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	if repository.handoff == nil {
		return CompletionHandoff{}, ErrCompletionHandoffIncomplete
	}
	if repository.failRecord {
		repository.failRecord = false
		return CompletionHandoff{}, errors.New("injected handoff evidence failure")
	}
	if request.ExpectedVersion != repository.handoff.Version || request.Position >= len(repository.handoff.Outputs) {
		return CompletionHandoff{}, ErrStateConflict
	}
	descriptor := &repository.handoff.Outputs[request.Position]
	if descriptor.Evidence != nil {
		if sameStagedOutput(*descriptor.Evidence, request.Evidence) {
			return cloneMemoryHandoff(*repository.handoff), nil
		}
		return CompletionHandoff{}, ErrStateConflict
	}
	mediaType := repository.handoff.Manifest.OutputMediaTypes[request.Position]
	if mediaType == UnresolvedImageMediaType {
		if _, err := CanonicalImageMediaType(request.Evidence.Metadata.MediaType); err != nil {
			return CompletionHandoff{}, err
		}
		repository.mu.Lock()
		resolved := request.Evidence.Metadata.MediaType
		repository.handoff.Manifest.OutputMediaTypes[request.Position] = resolved
		repository.handoff.Artifacts[request.Position].MediaType = resolved
		repository.artifacts[request.Position].MediaType = resolved
		repository.artifacts[request.Position].Version++
		repository.artifacts[request.Position].UpdatedAt = request.Now.UTC()
		repository.handoff.Artifacts[request.Position] = repository.artifacts[request.Position]
		repository.manifest = repository.handoff.Manifest.Clone()
		repository.mu.Unlock()
	} else if request.Evidence.Metadata.MediaType != mediaType {
		return CompletionHandoff{}, ErrStateConflict
	}
	evidence := request.Evidence
	descriptor.Evidence = &evidence
	repository.handoff.Version++
	repository.handoff.UpdatedAt = request.Now.UTC()
	if allHandoffEvidenceRecorded(repository.handoff.Outputs) {
		repository.handoff.Status = CompletionHandoffReady
	}
	return cloneMemoryHandoff(*repository.handoff), nil
}

func (repository *handoffMemoryRepository) LoadCompletionHandoff(_ context.Context, plan execution.Plan) (CompletionHandoff, error) {
	if err := plan.Validate(); err != nil {
		return CompletionHandoff{}, err
	}
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	if repository.handoff == nil {
		return CompletionHandoff{}, ErrCompletionHandoffIncomplete
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	loaded := cloneMemoryHandoff(*repository.handoff)
	// Production loading joins the handoff row with the current locked
	// Artifact snapshots. Keep the in-memory adapter faithful after a partial
	// transfer has already moved an Artifact to FAILED or AVAILABLE.
	loaded.Plan = cloneExecutionPlan(repository.plan)
	loaded.Plan.Action = execution.PlanTransfer
	loaded.Artifacts = cloneSnapshots(repository.artifacts)
	return loaded, nil
}

func (repository *handoffMemoryRepository) CommitCompletion(ctx context.Context, request CommitRequest) (execution.CompletionProcessingResult, error) {
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	if err := request.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if repository.handoff != nil && repository.handoff.Status == CompletionHandoffCommitted {
		if !handoffArtifactsAvailable(repository.handoff.Artifacts) {
			return execution.CompletionProcessingResult{}, ErrStateConflict
		}
		expected := resultFromManifest(repository.handoff.Plan, repository.handoff.Manifest, repository.handoff.Artifacts)
		if !reflect.DeepEqual(expected, request.Result) {
			return execution.CompletionProcessingResult{}, ErrStateConflict
		}
		plan := cloneExecutionPlan(repository.plan)
		plan.Action = execution.PlanFinalize
		return execution.CompletionProcessingResult{
			Plan:           plan,
			Result:         expected,
			ReleasePermits: true,
		}, nil
	}
	result, err := repository.memoryRepository.CommitCompletion(ctx, request)
	if err != nil {
		return result, err
	}
	if repository.handoff != nil {
		repository.handoff.Status = CompletionHandoffCommitted
		repository.handoff.Version++
		repository.handoff.UpdatedAt = request.Now.UTC()
		repository.handoff.Plan = cloneExecutionPlan(result.Plan)
		repository.handoff.Plan.Action = execution.PlanTransfer
		repository.handoff.Artifacts = cloneSnapshots(request.Artifacts)
	}
	return result, nil
}

func (repository *handoffMemoryRepository) hasDurableHandoff() bool {
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	return repository.handoff != nil
}

func (repository *handoffMemoryRepository) handoffStatus() CompletionHandoffStatus {
	repository.handoffMu.Lock()
	defer repository.handoffMu.Unlock()
	if repository.handoff == nil {
		return ""
	}
	return repository.handoff.Status
}

func cloneMemoryHandoff(source CompletionHandoff) CompletionHandoff {
	clone := source
	clone.Plan = cloneExecutionPlan(source.Plan)
	clone.Manifest.OutputMediaTypes = append([]string(nil), source.Manifest.OutputMediaTypes...)
	clone.Manifest.UsageMeasurements = append([]media.UsageMeasurement(nil), source.Manifest.UsageMeasurements...)
	clone.Outputs = cloneMemoryHandoffOutputs(source.Outputs)
	clone.Artifacts = cloneSnapshots(source.Artifacts)
	return clone
}

func cloneMemoryHandoffOutputs(source []CompletionHandoffOutput) []CompletionHandoffOutput {
	cloned := make([]CompletionHandoffOutput, len(source))
	for position, output := range source {
		cloned[position] = output
		if output.Evidence != nil {
			evidence := *output.Evidence
			cloned[position].Evidence = &evidence
		}
	}
	return cloned
}

func allHandoffEvidenceRecorded(outputs []CompletionHandoffOutput) bool {
	if len(outputs) == 0 {
		return false
	}
	for _, output := range outputs {
		if output.Evidence == nil {
			return false
		}
	}
	return true
}

func transferAtRecoveryBoundary(
	t *testing.T,
	ctx context.Context,
	processor *Processor,
	repository *handoffMemoryRepository,
	plan execution.Plan,
) (execution.CompletionProcessingResult, error) {
	t.Helper()
	advanceToRecoveryBoundary(t, processor, repository)
	return processor.Transfer(ctx, plan)
}

func advanceToRecoveryBoundary(t *testing.T, processor *Processor, repository *handoffMemoryRepository) {
	t.Helper()
	manualClock, ok := processor.clock.(*testkit.ManualClock)
	if !ok {
		t.Fatalf("Processor clock has type %T, want *testkit.ManualClock", processor.clock)
	}
	repository.handoffMu.Lock()
	if repository.handoff == nil || repository.handoff.Plan.Attempt == nil {
		repository.handoffMu.Unlock()
		t.Fatal("completion handoff has no recovery boundary")
	}
	boundary := repository.handoff.Plan.Attempt.NextActionAt
	repository.handoffMu.Unlock()
	if wait := boundary.Sub(manualClock.Now()); wait > 0 {
		manualClock.Advance(wait)
	}
}

type handoffObjectStore struct {
	*memoryObjectStore
	openCalls   int
	openByKey   map[string]int
	failOpenKey string
	failOpenOn  int
}

func newHandoffObjectStore() *handoffObjectStore {
	return &handoffObjectStore{
		memoryObjectStore: &memoryObjectStore{objects: make(map[string][]byte)},
		openByKey:         make(map[string]int),
	}
}

func (store *handoffObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.openCalls++
	store.openByKey[key]++
	if key == store.failOpenKey && store.failOpenOn > 0 && store.openByKey[key] == store.failOpenOn {
		return nil, errors.New("injected Object Store open failure")
	}
	content, found := store.objects[key]
	if !found {
		return nil, ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), content...))), nil
}

type driftAfterPublishStore struct {
	*handoffObjectStore
	replacement []byte
}

func (store *driftAfterPublishStore) Publish(ctx context.Context, staged StoredObject, destinationKey string) (StoredObject, error) {
	result, err := store.handoffObjectStore.Publish(ctx, staged, destinationKey)
	if err == nil {
		store.replace(destinationKey, store.replacement)
	}
	return result, err
}

func (store *handoffObjectStore) replace(key string, content []byte) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.objects[key] = append([]byte(nil), content...)
}

func (store *handoffObjectStore) delete(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.objects, key)
}

type countingRemoteFetcher struct {
	mu    sync.Mutex
	calls int
}

func (fetcher *countingRemoteFetcher) Open(context.Context, string) (artifactfetch.Result, error) {
	fetcher.mu.Lock()
	fetcher.calls++
	fetcher.mu.Unlock()
	return artifactfetch.Result{}, errors.New("provider fetcher must not be called during Transfer")
}

type handoffTrackingReader struct {
	reader io.Reader
	onRead func()
}

func (reader *handoffTrackingReader) Read(buffer []byte) (int, error) {
	reader.onRead()
	return reader.reader.Read(buffer)
}

func (reader *handoffTrackingReader) Close() error { return nil }

type handoffFailingReader struct {
	reads int
}

func (reader *handoffFailingReader) Read([]byte) (int, error) {
	reader.reads++
	return 0, errors.New("provider source must not be read")
}

func (reader *handoffFailingReader) Close() error { return nil }

var _ Repository = (*handoffMemoryRepository)(nil)
var _ CompletionHandoffRepository = (*handoffMemoryRepository)(nil)
var _ StagingStore = (*handoffObjectStore)(nil)
var _ StagingStore = (*driftAfterPublishStore)(nil)
