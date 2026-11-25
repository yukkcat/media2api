package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

const artifactCompletionSchemaVersion = 2

type ArtifactRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

type ArtifactRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

func NewArtifactRepository(pool *pgxpool.Pool, config ArtifactRepositoryConfig) (*ArtifactRepository, error) {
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
		return nil, fmt.Errorf("PostgreSQL Artifact timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL lock timeout cannot exceed statement timeout")
	}
	return &ArtifactRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *ArtifactRepository) CommitCompletion(
	ctx context.Context,
	request artifactapp.CommitRequest,
) (execution.CompletionProcessingResult, error) {
	if err := request.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("invalid Artifact Completion commit: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	storedPlan, attemptRow, err := lockArtifactCompletionPlan(ctx, queries, request.Plan)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if completionIdentityDiffers(storedPlan, request.Plan) {
		return execution.CompletionProcessingResult{}, execution.ErrStateConflict
	}
	// The handoff row is the source of staging evidence. The Attempt completion
	// document is written only after success and remains the durable final result.
	var (
		document      artifactCompletionDocument
		artifacts     []artifactapp.Snapshot
		handoffStatus artifactapp.CompletionHandoffStatus
	)
	handoffRow, handoffErr := queries.LockArtifactCompletionHandoff(ctx, postgresdb.LockArtifactCompletionHandoffParams{
		TenantID:  storedPlan.Job.TenantID,
		AttemptID: storedPlan.Attempt.ID,
	})
	if errors.Is(handoffErr, pgx.ErrNoRows) {
		return execution.CompletionProcessingResult{}, artifactapp.ErrCompletionHandoffIncomplete
	}
	if handoffErr != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("load Artifact completion handoff for commit", handoffErr)
	}
	handoffDocument, err := decodeArtifactCompletionHandoffDocument(handoffRow.Document, storedPlan.Job.Request.Kind)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	artifacts, err = lockCompletionArtifacts(ctx, queries, storedPlan, handoffDocument.Manifest)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	document, err = completionDocumentFromHandoff(handoffDocument)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	handoffStatus = artifactapp.CompletionHandoffStatus(handoffRow.Status)
	if err := matchCommitArtifacts(artifacts, request.Artifacts); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	expectedResult := resultFromManifest(document.Manifest, storedPlan.Attempt.RemoteOperationID, artifacts, storedPlan.Attempt.Route.Protocol, storedPlan.Job.Request)
	if !sameMediaResult(expectedResult, request.Result) {
		return execution.CompletionProcessingResult{}, artifactapp.ErrStateConflict
	}
	if local := storedPlan.Attempt.Route.ProcessingPolicy.Media; local.LocalImageTotal > 1 && local.LocalImageIndex == local.LocalImageTotal {
		expectedResult, err = aggregateLocalImageResult(ctx, tx, storedPlan, expectedResult)
		if err != nil {
			return execution.CompletionProcessingResult{}, err
		}
	}

	if (storedPlan.Job.Status == job.StatusFinalizing || storedPlan.Job.Status == job.StatusRunning) && storedPlan.Attempt.Status == attempt.StatusSucceeded {
		// The handoff contains staging evidence; the successful Attempt carries
		// the final result and is checked before an idempotent recovery response.
		successfulDocument, decodeErr := decodeArtifactCompletionDocument(attemptRow.Completion, storedPlan.Job.Request.Kind)
		if decodeErr != nil {
			return execution.CompletionProcessingResult{}, decodeErr
		}
		if successfulDocument.Result == nil || !sameMediaResult(*successfulDocument.Result, expectedResult) {
			return execution.CompletionProcessingResult{}, fmt.Errorf("stored successful Completion result is inconsistent")
		}
		if handoffStatus != artifactapp.CompletionHandoffCommitted {
			affected, markErr := queries.MarkArtifactCompletionHandoffCommitted(ctx, postgresdb.MarkArtifactCompletionHandoffCommittedParams{
				UpdatedAt: timestamptz(request.Now),
				TenantID:  storedPlan.Job.TenantID,
				AttemptID: storedPlan.Attempt.ID,
			})
			if markErr != nil {
				return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("mark recovered Artifact completion handoff committed", markErr)
			}
			if affected != 1 {
				return execution.CompletionProcessingResult{}, execution.ErrStateConflict
			}
		}
		storedPlan.Action = completedImageAction(storedPlan)
		if err := tx.Commit(ctx); err != nil {
			return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("commit successful Completion recovery read", err)
		}
		return execution.CompletionProcessingResult{
			Plan:           storedPlan,
			Result:         *successfulDocument.Result,
			ReleasePermits: true,
		}, nil
	}
	if storedPlan.Job.Status != job.StatusStoringArtifacts || storedPlan.Attempt.Status != attempt.StatusCompletionPending ||
		storedPlan.Job.Version != request.Plan.Job.Version || storedPlan.Attempt.Version != request.Plan.Attempt.Version {
		return execution.CompletionProcessingResult{}, execution.ErrStateConflict
	}
	nextJobStatus := job.StatusFinalizing
	local := storedPlan.Attempt.Route.ProcessingPolicy.Media
	if local.LocalImageIndex > 0 && local.LocalImageIndex < local.LocalImageTotal && !storedPlan.Job.CancelRequested {
		nextJobStatus = job.StatusRunning
	}
	if err := storedPlan.Job.Status.ValidateTransition(nextJobStatus); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := storedPlan.Attempt.Status.ValidateTransition(attempt.StatusSucceeded); err != nil {
		return execution.CompletionProcessingResult{}, err
	}

	document.Result = &expectedResult
	completionPayload, err := json.Marshal(document)
	if err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("encode durable Artifact Completion result: %w", err)
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(attempt.StatusSucceeded),
		ClearFailure:    true,
		Completion:      completionPayload,
		TerminalAt:      timestamptz(request.Now),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        storedPlan.Job.TenantID,
		JobID:           storedPlan.Job.ID,
		AttemptID:       storedPlan.Attempt.ID,
		ExpectedVersion: int64(storedPlan.Attempt.Version),
		ExpectedStatus:  string(storedPlan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionProcessingResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("commit successful Artifact Attempt", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(nextJobStatus),
		NextActionAt:    timestamptz(request.Now),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        storedPlan.Job.TenantID,
		JobID:           storedPlan.Job.ID,
		ExpectedVersion: int64(storedPlan.Job.Version),
		ExpectedStatus:  string(storedPlan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.CompletionProcessingResult{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("transition completed Job to FINALIZING", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             request.AttemptEventID,
		TenantID:       storedPlan.Job.TenantID,
		JobID:          storedPlan.Job.ID,
		AttemptID:      storedPlan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_SUCCEEDED",
		Payload:        completionPayload,
		OccurredAt:     timestamptz(request.Now),
	}); err != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("insert successful Completion Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         request.JobEventID,
		TenantID:   storedPlan.Job.TenantID,
		JobID:      storedPlan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_" + string(nextJobStatus),
		OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("insert completed Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 request.OutboxID,
		TenantID:           storedPlan.Job.TenantID,
		JobID:              storedPlan.Job.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: storedPlan.Job.SchedulingDomainID,
		Priority:           storedPlan.Priority,
		AvailableAt:        request.Now,
		CreatedAt:          request.Now,
	}); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	affected, markErr := queries.MarkArtifactCompletionHandoffCommitted(ctx, postgresdb.MarkArtifactCompletionHandoffCommittedParams{
		UpdatedAt: timestamptz(request.Now),
		TenantID:  storedPlan.Job.TenantID,
		AttemptID: storedPlan.Attempt.ID,
	})
	if markErr != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("mark Artifact completion handoff committed", markErr)
	}
	if affected != 1 && handoffStatus != artifactapp.CompletionHandoffCommitted {
		return execution.CompletionProcessingResult{}, execution.ErrStateConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.CompletionProcessingResult{}, translateExecutionDatabaseError("commit successful Artifact Completion", err)
	}

	storedPlan.Job.Status = nextJobStatus
	storedPlan.Job.Version = uint64(jobTransition.Version)
	storedPlan.Job.UpdatedAt = request.Now.UTC()
	storedPlan.Attempt.Status = attempt.StatusSucceeded
	storedPlan.Attempt.Failure, storedPlan.Attempt.FailureRetry = nil, ""
	storedPlan.Attempt.Version = uint64(attemptTransition.Version)
	storedPlan.Attempt.NextActionAt = time.Time{}
	storedPlan.Attempt.TerminalAt = request.Now.UTC()
	storedPlan.Attempt.UpdatedAt = request.Now.UTC()
	storedPlan.Action = completedImageAction(storedPlan)
	return execution.CompletionProcessingResult{
		Plan:           storedPlan,
		Result:         expectedResult,
		ReleasePermits: true,
	}, nil
}

type artifactTransition func(*postgresdb.Queries) (postgresdb.Artifact, error)

func (repository *ArtifactRepository) transitionArtifact(
	ctx context.Context,
	request artifactapp.TransitionRequest,
	eventType string,
	payload []byte,
	transition artifactTransition,
) (artifactapp.Snapshot, error) {
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactapp.Snapshot{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	row, err := transition(queries)
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.Snapshot{}, artifactapp.ErrStateConflict
	}
	if err != nil {
		return artifactapp.Snapshot{}, translateExecutionDatabaseError("transition output Artifact", err)
	}
	snapshot, err := decodeArtifact(row, request.Artifact.AttemptID, request.Artifact.Position)
	if err != nil {
		return artifactapp.Snapshot{}, err
	}
	if err := queries.InsertArtifactEvent(ctx, postgresdb.InsertArtifactEventParams{
		ID:              request.EventID,
		TenantID:        snapshot.TenantID,
		JobID:           snapshot.JobID,
		AttemptID:       snapshot.AttemptID,
		ArtifactID:      snapshot.ID,
		ArtifactVersion: int64(snapshot.Version),
		Type:            eventType,
		Payload:         payload,
		OccurredAt:      timestamptz(request.Now),
	}); err != nil {
		return artifactapp.Snapshot{}, translateExecutionDatabaseError("insert Artifact transition event", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactapp.Snapshot{}, translateExecutionDatabaseError("commit Artifact transition", err)
	}
	return snapshot, nil
}

func (repository *ArtifactRepository) begin(ctx context.Context) (pgx.Tx, *postgresdb.Queries, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateExecutionDatabaseError("begin Artifact transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateExecutionDatabaseError("configure Artifact transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

func lockArtifactCompletionPlan(
	ctx context.Context,
	queries *postgresdb.Queries,
	requested execution.Plan,
) (execution.Plan, artifactCompletionAttempt, error) {
	requested = cloneExecutionPlan(requested)
	jobRow, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: requested.Job.TenantID,
		JobID:    requested.Job.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, artifactCompletionAttempt{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, artifactCompletionAttempt{}, translateExecutionDatabaseError("lock Job for Artifact Completion", err)
	}
	jobSnapshot, err := decodeExecutionJob(jobRow)
	if err != nil {
		return execution.Plan{}, artifactCompletionAttempt{}, err
	}
	attemptRow, err := queries.GetExecutionAttempt(ctx, postgresdb.GetExecutionAttemptParams{
		TenantID:  requested.Job.TenantID,
		JobID:     requested.Job.ID,
		AttemptID: requested.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, artifactCompletionAttempt{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, artifactCompletionAttempt{}, translateExecutionDatabaseError("load Attempt for Artifact Completion", err)
	}
	attemptSnapshot, err := decodeExecutionAttempt(attemptRow)
	if err != nil {
		return execution.Plan{}, artifactCompletionAttempt{}, err
	}
	return execution.Plan{
		Action:   requested.Action,
		Priority: requested.Priority,
		Job:      jobSnapshot,
		Attempt:  &attemptSnapshot,
	}, artifactCompletionAttempt{Completion: attemptRow.Completion}, nil
}

// artifactCompletionAttempt keeps the completion document needed by the
// artifact handoff helpers without coupling them to a sqlc query-specific
// Attempt row type.
type artifactCompletionAttempt struct {
	Completion []byte
}

func lockCompletionArtifacts(
	ctx context.Context,
	queries *postgresdb.Queries,
	plan execution.Plan,
	manifest artifactapp.CompletionManifest,
) ([]artifactapp.Snapshot, error) {
	rows, err := queries.LockAttemptOutputArtifacts(ctx, postgresdb.LockAttemptOutputArtifactsParams{
		TenantID:  plan.Job.TenantID,
		JobID:     plan.Job.ID,
		AttemptID: plan.Attempt.ID,
	})
	if err != nil {
		return nil, translateExecutionDatabaseError("lock Attempt output Artifacts", err)
	}
	if len(rows) != len(manifest.OutputMediaTypes) {
		return nil, fmt.Errorf("stored Artifact reservation count differs from Completion manifest")
	}
	artifacts := make([]artifactapp.Snapshot, len(rows))
	for position, row := range rows {
		snapshot, err := decodeLockedArtifact(row)
		if err != nil {
			return nil, err
		}
		if snapshot.Position != position || snapshot.MediaType != manifest.OutputMediaTypes[position] {
			return nil, fmt.Errorf("stored Artifact reservation %d differs from Completion manifest", position)
		}
		artifacts[position] = snapshot
	}
	return artifacts, nil
}

func decodeLockedArtifact(row postgresdb.LockAttemptOutputArtifactsRow) (artifactapp.Snapshot, error) {
	return decodeArtifact(postgresdb.Artifact{
		ID:              row.ID,
		TenantID:        row.TenantID,
		JobID:           row.JobID,
		Kind:            row.Kind,
		ContentStatus:   row.ContentStatus,
		RetentionStatus: row.RetentionStatus,
		Store:           row.Store,
		ObjectKey:       row.ObjectKey,
		MediaType:       row.MediaType,
		SizeBytes:       row.SizeBytes,
		ChecksumSha256:  row.ChecksumSha256,
		Width:           row.Width,
		Height:          row.Height,
		DurationMillis:  row.DurationMillis,
		Metadata:        row.Metadata,
		ExpiresAt:       row.ExpiresAt,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
		Version:         row.Version,
	}, row.AttemptID, int(row.Position))
}

func decodeArtifact(row postgresdb.Artifact, attemptID string, position int) (artifactapp.Snapshot, error) {
	if row.Kind != "OUTPUT" || row.RetentionStatus != "RETAINED" || row.JobID == nil ||
		row.MediaType == nil || row.Version < 1 || !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return artifactapp.Snapshot{}, fmt.Errorf("stored output Artifact scalar values are invalid")
	}
	if len(row.ChecksumSha256) != 0 && len(row.ChecksumSha256) != 32 {
		return artifactapp.Snapshot{}, fmt.Errorf("stored output Artifact checksum is invalid")
	}
	snapshot := artifactapp.Snapshot{
		ID:             row.ID,
		TenantID:       row.TenantID,
		JobID:          *row.JobID,
		AttemptID:      attemptID,
		Position:       position,
		Status:         artifactapp.ContentStatus(row.ContentStatus),
		Version:        uint64(row.Version),
		Store:          row.Store,
		ObjectKey:      row.ObjectKey,
		MediaType:      *row.MediaType,
		SizeBytes:      int64Value(row.SizeBytes),
		Width:          int32Value(row.Width),
		Height:         int32Value(row.Height),
		DurationMillis: int64Value(row.DurationMillis),
		CreatedAt:      row.CreatedAt.Time.UTC(),
		UpdatedAt:      row.UpdatedAt.Time.UTC(),
	}
	copy(snapshot.ChecksumSHA256[:], row.ChecksumSha256)
	if err := snapshot.Validate(); err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("stored output Artifact is invalid: %w", err)
	}
	return snapshot, nil
}

type artifactCompletionDocument struct {
	SchemaVersion int                            `json:"schema_version"`
	Manifest      artifactapp.CompletionManifest `json:"manifest"`
	StagedOutputs []artifactapp.StagedOutput     `json:"staged_outputs"`
	Result        *media.Result                  `json:"result,omitempty"`
}

func completionDocumentFromHandoff(
	document artifactCompletionHandoffDocument,
) (artifactCompletionDocument, error) {
	if err := document.Manifest.Validate(); err != nil {
		return artifactCompletionDocument{}, err
	}
	if len(document.Outputs) != len(document.Manifest.OutputMediaTypes) {
		return artifactCompletionDocument{}, artifactapp.ErrCompletionHandoffIncomplete
	}
	if !allCompletionHandoffOutputsRecorded(document.Outputs) {
		return artifactCompletionDocument{}, artifactapp.ErrCompletionHandoffIncomplete
	}
	staged := make([]artifactapp.StagedOutput, len(document.Outputs))
	for position, output := range document.Outputs {
		if output.Evidence == nil {
			return artifactCompletionDocument{}, artifactapp.ErrCompletionHandoffIncomplete
		}
		staged[position] = *output.Evidence
	}
	return artifactCompletionDocument{
		SchemaVersion: artifactCompletionSchemaVersion,
		Manifest:      document.Manifest.Clone(),
		StagedOutputs: staged,
	}, nil
}

func decodeArtifactCompletionDocument(payload []byte, kind media.Kind) (artifactCompletionDocument, error) {
	if len(payload) == 0 {
		return artifactCompletionDocument{}, fmt.Errorf("stored Attempt has no Artifact Completion document")
	}
	var document artifactCompletionDocument
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return artifactCompletionDocument{}, fmt.Errorf("decode stored Artifact Completion document: %w", err)
	}
	if document.SchemaVersion != artifactCompletionSchemaVersion {
		return artifactCompletionDocument{}, fmt.Errorf("stored Artifact Completion schema version %d is unsupported", document.SchemaVersion)
	}
	if err := document.Manifest.Validate(); err != nil {
		return artifactCompletionDocument{}, fmt.Errorf("stored Artifact Completion manifest is invalid: %w", err)
	}
	if len(document.StagedOutputs) != len(document.Manifest.OutputMediaTypes) {
		return artifactCompletionDocument{}, fmt.Errorf("stored Artifact Completion staging count differs from manifest")
	}
	for position, output := range document.StagedOutputs {
		if err := output.Validate(kind); err != nil {
			return artifactCompletionDocument{}, fmt.Errorf("stored staged output %d is invalid: %w", position, err)
		}
		if output.Position != position || output.Metadata.MediaType != document.Manifest.OutputMediaTypes[position] {
			return artifactCompletionDocument{}, fmt.Errorf("stored staged output %d differs from Completion manifest", position)
		}
	}
	return document, nil
}

func completedImageAction(plan execution.Plan) execution.PlanAction {
	if plan.Job.Status == job.StatusRunning {
		return execution.PlanWait
	}
	return execution.PlanFinalize
}

func completionIdentityDiffers(stored execution.Plan, requested execution.Plan) bool {
	return stored.Job.ID != requested.Job.ID || stored.Job.TenantID != requested.Job.TenantID ||
		stored.Attempt.ID != requested.Attempt.ID || stored.Attempt.JobID != requested.Attempt.JobID ||
		stored.Attempt.ProviderIdempotencyKey != requested.Attempt.ProviderIdempotencyKey
}

func sameCompletionManifest(left, right artifactapp.CompletionManifest) bool {
	return sameCompletionJSON(left, right)
}

func sameMediaResult(left, right media.Result) bool {
	return sameCompletionJSON(left, right)
}

// PostgreSQL JSONB reorders native provider fields inside RawMessage. This
// occurs even when a pure link completion commits without an intervening
// staging read. Ordering of arrays and exact integer evidence still matter.
func sameCompletionJSON(left, right any) bool {
	leftPayload, leftErr := json.Marshal(left)
	rightPayload, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	if bytes.Equal(leftPayload, rightPayload) {
		return true
	}
	decode := func(b []byte) (any, error) {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var v any
		err := d.Decode(&v)
		return v, err
	}
	l, le := decode(leftPayload)
	r, re := decode(rightPayload)
	return le == nil && re == nil && reflect.DeepEqual(l, r)
}

func resultFromManifest(
	manifest artifactapp.CompletionManifest,
	providerTaskID string,
	artifacts []artifactapp.Snapshot,
	protocol string,
	requests ...media.Request,
) media.Result {
	results := make([]media.ArtifactResult, len(artifacts))
	for position, artifact := range artifacts {
		results[position] = media.ArtifactResult{
			ArtifactID: artifact.ID,
			MediaType:  artifact.MediaType,
			Width:      artifact.Width,
			Height:     artifact.Height,
			SizeBytes:  artifact.SizeBytes,
		}
	}
	result := media.Result{
		Artifacts:         manifest.OrderedResults(results),
		RevisedPrompt:     manifest.RevisedPrompt,
		ProviderRequestID: manifest.ProviderRequestID,
		ProviderTaskID:    providerTaskID,
		Usage:             manifest.Usage,
		TokenUsage:        media.CloneTokenUsage(manifest.TokenUsage),
		UsageMeasurements: append([]media.UsageMeasurement(nil), manifest.UsageMeasurements...),
		Warnings:          append([]string(nil), manifest.Warnings...),
		NativeResponse:    manifest.NativeResponse.Clone(),
		ImageTarget:       media.CloneImageTargetEvidence(manifest.ImageTarget),
	}
	if len(requests) > 0 && requests[0].ImageContract != nil {
		_, omissions := requests[0].ImageTargetIntent(protocol)
		for _, omission := range omissions {
			warning := "省略 " + omission.Path + "：" + omission.Reason
			if !slices.Contains(result.Warnings, warning) {
				result.Warnings = append(result.Warnings, warning)
			}
		}
		result.ImageContract, _ = result.NormalizeImageResult(manifest.ImageExtensions...)
	}
	return result
}

func matchCommitArtifacts(stored, requested []artifactapp.Snapshot) error {
	if len(stored) != len(requested) {
		return artifactapp.ErrStateConflict
	}
	for position := range stored {
		if stored[position].ID != requested[position].ID || stored[position].Version != requested[position].Version ||
			stored[position].Status != artifactapp.ContentAvailable || requested[position].Status != artifactapp.ContentAvailable {
			return artifactapp.ErrStateConflict
		}
	}
	return nil
}

func int32Value(value *int32) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

func int64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

type artifactReservationEvent struct {
	Position  int    `json:"position"`
	Store     string `json:"store"`
	ObjectKey string `json:"object_key"`
	MediaType string `json:"media_type"`
}

var _ artifactapp.Repository = (*ArtifactRepository)(nil)
