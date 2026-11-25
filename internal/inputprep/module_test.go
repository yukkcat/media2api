package inputprep

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	localstore "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestModulePreparesFetchedImageAndPublishesArtifact(t *testing.T) {
	t.Parallel()

	content := inputPreparationPNG(t, 3, 2)
	module, repository, store := newInputPreparationTestModule(t, &stubFetcher{
		content: content, mediaType: "image/png",
	}, CompletionState{JobQueued: true, JobVersion: 2})

	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() error = %v", err)
	}
	if got := repository.transitionSequence(); got != "claim,start,verify,available,complete" {
		t.Fatalf("transition sequence = %q, failure = %+v", got, repository.failure)
	}
	if repository.completion == nil || repository.completion.Preparation.Width != 3 || repository.completion.Preparation.Height != 2 || repository.completion.Preparation.MediaType != "image/png" {
		t.Fatalf("completion = %+v", repository.completion)
	}
	published, err := store.Open(context.Background(), repository.initial.ObjectKey)
	if err != nil {
		t.Fatalf("open published Input Artifact: %v", err)
	}
	stored, readErr := io.ReadAll(published)
	closeErr := published.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(stored, content) {
		t.Fatalf("published bytes differ: read=%v close=%v bytes=%d", readErr, closeErr, len(stored))
	}
	if _, err := store.Open(context.Background(), stagingKey(repository.initial)); err == nil {
		t.Fatal("completed staging object was not removed")
	}
}

func TestModuleCleansCompletedStagingBeforeReturningMoreWork(t *testing.T) {
	t.Parallel()

	content := inputPreparationPNG(t, 2, 2)
	module, repository, store := newInputPreparationTestModule(t, &stubFetcher{
		content: content, mediaType: "image/png",
	}, CompletionState{MorePending: true, JobVersion: 1})

	err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
	if !errors.Is(err, ErrMoreWork) {
		t.Fatalf("PrepareInputs() error = %v, want ErrMoreWork", err)
	}
	if repository.completion == nil {
		t.Fatal("completed preparation was not persisted")
	}
	if _, err := store.Open(context.Background(), stagingKey(repository.initial)); err == nil {
		t.Fatal("staging object leaked when more preparations remained")
	}
}

func TestModuleClassifiesTransientFetchFailureForRetry(t *testing.T) {
	t.Parallel()

	module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{
		err: artifactfetch.ErrResolutionFailed,
	}, CompletionState{})

	err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
	if !errors.Is(err, artifactfetch.ErrResolutionFailed) {
		t.Fatalf("PrepareInputs() error = %v, want resolution failure", err)
	}
	if repository.retry == nil || repository.retry.Code != "input_fetch_unavailable" || !repository.retry.NextAttemptAt.Equal(inputPreparationNow.Add(3*time.Second)) {
		t.Fatalf("retry = %+v", repository.retry)
	}
	if repository.failure != nil || repository.completion != nil {
		t.Fatalf("transient failure became terminal: failure=%+v completion=%+v", repository.failure, repository.completion)
	}
}

func TestModuleClassifiesBlockedURLAsPermanentFailure(t *testing.T) {
	t.Parallel()

	module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{
		err: artifactfetch.ErrBlockedAddress,
	}, CompletionState{})

	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() error = %v, want durable terminal acknowledgement", err)
	}
	if repository.failure == nil || repository.failure.Code != "invalid_source_url" {
		t.Fatalf("failure = %+v", repository.failure)
	}
	if repository.retry != nil || repository.completion != nil {
		t.Fatalf("permanent failure was retried/completed: retry=%+v completion=%+v", repository.retry, repository.completion)
	}
}

type stubFetcher struct {
	content   []byte
	mediaType string
	err       error
}

func (fetcher *stubFetcher) Open(context.Context, string) (artifactfetch.Result, error) {
	if fetcher.err != nil {
		return artifactfetch.Result{}, fetcher.err
	}
	return artifactfetch.Result{
		Body:          io.NopCloser(bytes.NewReader(fetcher.content)),
		MediaType:     fetcher.mediaType,
		ContentLength: int64(len(fetcher.content)),
	}, nil
}

type memoryPreparationRepository struct {
	initial         Preparation
	current         Preparation
	completionState CompletionState
	transitions     []string
	retry           *RetryRequest
	failure         *FailureRequest
	completion      *CompletionRequest
}

func (repository *memoryPreparationRepository) ClaimForJob(_ context.Context, request ClaimRequest) (Preparation, bool, error) {
	if err := request.Validate(); err != nil {
		return Preparation{}, false, err
	}
	if request.TenantID != repository.current.TenantID || request.JobID != repository.current.JobID {
		return Preparation{}, false, nil
	}
	current := repository.current
	current.Status = StatusFetching
	current.AttemptCount++
	current.LeaseOwner = request.LeaseOwner
	current.LeaseExpiresAt = request.LeaseExpiresAt
	current.Version++
	current.UpdatedAt = request.Now
	repository.current = current
	repository.transitions = append(repository.transitions, "claim")
	return current, true, nil
}

func (repository *memoryPreparationRepository) StartTransfer(_ context.Context, request TransitionRequest) (Preparation, error) {
	if err := request.Validate(); err != nil {
		return Preparation{}, err
	}
	current := request.Preparation
	current.ArtifactStatus = artifact.ContentTransferring
	current.ArtifactVersion++
	current.UpdatedAt = request.Now
	repository.current = current
	repository.transitions = append(repository.transitions, "start")
	return current, nil
}

