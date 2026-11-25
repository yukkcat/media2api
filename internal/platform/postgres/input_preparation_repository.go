package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const (
	inputEventTransferring = "INPUT_ARTIFACT_TRANSFERRING"
	inputEventVerifying    = "INPUT_ARTIFACT_VERIFYING"
	inputEventAvailable    = "INPUT_ARTIFACT_AVAILABLE"
	inputEventRetry        = "INPUT_PREPARATION_RETRY"
	inputEventCompleted    = "INPUT_PREPARATION_COMPLETED"
	inputEventFailed       = "INPUT_PREPARATION_FAILED"
)

type InputPreparationRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

type InputPreparationRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

func NewInputPreparationRepository(
	pool *pgxpool.Pool,
	config InputPreparationRepositoryConfig,
) (*InputPreparationRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = 2 * time.Second
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = 5 * time.Second
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Input Preparation timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL Input Preparation lock timeout cannot exceed statement timeout")
	}
	return &InputPreparationRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *InputPreparationRepository) ClaimForJob(
	ctx context.Context,
	request inputprep.ClaimRequest,
) (inputprep.Preparation, bool, error) {
	if err := request.Validate(); err != nil {
		return inputprep.Preparation{}, false, fmt.Errorf("invalid Input preparation claim: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return inputprep.Preparation{}, false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	leaseOwner := request.LeaseOwner
	claimed, err := queries.ClaimInputArtifactPreparation(ctx, postgresdb.ClaimInputArtifactPreparationParams{
		LeaseOwner: &leaseOwner, LeaseExpiresAt: timestamptz(request.LeaseExpiresAt), Now: timestamptz(request.Now),
		TenantID: request.TenantID, JobID: request.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return inputprep.Preparation{}, false, translateInputPreparationDatabaseError("commit empty Input preparation claim", err)
		}
		return inputprep.Preparation{}, false, nil
	}
	if err != nil {
		return inputprep.Preparation{}, false, translateInputPreparationDatabaseError("claim Input preparation", err)
	}
	row, err := queries.LockInputArtifactPreparation(ctx, postgresdb.LockInputArtifactPreparationParams{
		TenantID: request.TenantID, JobID: request.JobID, ArtifactID: claimed.ArtifactID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return inputprep.Preparation{}, false, inputprep.ErrStateConflict
	}
	if err != nil {
		return inputprep.Preparation{}, false, translateInputPreparationDatabaseError("lock claimed Input preparation", err)
	}
	preparation, err := decodeInputPreparation(row)
	if err != nil {
		return inputprep.Preparation{}, false, err
	}
	if !claimMatchesPreparation(claimed, preparation, request) {
		return inputprep.Preparation{}, false, inputprep.ErrStateConflict
	}
	jobRow, err := queries.LockPreparingJob(ctx, postgresdb.LockPreparingJobParams{
		TenantID: request.TenantID, JobID: request.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return inputprep.Preparation{}, false, nil
	}
	if err != nil {
		return inputprep.Preparation{}, false, translateInputPreparationDatabaseError("lock Job for Input preparation claim", err)
	}
	status := job.Status(jobRow.Status)
	if status != job.StatusPreparingInputs {
		if status.IsTerminal() || status == job.StatusQueued {
			return inputprep.Preparation{}, false, nil
		}
		return inputprep.Preparation{}, false, inputprep.ErrStateConflict
	}
	if jobRow.Version < 1 || jobRow.ID != request.JobID || jobRow.TenantID != request.TenantID ||
		!jobRow.UpdatedAt.Valid || !jobRow.NextActionAt.Valid {
		return inputprep.Preparation{}, false, fmt.Errorf("stored preparing Job scalar values are invalid")
	}
	if err := tx.Commit(ctx); err != nil {
		return inputprep.Preparation{}, false, translateInputPreparationDatabaseError("commit Input preparation claim", err)
	}
	return preparation, true, nil
}

func (repository *InputPreparationRepository) StartTransfer(
	ctx context.Context,
	request inputprep.TransitionRequest,
) (inputprep.Preparation, error) {
	if err := request.Validate(); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("invalid Input preparation transfer: %w", err)
	}
	if request.Preparation.Status != inputprep.StatusFetching ||
		request.Preparation.ArtifactStatus != artifact.ContentReserved {
		return inputprep.Preparation{}, fmt.Errorf("Input preparation transfer requires a reserved FETCHING row")
	}
	return repository.transition(ctx, request, func(
		ctx context.Context,
		queries *postgresdb.Queries,
		stored inputprep.Preparation,
		jobRow postgresdb.LockPreparingJobRow,
	) error {
		rows, err := queries.StartInputArtifactTransfer(ctx, postgresdb.StartInputArtifactTransferParams{
			UpdatedAt: timestamptz(request.Now), TenantID: stored.TenantID, ArtifactID: stored.ArtifactID,
			ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return translateInputPreparationDatabaseError("start prepared Input Artifact transfer", err)
		}
		if rows != 1 {
			return inputprep.ErrStateConflict
		}
		return insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobRow.Version,
			inputEventTransferring, request.Now, map[string]any{"content_status": artifact.ContentTransferring})
	})
}

func (repository *InputPreparationRepository) MarkVerifying(
	ctx context.Context,
	request inputprep.MarkVerifyingRequest,
) (inputprep.Preparation, error) {
	if err := request.Validate(); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("invalid Input preparation verification transition: %w", err)
	}
	if err := request.Stored.Validate(); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("invalid staged Input Artifact: %w", err)
	}
	if request.Preparation.Status != inputprep.StatusFetching ||
		request.Preparation.ArtifactStatus != artifact.ContentTransferring ||
		request.Stored.Key != inputPreparationStagingKey(request.Preparation) {
		return inputprep.Preparation{}, fmt.Errorf("Input preparation verification requires its staged TRANSFERRING Artifact")
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		ctx context.Context,
		queries *postgresdb.Queries,
		stored inputprep.Preparation,
		jobRow postgresdb.LockPreparingJobRow,
	) error {
		size := request.Stored.SizeBytes
		rows, err := queries.MarkInputArtifactVerifying(ctx, postgresdb.MarkInputArtifactVerifyingParams{
			SizeBytes: &size, ChecksumSha256: request.Stored.ChecksumSHA256[:], UpdatedAt: timestamptz(request.Now),
			TenantID: stored.TenantID, ArtifactID: stored.ArtifactID, ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return translateInputPreparationDatabaseError("mark prepared Input Artifact verifying", err)
		}
		if rows != 1 {
			return inputprep.ErrStateConflict
		}
		return insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobRow.Version,
			inputEventVerifying, request.Now, map[string]any{
				"content_status": artifact.ContentVerifying,
				"size_bytes":     request.Stored.SizeBytes,
			})
	})
}

