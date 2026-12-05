package inputprep

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const (
	defaultMaxObjectBytes     int64 = 64 << 20
	defaultRetryDelay               = time.Second
	defaultMaxAttempts              = 5
	defaultMaxElapsed               = 10 * time.Minute
	defaultMaxRetryDelay            = 30 * time.Second
	defaultPersistenceTimeout       = 5 * time.Second
)

var (
	errPreparationDeadline       = errors.New("Input preparation time budget exhausted")
	errPermanentSource           = errors.New("Input source cannot be fetched")
	errDeclaredMediaTypeMismatch = errors.New("remote media type does not match the declared type")
	errResponseMediaTypeMismatch = errors.New("remote media type does not match the image bytes")
	errStagingCleanupFailed      = errors.New("invalid Input staging object could not be removed")
)

// Config bounds one preparation operation. A preparation intentionally does
// not share the provider execution timeout: remote input fetches can be
// retried independently while the Redis Work Item remains leased.
type Config struct {
	StoreName          string
	MaxObjectBytes     int64
	RetryDelay         time.Duration
	MaxAttempts        int
	MaxElapsed         time.Duration
	MaxElapsedResolver func(context.Context) time.Duration
	MaxRetryDelay      time.Duration
	PersistenceTimeout time.Duration
}

func (config Config) withDefaults() Config {
	if strings.TrimSpace(config.StoreName) == "" {
		config.StoreName = "local"
	}
	if config.MaxObjectBytes == 0 {
		config.MaxObjectBytes = defaultMaxObjectBytes
	}
	if config.RetryDelay == 0 {
		config.RetryDelay = defaultRetryDelay
	}
	if config.MaxAttempts == 0 {
		config.MaxAttempts = defaultMaxAttempts
	}
	if config.MaxElapsed == 0 {
		config.MaxElapsed = defaultMaxElapsed
	}
	if config.MaxRetryDelay == 0 {
		config.MaxRetryDelay = defaultMaxRetryDelay
	}
	if config.PersistenceTimeout == 0 {
		config.PersistenceTimeout = defaultPersistenceTimeout
	}
	return config
}

func (config Config) Validate() error {
	if strings.TrimSpace(config.StoreName) == "" || config.MaxObjectBytes < 1 ||
		config.RetryDelay < time.Millisecond || config.MaxAttempts < 1 || config.MaxElapsed < time.Millisecond ||
		config.MaxRetryDelay < config.RetryDelay || config.PersistenceTimeout < time.Millisecond {
		return fmt.Errorf("Input preparation configuration is invalid")
	}
	return nil
}

type Module struct {
	repository Repository
	store      artifact.StagingStore
	fetcher    Fetcher
	validator  artifact.Validator
	ids        idgen.Generator
	clock      clock.Clock
	config     Config
}

func NewModule(
	repository Repository,
	store artifact.StagingStore,
	fetcher Fetcher,
	validator artifact.Validator,
	ids idgen.Generator,
	source clock.Clock,
	config Config,
) (*Module, error) {
	config = config.withDefaults()
	if repository == nil || store == nil || fetcher == nil || validator == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Input preparation Repository, Staging Store, Fetcher, Validator, ID generator, and clock are required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Module{repository: repository, store: store, fetcher: fetcher, validator: validator, ids: ids, clock: source, config: config}, nil
}

