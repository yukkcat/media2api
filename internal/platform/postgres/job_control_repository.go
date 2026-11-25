package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/scheduling"
)

type JobControlRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

type JobControlRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

func NewJobControlRepository(pool *pgxpool.Pool, config JobControlRepositoryConfig) (*JobControlRepository, error) {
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
		return nil, fmt.Errorf("PostgreSQL Job Control timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL lock timeout cannot exceed statement timeout")
	}
	return &JobControlRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *JobControlRepository) GetJob(
	ctx context.Context,
	client intake.AuthenticatedClient,
	clientProtocol intake.ClientProtocolIdentity,
	publicJobID string,
) (jobcontrol.Job, error) {
	lookup, err := encodeJobControlLookup(client, clientProtocol, publicJobID)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	row, err := repository.queries.GetClientJob(ctx, postgresdb.GetClientJobParams{
		TenantID: lookup.tenantID, ClientKeyID: lookup.clientKeyID,
		ClientProtocol: lookup.clientProtocol, ClientAdapterRevision: lookup.clientAdapterRevision,
		ClientTemplateRevision: lookup.clientTemplateRevision, JobID: lookup.jobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return jobcontrol.Job{}, jobcontrol.ErrNotFound
	}
	if err != nil {
		return jobcontrol.Job{}, translateJobControlDatabaseError("load Client Job", err)
	}
	result, err := decodeClientJob(row)
	if err != nil {
		return jobcontrol.Job{}, fmt.Errorf("decode Client Job: %w", err)
	}
	return result, nil
}

func (repository *JobControlRepository) ListArtifacts(
	ctx context.Context,
	client intake.AuthenticatedClient,
	clientProtocol intake.ClientProtocolIdentity,
	publicJobID string,
) ([]jobcontrol.Artifact, error) {
	artifacts, _, err := repository.ListProjectedArtifacts(ctx, client, clientProtocol, publicJobID, jobcontrol.ProjectionMetadata)
	return artifacts, err
}

// Resolve async delivery from the same authorized snapshot as the output list.
func (repository *JobControlRepository) ListProjectedArtifacts(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, publicJobID string, projection jobcontrol.Projection) ([]jobcontrol.Artifact, jobcontrol.Projection, error) {
	lookup, err := encodeJobControlLookup(client, clientProtocol, publicJobID)
	if err != nil {
		return nil, "", err
	}
	tx, err := repository.beginArtifactRead(ctx)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	rows, jobRow, err := listAuthorizedClientArtifacts(ctx, repository.queries.WithTx(tx), lookup)
	if err != nil {
		return nil, "", err
	}
	projection, err = clientArtifactProjection(jobRow, projection)
	if err != nil {
		return nil, "", err
	}
	artifacts := make([]jobcontrol.Artifact, 0, len(rows))
	for index, row := range rows {
		value, err := decodeClientArtifact(row)
		if err != nil {
			return nil, "", fmt.Errorf("decode Client Job Artifact %d: %w", index, err)
		}
		artifacts = append(artifacts, value)
	}
	if jobRow.Status == "SUCCEEDED" && len(jobRow.AttemptCompletion) > 0 {
		artifacts, err = mergePublicImageLinks(ctx, tx, jobRow, artifacts, projection != jobcontrol.ProjectionMetadata)
		if err != nil {
			return nil, "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", translateJobControlDatabaseError("commit Client Artifact reads", err)
	}
	return artifacts, projection, nil
}

func clientArtifactProjection(row postgresdb.GetClientJobRow, requested jobcontrol.Projection) (jobcontrol.Projection, error) {
	fallback := requested
	if fallback == "" {
		fallback = jobcontrol.ProjectionURL
	}
	if row.ClientProtocol != "UNIFIED_ASYNC" || requested == jobcontrol.ProjectionMetadata || row.Status != string(job.StatusSucceeded) {
		return fallback, nil
	}
	var request struct {
		Kind media.Kind `json:"kind"`
	}
	if err := json.Unmarshal(row.CanonicalRequest, &request); err != nil {
		return "", err
	}
	if request.Kind != media.KindImage {
		return fallback, nil
	}
	var policy channelpolicy.Policy
	if err := json.Unmarshal(row.ProcessingPolicySnapshot, &policy); err != nil {
		return "", err
	}
	if requested == "" || policy.Media.DeliveryForced {
		return (jobcontrol.Job{MediaPolicy: policy.Media}).ImageProjection(fallback), nil
	}
	return requested, nil
}

func listAuthorizedClientArtifacts(ctx context.Context, queries *postgresdb.Queries, lookup encodedJobControlLookup) ([]postgresdb.ListClientJobArtifactsRow, postgresdb.GetClientJobRow, error) {
	params := postgresdb.GetClientJobParams{
		TenantID: lookup.tenantID, ClientKeyID: lookup.clientKeyID,
		ClientProtocol: lookup.clientProtocol, ClientAdapterRevision: lookup.clientAdapterRevision,
		ClientTemplateRevision: lookup.clientTemplateRevision, JobID: lookup.jobID,
	}
	jobRow, err := queries.GetClientJob(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, jobRow, jobcontrol.ErrNotFound
	} else if err != nil {
		return nil, jobRow, translateJobControlDatabaseError("verify Client Job visibility", err)
	}
	rows, err := queries.ListClientJobArtifacts(ctx, postgresdb.ListClientJobArtifactsParams{
		TenantID: lookup.tenantID, ClientKeyID: lookup.clientKeyID,
		ClientProtocol: lookup.clientProtocol, ClientAdapterRevision: lookup.clientAdapterRevision,
		ClientTemplateRevision: lookup.clientTemplateRevision, JobID: lookup.jobID,
	})
	if err != nil {
		return nil, jobRow, translateJobControlDatabaseError("list Client Job Artifacts", err)
	}
	return rows, jobRow, nil
}

func (repository *JobControlRepository) beginArtifactRead(ctx context.Context) (pgx.Tx, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, translateJobControlDatabaseError("begin Client Artifact read", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, translateJobControlDatabaseError("configure Client Artifact read", err)
	}
	return tx, nil
}

type cancellationJobRow struct {
	Status             string
	Version            int64
	CancelRequested    bool
	SchedulingDomainID string
}

type cancellationAttemptRow struct {
	ID                string
	Status            string
	Version           int64
	RemoteOperationID *string
	Failure           []byte
	LocalImageTotal   int
	LocalImageIndex   int
}

func (repository *JobControlRepository) Cancel(ctx context.Context, request jobcontrol.CancelRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Job cancellation: %w", err)
	}
	lookup, err := encodeJobControlLookup(request.Client, request.ClientProtocol, request.JobID)
	if err != nil {
		return err
	}
	tenantID, jobID := lookup.tenantID, lookup.jobID
	jobEventID, attemptEventID, outboxID, err := encodeCancellationIDs(request)
	if err != nil {
		return err
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return translateJobControlDatabaseError("begin Job cancellation", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		return translateJobControlDatabaseError("configure Job cancellation", err)
	}

	jobRow, err := lockCancellationJob(ctx, tx, lookup)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobcontrol.ErrNotFound
	}
	if err != nil {
		return translateJobControlDatabaseError("lock Client Job for cancellation", err)
	}
	if job.Status(jobRow.Status).IsTerminal() {
		return commitJobControlTransaction(ctx, tx, "commit terminal Job cancellation read")
	}
	attemptRow, hasAttempt, err := lockLatestCancellationAttempt(ctx, tx, tenantID, jobID)
	if err != nil {
		return translateJobControlDatabaseError("lock latest cancellation Attempt", err)
	}
	if cancellationCanRelease(jobRow, attemptRow, hasAttempt) {
		err = repository.cancelBeforeProvider(ctx, tx, request, tenantID, jobID, jobEventID, attemptEventID, jobRow, attemptRow, hasAttempt)
	} else if cancellationNeedsFinalization(jobRow, attemptRow, hasAttempt) {
		err = repository.stopRetryForFinalization(ctx, tx, request, tenantID, jobID, jobEventID, attemptEventID, outboxID, jobRow, attemptRow)
	} else if job.Status(jobRow.Status) == job.StatusStoringArtifacts &&
		attemptRow.LocalImageIndex > 0 && attemptRow.LocalImageIndex < attemptRow.LocalImageTotal {
		err = repository.stopLocalImagesAfterTransfer(ctx, tx, request, tenantID, jobID, jobEventID, outboxID, jobRow)
	} else if cancellationIsTooLate(jobRow) {
		// Artifact transfer and finalization own the durable provider outcome.
		// Late cancellation must not invalidate that transition.
		return commitJobControlTransaction(ctx, tx, "commit late Job cancellation read")
	} else {
		err = repository.requestProviderCancellation(ctx, tx, request, tenantID, jobID, jobEventID, attemptEventID, outboxID, jobRow, attemptRow, hasAttempt)
	}
	if err != nil {
		return err
	}
	return commitJobControlTransaction(ctx, tx, "commit Job cancellation")
}

func lockCancellationJob(ctx context.Context, tx pgx.Tx, lookup encodedJobControlLookup) (cancellationJobRow, error) {
	var row cancellationJobRow
	err := tx.QueryRow(ctx, `
SELECT status, version, cancel_requested, scheduling_domain_id
FROM jobs
WHERE tenant_id = $1
  AND client_key_id = $2
  AND client_protocol = $3
  AND client_adapter_revision = $4
  AND client_template_revision IS NOT DISTINCT FROM $5::text
  AND id = $6
FOR UPDATE`, lookup.tenantID, lookup.clientKeyID, lookup.clientProtocol, lookup.clientAdapterRevision, lookup.clientTemplateRevision, lookup.jobID).Scan(
		&row.Status,
		&row.Version,
		&row.CancelRequested,
		&row.SchedulingDomainID,
	)
	return row, err
}

func lockLatestCancellationAttempt(ctx context.Context, tx pgx.Tx, tenantID, jobID string) (cancellationAttemptRow, bool, error) {
	var row cancellationAttemptRow
	err := tx.QueryRow(ctx, `
SELECT id, status, version, remote_operation_id, failure,
       COALESCE((processing_policy_snapshot->'media'->>'local_image_total')::integer, 0),
       COALESCE((processing_policy_snapshot->'media'->>'local_image_index')::integer, 0)
FROM attempts
WHERE tenant_id = $1 AND job_id = $2
ORDER BY sequence DESC
LIMIT 1
FOR UPDATE`, tenantID, jobID).Scan(&row.ID, &row.Status, &row.Version, &row.RemoteOperationID, &row.Failure, &row.LocalImageTotal, &row.LocalImageIndex)
	if errors.Is(err, pgx.ErrNoRows) {
		return cancellationAttemptRow{}, false, nil
	}
	return row, err == nil, err
}

func cancellationCanRelease(jobRow cancellationJobRow, attemptRow cancellationAttemptRow, hasAttempt bool) bool {
	switch job.Status(jobRow.Status) {
	case job.StatusCreated, job.StatusPreparingInputs, job.StatusQueued:
		return !hasAttempt || attempt.Status(attemptRow.Status) == attempt.StatusCreated
	case job.StatusRunning:
		return hasAttempt && (attempt.Status(attemptRow.Status) == attempt.StatusCreated ||
			attempt.Status(attemptRow.Status) == attempt.StatusSubmitRetryWait ||
			attempt.Status(attemptRow.Status) == attempt.StatusSucceeded)
	case job.StatusRetryWait:
		if !hasAttempt {
			return false
		}
		if attempt.Status(attemptRow.Status) == attempt.StatusSubmitRetryWait {
			return true
		}
		return attempt.Status(attemptRow.Status) == attempt.StatusRetryableFailed && failureHasNoProviderLiability(attemptRow.Failure)
	default:
		return false
	}
}

func cancellationIsTooLate(jobRow cancellationJobRow) bool {
	switch job.Status(jobRow.Status) {
	case job.StatusStoringArtifacts, job.StatusFinalizing:
		return true
	default:
		return false
	}
}

func cancellationNeedsFinalization(jobRow cancellationJobRow, attemptRow cancellationAttemptRow, hasAttempt bool) bool {
	return job.Status(jobRow.Status) == job.StatusRetryWait &&
		hasAttempt &&
		attempt.Status(attemptRow.Status) == attempt.StatusRetryableFailed &&
		!failureHasNoProviderLiability(attemptRow.Failure)
}

func failureHasNoProviderLiability(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	var document failureDocument
	return json.Unmarshal(payload, &document) == nil && document.Liability == provider.LiabilityNone
}

func (repository *JobControlRepository) cancelBeforeProvider(
	ctx context.Context, tx pgx.Tx, request jobcontrol.CancelRequest, tenantID, jobID, jobEventID, attemptEventID string,
	jobRow cancellationJobRow, attemptRow cancellationAttemptRow, hasAttempt bool,
) error {
	queries := repository.queries.WithTx(tx)
	if hasAttempt {
		current := attempt.Status(attemptRow.Status)
		if current == attempt.StatusCreated || current == attempt.StatusSubmitRetryWait {
			if err := current.ValidateTransition(attempt.StatusCanceled); err != nil {
				return err
			}
			cancellation, _ := json.Marshal(map[string]any{"disposition": provider.CancellationNotSent, "requested_at": request.Now.UTC()})
			transition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
				NextStatus: string(attempt.StatusCanceled), Cancellation: cancellation, TerminalAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
				TenantID: tenantID, JobID: jobID, AttemptID: attemptRow.ID, ExpectedVersion: attemptRow.Version, ExpectedStatus: attemptRow.Status,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("Attempt changed during cancellation")
			}
			if err != nil {
				return translateJobControlDatabaseError("cancel pre-provider Attempt", err)
			}
			attemptRow.Version = transition.Version
		}
		if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
			ID: attemptEventID, TenantID: tenantID, JobID: jobID, AttemptID: attemptRow.ID, AttemptVersion: attemptRow.Version,
			Type: "ATTEMPT_CANCELED_BY_CLIENT", Payload: emptyJSONObject, OccurredAt: timestamptz(request.Now),
		}); err != nil {
			return translateJobControlDatabaseError("insert cancellation Attempt event", err)
		}
	}
	if err := job.Status(jobRow.Status).ValidateTransition(job.StatusCanceled); err != nil {
		return err
	}
	if attemptRow.LocalImageTotal > 1 {
		if err := extendLocalImageOutputLifetime(ctx, tx, tenantID, jobID, request.Now); err != nil {
			return err
		}
	}
	var jobVersion int64
	err := tx.QueryRow(ctx, `
UPDATE jobs
SET status = 'CANCELED', cancel_requested = true, version = version + 1, next_action_at = NULL, terminal_at = $1, updated_at = $1
WHERE tenant_id = $2 AND id = $3 AND version = $4 AND status = $5
RETURNING version`, request.Now.UTC(), tenantID, jobID, jobRow.Version, jobRow.Status).Scan(&jobVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Job changed during cancellation")
	}
	if err != nil {
		return translateJobControlDatabaseError("cancel pre-provider Job", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: jobEventID, TenantID: tenantID, JobID: jobID, JobVersion: jobVersion, Type: "JOB_CANCELED", OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("insert canceled Job event", err)
	}
	return nil
}

