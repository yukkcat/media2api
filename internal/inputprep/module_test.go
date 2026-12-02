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
	var delayed *RetryError
	if !errors.As(err, &delayed) || !delayed.RetryAt.Equal(repository.retry.NextAttemptAt) {
		t.Fatalf("retry schedule was not propagated to the Worker: %v", err)
	}
	if repository.failure != nil || repository.completion != nil {
		t.Fatalf("transient failure became terminal: failure=%+v completion=%+v", repository.failure, repository.completion)
	}
}

func TestModuleRetriesResponseLengthAndEmptyEvidence(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		result    artifactfetch.Result
		openErr   error
		wantCause error
	}{
		{
			name:      "reader open reports truncated response",
			openErr:   artifactfetch.ErrContentLength,
			wantCause: artifactfetch.ErrContentLength,
		},
		{
			name:      "reader open reports empty response",
			openErr:   artifactfetch.ErrEmptyResponse,
			wantCause: artifactfetch.ErrEmptyResponse,
		},
		{
			name: "body ends before declared length",
			result: artifactfetch.Result{
				Body:      io.NopCloser(bytes.NewReader(inputPreparationPNG(t, 1, 1))),
				MediaType: "", ContentLength: int64(len(inputPreparationPNG(t, 1, 1)) + 1),
			},
			wantCause: artifactfetch.ErrContentLength,
		},
		{
			name:      "unknown length body is empty",
			result:    artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(nil)), ContentLength: -1},
			wantCause: artifactfetch.ErrEmptyResponse,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fetcher := &stubFetcher{err: test.openErr}
			if test.openErr == nil {
				fetcher.open = func(context.Context, string) (artifactfetch.Result, error) { return test.result, nil }
			}
			module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
			err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
			if !errors.Is(err, test.wantCause) || repository.retry == nil || repository.failure != nil || repository.current.Status != StatusRetryWait {
				t.Fatalf("PrepareInputs() = %v, current=%+v retry=%+v failure=%+v", err, repository.current, repository.retry, repository.failure)
			}
		})
	}
}

func TestModuleRejectsInvalidResponseLengthEvidenceBeforePut(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		length    int64
		wantCause error
		wantRetry bool
	}{
		{name: "invalid negative sentinel", length: -2, wantCause: artifactfetch.ErrContentLength, wantRetry: true},
		{name: "empty", length: 0, wantCause: artifactfetch.ErrEmptyResponse, wantRetry: true},
		{name: "over configured maximum", length: 1 << 21, wantCause: artifactfetch.ErrResponseTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			fetcher := &stubFetcher{open: func(context.Context, string) (artifactfetch.Result, error) {
				return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader([]byte("body"))), ContentLength: test.length}, nil
			}}
			module, repository, store := newInputPreparationTestModule(t, fetcher, CompletionState{})
			err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
			if test.wantRetry {
				if !errors.Is(err, test.wantCause) || repository.retry == nil || repository.failure != nil {
					t.Fatalf("PrepareInputs() = %v, retry=%+v failure=%+v", err, repository.retry, repository.failure)
				}
			} else if err != nil || repository.failure == nil || repository.failure.Code != "input_too_large" || repository.retry != nil {
				t.Fatalf("PrepareInputs() = %v, retry=%+v failure=%+v", err, repository.retry, repository.failure)
			}
			if reader, openErr := store.Open(context.Background(), stagingKey(repository.initial)); openErr == nil {
				_ = reader.Close()
				t.Fatal("invalid response length created a staging object")
			}
		})
	}
}