func (repository *memoryPreparationRepository) MarkVerifying(_ context.Context, request MarkVerifyingRequest) (Preparation, error) {
	if err := request.Validate(); err != nil {
		return Preparation{}, err
	}
	if err := request.Stored.Validate(); err != nil {
		return Preparation{}, err
	}
	current := request.Preparation
	current.ArtifactStatus = artifact.ContentVerifying
	current.ArtifactVersion++
	current.SizeBytes = request.Stored.SizeBytes
	current.ChecksumSHA256 = request.Stored.ChecksumSHA256
	current.UpdatedAt = request.Now
	repository.current = current
	repository.transitions = append(repository.transitions, "verify")
	return current, nil
}

func (repository *memoryPreparationRepository) MarkAvailable(_ context.Context, request MarkAvailableRequest) (Preparation, error) {
	if err := request.Validate(); err != nil {
		return Preparation{}, err
	}
	if err := request.Metadata.Validate(media.KindImage); err != nil {
		return Preparation{}, err
	}
	current := request.Preparation
	current.ArtifactStatus = artifact.ContentAvailable
	current.ArtifactVersion++
	current.MediaType = request.Metadata.MediaType
	current.Width = request.Metadata.Width
	current.Height = request.Metadata.Height
	current.DurationMillis = request.Metadata.DurationMillis
	current.UpdatedAt = request.Now
	repository.current = current
	repository.transitions = append(repository.transitions, "available")
	return current, nil
}

func (repository *memoryPreparationRepository) MarkRetry(_ context.Context, request RetryRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	copy := request
	repository.retry = &copy
	repository.transitions = append(repository.transitions, "retry")
	return nil
}

func (repository *memoryPreparationRepository) MarkFailed(_ context.Context, request FailureRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	copy := request
	repository.failure = &copy
	repository.transitions = append(repository.transitions, "failed")
	return nil
}

func (repository *memoryPreparationRepository) Complete(_ context.Context, request CompletionRequest) (CompletionState, error) {
	if err := request.Validate(); err != nil {
		return CompletionState{}, err
	}
	copy := request
	repository.completion = &copy
	repository.transitions = append(repository.transitions, "complete")
	return repository.completionState, nil
}

func (repository *memoryPreparationRepository) transitionSequence() string {
	var result string
	for index, transition := range repository.transitions {
		if index != 0 {
			result += ","
		}
		result += transition
	}
	return result
}

func newInputPreparationTestModule(
	t *testing.T,
	fetcher Fetcher,
	completion CompletionState,
) (*Module, *memoryPreparationRepository, artifact.StagingStore) {
	t.Helper()
	preparation := validInputPreparation()
	repository := &memoryPreparationRepository{
		initial: preparation, current: preparation, completionState: completion,
	}
	store, err := localstore.New(t.TempDir())
	if err != nil {
		t.Fatalf("new Local Object Store: %v", err)
	}
	validator, err := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1_000, MaxDimension: 100})
	if err != nil {
		t.Fatalf("new image Validator: %v", err)
	}
	clock := testkit.NewManualClock(inputPreparationNow)
	module, err := NewModule(repository, store, fetcher, validator, idgen.NewULIDGenerator(clock), clock, Config{
		StoreName: "local", MaxObjectBytes: 1 << 20, RetryDelay: 3 * time.Second, PersistenceTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module, repository, store
}

func validInputPreparation() Preparation {
	return Preparation{
		TenantID:          inputPreparationIDs[0],
		JobID:             inputPreparationIDs[1],
		ArtifactID:        inputPreparationIDs[2],
		Role:              "INPUT",
		Position:          0,
		SourceURL:         "https://cdn.example.test/input.png",
		DeclaredMediaType: "image/png",
		Status:            StatusPending,
		Version:           1,
		Store:             "local",
		ObjectKey:         "tenants/" + inputPreparationIDs[0] + "/input-artifacts/" + inputPreparationIDs[2],
		ArtifactStatus:    artifact.ContentReserved,
		ArtifactVersion:   1,
		CreatedAt:         inputPreparationNow,
		UpdatedAt:         inputPreparationNow,
	}
}

func validInputPreparationReservation() scheduling.Reservation {
	return scheduling.Reservation{
		Item: scheduling.WorkItem{
			SchemaVersion: scheduling.WorkItemSchemaVersion,
			OutboxID:      inputPreparationIDs[3],
			JobID:         inputPreparationIDs[1],
			JobVersion:    1,
			TenantID:      inputPreparationIDs[0],
			Action:        scheduling.ActionPrepareInputs,
			Priority:      scheduling.MinimumPriority,
			AvailableAt:   inputPreparationNow,
		},
		Lease: scheduling.ActionLease{
			Domain:     "m2a:{img:000}",
			JobID:      inputPreparationIDs[1],
			OutboxID:   inputPreparationIDs[3],
			JobVersion: 1,
			Token:      "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
			ExpiresAt:  inputPreparationNow.Add(time.Minute),
		},
		ReservedAt: inputPreparationNow,
	}
}

func stagingKey(preparation Preparation) string {
	return "tenants/" + preparation.TenantID + "/input-preparation-staging/" + preparation.JobID + "/" + preparation.ArtifactID
}

func inputPreparationPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	value := image.NewRGBA(image.Rect(0, 0, width, height))
	value.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, value); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buffer.Bytes()
}

var inputPreparationNow = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

var inputPreparationIDs = [...]string{
	"01J6FH8K9M7N2Q4R6S8T0V1W3X",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Y",
	"01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	"01J6FH8K9M7N2Q4R6S8T0V1W30",
}