func (repository *JobControlRepository) stopRetryForFinalization(
	ctx context.Context, tx pgx.Tx, request jobcontrol.CancelRequest, tenantID, jobID, jobEventID, attemptEventID, outboxID string,
	jobRow cancellationJobRow, attemptRow cancellationAttemptRow,
) error {
	if jobRow.CancelRequested {
		return nil
	}
	if err := job.Status(jobRow.Status).ValidateTransition(job.StatusFinalizing); err != nil {
		return err
	}
	if attempt.Status(attemptRow.Status) != attempt.StatusRetryableFailed {
		return fmt.Errorf("only a terminal retryable Attempt can stop for finalization")
	}
	queries := repository.queries.WithTx(tx)
	var attemptVersion int64
	err := tx.QueryRow(ctx, `
UPDATE attempts
SET next_action_at = NULL, version = version + 1, updated_at = $1
WHERE tenant_id = $2 AND job_id = $3 AND id = $4 AND version = $5 AND status = $6
RETURNING version`, request.Now.UTC(), tenantID, jobID, attemptRow.ID, attemptRow.Version, attemptRow.Status).Scan(&attemptVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Attempt changed while stopping retry")
	}
	if err != nil {
		return translateJobControlDatabaseError("stop unsafe Attempt retry", err)
	}
	var jobVersion int64
	err = tx.QueryRow(ctx, `
UPDATE jobs
SET status = 'FINALIZING', cancel_requested = true, version = version + 1, next_action_at = $1, updated_at = $1
WHERE tenant_id = $2 AND id = $3 AND version = $4 AND status = $5
RETURNING version`, request.Now.UTC(), tenantID, jobID, jobRow.Version, jobRow.Status).Scan(&jobVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Job changed while stopping retry")
	}
	if err != nil {
		return translateJobControlDatabaseError("finalize canceled Job retry", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: attemptEventID, TenantID: tenantID, JobID: jobID, AttemptID: attemptRow.ID, AttemptVersion: attemptVersion,
		Type: "ATTEMPT_RETRY_STOPPED_BY_CLIENT", Payload: emptyJSONObject, OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("insert stopped retry Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: jobEventID, TenantID: tenantID, JobID: jobID, JobVersion: jobVersion, Type: "JOB_CANCEL_REQUESTED", OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("insert stopped retry Job event", err)
	}
	return insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: outboxID, TenantID: tenantID, JobID: jobID, JobVersion: uint64(jobVersion), SchedulingDomainID: jobRow.SchedulingDomainID,
		Priority: scheduling.MinimumPriority, AvailableAt: request.Now, CreatedAt: request.Now,
	})
}