func TestModuleRetriesPutLengthErrorAndClearsSuccessfulPartialPut(t *testing.T) {
	t.Parallel()

	t.Run("Put returns length error", func(t *testing.T) {
		content := inputPreparationPNG(t, 1, 1)
		fetcher := &stubFetcher{open: func(context.Context, string) (artifactfetch.Result, error) {
			return artifactfetch.Result{
				Body: io.NopCloser(bytes.NewReader(content)), ContentLength: int64(len(content) + 1),
			}, nil
		}}
		module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
		module.store = &putErrorStore{StagingStore: module.store, err: artifactfetch.ErrContentLength}
		err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
		if !errors.Is(err, artifactfetch.ErrContentLength) || repository.retry == nil || repository.failure != nil {
			t.Fatalf("PrepareInputs() = %v, retry=%+v failure=%+v", err, repository.retry, repository.failure)
		}
	})

	t.Run("Put succeeds after short read", func(t *testing.T) {
		content := inputPreparationPNG(t, 1, 1)
		fetcher := &stubFetcher{}
		fetcher.open = func(context.Context, string) (artifactfetch.Result, error) {
			length := int64(len(content) + 1)
			mediaType := ""
			if fetcher.calls > 1 {
				length = int64(len(content))
				mediaType = "image/png"
			}
			return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(content)), MediaType: mediaType, ContentLength: length}, nil
		}
		module, repository, store := newInputPreparationTestModule(t, fetcher, CompletionState{JobQueued: true})
		module.store = &successfulPartialPutStore{StagingStore: store}

		firstErr := module.PrepareInputs(context.Background(), validInputPreparationReservation())
		if !errors.Is(firstErr, artifactfetch.ErrContentLength) || repository.retry == nil || repository.failure != nil {
			t.Fatalf("first PrepareInputs() = %v, retry=%+v failure=%+v", firstErr, repository.retry, repository.failure)
		}
		if reader, openErr := store.Open(context.Background(), stagingKey(repository.initial)); openErr == nil {
			_ = reader.Close()
			t.Fatal("invalid partial staging object survived its failed length check")
		}

		clock := module.clock.(*testkit.ManualClock)
		clock.Advance(repository.retry.NextAttemptAt.Sub(clock.Now()))
		reservation := validInputPreparationReservation()
		reservation.Lease.ExpiresAt = clock.Now().Add(time.Minute)
		if err := module.PrepareInputs(context.Background(), reservation); err != nil {
			t.Fatalf("retry PrepareInputs() = %v", err)
		}
		if fetcher.calls != 2 || repository.failure != nil || repository.completion == nil {
			t.Fatalf("calls=%d failure=%+v completion=%+v", fetcher.calls, repository.failure, repository.completion)
		}
	})

	t.Run("cleanup failure terminates instead of accepting residue", func(t *testing.T) {
		content := inputPreparationPNG(t, 1, 1)
		fetcher := &stubFetcher{open: func(context.Context, string) (artifactfetch.Result, error) {
			return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(content)), ContentLength: int64(len(content) + 1)}, nil
		}}
		module, repository, store := newInputPreparationTestModule(t, fetcher, CompletionState{})
		module.store = &successfulPartialPutStore{StagingStore: store, deleteErr: errors.New("cleanup failed")}
		err := module.PrepareInputs(context.Background(), validInputPreparationReservation())
		if err != nil || repository.failure == nil || repository.failure.Code != "input_staging_integrity" || repository.retry != nil || repository.current.Status != StatusFailed {
			t.Fatalf("PrepareInputs() = %v, current=%+v retry=%+v failure=%+v", err, repository.current, repository.retry, repository.failure)
		}
	})
}

type putErrorStore struct {
	artifact.StagingStore
	err error
}

func (store *putErrorStore) Put(context.Context, artifact.PutRequest) (artifact.StoredObject, error) {
	return artifact.StoredObject{}, store.err
}

type successfulPartialPutStore struct {
	artifact.StagingStore
	deleteErr error
}

func (store *successfulPartialPutStore) Put(ctx context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	content, _ := io.ReadAll(request.Body)
	return store.StagingStore.Put(ctx, artifact.PutRequest{
		Key: request.Key, Body: bytes.NewReader(content), MaxBytes: request.MaxBytes,
	})
}