// PrepareInputs claims at most one URL preparation for the reserved Job. The
// claim is scoped by both TenantID and JobID; a Worker can never consume a
// preparation belonging to another Job in the same scheduling domain.
func (module *Module) PrepareInputs(ctx context.Context, reservation scheduling.Reservation) error {
	if ctx == nil {
		return fmt.Errorf("Input preparation context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := reservation.Validate(); err != nil {
		return fmt.Errorf("validate Input preparation reservation: %w", err)
	}
	if reservation.Item.Action != scheduling.ActionPrepareInputs {
		return fmt.Errorf("Input preparation Worker received action %q", reservation.Item.Action)
	}
	now := module.clock.Now().UTC()
	if !reservation.Lease.ExpiresAt.After(now) {
		return scheduling.ErrActionLeaseLost
	}
	preparation, found, err := module.repository.ClaimForJob(ctx, ClaimRequest{
		TenantID: reservation.Item.TenantID, JobID: reservation.Item.JobID,
		LeaseOwner: reservation.Lease.Token, LeaseExpiresAt: reservation.Lease.ExpiresAt.UTC(), Now: now,
	})
	if err != nil {
		return err
	}
	if !found {
		// The Job may already have been completed, failed, or queued by a
		// previous Worker. The durable Outbox item is safe to acknowledge.
		return nil
	}
	if err := preparation.Validate(); err != nil {
		return fmt.Errorf("validate claimed Input preparation: %w", err)
	}
	if preparation.TenantID != reservation.Item.TenantID || preparation.JobID != reservation.Item.JobID {
		return ErrStateConflict
	}
	return module.process(ctx, preparation)
}

func (module *Module) process(ctx context.Context, preparation Preparation) error {
	current := preparation
	if code, cause := module.terminalBudget(ctx, current); cause != nil {
		return module.permanent(ctx, current, code, cause)
	}
	deadline, _ := module.deadline(current)
	ctx, cancel := context.WithTimeoutCause(ctx, deadline.Sub(module.clock.Now().UTC()), errPreparationDeadline)
	defer cancel()
	if current.Store != module.config.StoreName {
		return module.retry(ctx, current, "input_store_mismatch", errors.New("Input preparation store is not configured on this Worker"))
	}

	switch current.ArtifactStatus {
	case artifact.ContentReserved:
		eventID, err := module.newEventID()
		if err != nil {
			return err
		}
		transitionContext, cancel := module.persistenceContext(ctx)
		current, err = module.repository.StartTransfer(transitionContext, TransitionRequest{
			Preparation: current, EventID: eventID, Now: module.clock.Now().UTC(),
		})
		cancel()
		if err != nil {
			return err
		}
	case artifact.ContentTransferring, artifact.ContentVerifying, artifact.ContentAvailable:
		// Resume from the durable Artifact state after a crash.
	case artifact.ContentFailed, artifact.ContentQuarantined:
		return module.permanent(ctx, current, "input_artifact_unavailable", errors.New("Input Artifact is already failed"))
	default:
		return module.retry(ctx, current, "input_artifact_state_unknown", errors.New("Input Artifact state is unknown"))
	}

	if current.ArtifactStatus == artifact.ContentAvailable {
		return module.complete(ctx, current)
	}

	stagingKey := StagingKey(current.TenantID, current.JobID, current.ArtifactID)
	stored, haveStored, inspectErr := module.inspectObject(ctx, stagingKey)
	if inspectErr != nil && !isNotFound(inspectErr) {
		if isPermanentFetchOrStoreError(inspectErr) {
			return module.permanent(ctx, current, failureCode(inspectErr), inspectErr)
		}
		return module.retry(ctx, current, "input_staging_unavailable", inspectErr)
	}
	if !haveStored {
		if current.ArtifactStatus == artifact.ContentVerifying {
			// VERIFYING means the database already recorded evidence. Losing
			// the staged object is recoverable only by retrying the preparation;
			// do not silently replace it with a different remote response.
			return module.retry(ctx, current, "input_staging_missing", artifact.ErrObjectNotFound)
		}
		fetched, fetchErr := module.fetchAndStore(ctx, current, stagingKey)
		if fetchErr != nil {
			if isPermanentFetchOrStoreError(fetchErr) {
				return module.permanent(ctx, current, failureCode(fetchErr), fetchErr)
			}
			return module.retry(ctx, current, "input_fetch_unavailable", fetchErr)
		}
		stored = fetched
		eventID, err := module.newEventID()
		if err != nil {
			return err
		}
		transitionContext, cancel := module.persistenceContext(ctx)
		current, err = module.repository.MarkVerifying(transitionContext, MarkVerifyingRequest{
			TransitionRequest: TransitionRequest{Preparation: current, EventID: eventID, Now: module.clock.Now().UTC()},
			Stored:            stored,
		})
		cancel()
		if err != nil {
			return err
		}
	} else if current.ArtifactStatus == artifact.ContentVerifying {
		if current.SizeBytes != stored.SizeBytes || current.ChecksumSHA256 != stored.ChecksumSHA256 {
			return module.permanent(ctx, current, "input_staging_integrity", artifact.ErrObjectConflict)
		}
	} else if current.ArtifactStatus == artifact.ContentTransferring {
		// A previous attempt may have written the staging object but crashed
		// before the MarkVerifying CAS. Persist the evidence now.
		eventID, err := module.newEventID()
		if err != nil {
			return err
		}
		transitionContext, cancel := module.persistenceContext(ctx)
		current, err = module.repository.MarkVerifying(transitionContext, MarkVerifyingRequest{
			TransitionRequest: TransitionRequest{Preparation: current, EventID: eventID, Now: module.clock.Now().UTC()},
			Stored:            stored,
		})
		cancel()
		if err != nil {
			return err
		}
	}

	if current.ArtifactStatus != artifact.ContentVerifying {
		return module.retry(ctx, current, "input_artifact_state_unknown", errors.New("Input Artifact did not enter VERIFYING state"))
	}
	return module.verifyPublishComplete(ctx, current, stored, stagingKey)
}

func (module *Module) verifyPublishComplete(ctx context.Context, preparation Preparation, stored artifact.StoredObject, stagingKey string) error {
	reader, err := module.store.Open(ctx, stagingKey)
	if err != nil {
		return module.retry(ctx, preparation, "input_staging_unavailable", err)
	}
	declared := preparation.DeclaredMediaType
	if declared == "" {
		declared = preparation.MediaType
	}
	metadata, validationErr := module.validator.Validate(ctx, media.KindImage, declared, reader, stored.SizeBytes)
	closeErr := reader.Close()
	if err := ctx.Err(); err != nil {
		return module.retry(ctx, preparation, "input_validation_unavailable", err)
	}
	if validationErr != nil {
		return module.permanent(ctx, preparation, "invalid_image", validationErr)
	}
	if closeErr != nil {
		return module.retry(ctx, preparation, "input_staging_close_failed", closeErr)
	}
	if _, err := artifact.CanonicalImageMediaType(metadata.MediaType); err != nil {
		return module.permanent(ctx, preparation, "unsupported_media_type", err)
	}
	if metadata.MediaType != "" && preparation.DeclaredMediaType != "" && metadata.MediaType != preparation.DeclaredMediaType {
		return module.permanent(ctx, preparation, "invalid_image", errors.New("verified media type does not match declaration"))
	}
	storageContext, storageCancel := context.WithTimeout(ctx, module.config.PersistenceTimeout)
	_, publishErr := module.store.Publish(storageContext, stored, preparation.ObjectKey)
	storageCancel()
	if publishErr != nil {
		if errors.Is(publishErr, artifact.ErrObjectConflict) {
			return module.permanent(ctx, preparation, "input_publish_conflict", publishErr)
		}
		return module.retry(ctx, preparation, "input_publish_unavailable", publishErr)
	}
	if err := ctx.Err(); err != nil {
		return module.retry(ctx, preparation, "input_publish_unavailable", err)
	}
	eventID, err := module.newEventID()
	if err != nil {
		return err
	}
	transitionContext, cancel := module.persistenceContext(ctx)
	available, err := module.repository.MarkAvailable(transitionContext, MarkAvailableRequest{
		TransitionRequest: TransitionRequest{Preparation: preparation, EventID: eventID, Now: module.clock.Now().UTC()},
		Metadata:          metadata,
	})
	cancel()
	if err != nil {
		return err
	}
	if err := available.Validate(); err != nil {
		return fmt.Errorf("validate available Input preparation: %w", err)
	}
	completionErr := module.complete(ctx, available)
	if completionErr != nil && !errors.Is(completionErr, ErrMoreWork) {
		return completionErr
	}
	// Staging is private and no longer needed after the durable destination
	// and database state are committed. Cleanup is best-effort and detached so
	// a client/Redis cancellation cannot resurrect a completed preparation.
	cleanupContext, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	_ = module.store.Delete(cleanupContext, stagingKey)
	cleanupCancel()
	return completionErr
}

func (module *Module) fetchAndStore(ctx context.Context, preparation Preparation, stagingKey string) (artifact.StoredObject, error) {
	if err := ctx.Err(); err != nil {
		return artifact.StoredObject{}, err
	}
	result, err := module.fetcher.Open(ctx, preparation.SourceURL)
	if err != nil {
		if !artifactfetch.IsRetryable(err) {
			return artifact.StoredObject{}, errors.Join(errPermanentSource, err)
		}
		return artifact.StoredObject{}, err
	}
	if result.Body == nil {
		return artifact.StoredObject{}, artifactfetch.ErrEmptyResponse
	}
	defer func() { _ = result.Body.Close() }()
	boundedBody, err := result.BoundedBody(module.config.MaxObjectBytes)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	mediaType := ""
	if result.MediaType != "" {
		var mediaErr error
		mediaType, mediaErr = artifact.CanonicalImageMediaType(result.MediaType)
		if mediaErr != nil {
			return artifact.StoredObject{}, errors.Join(artifactfetch.ErrUnsupportedMIME, mediaErr)
		}
	}
	if preparation.DeclaredMediaType != "" && mediaType != "" {
		declared, declaredErr := artifact.CanonicalImageMediaType(preparation.DeclaredMediaType)
		if declaredErr != nil || declared != mediaType {
			return artifact.StoredObject{}, errDeclaredMediaTypeMismatch
		}
	}
	body := bufio.NewReader(boundedBody)
	if mediaType != "" {
		// Bind explicit HTTP evidence to the bytes before the staging object
		// becomes visible. A resumed staged transfer can then be validated
		// without refetching the source or losing the original HTTP assertion.
		header, peekErr := body.Peek(512)
		if peekErr != nil && !errors.Is(peekErr, io.EOF) {
			return artifact.StoredObject{}, peekErr
		}
		detected, detectErr := artifact.CanonicalImageMediaType(http.DetectContentType(header))
		if detectErr != nil || detected != mediaType {
			return artifact.StoredObject{}, errResponseMediaTypeMismatch
		}
	}
	stored, err := module.store.Put(ctx, artifact.PutRequest{Key: stagingKey, Body: body, MaxBytes: module.config.MaxObjectBytes})
	if err != nil {
		return artifact.StoredObject{}, err
	}
	if bodyErr := boundedBody.VerifyComplete(); bodyErr != nil {
		return artifact.StoredObject{}, module.discardRejectedStaging(ctx, stagingKey, bodyErr)
	}
	if result.ContentLength >= 0 && stored.SizeBytes != result.ContentLength {
		return artifact.StoredObject{}, module.discardRejectedStaging(ctx, stagingKey, artifactfetch.ErrContentLength)
	}
	return stored, nil
}

func (module *Module) discardRejectedStaging(ctx context.Context, stagingKey string, cause error) error {
	cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.PersistenceTimeout)
	cleanupErr := module.store.Delete(cleanupContext, stagingKey)
	cancel()
	if cleanupErr != nil {
		// If an invalid object cannot be removed, fail the durable preparation
		// rather than allowing a later transfer lease to mistake those bytes
		// for a crash-recovered successful Put.
		return errors.Join(errStagingCleanupFailed, cause, cleanupErr)
	}
	return cause
}

