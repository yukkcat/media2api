package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestProcessorMaterializesInlinePNGAndCommitsCompletion(t *testing.T) {
	t.Parallel()

	processor, repository, store := newProcessorFixture(t)
	content := processorTestPNG(t, 4, 3)
	completion := inlineCompletion(content)
	completion.RevisedPrompt = "revised durable image"
	completion.ProviderRequestID = "provider-request-1"

	result, err := processor.Process(context.Background(), validCompletionPlan(), completion)
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if !result.ReleasePermits || result.Plan.Action != execution.PlanFinalize ||
		result.Plan.Job.Status != job.StatusFinalizing || result.Plan.Attempt.Status != attempt.StatusSucceeded {
		t.Fatalf("Completion result plan = %+v", result)
	}
	if len(result.Result.Artifacts) != 1 {
		t.Fatalf("result Artifacts = %d, want 1", len(result.Result.Artifacts))
	}
	output := result.Result.Artifacts[0]
	if output.Width != 4 || output.Height != 3 || output.MediaType != "image/png" || output.SizeBytes != int64(len(content)) {
		t.Fatalf("result Artifact = %+v", output)
	}
	stored := repository.artifactAt(0)
	if stored.Status != ContentAvailable || stored.ID != output.ArtifactID || stored.ChecksumSHA256 != sha256.Sum256(content) {
		t.Fatalf("durable Artifact = %+v", stored)
	}
	reader, err := store.Open(context.Background(), stored.ObjectKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	got, _ := io.ReadAll(reader)
	_ = reader.Close()
	if !bytes.Equal(got, content) {
		t.Fatal("Object Store bytes differ from provider output")
	}
	if want := []ContentStatus{ContentReserved, ContentTransferring, ContentVerifying, ContentAvailable}; !reflect.DeepEqual(repository.statuses(), want) {
		t.Fatalf("Artifact status path = %v, want %v", repository.statuses(), want)
	}
}

func TestProcessorPublishesRequestedImageEncoding(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		sourceMIME   string
		outputFormat string
		wantFormat   string
		preserve     bool
	}{
		{name: "unprocessed PNG", sourceMIME: "image/png", outputFormat: "NONE", wantFormat: "png", preserve: true},
		{name: "already PNG", sourceMIME: "image/png", outputFormat: "PNG", wantFormat: "png", preserve: true},
		{name: "JPEG to PNG", sourceMIME: "image/jpeg", outputFormat: "PNG", wantFormat: "png"},
		{name: "PNG to JPEG", sourceMIME: "image/png", outputFormat: "JPEG", wantFormat: "jpeg"},
		{name: "PNG to WebP", sourceMIME: "image/png", outputFormat: "WEBP", wantFormat: "webp"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			processor, repository, store := newProcessorFixture(t)
			content := processorTestPNG(t, 32, 24)
			if test.sourceMIME == "image/jpeg" {
				decoded, err := png.Decode(bytes.NewReader(content))
				if err != nil {
					t.Fatal(err)
				}
				var buffer bytes.Buffer
				if err := jpeg.Encode(&buffer, decoded, nil); err != nil {
					t.Fatal(err)
				}
				content = buffer.Bytes()
			}
			plan := validCompletionPlan()
			plan.Attempt.Route.ProcessingPolicy.Media.OutputFormat = test.outputFormat
			completion := inlineCompletion(content)
			completion.Outputs[0].MediaType = test.sourceMIME
			result, err := processor.Process(context.Background(), plan, completion)
			if err != nil {
				t.Fatalf("Process() error = %v", err)
			}
			if len(result.Result.Artifacts) != 1 {
				t.Fatalf("Artifacts = %d, want 1", len(result.Result.Artifacts))
			}
			stored := repository.artifactAt(0)
			reader, err := store.Open(context.Background(), stored.ObjectKey)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(reader)
			closeErr := reader.Close()
			if err != nil || closeErr != nil {
				t.Fatalf("read stored image: %v, close: %v", err, closeErr)
			}
			decoded, format, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("decode stored image: %v", err)
			}
			if format != test.wantFormat || decoded.Bounds().Dx() != 32 || decoded.Bounds().Dy() != 24 {
				t.Fatalf("stored image = %s %v, want %s 32x24", format, decoded.Bounds(), test.wantFormat)
			}
			wantMIME := "image/" + test.wantFormat
			output := result.Result.Artifacts[0]
			if output.MediaType != wantMIME || output.Width != 32 || output.Height != 24 || output.SizeBytes != int64(len(data)) {
				t.Fatalf("response metadata does not match stored encoding: %+v", output)
			}
			if stored.Status != ContentAvailable || stored.MediaType != wantMIME || stored.Width != 32 || stored.Height != 24 ||
				stored.SizeBytes != int64(len(data)) || stored.ChecksumSHA256 != sha256.Sum256(data) {
				t.Fatalf("durable metadata does not match stored encoding: %+v", stored)
			}
			if bytes.Equal(data, content) != test.preserve {
				t.Fatalf("original byte preservation = %t, want %t", bytes.Equal(data, content), test.preserve)
			}
			if test.outputFormat == "JPEG" {
				r, g, b, a := decoded.At(31, 23).RGBA()
				if r < 0xf000 || g < 0xf000 || b < 0xf000 || a != 0xffff {
					t.Fatalf("transparent background became RGBA(%d,%d,%d,%d), want white", r, g, b, a)
				}
			}
			if test.outputFormat == "WEBP" {
				_, _, _, a := decoded.At(31, 23).RGBA()
				if a != 0 {
					t.Fatalf("WebP lost transparency: alpha = %d", a)
				}
			}
		})
	}
}