func (store *successfulPartialPutStore) Delete(ctx context.Context, key string) error {
	if store.deleteErr != nil {
		return store.deleteErr
	}
	return store.StagingStore.Delete(ctx, key)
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

func TestModuleClassifiesPermanentSourceFailures(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name         string
		responseType string
		declaredType string
		fetchErr     error
		wantCode     string
	}{
		{name: "unsupported MIME", responseType: "image/avif", wantCode: "unsupported_media_type"},
		{name: "declared mismatch", responseType: "image/png", declaredType: "image/jpeg", wantCode: "invalid_image"},
		{name: "expired signed URL", fetchErr: &artifactfetch.HTTPStatusError{StatusCode: 403}, wantCode: "invalid_input_artifact"},
		{name: "missing image", fetchErr: &artifactfetch.HTTPStatusError{StatusCode: 404}, wantCode: "invalid_input_artifact"},
	} {
		t.Run(test.name, func(t *testing.T) {
			module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{content: inputPreparationPNG(t, 1, 1), mediaType: test.responseType, err: test.fetchErr}, CompletionState{})
			if test.declaredType != "" {
				repository.current.DeclaredMediaType = test.declaredType
			}
			if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
				t.Fatalf("PrepareInputs() = %v", err)
			}
			if repository.failure == nil || repository.failure.Code != test.wantCode || repository.retry != nil {
				t.Fatalf("failure=%+v retry=%+v", repository.failure, repository.retry)
			}
		})
	}
}

func TestModuleRetriesHTTPRateLimits(t *testing.T) {
	t.Parallel()
	module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{err: &artifactfetch.HTTPStatusError{StatusCode: 429}}, CompletionState{})
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err == nil {
		t.Fatal("rate limit did not schedule retry")
	}
	if repository.retry == nil || repository.failure != nil {
		t.Fatalf("retry=%+v failure=%+v", repository.retry, repository.failure)
	}
}

func TestModuleRejectsHeaderBodyMismatchBeforePublishingStaging(t *testing.T) {
	t.Parallel()
	module, repository, store := newInputPreparationTestModule(t, &stubFetcher{content: inputPreparationPNG(t, 1, 1), mediaType: "image/jpeg"}, CompletionState{})
	repository.current.DeclaredMediaType = ""
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if repository.failure == nil || repository.failure.Code != "invalid_image" || repository.retry != nil {
		t.Fatalf("failure=%+v retry=%+v", repository.failure, repository.retry)
	}
	if reader, err := store.Open(context.Background(), stagingKey(repository.initial)); err == nil {
		_ = reader.Close()
		t.Fatal("header/body mismatch became a resumable staging object")
	}
}

func TestModuleAcceptsMissingHTTPMediaTypeUsingByteValidation(t *testing.T) {
	t.Parallel()
	for _, declared := range []string{"", "image/png"} {
		t.Run(declared, func(t *testing.T) {
			module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{content: inputPreparationPNG(t, 1, 1)}, CompletionState{JobQueued: true})
			repository.current.DeclaredMediaType = declared
			if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
				t.Fatalf("PrepareInputs() = %v", err)
			}
			if repository.failure != nil || repository.completion == nil || repository.completion.Preparation.MediaType != "image/png" {
				t.Fatalf("failure=%+v completion=%+v", repository.failure, repository.completion)
			}
		})
	}
}

func TestModuleValidatesStagedBytesWithoutRefetchingSource(t *testing.T) {
	t.Parallel()
	fetcher := &stubFetcher{err: errors.New("source no longer available")}
	module, repository, store := newInputPreparationTestModule(t, fetcher, CompletionState{JobQueued: true})
	repository.current.DeclaredMediaType = ""
	repository.current.ArtifactStatus = artifact.ContentTransferring
	content := inputPreparationPNG(t, 2, 1)
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: stagingKey(repository.initial), Body: bytes.NewReader(content), MaxBytes: module.config.MaxObjectBytes}); err != nil {
		t.Fatalf("store resumed image: %v", err)
	}
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if fetcher.calls != 0 || repository.failure != nil || repository.completion == nil || repository.completion.Preparation.MediaType != "image/png" {
		t.Fatalf("fetch calls=%d failure=%+v completion=%+v", fetcher.calls, repository.failure, repository.completion)
	}
}

func TestModuleTerminatesAtAttemptLimit(t *testing.T) {
	t.Parallel()
	fetcher := &stubFetcher{err: artifactfetch.ErrResolutionFailed}
	module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
	repository.current.AttemptCount = module.config.MaxAttempts - 1
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if fetcher.calls != 1 || repository.retry != nil || repository.failure == nil || repository.failure.Code != "input_preparation_attempts_exhausted" {
		t.Fatalf("calls=%d retry=%+v failure=%+v", fetcher.calls, repository.retry, repository.failure)
	}
}