func (module *Module) inspectObject(ctx context.Context, key string) (artifact.StoredObject, bool, error) {
	reader, err := module.store.Open(ctx, key)
	if err != nil {
		return artifact.StoredObject{}, false, err
	}
	defer func() { _ = reader.Close() }()
	hash := sha256.New()
	limit := module.config.MaxObjectBytes
	if limit < int64(^uint64(0)>>1) {
		limit++
	}
	size, copyErr := io.Copy(hash, io.LimitReader(reader, limit))
	if copyErr != nil {
		return artifact.StoredObject{}, false, copyErr
	}
	if size > module.config.MaxObjectBytes {
		return artifact.StoredObject{}, false, artifact.ErrObjectTooLarge
	}
	var checksum [sha256.Size]byte
	copy(checksum[:], hash.Sum(nil))
	return artifact.StoredObject{Key: key, SizeBytes: size, ChecksumSHA256: checksum}, true, nil
}

func (module *Module) complete(ctx context.Context, preparation Preparation) error {
	if code, cause := module.terminalBudget(ctx, preparation); cause != nil {
		return module.permanent(ctx, preparation, code, cause)
	}
	eventID, err := module.newEventID()
	if err != nil {
		return err
	}
	outboxID, err := module.newOutboxID()
	if err != nil {
		return err
	}
	persist, cancel := module.persistenceContext(ctx)
	state, err := module.repository.Complete(persist, CompletionRequest{
		Preparation: preparation, EventID: eventID, OutboxID: outboxID, Now: module.clock.Now().UTC(),
	})
	cancel()
	if err != nil {
		return err
	}
	if state.MorePending {
		return &RetryError{Cause: fmt.Errorf("%w: Job still has pending Input Artifacts", ErrMoreWork)}
	}
	return nil
}