func decodeClientJob(row postgresdb.GetClientJobRow) (jobcontrol.Job, error) {
	jobID, err := publicID(row.ID, idPrefixJob)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	tenantID, err := publicID(row.TenantID, idPrefixTenant)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	clientKeyID, err := publicID(row.ClientKeyID, idPrefixClientKey)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	clientProtocol, err := decodeClientProtocolIdentity(row.ClientProtocol, row.ClientAdapterRevision, row.ClientTemplateRevision)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	modelRevisionID, err := publicID(row.ModelRevisionID, idPrefixModelRevision)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	request, err := decodeCanonicalRequest(row.CanonicalRequest, row.RequestID)
	if err != nil {
		return jobcontrol.Job{}, err
	}
	if row.Version < 1 || row.ExpectedOutputs < 1 || !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return jobcontrol.Job{}, fmt.Errorf("stored Job scalar values are invalid")
	}
	var webhook *intake.Webhook
	if len(row.Webhook) > 0 {
		webhook = new(intake.Webhook)
		if err := json.Unmarshal(row.Webhook, webhook); err != nil {
			return jobcontrol.Job{}, fmt.Errorf("decode stored Webhook: %w", err)
		}
	}
	metadata := map[string]string{}
	if err := json.Unmarshal(row.Metadata, &metadata); err != nil {
		return jobcontrol.Job{}, fmt.Errorf("decode stored metadata: %w", err)
	}
	result := jobcontrol.Job{Snapshot: intake.JobSnapshot{
		PartialOutputPolicy: media.PartialOutputPolicy(row.PartialOutputPolicy),
		ID:                  jobID, TenantID: tenantID, ClientKeyID: clientKeyID, ClientProtocol: clientProtocol, ModelRevisionID: modelRevisionID,
		SchedulingDomainID: row.SchedulingDomainID, CanonicalRequest: request, Delivery: intake.Delivery(row.Delivery), Webhook: webhook, Metadata: metadata,
		Status: job.Status(row.Status), Version: uint64(row.Version),
		CancelRequested: row.CancelRequested,
		StartedAt:       optionalTimestamptz(row.StartedAt), CompletedAt: optionalTimestamptz(row.CompletedAt),
		CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(),
	}}
	if !result.Snapshot.Delivery.Valid() {
		return jobcontrol.Job{}, fmt.Errorf("stored Job Delivery is invalid")
	}
	if len(row.ProcessingPolicySnapshot) > 0 {
		var policy channelpolicy.Policy
		if err := json.Unmarshal(row.ProcessingPolicySnapshot, &policy); err != nil {
			return jobcontrol.Job{}, fmt.Errorf("decode stored processing policy: %w", err)
		}
		result.MediaPolicy = policy.Media
	}
	if len(row.AttemptFailure) > 0 {
		var failure failureDocument
		if err := json.Unmarshal(row.AttemptFailure, &failure); err != nil {
			return jobcontrol.Job{}, fmt.Errorf("decode stored failure class: %w", err)
		}
		if failure.RetryAfterMillis < 0 {
			return jobcontrol.Job{}, fmt.Errorf("stored failure retry delay is invalid")
		}
		result.Failure = &jobcontrol.FailureEvidence{
			PublicStatus: failure.PublicStatus, PublicMessage: failure.PublicMessage,
			Class: string(failure.Class), Code: failure.Code, Param: failure.Param, Message: failure.Message,
			Retryable:         failure.Retry != provider.RetryNone && !failure.RetrySuppressed,
			RetryAfterSeconds: int((failure.RetryAfterMillis + 999) / 1000),
		}
	}
	if len(row.AttemptCompletion) > 0 {
		var completion durableCompletionDocument
		if err := json.Unmarshal(row.AttemptCompletion, &completion); err != nil {
			return jobcontrol.Job{}, fmt.Errorf("decode durable Completion: %w", err)
		}
		result.Result = completion.Result
		if result.Result != nil && result.Result.ImageContract != nil {
			c := result.Result.ImageContract
			identities := map[string]string{}
			for i := range c.Assets {
				a := &c.Assets[i]
				external := a.IsPublicImageReference()
				rawID := a.Source.ArtifactID
				if external {
					rawID = a.Source.Reference
				}
				id, err := publicID(rawID, idPrefixArtifact)
				if err != nil {
					return jobcontrol.Job{}, err
				}
				identities[a.ID] = id
				a.ID = id
				if external {
					a.Source.Reference, a.Source.ScopeID = id, id
				} else {
					a.Source.ArtifactID = id
				}
			}
			for i := range c.Groups {
				for j := range c.Groups[i].Parts {
					p := &c.Groups[i].Parts[j]
					if p.Type == "image" {
						p.AssetID = identities[p.AssetID]
					}
				}
			}
		}
	}
	return result, nil
}