func TestProcessorAppliesOutputRetentionPolicyAtPublication(t *testing.T) {
	t.Parallel()

	processor, repository, _ := newProcessorFixture(t)
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.ArtifactURLTTLSeconds = 600
	hours := 2
	plan.Attempt.Route.ProcessingPolicy.Media.OutputRetentionHours = &hours
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 2, 2))); err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	want := time.Date(2026, 8, 30, 14, 0, 0, 0, time.UTC)
	if !repository.lastAvailable.ExpiresAt.Equal(want) {
		t.Fatalf("output expiry = %v, want %v", repository.lastAvailable.ExpiresAt, want)
	}

	retainedProcessor, retainedRepository, _ := newProcessorFixture(t)
	retainedPlan := validCompletionPlan()
	retainedPlan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveManaged
	if _, err := retainedProcessor.Process(context.Background(), retainedPlan, inlineCompletion(processorTestPNG(t, 2, 2))); err != nil {
		t.Fatalf("retained Process() error = %v", err)
	}
	if !retainedRepository.lastAvailable.ExpiresAt.IsZero() {
		t.Fatalf("retained output expiry = %v, want zero", retainedRepository.lastAvailable.ExpiresAt)
	}
}

func TestProcessorRetriesTransferWithSameArtifactAndAttempt(t *testing.T) {
	t.Parallel()

	processor, repository, store := newProcessorFixture(t)
	store.failPublishes = 1
	plan := validCompletionPlan()
	content := processorTestPNG(t, 2, 2)

	_, firstErr := processor.Process(context.Background(), plan, inlineCompletion(content))
	if firstErr == nil {
		t.Fatal("first Process() unexpectedly succeeded")
	}
	failed := repository.artifactAt(0)
	if failed.Status != ContentFailed || repository.commitCount != 0 {
		t.Fatalf("failed transfer state = Artifact:%s commits:%d", failed.Status, repository.commitCount)
	}

	result, err := processor.Process(context.Background(), plan, inlineCompletion(content))
	if err != nil {
		t.Fatalf("retry Process() error = %v", err)
	}
	available := repository.artifactAt(0)
	if available.ID != failed.ID || available.ObjectKey != failed.ObjectKey ||
		result.Plan.Attempt.ID != plan.Attempt.ID || repository.beginCount != 1 || repository.commitCount != 1 {
		t.Fatalf("retry changed paid identity: before=%+v after=%+v plan=%+v", failed, available, result.Plan.Attempt)
	}
	if want := []ContentStatus{
		ContentReserved,
		ContentTransferring,
		ContentFailed,
		ContentTransferring,
		ContentVerifying,
		ContentAvailable,
	}; !reflect.DeepEqual(repository.statuses(), want) {
		t.Fatalf("retry status path = %v, want %v", repository.statuses(), want)
	}
}