func (module *Module) retry(ctx context.Context, preparation Preparation, code string, cause error) error {
	if budgetCode, budgetErr := module.terminalBudget(ctx, preparation); budgetErr != nil {
		return module.permanent(ctx, preparation, budgetCode, errors.Join(cause, budgetErr))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if preparation.AttemptCount >= module.config.MaxAttempts {
		return module.permanent(ctx, preparation, "input_preparation_attempts_exhausted", cause)
	}
	now := module.clock.Now().UTC()
	nextAttemptAt := now.Add(module.retryDelay(preparation.AttemptCount))
	deadline, deadlineCode := module.deadline(preparation)
	if !nextAttemptAt.Before(deadline) {
		return module.permanent(ctx, preparation, deadlineCode, errors.Join(cause, errPreparationDeadline))
	}
	eventID, err := module.newEventID()
	if err != nil {
		return errors.Join(cause, err)
	}
	request := RetryRequest{
		Preparation:   preparation,
		EventID:       eventID,
		Code:          code,
		Message:       "Input Artifact preparation is temporarily unavailable",
		NextAttemptAt: nextAttemptAt,
		Now:           now,
	}
	persist, cancel := module.persistenceContext(ctx)
	persistErr := module.repository.MarkRetry(persist, request)
	cancel()
	if persistErr != nil {
		return errors.Join(cause, persistErr)
	}
	return &RetryError{RetryAt: nextAttemptAt, Cause: cause}
}

func (module *Module) permanent(ctx context.Context, preparation Preparation, code string, cause error) error {
	eventID, err := module.newEventID()
	if err != nil {
		return errors.Join(cause, err)
	}
	request := FailureRequest{
		Preparation: preparation,
		EventID:     eventID,
		Code:        code,
		Message:     failureMessage(code),
		Now:         module.clock.Now().UTC(),
	}
	persist, cancel := module.persistenceContext(ctx)
	persistErr := module.repository.MarkFailed(persist, request)
	cancel()
	if persistErr != nil {
		return errors.Join(cause, persistErr)
	}
	// A terminally failed preparation is durably reflected in Job state by the
	// Repository, so returning nil lets the Worker ACK the obsolete Work Item.
	return nil
}

func (module *Module) persistenceContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), module.config.PersistenceTimeout)
}