func TestModuleRejectsExpiredBudgetsBeforeIO(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		mutate   func(*Preparation, Config)
		wantCode string
	}{
		{name: "attempts", mutate: func(preparation *Preparation, config Config) { preparation.AttemptCount = config.MaxAttempts }, wantCode: "input_preparation_attempts_exhausted"},
		{name: "elapsed time", mutate: func(preparation *Preparation, config Config) {
			preparation.CreatedAt = inputPreparationNow.Add(-config.MaxElapsed)
		}, wantCode: "input_preparation_deadline_exceeded"},
		{name: "artifact expiry", mutate: func(preparation *Preparation, _ Config) { preparation.ArtifactExpiresAt = inputPreparationNow }, wantCode: "input_artifact_expired"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fetcher := &stubFetcher{err: artifactfetch.ErrResolutionFailed}
			module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
			test.mutate(&repository.current, module.config)
			if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
				t.Fatalf("PrepareInputs() = %v", err)
			}
			if fetcher.calls != 0 || repository.retry != nil || repository.failure == nil || repository.failure.Code != test.wantCode {
				t.Fatalf("calls=%d retry=%+v failure=%+v", fetcher.calls, repository.retry, repository.failure)
			}
		})
	}
}

func TestModuleDoesNotScheduleRetryPastDeadline(t *testing.T) {
	t.Parallel()
	module, repository, _ := newInputPreparationTestModule(t, &stubFetcher{err: artifactfetch.ErrResolutionFailed}, CompletionState{})
	module.config.MaxElapsed = 2 * time.Second
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if repository.retry != nil || repository.failure == nil || repository.failure.Code != "input_preparation_deadline_exceeded" {
		t.Fatalf("retry=%+v failure=%+v", repository.retry, repository.failure)
	}
}