func TestProcessorResumesTransferAfterRestartWithoutProviderSource(t *testing.T) {
	t.Parallel()

	processor, repository, store := newProcessorFixture(t)
	store.failPublishes = 1
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputFormat = "JPEG"
	content := processorTestPNG(t, 5, 2)
	stream := io.NopCloser(bytes.NewReader(content))
	completion := provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceInline,
		MediaType: "image/png",
		Inline:    stream,
	}}}

	if _, err := processor.Process(context.Background(), plan, completion); err == nil {
		t.Fatal("Process() unexpectedly completed despite injected publish failure")
	}
	_ = stream.Close()
	if repository.plan.Action != execution.PlanTransfer ||
		repository.plan.Attempt.Status != attempt.StatusCompletionPending || repository.beginCount != 1 {
		t.Fatalf("durable transfer hand-off = plan:%+v begins:%d", repository.plan, repository.beginCount)
	}
	stagingKey := repository.handoff.Outputs[0].StagingObjectKey
	stagedReader, err := store.Open(context.Background(), stagingKey)
	if err != nil {
		t.Fatalf("durable staged bytes are unavailable: %v", err)
	}
	stagedBytes, err := io.ReadAll(stagedReader)
	closeErr := stagedReader.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("read staged image: %v, close: %v", err, closeErr)
	}
	if _, err := jpeg.Decode(bytes.NewReader(stagedBytes)); err != nil {
		t.Fatalf("staging did not persist converted JPEG: %v", err)
	}

	restartClock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 5, 0, 0, time.UTC))
	restarted := newTestProcessor(t, repository, store, restartClock)
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatalf("Transfer() after restart error = %v", err)
	}
	if result.Plan.Action != execution.PlanFinalize || result.Plan.Attempt.Status != attempt.StatusSucceeded ||
		result.Result.Artifacts[0].Width != 5 || result.Result.Artifacts[0].Height != 2 || result.Result.Artifacts[0].MediaType != "image/jpeg" {
		t.Fatalf("restarted transfer result = %+v", result)
	}
	if repository.beginCount != 1 || repository.commitCount != 1 {
		t.Fatalf("restart repeated completion start: begins:%d commits:%d", repository.beginCount, repository.commitCount)
	}
	if stored := repository.artifactAt(0); stored.ChecksumSHA256 != sha256.Sum256(stagedBytes) || stored.SizeBytes != int64(len(stagedBytes)) {
		t.Fatalf("restart changed the already encoded image: %+v", stored)
	}
	if _, err := store.Open(context.Background(), stagingKey); err == nil {
		t.Fatal("published staging object was not cleaned up")
	}
}

func TestProcessorTransferRejectsObjectStoreDriftBeforeArtifactMutation(t *testing.T) {
	t.Parallel()

	processor, repository, store := newProcessorFixture(t)
	store.failPublishes = 1
	plan := validCompletionPlan()
	content := processorTestPNG(t, 3, 2)

	if _, err := processor.Process(context.Background(), plan, inlineCompletion(content)); err == nil {
		t.Fatal("Process() unexpectedly completed despite injected publish failure")
	}
	before := repository.artifactAt(0)
	restartClock := testkit.NewManualClock(time.Date(2026, 8, 30, 12, 5, 0, 0, time.UTC))
	restarted := newTestProcessorWithStoreName(t, repository, store, restartClock, "replacement")

	_, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err == nil || !strings.Contains(err.Error(), "belongs to Object Store") {
		t.Fatalf("Transfer() error = %v, want Object Store mismatch", err)
	}
	after := repository.artifactAt(0)
	if after.Status != before.Status || after.Version != before.Version {
		t.Fatalf("Object Store mismatch mutated Artifact: before=%+v after=%+v", before, after)
	}
}

func TestProcessorRejectsMissingRequiredOutputBeforeReservation(t *testing.T) {
	t.Parallel()

	processor, repository, _ := newProcessorFixture(t)
	plan := validCompletionPlan()
	plan.Job.ExpectedOutputs = 2

	plan.Job.Request.Output.Count = 2

	_, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 1, 1)))
	if err == nil || !strings.Contains(err.Error(), "REQUIRE_ALL") {
		t.Fatalf("Process() error = %v, want REQUIRE_ALL rejection", err)
	}
	if repository.beginCount != 0 {
		t.Fatalf("invalid output count began %d Completion transactions", repository.beginCount)
	}
}

func TestProcessorFailsClosedForUnconfiguredRemoteSourceWithoutPersistingURL(t *testing.T) {
	t.Parallel()

	processor, repository, _ := newProcessorFixture(t)
	secretURL := "https://provider.invalid/result.png?token=secret"
	completion := provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceRemoteURL,
		MediaType: "image/png",
		URL:       secretURL,
	}}}

	_, err := processor.Process(context.Background(), validCompletionPlan(), completion)
	if !errors.Is(err, ErrRemoteSourceUnsupported) {
		t.Fatalf("Process() error = %v, want unsupported remote source", err)
	}
	if !repository.hasDurableHandoff() {
		t.Fatal("provider completion was not durably associated before opening its source")
	}
	if strings.Contains(strings.Join(repository.handoff.Manifest.OutputMediaTypes, ","), secretURL) {
		t.Fatal("provider source URL entered durable Artifact state")
	}
}