func decodeClientArtifact(row postgresdb.ListClientJobArtifactsRow) (jobcontrol.Artifact, error) {
	id, err := publicID(row.ID, idPrefixArtifact)
	if err != nil {
		return jobcontrol.Artifact{}, err
	}
	tenantID, err := publicID(row.TenantID, idPrefixTenant)
	if err != nil {
		return jobcontrol.Artifact{}, err
	}
	if row.JobID == nil {
		return jobcontrol.Artifact{}, fmt.Errorf("output Artifact has no Job")
	}
	jobID, err := publicID(*row.JobID, idPrefixJob)
	if err != nil {
		return jobcontrol.Artifact{}, err
	}
	if !row.CreatedAt.Valid || row.SizeBytes == nil || *row.SizeBytes < 0 || len(row.ChecksumSha256) != 32 {
		return jobcontrol.Artifact{}, fmt.Errorf("stored Artifact scalar values are invalid")
	}
	var checksum [32]byte
	copy(checksum[:], row.ChecksumSha256)
	artifact := jobcontrol.Artifact{
		ID: id, TenantID: tenantID, JobID: jobID, Kind: row.Kind, ContentStatus: row.ContentStatus, RetentionStatus: row.RetentionStatus,
		Store: row.Store, ObjectKey: row.ObjectKey, MediaType: stringValue(row.MediaType), SizeBytes: *row.SizeBytes, ChecksumSHA256: checksum,
		Width: int32Value(row.Width), Height: int32Value(row.Height), DurationMillis: int64Value(row.DurationMillis),
		CreatedAt: row.CreatedAt.Time.UTC(), ExpiresAt: optionalTimestamptz(row.ExpiresAt),
	}
	return artifact, nil
}