func (module *Module) newEventID() (string, error) {
	return module.newRawID("evt")
}

func (module *Module) newOutboxID() (string, error) {
	return module.newRawID("out")
}

func (module *Module) newRawID(prefix string) (string, error) {
	value, err := module.ids.New(prefix)
	if err != nil {
		return "", fmt.Errorf("generate Input preparation %s identity: %w", prefix, err)
	}
	raw, found := strings.CutPrefix(value, prefix+"_")
	if !found || raw == "" {
		return "", fmt.Errorf("ID generator returned an invalid Input preparation %s identity", prefix)
	}
	if parsed, parseErr := ulid.ParseStrict(raw); parseErr != nil || parsed.String() != raw {
		return "", fmt.Errorf("ID generator returned an invalid Input preparation %s identity", prefix)
	}
	return raw, nil
}

func (module *Module) deadline(preparation Preparation) (time.Time, string) {
	maxElapsed := module.config.MaxElapsed
	if module.config.MaxElapsedResolver != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resolved := module.config.MaxElapsedResolver(ctx)
		cancel()
		if resolved >= time.Millisecond {
			maxElapsed = resolved
		}
	}
	deadline := preparation.CreatedAt.Add(maxElapsed)
	code := "input_preparation_deadline_exceeded"
	if !preparation.ArtifactExpiresAt.IsZero() && !preparation.ArtifactExpiresAt.After(deadline) {
		return preparation.ArtifactExpiresAt, "input_artifact_expired"
	}
	return deadline, code
}