func (repository *InputPreparationRepository) MarkAvailable(
	ctx context.Context,
	request inputprep.MarkAvailableRequest,
) (inputprep.Preparation, error) {
	if err := request.Validate(); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("invalid Input preparation availability transition: %w", err)
	}
	if err := request.Metadata.Validate(media.KindImage); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("invalid verified Input Artifact metadata: %w", err)
	}
	canonicalMediaType, err := artifact.CanonicalImageMediaType(request.Metadata.MediaType)
	if err != nil || canonicalMediaType != request.Metadata.MediaType ||
		(request.Preparation.DeclaredMediaType != "" && request.Preparation.DeclaredMediaType != canonicalMediaType) ||
		request.Metadata.Width > math.MaxInt32 || request.Metadata.Height > math.MaxInt32 {
		return inputprep.Preparation{}, fmt.Errorf("verified Input Artifact metadata does not match its preparation")
	}
	if request.Preparation.Status != inputprep.StatusFetching ||
		request.Preparation.ArtifactStatus != artifact.ContentVerifying {
		return inputprep.Preparation{}, fmt.Errorf("Input preparation availability requires a verifying FETCHING row")
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		ctx context.Context,
		queries *postgresdb.Queries,
		stored inputprep.Preparation,
		jobRow postgresdb.LockPreparingJobRow,
	) error {
		mediaType := canonicalMediaType
		width, height := int32(request.Metadata.Width), int32(request.Metadata.Height)
		duration := request.Metadata.DurationMillis
		rows, err := queries.MarkInputArtifactAvailable(ctx, postgresdb.MarkInputArtifactAvailableParams{
			MediaType: &mediaType, Width: &width, Height: &height, DurationMillis: &duration,
			UpdatedAt: timestamptz(request.Now), TenantID: stored.TenantID, ArtifactID: stored.ArtifactID,
			ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return translateInputPreparationDatabaseError("mark prepared Input Artifact available", err)
		}
		if rows != 1 {
			return inputprep.ErrStateConflict
		}
		return insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobRow.Version,
			inputEventAvailable, request.Now, map[string]any{
				"content_status": artifact.ContentAvailable,
				"media_type":     canonicalMediaType,
				"width":          request.Metadata.Width,
				"height":         request.Metadata.Height,
			})
	})
}