type encodedJobControlLookup struct {
	tenantID               string
	clientKeyID            string
	clientProtocol         string
	clientAdapterRevision  string
	clientTemplateRevision *string
	jobID                  string
}

func encodeJobControlLookup(client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, publicJobID string) (encodedJobControlLookup, error) {
	if err := client.Validate(); err != nil {
		return encodedJobControlLookup{}, fmt.Errorf("invalid authenticated Client: %w", err)
	}
	tenantID, err := databaseID(client.TenantID, idPrefixTenant)
	if err != nil {
		return encodedJobControlLookup{}, fmt.Errorf("invalid authenticated Tenant: %w", err)
	}
	clientKeyID, err := databaseID(client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		return encodedJobControlLookup{}, fmt.Errorf("invalid authenticated Client Key: %w", err)
	}
	protocol, adapterRevision, templateRevision, err := encodeClientProtocolIdentity(clientProtocol)
	if err != nil {
		return encodedJobControlLookup{}, err
	}
	jobID, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		return encodedJobControlLookup{}, jobcontrol.ErrNotFound
	}
	return encodedJobControlLookup{
		tenantID: tenantID, clientKeyID: clientKeyID,
		clientProtocol: protocol, clientAdapterRevision: adapterRevision,
		clientTemplateRevision: templateRevision, jobID: jobID,
	}, nil
}