func (module *Module) terminalBudget(ctx context.Context, preparation Preparation) (string, error) {
	deadline, code := module.deadline(preparation)
	if !deadline.After(module.clock.Now().UTC()) || errors.Is(context.Cause(ctx), errPreparationDeadline) {
		return code, errPreparationDeadline
	}
	if preparation.AttemptCount > module.config.MaxAttempts {
		return "input_preparation_attempts_exhausted", errors.New("Input preparation attempt budget exhausted")
	}
	return "", nil
}

func (module *Module) retryDelay(attempt int) time.Duration {
	delay := module.config.RetryDelay
	for index := 1; index < attempt && delay < module.config.MaxRetryDelay; index++ {
		if delay > module.config.MaxRetryDelay/2 {
			return module.config.MaxRetryDelay
		}
		delay *= 2
	}
	return delay
}

func isNotFound(err error) bool {
	return errors.Is(err, artifact.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist)
}

func isPermanentFetchOrStoreError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch {
	case errors.Is(err, errPermanentSource),
		errors.Is(err, errDeclaredMediaTypeMismatch),
		errors.Is(err, errResponseMediaTypeMismatch),
		errors.Is(err, errStagingCleanupFailed),
		errors.Is(err, artifact.ErrObjectTooLarge),
		errors.Is(err, artifact.ErrObjectConflict):
		return true
	default:
		return !artifactfetch.IsRetryable(err)
	}
}

func failureCode(err error) string {
	switch {
	case errors.Is(err, artifactfetch.ErrInvalidURL), errors.Is(err, artifactfetch.ErrBlockedAddress):
		return "invalid_source_url"
	case errors.Is(err, artifactfetch.ErrUnsupportedMIME):
		return "unsupported_media_type"
	case errors.Is(err, errDeclaredMediaTypeMismatch), errors.Is(err, errResponseMediaTypeMismatch):
		return "invalid_image"
	case errors.Is(err, artifactfetch.ErrResponseTooLarge), errors.Is(err, artifact.ErrObjectTooLarge):
		return "input_too_large"
	case errors.Is(err, artifact.ErrObjectConflict):
		return "input_staging_conflict"
	case errors.Is(err, errStagingCleanupFailed):
		return "input_staging_integrity"
	default:
		return "invalid_input_artifact"
	}
}

func failureMessage(code string) string {
	switch code {
	case "input_preparation_attempts_exhausted":
		return "Input Artifact preparation exhausted its retry limit"
	case "input_preparation_deadline_exceeded":
		return "Input Artifact preparation exceeded its time limit"
	case "input_artifact_expired":
		return "Input Artifact expired before preparation completed"
	default:
		return "Input Artifact could not be materialized"
	}
}

var _ interface {
	PrepareInputs(context.Context, scheduling.Reservation) error
} = (*Module)(nil)