func (repository *InputPreparationRepository) MarkRetry(
	ctx context.Context,
	request inputprep.RetryRequest,
) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Input preparation retry: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, err := lockMatchingInputPreparation(ctx, queries, request.Preparation)
	if err != nil {
		return err
	}
	jobRow, err := lockInputPreparationJob(ctx, queries, stored.TenantID, stored.JobID)
	if err != nil {
		return err
	}
	if request.Now.Before(stored.CreatedAt) || request.NextAttemptAt.Before(stored.CreatedAt) {
		return fmt.Errorf("Input preparation retry timestamps precede creation")
	}
	code, message, leaseOwner := request.Code, request.Message, stored.LeaseOwner
	rows, err := queries.MarkInputArtifactPreparationRetry(ctx, postgresdb.MarkInputArtifactPreparationRetryParams{
		NextAttemptAt: timestamptz(request.NextAttemptAt), LastErrorCode: &code, LastErrorMessage: &message,
		UpdatedAt: timestamptz(request.Now), TenantID: stored.TenantID, JobID: stored.JobID,
		ArtifactID: stored.ArtifactID, LeaseOwner: &leaseOwner, ExpectedVersion: int64(stored.Version),
	})
	if err != nil {
		return translateInputPreparationDatabaseError("mark Input preparation retry", err)
	}
	if rows != 1 {
		return inputprep.ErrStateConflict
	}
	if err := insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobRow.Version,
		inputEventRetry, request.Now, map[string]any{
			"code": request.Code, "next_attempt_at": request.NextAttemptAt.UTC(),
		}); err != nil {
		return err
	}
	return commitInputPreparationTransaction(ctx, tx, "commit Input preparation retry")
}

func (repository *InputPreparationRepository) MarkFailed(
	ctx context.Context,
	request inputprep.FailureRequest,
) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Input preparation failure: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, err := lockMatchingInputPreparation(ctx, queries, request.Preparation)
	if err != nil {
		return err
	}
	jobRow, err := lockInputPreparationFailureJob(ctx, tx, stored.TenantID, stored.JobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return inputprep.ErrStateConflict
	}
	if err != nil {
		return translateInputPreparationDatabaseError("lock failed Input preparation Job", err)
	}
	status := job.Status(jobRow.Status)
	if status.IsTerminal() {
		return commitInputPreparationTransaction(ctx, tx, "commit terminal Input preparation failure read")
	}
	if status != job.StatusPreparingInputs || jobRow.Version < 1 {
		return inputprep.ErrStateConflict
	}
	switch stored.ArtifactStatus {
	case artifact.ContentReserved, artifact.ContentTransferring, artifact.ContentVerifying:
		rows, err := queries.MarkInputArtifactFailed(ctx, postgresdb.MarkInputArtifactFailedParams{
			UpdatedAt: timestamptz(request.Now), TenantID: stored.TenantID, ArtifactID: stored.ArtifactID,
			ExpectedStatus: string(stored.ArtifactStatus), ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return translateInputPreparationDatabaseError("mark prepared Input Artifact failed", err)
		}
		if rows != 1 {
			return inputprep.ErrStateConflict
		}
	case artifact.ContentFailed, artifact.ContentQuarantined:
		// Terminal Artifact evidence can be adopted by the Job failure.
	default:
		return inputprep.ErrStateConflict
	}
	code, message, leaseOwner := request.Code, request.Message, stored.LeaseOwner
	rows, err := queries.MarkInputArtifactPreparationFailed(ctx, postgresdb.MarkInputArtifactPreparationFailedParams{
		LastErrorCode: &code, LastErrorMessage: &message, UpdatedAt: timestamptz(request.Now),
		TenantID: stored.TenantID, JobID: stored.JobID, ArtifactID: stored.ArtifactID,
		LeaseOwner: &leaseOwner, ExpectedVersion: int64(stored.Version),
	})
	if err != nil {
		return translateInputPreparationDatabaseError("fail Input preparation", err)
	}
	if rows != 1 {
		return inputprep.ErrStateConflict
	}
	var jobVersion int64
	err = tx.QueryRow(ctx, `
UPDATE jobs
SET status = 'FAILED',
    version = version + 1,
    next_action_at = NULL,
    terminal_at = $1,
    updated_at = $1
WHERE tenant_id = $2
  AND id = $3
  AND status = 'PREPARING_INPUTS'
  AND version = $4
RETURNING version`, request.Now.UTC(), stored.TenantID, stored.JobID, jobRow.Version).Scan(&jobVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return inputprep.ErrStateConflict
	}
	if err != nil {
		return translateInputPreparationDatabaseError("fail Input preparation Job", err)
	}
	if err := insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobVersion,
		inputEventFailed, request.Now, map[string]any{"code": request.Code, "message": request.Message}); err != nil {
		return err
	}
	return commitInputPreparationTransaction(ctx, tx, "commit Input preparation failure")
}