func newProcessorFixture(t *testing.T) (*Processor, *handoffMemoryRepository, *memoryObjectStore) {
	t.Helper()
	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	manualClock := testkit.NewManualClock(now)
	repository := newHandoffMemoryRepository()
	store := &memoryObjectStore{objects: make(map[string][]byte)}
	return newTestProcessor(t, repository, store, manualClock), repository, store
}

func newTestProcessor(
	t *testing.T,
	repository Repository,
	store StagingStore,
	manualClock *testkit.ManualClock,
) *Processor {
	return newTestProcessorWithStoreName(t, repository, store, manualClock, "local")
}

func newTestProcessorWithStoreName(
	t *testing.T,
	repository Repository,
	store StagingStore,
	manualClock *testkit.ManualClock,
	storeName string,
) *Processor {
	t.Helper()
	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 1_000_000, MaxDimension: 4096})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	processor, err := NewProcessor(
		repository,
		store,
		nil,
		validator,
		idgen.NewULIDGenerator(manualClock),
		manualClock,
		ProcessorConfig{StoreName: storeName, MaxObjectBytes: 1 << 20, PersistenceTimeout: time.Second},
	)
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}
	return processor
}

func validCompletionPlan() execution.Plan {
	now := time.Date(2026, 8, 30, 11, 0, 0, 0, time.UTC)
	jobID := processorTestIDs[0]
	attemptID := processorTestIDs[5]
	retentionHours := 0
	return execution.Plan{
		Action:   execution.PlanSubmit,
		Priority: 1,
		Job: execution.JobSnapshot{
			ID:          jobID,
			TenantID:    processorTestIDs[1],
			ClientKeyID: processorTestIDs[2],

			PublicModelID:      processorTestIDs[3],
			ModelRevisionID:    processorTestIDs[4],
			SchedulingDomainID: "m2a:{img:000}",
			Status:             job.StatusRunning,
			Version:            2,

			PartialOutputPolicy: media.PartialRequireAll,
			ExpectedOutputs:     1,
			CreatedAt:           now,
			UpdatedAt:           now,
			Request: media.Request{
				RequestID:     "req_test",
				Kind:          media.KindImage,
				Operation:     media.OperationGenerate,
				PublicModelID: "image-pro",
				Prompt:        "durable image",
				CountExplicit: true,
				Output:        media.OutputOptions{Count: 1},
			},
		},
		Attempt: &execution.AttemptSnapshot{
			ID:                     attemptID,
			JobID:                  jobID,
			Sequence:               1,
			Status:                 attempt.StatusSubmitting,
			Version:                2,
			ProviderIdempotencyKey: "m2a-attempt-" + attemptID,
			SubmittedAt:            now,
			CreatedAt:              now,
			UpdatedAt:              now,
			Route: execution.RouteSnapshot{
				Protocol:        "FAKE",
				ChannelID:       processorTestIDs[6],
				CredentialID:    processorTestIDs[7],
				UpstreamModelID: "fake-image-v1",
				AdapterRevision: "fake/v1",
				ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{
					ReferenceTransport: "AUTO", Delivery: "FORCE_URL", OutputFormat: "NONE",
					Storage: "LOCAL", UploadTimeoutSeconds: 30,
					OutputSaveMode: channelpolicy.SaveManaged, OutputRetentionHours: &retentionHours, ArtifactURLTTLSeconds: 900,
				}},

				MaxChannelRemoteOperations: 3,
			},
		},
	}
}

func inlineCompletion(content []byte) provider.Completion {
	return provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceInline,
		MediaType: "image/png",
		Inline:    io.NopCloser(bytes.NewReader(content)),
	}}}
}

func processorTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	value := image.NewRGBA(image.Rect(0, 0, width, height))
	value.Set(0, 0, color.RGBA{G: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, value); err != nil {
		t.Fatalf("encode test PNG: %v", err)
	}
	return buffer.Bytes()
}