func TestModuleFetchContextUsesRemainingBudgetAndPersistsTerminalState(t *testing.T) {
	t.Parallel()
	fetcher := &stubFetcher{open: func(ctx context.Context, _ string) (artifactfetch.Result, error) {
		if _, found := ctx.Deadline(); !found {
			t.Fatal("fetch context is not bounded")
		}
		<-ctx.Done()
		return artifactfetch.Result{}, ctx.Err()
	}}
	module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
	module.config.MaxElapsed = 20 * time.Millisecond
	if err := module.PrepareInputs(context.Background(), validInputPreparationReservation()); err != nil {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if repository.failure == nil || repository.failure.Code != "input_preparation_deadline_exceeded" || repository.failureContextErr != nil || repository.retry != nil {
		t.Fatalf("failure=%+v persistence context=%v retry=%+v", repository.failure, repository.failureContextErr, repository.retry)
	}
}

func TestModuleExternalCancellationLeavesPreparationResumable(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetcher := &stubFetcher{open: func(ctx context.Context, _ string) (artifactfetch.Result, error) {
		cancel()
		<-ctx.Done()
		return artifactfetch.Result{}, ctx.Err()
	}}
	module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
	if err := module.PrepareInputs(ctx, validInputPreparationReservation()); !errors.Is(err, context.Canceled) {
		t.Fatalf("PrepareInputs() = %v", err)
	}
	if repository.failure != nil || repository.retry != nil || repository.completion != nil {
		t.Fatalf("failure=%+v retry=%+v completion=%+v", repository.failure, repository.retry, repository.completion)
	}
}

func TestModuleRetryBackoffCapsWithoutOverflow(t *testing.T) {
	t.Parallel()
	module, _, _ := newInputPreparationTestModule(t, &stubFetcher{}, CompletionState{})
	for index, want := range []time.Duration{3, 6, 12, 24, 30, 30} {
		if got := module.retryDelay(index + 1); got != want*time.Second {
			t.Errorf("retryDelay(%d) = %s, want %s", index+1, got, want*time.Second)
		}
	}
	if got := module.retryDelay(int(^uint(0) >> 1)); got != 30*time.Second {
		t.Fatalf("large attempt retry delay = %s", got)
	}
}

func TestModuleRepeatedTransientFailuresReachOneTerminalState(t *testing.T) {
	t.Parallel()
	fetcher := &stubFetcher{err: artifactfetch.ErrResolutionFailed}
	module, repository, _ := newInputPreparationTestModule(t, fetcher, CompletionState{})
	clock := module.clock.(*testkit.ManualClock)
	for attempt := 1; attempt <= module.config.MaxAttempts; attempt++ {
		reservation := validInputPreparationReservation()
		reservation.Lease.ExpiresAt = clock.Now().Add(time.Minute)
		err := module.PrepareInputs(context.Background(), reservation)
		if attempt == module.config.MaxAttempts {
			if err != nil || repository.current.Status != StatusFailed || repository.failure == nil || repository.failure.Code != "input_preparation_attempts_exhausted" {
				t.Fatalf("final error=%v current=%+v failure=%+v", err, repository.current, repository.failure)
			}
			continue
		}
		if !errors.Is(err, artifactfetch.ErrResolutionFailed) || repository.current.Status != StatusRetryWait || repository.retry == nil {
			t.Fatalf("attempt %d error=%v current=%+v retry=%+v", attempt, err, repository.current, repository.retry)
		}
		var delayed *RetryError
		if err := module.PrepareInputs(context.Background(), reservation); !errors.As(err, &delayed) || !delayed.RetryAt.Equal(repository.current.NextAttemptAt) || fetcher.calls != attempt {
			t.Fatalf("early delivery error=%v fetch calls=%d attempt=%d", err, fetcher.calls, attempt)
		}
		clock.Advance(repository.retry.NextAttemptAt.Sub(clock.Now()))
	}
	reservation := validInputPreparationReservation()
	reservation.Lease.ExpiresAt = clock.Now().Add(time.Minute)
	if err := module.PrepareInputs(context.Background(), reservation); err != nil || fetcher.calls != module.config.MaxAttempts {
		t.Fatalf("terminal re-delivery error=%v fetch calls=%d", err, fetcher.calls)
	}
}

type stubFetcher struct {
	content   []byte
	mediaType string
	err       error
	open      func(context.Context, string) (artifactfetch.Result, error)
	calls     int
}

func (fetcher *stubFetcher) Open(ctx context.Context, source string) (artifactfetch.Result, error) {
	fetcher.calls++
	if fetcher.open != nil {
		return fetcher.open(ctx, source)
	}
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
	initial           Preparation
	current           Preparation
	completionState   CompletionState
	transitions       []string
	retry             *RetryRequest
	failure           *FailureRequest
	completion        *CompletionRequest
	failureContextErr error
}

func (repository *memoryPreparationRepository) ClaimForJob(_ context.Context, request ClaimRequest) (Preparation, bool, error) {
	if err := request.Validate(); err != nil {
		return Preparation{}, false, err
	}
	if request.TenantID != repository.current.TenantID || request.JobID != repository.current.JobID {
		return Preparation{}, false, nil
	}
	current := repository.current
	if current.Status == StatusCompleted || current.Status == StatusFailed || current.Status == StatusCanceled {
		return Preparation{}, false, nil
	}
	if current.NextAttemptAt.After(request.Now) {
		return Preparation{}, false, &RetryError{RetryAt: current.NextAttemptAt, Cause: ErrMoreWork}
	}
	current.Status = StatusFetching
	current.AttemptCount++
	current.LeaseOwner = request.LeaseOwner
	current.LeaseExpiresAt = request.LeaseExpiresAt
	current.Version++
	current.UpdatedAt = request.Now
	current.LastErrorCode, current.LastErrorMessage = "", ""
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
	current := request.Preparation
	current.Status, current.NextAttemptAt = StatusRetryWait, request.NextAttemptAt
	current.LastErrorCode, current.LastErrorMessage = request.Code, request.Message
	current.LeaseOwner, current.LeaseExpiresAt = "", time.Time{}
	current.Version++
	current.UpdatedAt = request.Now
	repository.current = current
	repository.transitions = append(repository.transitions, "retry")
	return nil
}

func (repository *memoryPreparationRepository) MarkFailed(ctx context.Context, request FailureRequest) error {
	repository.failureContextErr = ctx.Err()
	if err := request.Validate(); err != nil {
		return err
	}
	copy := request
	repository.failure = &copy
	current := request.Preparation
	current.Status = StatusFailed
	current.LastErrorCode, current.LastErrorMessage = request.Code, request.Message
	current.LeaseOwner, current.LeaseExpiresAt = "", time.Time{}
	current.Version++
	current.UpdatedAt = request.Now
	repository.current = current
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