func encodeCancellationIDs(request jobcontrol.CancelRequest) (string, string, string, error) {
	targets := []struct{ value, prefix string }{
		{request.JobEventID, idPrefixEvent},
		{request.AttemptEventID, idPrefixEvent}, {request.OutboxID, idPrefixOutbox},
	}
	values := make([]string, len(targets))
	for index, target := range targets {
		raw, err := databaseID(target.value, target.prefix)
		if err != nil {
			return "", "", "", fmt.Errorf("invalid cancellation identity: %w", err)
		}
		values[index] = raw
	}
	return values[0], values[1], values[2], nil
}

func commitJobControlTransaction(ctx context.Context, tx pgx.Tx, operation string) error {
	if err := tx.Commit(ctx); err != nil {
		return translateJobControlDatabaseError(operation, err)
	}
	return nil
}

func translateJobControlDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ jobcontrol.Repository = (*JobControlRepository)(nil)

func (repository *JobControlRepository) requestProviderCancellation(
	ctx context.Context, tx pgx.Tx, request jobcontrol.CancelRequest, tenantID, jobID, jobEventID, attemptEventID, outboxID string,
	jobRow cancellationJobRow, attemptRow cancellationAttemptRow, hasAttempt bool,
) error {
	if jobRow.CancelRequested {
		return nil
	}
	if !hasAttempt {
		return fmt.Errorf("active Job has no Attempt to cancel")
	}
	queries := repository.queries.WithTx(tx)
	nextJobStatus := job.Status(jobRow.Status)
	nextAttemptStatus := attempt.Status(attemptRow.Status)
	if !nextAttemptStatus.CanTransitionTo(attempt.StatusCancelRequested) ||
		!nextJobStatus.CanTransitionTo(job.StatusCancelRequested) {
		return fmt.Errorf("Job and Attempt cannot enter cancellation from %s/%s", nextJobStatus, nextAttemptStatus)
	}
	nextAttemptStatus = attempt.StatusCancelRequested
	nextJobStatus = job.StatusCancelRequested
	cancellation, _ := json.Marshal(map[string]any{"disposition": provider.CancellationRequested, "requested_at": request.Now.UTC()})
	transition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus: string(nextAttemptStatus), Cancellation: cancellation, NextActionAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
		TenantID: tenantID, JobID: jobID, AttemptID: attemptRow.ID, ExpectedVersion: attemptRow.Version, ExpectedStatus: attemptRow.Status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Attempt changed during cancellation request")
	}
	if err != nil {
		return translateJobControlDatabaseError("request provider Attempt cancellation", err)
	}
	attemptRow.Version = transition.Version
	var jobVersion int64
	err = tx.QueryRow(ctx, `
UPDATE jobs
SET status = $1, cancel_requested = true, version = version + 1, next_action_at = $2, updated_at = $2
WHERE tenant_id = $3 AND id = $4 AND version = $5 AND status = $6
RETURNING version`, string(nextJobStatus), request.Now.UTC(), tenantID, jobID, jobRow.Version, jobRow.Status).Scan(&jobVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Job changed during cancellation request")
	}
	if err != nil {
		return translateJobControlDatabaseError("request provider Job cancellation", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: attemptEventID, TenantID: tenantID, JobID: jobID, AttemptID: attemptRow.ID, AttemptVersion: attemptRow.Version,
		Type: "ATTEMPT_CANCEL_REQUESTED", Payload: emptyJSONObject, OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("insert cancellation request Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: jobEventID, TenantID: tenantID, JobID: jobID, JobVersion: jobVersion, Type: "JOB_CANCEL_REQUESTED", OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("insert cancellation request Job event", err)
	}
	return insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: outboxID, TenantID: tenantID, JobID: jobID, JobVersion: uint64(jobVersion), SchedulingDomainID: jobRow.SchedulingDomainID,
		Priority: scheduling.MinimumPriority, AvailableAt: request.Now, CreatedAt: request.Now,
	})
}