var processorTestIDs = [...]string{
	"01J6FH8K9M7N2Q4R6S8T0V1W3X",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Y",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	"01J6FH8K9M7N2Q4R6S8T0V1W30",
	"01J6FH8K9M7N2Q4R6S8T0V1W31",
	"01J6FH8K9M7N2Q4R6S8T0V1W32",
	"01J6FH8K9M7N2Q4R6S8T0V1W33",
	"01J6FH8K9M7N2Q4R6S8T0V1W34",
}

type memoryRepository struct {
	mu            sync.Mutex
	beginCount    int
	commitCount   int
	begun         bool
	plan          execution.Plan
	manifest      CompletionManifest
	artifacts     []Snapshot
	statusPath    []ContentStatus
	lastFailure   MarkFailedRequest
	lastAvailable MarkAvailableRequest
}

func (repository *memoryRepository) StartTransfer(_ context.Context, request TransitionRequest) (Snapshot, error) {
	if err := request.Validate(); err != nil {
		return Snapshot{}, err
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	current, err := repository.current(request.Artifact)
	if err != nil {
		return Snapshot{}, err
	}
	if err := current.Status.ValidateTransition(ContentTransferring); err != nil {
		return Snapshot{}, err
	}
	current.Status = ContentTransferring
	current.Version++
	current.UpdatedAt = request.Now
	repository.save(current)
	return current, nil
}

func (repository *memoryRepository) MarkVerifying(_ context.Context, request MarkVerifyingRequest) (Snapshot, error) {
	if err := request.Validate(); err != nil {
		return Snapshot{}, err
	}
	if err := request.Stored.Validate(); err != nil {
		return Snapshot{}, err
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	current, err := repository.current(request.Artifact)
	if err != nil {
		return Snapshot{}, err
	}
	if err := current.Status.ValidateTransition(ContentVerifying); err != nil {
		return Snapshot{}, err
	}
	if request.Stored.Key != current.ObjectKey {
		return Snapshot{}, errors.New("stored Object key differs from Artifact")
	}
	current.Status = ContentVerifying
	current.Version++
	current.SizeBytes = request.Stored.SizeBytes
	current.ChecksumSHA256 = request.Stored.ChecksumSHA256
	current.UpdatedAt = request.Now
	repository.save(current)
	return current, nil
}

func (repository *memoryRepository) MarkAvailable(_ context.Context, request MarkAvailableRequest) (Snapshot, error) {
	if err := request.Validate(); err != nil {
		return Snapshot{}, err
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	current, err := repository.current(request.Artifact)
	if err != nil {
		return Snapshot{}, err
	}
	if err := current.Status.ValidateTransition(ContentAvailable); err != nil {
		return Snapshot{}, err
	}
	if err := request.Metadata.Validate(media.KindImage); err != nil {
		return Snapshot{}, err
	}
	current.Status = ContentAvailable
	current.Version++
	current.MediaType = request.Metadata.MediaType
	current.Width = request.Metadata.Width
	current.Height = request.Metadata.Height
	current.DurationMillis = request.Metadata.DurationMillis
	current.UpdatedAt = request.Now
	repository.lastAvailable = request
	repository.save(current)
	return current, nil
}

func (repository *memoryRepository) MarkFailed(_ context.Context, request MarkFailedRequest) (Snapshot, error) {
	if err := request.Validate(); err != nil {
		return Snapshot{}, err
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	current, err := repository.current(request.Artifact)
	if err != nil {
		return Snapshot{}, err
	}
	if err := current.Status.ValidateTransition(ContentFailed); err != nil {
		return Snapshot{}, err
	}
	current.Status = ContentFailed
	current.Version++
	current.UpdatedAt = request.Now
	repository.lastFailure = request
	repository.save(current)
	return current, nil
}

func (repository *memoryRepository) CommitCompletion(_ context.Context, request CommitRequest) (execution.CompletionProcessingResult, error) {
	if err := request.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	var managed []media.ArtifactResult
	for _, a := range request.Result.Artifacts {
		if !a.External {
			managed = append(managed, a)
		}
	}
	for position, expected := range request.Artifacts {
		current, err := repository.current(expected)
		if err != nil || current.Status != ContentAvailable {
			return execution.CompletionProcessingResult{}, ErrStateConflict
		}
		if current.Version != expected.Version || current.ID != managed[position].ArtifactID {
			return execution.CompletionProcessingResult{}, ErrStateConflict
		}
	}
	plan := cloneExecutionPlan(request.Plan)
	plan.Action = execution.PlanFinalize
	plan.Job.Status = job.StatusFinalizing
	plan.Job.Version++
	plan.Job.UpdatedAt = request.Now
	plan.Attempt.Status = attempt.StatusSucceeded
	plan.Attempt.Version++
	plan.Attempt.TerminalAt = request.Now
	plan.Attempt.UpdatedAt = request.Now
	repository.plan = cloneExecutionPlan(plan)
	repository.commitCount++
	return execution.CompletionProcessingResult{Plan: plan, Result: request.Result, ReleasePermits: true}, nil
}

func (repository *memoryRepository) current(expected Snapshot) (Snapshot, error) {
	if expected.Position < 0 || expected.Position >= len(repository.artifacts) {
		return Snapshot{}, ErrStateConflict
	}
	current := repository.artifacts[expected.Position]
	if current.ID != expected.ID || current.Version != expected.Version || current.Status != expected.Status {
		return Snapshot{}, ErrStateConflict
	}
	return current, nil
}

func (repository *memoryRepository) save(snapshot Snapshot) {
	repository.artifacts[snapshot.Position] = snapshot
	repository.statusPath = append(repository.statusPath, snapshot.Status)
}

func (repository *memoryRepository) artifactAt(position int) Snapshot {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.artifacts[position]
}

func (repository *memoryRepository) statuses() []ContentStatus {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return append([]ContentStatus(nil), repository.statusPath...)
}

func cloneExecutionPlan(plan execution.Plan) execution.Plan {
	clone := plan
	if plan.Attempt != nil {
		attempt := *plan.Attempt
		clone.Attempt = &attempt
	}
	return clone
}

func cloneSnapshots(source []Snapshot) []Snapshot {
	return append([]Snapshot(nil), source...)
}

type memoryObjectStore struct {
	mu            sync.Mutex
	objects       map[string][]byte
	failPuts      int
	failPublishes int
}

func (store *memoryObjectStore) Put(_ context.Context, request PutRequest) (StoredObject, error) {
	if err := request.Validate(); err != nil {
		return StoredObject{}, err
	}
	content, err := io.ReadAll(io.LimitReader(request.Body, request.MaxBytes+1))
	if err != nil {
		return StoredObject{}, err
	}
	if int64(len(content)) > request.MaxBytes {
		return StoredObject{}, ErrObjectTooLarge
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.failPuts > 0 {
		store.failPuts--
		return StoredObject{}, errors.New("injected Object Store failure")
	}
	if existing, found := store.objects[request.Key]; found && !bytes.Equal(existing, content) {
		return StoredObject{}, ErrObjectConflict
	}
	store.objects[request.Key] = append([]byte(nil), content...)
	return StoredObject{Key: request.Key, SizeBytes: int64(len(content)), ChecksumSHA256: sha256.Sum256(content)}, nil
}

func (store *memoryObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	content, found := store.objects[key]
	if !found {
		return nil, ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), content...))), nil
}

func (store *memoryObjectStore) Delete(_ context.Context, key string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.objects, key)
	return nil
}

func (store *memoryObjectStore) Publish(_ context.Context, staged StoredObject, destinationKey string) (StoredObject, error) {
	if err := staged.Validate(); err != nil {
		return StoredObject{}, err
	}
	if err := ValidateObjectKey(destinationKey); err != nil {
		return StoredObject{}, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.failPublishes > 0 {
		store.failPublishes--
		return StoredObject{}, errors.New("injected Object Store publish failure")
	}
	expected := func(content []byte) bool {
		return int64(len(content)) == staged.SizeBytes && sha256.Sum256(content) == staged.ChecksumSHA256
	}
	if content, found := store.objects[staged.Key]; found {
		if !expected(content) {
			return StoredObject{}, ErrObjectConflict
		}
		if existing, destinationExists := store.objects[destinationKey]; destinationExists && !bytes.Equal(existing, content) {
			return StoredObject{}, ErrObjectConflict
		}
		store.objects[destinationKey] = append([]byte(nil), content...)
		return StoredObject{Key: destinationKey, SizeBytes: staged.SizeBytes, ChecksumSHA256: staged.ChecksumSHA256}, nil
	}
	if content, found := store.objects[destinationKey]; found && expected(content) {
		return StoredObject{Key: destinationKey, SizeBytes: staged.SizeBytes, ChecksumSHA256: staged.ChecksumSHA256}, nil
	}
	return StoredObject{}, ErrObjectNotFound
}

var _ StagingStore = (*memoryObjectStore)(nil)