func (repository *InputPreparationRepository) Complete(
	ctx context.Context,
	request inputprep.CompletionRequest,
) (inputprep.CompletionState, error) {
	if err := request.Validate(); err != nil {
		return inputprep.CompletionState{}, fmt.Errorf("invalid Input preparation completion: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return inputprep.CompletionState{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, err := lockMatchingInputPreparation(ctx, queries, request.Preparation)
	if err != nil {
		return inputprep.CompletionState{}, err
	}
	jobRow, err := lockInputPreparationJob(ctx, queries, stored.TenantID, stored.JobID)
	if err != nil {
		return inputprep.CompletionState{}, err
	}
	if request.Now.Before(stored.CreatedAt) {
		return inputprep.CompletionState{}, fmt.Errorf("Input preparation completion precedes creation")
	}
	leaseOwner := stored.LeaseOwner
	rows, err := queries.MarkInputArtifactPreparationCompleted(ctx, postgresdb.MarkInputArtifactPreparationCompletedParams{
		UpdatedAt: timestamptz(request.Now), CompletedAt: timestamptz(request.Now), TenantID: stored.TenantID,
		JobID: stored.JobID, ArtifactID: stored.ArtifactID, LeaseOwner: &leaseOwner,
		ExpectedVersion: int64(stored.Version),
	})
	if err != nil {
		return inputprep.CompletionState{}, translateInputPreparationDatabaseError("complete Input preparation", err)
	}
	if rows != 1 {
		return inputprep.CompletionState{}, inputprep.ErrStateConflict
	}
	if err := insertInputPreparationJobEvent(ctx, queries, request.EventID, stored, jobRow.Version,
		inputEventCompleted, request.Now, map[string]any{"content_status": artifact.ContentAvailable}); err != nil {
		return inputprep.CompletionState{}, err
	}
	incomplete, err := queries.CountIncompleteInputArtifactPreparations(ctx,
		postgresdb.CountIncompleteInputArtifactPreparationsParams{TenantID: stored.TenantID, JobID: stored.JobID})
	if err != nil {
		return inputprep.CompletionState{}, translateInputPreparationDatabaseError("count incomplete Input preparations", err)
	}
	if incomplete > 0 {
		if err := tx.Commit(ctx); err != nil {
			return inputprep.CompletionState{}, translateInputPreparationDatabaseError("commit partial Input preparation completion", err)
		}
		return inputprep.CompletionState{MorePending: true, JobVersion: uint64(jobRow.Version)}, nil
	}
	if incomplete < 0 {
		return inputprep.CompletionState{}, fmt.Errorf("stored incomplete Input preparation count is invalid")
	}
	if err := repository.rebindPreparedImageRequest(ctx, queries, stored, jobRow); err != nil {
		return inputprep.CompletionState{}, err
	}
	rows, err = queries.TransitionPreparingJobQueued(ctx, postgresdb.TransitionPreparingJobQueuedParams{
		NextActionAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
		TenantID: stored.TenantID, JobID: stored.JobID, ExpectedVersion: jobRow.Version,
	})
	if err != nil {
		return inputprep.CompletionState{}, translateInputPreparationDatabaseError("queue prepared Job", err)
	}
	if rows != 1 {
		return inputprep.CompletionState{}, inputprep.ErrStateConflict
	}
	jobVersion := jobRow.Version + 1
	item := scheduling.WorkItem{
		SchemaVersion: scheduling.WorkItemSchemaVersion,
		OutboxID:      request.OutboxID,
		JobID:         stored.JobID,
		JobVersion:    uint64(jobVersion),
		TenantID:      stored.TenantID,
		Action:        scheduling.ActionExecute,
		Priority:      scheduling.MinimumPriority,
		AvailableAt:   request.Now.UTC(),
	}
	if err := item.Validate(); err != nil {
		return inputprep.CompletionState{}, fmt.Errorf("build prepared Job Work Item: %w", err)
	}
	payload, err := json.Marshal(item)
	if err != nil {
		return inputprep.CompletionState{}, fmt.Errorf("encode prepared Job Work Item: %w", err)
	}
	if err := queries.InsertOutboxEvent(ctx, postgresdb.InsertOutboxEventParams{
		ID: request.OutboxID, TenantID: stored.TenantID, AggregateID: stored.JobID,
		AggregateVersion: jobVersion, SchedulingDomainID: jobRow.SchedulingDomainID,
		Action: string(scheduling.ActionExecute), Payload: payload, AvailableAt: timestamptz(request.Now),
		NextAttemptAt: timestamptz(request.Now), CreatedAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
	}); err != nil {
		return inputprep.CompletionState{}, translateInputPreparationDatabaseError("insert prepared Job Outbox event", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return inputprep.CompletionState{}, translateInputPreparationDatabaseError("commit final Input preparation completion", err)
	}
	return inputprep.CompletionState{JobQueued: true, JobVersion: uint64(jobVersion)}, nil
}

func (repository *InputPreparationRepository) rebindPreparedImageRequest(
	ctx context.Context,
	queries *postgresdb.Queries,
	preparation inputprep.Preparation,
	jobRow postgresdb.LockPreparingJobRow,
) error {
	request, err := decodeCanonicalRequest(jobRow.CanonicalRequest, jobRow.RequestID)
	if err != nil {
		return fmt.Errorf("decode prepared Job Canonical Request: %w", err)
	}
	if request.Kind != media.KindImage {
		return nil
	}
	artifacts, err := queries.ListCompletedInputArtifactPreparations(ctx, postgresdb.ListCompletedInputArtifactPreparationsParams{
		TenantID: preparation.TenantID,
		JobID:    preparation.JobID,
	})
	if err != nil {
		return translateInputPreparationDatabaseError("read verified Input Artifact metadata", err)
	}
	metadata := make([]preparedImageMetadata, 0, len(artifacts))
	for _, prepared := range artifacts {
		artifactID, err := publicID(prepared.ArtifactID, idPrefixArtifact)
		if err != nil {
			return fmt.Errorf("decode prepared Input Artifact identity: %w", err)
		}
		metadata = append(metadata, preparedImageMetadata{
			role: prepared.Role, position: int(prepared.Position), artifactID: artifactID, mediaType: prepared.MediaType,
		})
	}
	if err := rebindPreparedImageRequest(&request, jobRow.ClientProtocol, metadata); err != nil {
		return err
	}
	canonical, _, err := encodeCanonicalRequest(request)
	if err != nil {
		return fmt.Errorf("encode prepared image Canonical Request: %w", err)
	}
	rows, err := queries.UpdatePreparingJobCanonicalRequest(ctx, postgresdb.UpdatePreparingJobCanonicalRequestParams{
		CanonicalRequest: canonical,
		TenantID:         preparation.TenantID,
		JobID:            preparation.JobID,
		ExpectedVersion:  jobRow.Version,
	})
	if err != nil {
		return translateInputPreparationDatabaseError("persist prepared image intermediate request", err)
	}
	if rows != 1 {
		return inputprep.ErrStateConflict
	}
	return nil
}

type preparedImageMetadata struct {
	role       string
	position   int
	artifactID string
	mediaType  string
}

func rebindPreparedImageRequest(request *media.Request, protocol string, artifacts []preparedImageMetadata) error {
	if request == nil || request.Kind != media.KindImage {
		return nil
	}
	if len(artifacts) == 0 {
		return fmt.Errorf("completed Input preparations have no verified Artifact metadata")
	}
	verifiedMediaTypes := make(map[string]string, len(artifacts))
	for _, prepared := range artifacts {
		mediaType, err := artifact.CanonicalImageMediaType(prepared.mediaType)
		if err != nil || mediaType != prepared.mediaType {
			return fmt.Errorf("prepared Input Artifact %q has invalid verified media type", prepared.artifactID)
		}
		reference, err := preparedImageReference(request, prepared.role, prepared.position, prepared.artifactID)
		if err != nil {
			return err
		}
		if reference.MediaType != "" && reference.MediaType != "image/unknown" && reference.MediaType != mediaType {
			return fmt.Errorf("prepared Input Artifact %q media type differs from the Canonical Request", prepared.artifactID)
		}
		reference.MediaType = mediaType
		verifiedMediaTypes[prepared.artifactID] = mediaType
	}
	if request.ImageContract != nil {
		for index := range request.ImageContract.Assets {
			asset := &request.ImageContract.Assets[index]
			if asset.Source.Kind == "artifact" {
				if mediaType := verifiedMediaTypes[asset.Source.ArtifactID]; mediaType != "" {
					asset.MediaType = mediaType
				}
			}
		}
	}
	if protocol == "OPENAI" || protocol == "GEMINI" || protocol == "UNIFIED_ASYNC" {
		request.ImageContract = nil
		request.ImageCodecRevision = ""
		if err := request.BindImageContract(protocol); err != nil {
			return fmt.Errorf("bind prepared image intermediate request: %w", err)
		}
		if protocol == "UNIFIED_ASYNC" && request.ImageContract == nil &&
			(request.NativeRequest == nil || !request.NativeRequest.Stream) {
			return fmt.Errorf("Unified Async image request could not be bound after input preparation")
		}
	}
	if err := request.ValidatePayload(); err != nil {
		return fmt.Errorf("validate prepared image Canonical Request: %w", err)
	}
	return nil
}

func preparedImageReference(request *media.Request, role string, position int, artifactID string) (*media.ArtifactReference, error) {
	if request == nil {
		return nil, fmt.Errorf("prepared image request is required")
	}
	switch role {
	case intake.InputPreparationRoleInput:
		if position < 0 || position >= len(request.Inputs) || request.Inputs[position].ArtifactID != artifactID {
			return nil, fmt.Errorf("prepared Input Artifact %q does not match its Canonical Request slot", artifactID)
		}
		return &request.Inputs[position], nil
	case intake.InputPreparationRoleMask:
		if position != 0 || request.Mask == nil || request.Mask.ArtifactID != artifactID {
			return nil, fmt.Errorf("prepared mask Artifact %q does not match its Canonical Request slot", artifactID)
		}
		return request.Mask, nil
	default:
		return nil, fmt.Errorf("prepared Input Artifact %q has invalid role %q", artifactID, role)
	}
}

type inputPreparationTransition func(
	context.Context,
	*postgresdb.Queries,
	inputprep.Preparation,
	postgresdb.LockPreparingJobRow,
) error

func (repository *InputPreparationRepository) transition(
	ctx context.Context,
	request inputprep.TransitionRequest,
	apply inputPreparationTransition,
) (inputprep.Preparation, error) {
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return inputprep.Preparation{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, err := lockMatchingInputPreparation(ctx, queries, request.Preparation)
	if err != nil {
		return inputprep.Preparation{}, err
	}
	jobRow, err := lockInputPreparationJob(ctx, queries, stored.TenantID, stored.JobID)
	if err != nil {
		return inputprep.Preparation{}, err
	}
	if request.Now.Before(stored.CreatedAt) {
		return inputprep.Preparation{}, fmt.Errorf("Input preparation transition precedes creation")
	}
	if err := apply(ctx, queries, stored, jobRow); err != nil {
		return inputprep.Preparation{}, err
	}
	row, err := queries.LockInputArtifactPreparation(ctx, postgresdb.LockInputArtifactPreparationParams{
		TenantID: stored.TenantID, JobID: stored.JobID, ArtifactID: stored.ArtifactID,
	})
	if err != nil {
		return inputprep.Preparation{}, translateInputPreparationDatabaseError("reload transitioned Input preparation", err)
	}
	updated, err := decodeInputPreparation(row)
	if err != nil {
		return inputprep.Preparation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return inputprep.Preparation{}, translateInputPreparationDatabaseError("commit Input preparation transition", err)
	}
	return updated, nil
}

func (repository *InputPreparationRepository) begin(
	ctx context.Context,
) (pgx.Tx, *postgresdb.Queries, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateInputPreparationDatabaseError("begin Input preparation transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateInputPreparationDatabaseError("configure Input preparation transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

func lockMatchingInputPreparation(
	ctx context.Context,
	queries *postgresdb.Queries,
	expected inputprep.Preparation,
) (inputprep.Preparation, error) {
	row, err := queries.LockInputArtifactPreparation(ctx, postgresdb.LockInputArtifactPreparationParams{
		TenantID: expected.TenantID, JobID: expected.JobID, ArtifactID: expected.ArtifactID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return inputprep.Preparation{}, inputprep.ErrStateConflict
	}
	if err != nil {
		return inputprep.Preparation{}, translateInputPreparationDatabaseError("lock Input preparation", err)
	}
	stored, err := decodeInputPreparation(row)
	if err != nil {
		return inputprep.Preparation{}, err
	}
	if !matchesInputPreparationSnapshot(stored, expected) {
		return inputprep.Preparation{}, inputprep.ErrStateConflict
	}
	return stored, nil
}

func lockInputPreparationJob(
	ctx context.Context,
	queries *postgresdb.Queries,
	tenantID, jobID string,
) (postgresdb.LockPreparingJobRow, error) {
	row, err := queries.LockPreparingJob(ctx, postgresdb.LockPreparingJobParams{TenantID: tenantID, JobID: jobID})
	if errors.Is(err, pgx.ErrNoRows) {
		return postgresdb.LockPreparingJobRow{}, inputprep.ErrStateConflict
	}
	if err != nil {
		return postgresdb.LockPreparingJobRow{}, translateInputPreparationDatabaseError("lock preparing Job", err)
	}
	if row.ID != jobID || row.TenantID != tenantID || row.Version < 1 || !row.UpdatedAt.Valid ||
		job.Status(row.Status) != job.StatusPreparingInputs {
		return postgresdb.LockPreparingJobRow{}, inputprep.ErrStateConflict
	}
	if row.SchedulingDomainID == "" {
		return postgresdb.LockPreparingJobRow{}, fmt.Errorf("stored preparing Job has no Scheduling Domain")
	}
	return row, nil
}

type inputPreparationFailureJob struct {
	TenantID    string
	ID          string
	ClientKeyID string

	Status           string
	Version          int64
	SchedulingDomain string
}

func lockInputPreparationFailureJob(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, jobID string,
) (inputPreparationFailureJob, error) {
	var row inputPreparationFailureJob
	err := tx.QueryRow(ctx, `
SELECT tenant_id, id, client_key_id, status, version, scheduling_domain_id
FROM jobs
WHERE tenant_id = $1 AND id = $2
FOR UPDATE`, tenantID, jobID).Scan(
		&row.TenantID, &row.ID, &row.ClientKeyID,
		&row.Status, &row.Version, &row.SchedulingDomain,
	)
	if err == nil && (row.TenantID != tenantID || row.ID != jobID || row.ClientKeyID == "") {
		return inputPreparationFailureJob{}, fmt.Errorf("stored Input preparation Job identity is invalid")
	}
	return row, err
}

func insertInputPreparationJobEvent(
	ctx context.Context,
	queries *postgresdb.Queries,
	eventID string,
	preparation inputprep.Preparation,
	jobVersion int64,
	eventType string,
	now time.Time,
	details map[string]any,
) error {
	payload := map[string]any{
		"artifact_id": preparation.ArtifactID,
		"role":        preparation.Role,
		"position":    preparation.Position,
	}
	for key, value := range details {
		payload[key] = value
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode Input preparation Job event: %w", err)
	}
	rows, err := queries.InsertInputPreparationJobEvent(ctx, postgresdb.InsertInputPreparationJobEventParams{
		ID:         eventID,
		TenantID:   preparation.TenantID,
		JobID:      preparation.JobID,
		JobVersion: jobVersion,
		Type:       eventType,
		Payload:    encoded,
		OccurredAt: timestamptz(now),
	})
	if err != nil {
		return translateInputPreparationDatabaseError("insert Input preparation Job event", err)
	}
	if rows != 0 && rows != 1 {
		return fmt.Errorf("Input preparation Job event affected %d rows", rows)
	}
	return nil
}

func decodeInputPreparation(row postgresdb.LockInputArtifactPreparationRow) (inputprep.Preparation, error) {
	if row.Position < 0 || row.AttemptCount < 0 || row.Version < 1 || row.ArtifactVersion < 1 ||
		!row.NextAttemptAt.Valid || !row.CreatedAt.Valid || !row.UpdatedAt.Valid || !row.ArtifactExpiresAt.Valid ||
		(len(row.ChecksumSha256) != 0 && len(row.ChecksumSha256) != sha256.Size) {
		return inputprep.Preparation{}, fmt.Errorf("stored Input preparation scalar values are invalid")
	}
	if row.ArtifactRetentionStatus != "RETAINED" {
		return inputprep.Preparation{}, fmt.Errorf("stored Input preparation Artifact is not retained")
	}
	preparation := inputprep.Preparation{
		TenantID: row.TenantID, JobID: row.JobID, ArtifactID: row.ArtifactID,
		Role: row.Role, Position: int(row.Position), SourceURL: row.SourceUrl,
		DeclaredMediaType: row.DeclaredMediaType, Status: inputprep.Status(row.Status),
		AttemptCount: int(row.AttemptCount), NextAttemptAt: row.NextAttemptAt.Time.UTC(),
		LeaseOwner: stringValue(row.LeaseOwner), LeaseExpiresAt: timeValue(row.LeaseExpiresAt),
		Version: uint64(row.Version), Store: row.Store, ObjectKey: row.ObjectKey,
		ArtifactStatus: artifact.ContentStatus(row.ArtifactContentStatus), ArtifactVersion: uint64(row.ArtifactVersion),
		ArtifactExpiresAt: row.ArtifactExpiresAt.Time.UTC(), SizeBytes: int64Value(row.SizeBytes),
		MediaType: stringValue(row.MediaType), Width: int32Value(row.Width), Height: int32Value(row.Height),
		DurationMillis: int64Value(row.DurationMillis), LastErrorCode: stringValue(row.LastErrorCode),
		LastErrorMessage: stringValue(row.LastErrorMessage), CreatedAt: row.CreatedAt.Time.UTC(),
		UpdatedAt: row.UpdatedAt.Time.UTC(), CompletedAt: timeValue(row.CompletedAt),
	}
	copy(preparation.ChecksumSHA256[:], row.ChecksumSha256)
	if preparation.ArtifactStatus == artifact.ContentVerifying ||
		preparation.ArtifactStatus == artifact.ContentAvailable ||
		preparation.ArtifactStatus == artifact.ContentQuarantined {
		if preparation.SizeBytes < 1 || preparation.ChecksumSHA256 == ([sha256.Size]byte{}) {
			return inputprep.Preparation{}, fmt.Errorf("stored materialized Input Artifact evidence is invalid")
		}
	}
	if preparation.ArtifactStatus == artifact.ContentAvailable &&
		(preparation.MediaType == "" || preparation.Width < 1 || preparation.Height < 1) {
		return inputprep.Preparation{}, fmt.Errorf("stored available Input Artifact metadata is invalid")
	}
	if err := preparation.Validate(); err != nil {
		return inputprep.Preparation{}, fmt.Errorf("stored Input preparation is invalid: %w", err)
	}
	return preparation, nil
}

func claimMatchesPreparation(
	claimed postgresdb.InputArtifactPreparation,
	stored inputprep.Preparation,
	request inputprep.ClaimRequest,
) bool {
	return claimed.TenantID == stored.TenantID && claimed.JobID == stored.JobID &&
		claimed.ArtifactID == stored.ArtifactID && claimed.Role == stored.Role &&
		int(claimed.Position) == stored.Position && claimed.SourceUrl == stored.SourceURL &&
		claimed.DeclaredMediaType == stored.DeclaredMediaType &&
		inputprep.Status(claimed.Status) == inputprep.StatusFetching && stored.Status == inputprep.StatusFetching &&
		int(claimed.AttemptCount) == stored.AttemptCount && claimed.Version == int64(stored.Version) &&
		stringValue(claimed.LeaseOwner) == request.LeaseOwner && stored.LeaseOwner == request.LeaseOwner &&
		claimed.LeaseExpiresAt.Valid && claimed.LeaseExpiresAt.Time.Equal(request.LeaseExpiresAt) &&
		stored.LeaseExpiresAt.Equal(request.LeaseExpiresAt) && stored.LeaseExpiresAt.After(request.Now)
}

func matchesInputPreparationSnapshot(stored, expected inputprep.Preparation) bool {
	return stored.TenantID == expected.TenantID && stored.JobID == expected.JobID &&
		stored.ArtifactID == expected.ArtifactID && stored.Role == expected.Role && stored.Position == expected.Position &&
		stored.SourceURL == expected.SourceURL && stored.DeclaredMediaType == expected.DeclaredMediaType &&
		stored.Status == expected.Status && stored.AttemptCount == expected.AttemptCount &&
		sameInputPreparationTime(stored.NextAttemptAt, expected.NextAttemptAt) &&
		stored.LeaseOwner == expected.LeaseOwner && sameInputPreparationTime(stored.LeaseExpiresAt, expected.LeaseExpiresAt) &&
		stored.Version == expected.Version && stored.Store == expected.Store && stored.ObjectKey == expected.ObjectKey &&
		stored.ArtifactStatus == expected.ArtifactStatus && stored.ArtifactVersion == expected.ArtifactVersion &&
		sameInputPreparationTime(stored.ArtifactExpiresAt, expected.ArtifactExpiresAt) &&
		stored.SizeBytes == expected.SizeBytes && stored.ChecksumSHA256 == expected.ChecksumSHA256 &&
		stored.MediaType == expected.MediaType && stored.Width == expected.Width && stored.Height == expected.Height &&
		stored.DurationMillis == expected.DurationMillis && stored.LastErrorCode == expected.LastErrorCode &&
		stored.LastErrorMessage == expected.LastErrorMessage && sameInputPreparationTime(stored.CreatedAt, expected.CreatedAt) &&
		sameInputPreparationTime(stored.UpdatedAt, expected.UpdatedAt) &&
		sameInputPreparationTime(stored.CompletedAt, expected.CompletedAt)
}

func sameInputPreparationTime(left, right time.Time) bool {
	if left.IsZero() || right.IsZero() {
		return left.IsZero() && right.IsZero()
	}
	return left.Equal(right)
}

func inputPreparationStagingKey(preparation inputprep.Preparation) string {
	return fmt.Sprintf("tenants/%s/input-preparation-staging/%s/%s",
		preparation.TenantID, preparation.JobID, preparation.ArtifactID)
}

func commitInputPreparationTransaction(ctx context.Context, tx pgx.Tx, operation string) error {
	if err := tx.Commit(ctx); err != nil {
		return translateInputPreparationDatabaseError(operation, err)
	}
	return nil
}

func translateInputPreparationDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		switch postgresError.Code {
		case "40001", "40P01", "53300", "55P03", "57014", "57P03":
			return fmt.Errorf("%s temporarily unavailable: %w", operation, err)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ inputprep.Repository = (*InputPreparationRepository)(nil)
