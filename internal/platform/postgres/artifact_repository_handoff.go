package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

// BeginCompletionHandoff durably records the association between a provider
// completion and its output Artifacts before any transient provider stream is
// consumed.  The handoff row, reservations, state transitions, events, and
// the next Work Item are committed together so a Worker restart can always
// discover the same Attempt and deterministic staging keys.
func (repository *ArtifactRepository) BeginCompletionHandoff(
	ctx context.Context,
	request artifactapp.BeginHandoffRequest,
) (artifactapp.CompletionHandoff, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("invalid Artifact completion handoff start: %w", err)
	}
	document, err := newArtifactCompletionHandoffDocument(request)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	handoffPayload, err := json.Marshal(document)
	if err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("encode Artifact completion handoff: %w", err)
	}

	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	storedPlan, attemptRow, err := lockArtifactCompletionPlan(ctx, queries, request.Plan)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if completionIdentityDiffers(storedPlan, request.Plan) {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}

	// A handoff is keyed by Attempt, so retries with a newly generated set of
	// event/artifact IDs must reuse the first durable association rather than
	// creating a second set of Artifacts.
	storedHandoffRow, handoffErr := queries.LockArtifactCompletionHandoff(ctx, postgresdb.LockArtifactCompletionHandoffParams{
		TenantID:  storedPlan.Job.TenantID,
		AttemptID: storedPlan.Attempt.ID,
	})
	if handoffErr == nil {
		if storedHandoffRow.JobID != storedPlan.Job.ID || storedHandoffRow.AttemptID != storedPlan.Attempt.ID {
			return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
		}
		storedDocument, decodeErr := decodeArtifactCompletionHandoffDocument(storedHandoffRow.Document, storedPlan.Job.Request.Kind)
		if decodeErr != nil {
			return artifactapp.CompletionHandoff{}, decodeErr
		}
		if !storedDocument.Manifest.MatchesSource(request.Manifest) {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrCompletionAlreadyBegun
		}
		artifacts, lockErr := lockCompletionArtifacts(ctx, queries, storedPlan, storedDocument.Manifest)
		if lockErr != nil {
			return artifactapp.CompletionHandoff{}, lockErr
		}
		handoff, decodeErr := decodeArtifactCompletionHandoff(storedHandoffRow, storedPlan, storedDocument, artifacts)
		if decodeErr != nil {
			return artifactapp.CompletionHandoff{}, decodeErr
		}
		if err := tx.Commit(ctx); err != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("commit Artifact completion handoff recovery read", err)
		}
		return handoff, nil
	}
	if !errors.Is(handoffErr, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("load Artifact completion handoff", handoffErr)
	}

	if len(attemptRow.Completion) != 0 {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrCompletionAlreadyBegun
	}
	if storedPlan.Job.Version != request.Plan.Job.Version || storedPlan.Job.Status != request.Plan.Job.Status ||
		storedPlan.Job.CancelRequested != request.Plan.Job.CancelRequested ||
		storedPlan.Attempt.Version != request.Plan.Attempt.Version || storedPlan.Attempt.Status != request.Plan.Attempt.Status {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	if err := storedPlan.Job.Status.ValidateTransition(job.StatusStoringArtifacts); err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if err := storedPlan.Attempt.Status.ValidateTransition(attempt.StatusCompletionPending); err != nil {
		return artifactapp.CompletionHandoff{}, err
	}

	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(attempt.StatusCompletionPending),
		NextActionAt:    timestamptz(request.RecoveryNotBefore),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        storedPlan.Job.TenantID,
		JobID:           storedPlan.Job.ID,
		AttemptID:       storedPlan.Attempt.ID,
		ExpectedVersion: int64(storedPlan.Attempt.Version),
		ExpectedStatus:  string(storedPlan.Attempt.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("transition Attempt to COMPLETION_PENDING for handoff", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(job.StatusStoringArtifacts),
		NextActionAt:    timestamptz(request.RecoveryNotBefore),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        storedPlan.Job.TenantID,
		JobID:           storedPlan.Job.ID,
		ExpectedVersion: int64(storedPlan.Job.Version),
		ExpectedStatus:  string(storedPlan.Job.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("transition Job to STORING_ARTIFACTS for handoff", err)
	}

	for _, reservation := range request.Reservations {
		jobID := storedPlan.Job.ID
		mediaType := reservation.MediaType
		inserted, insertErr := queries.InsertOutputArtifact(ctx, postgresdb.InsertOutputArtifactParams{
			ID:        reservation.ArtifactID,
			TenantID:  storedPlan.Job.TenantID,
			JobID:     &jobID,
			Store:     reservation.Store,
			ObjectKey: reservation.ObjectKey,
			MediaType: &mediaType,
			CreatedAt: timestamptz(request.Now),
			UpdatedAt: timestamptz(request.Now),
		})
		if insertErr != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("reserve output Artifact for handoff", insertErr)
		}
		if inserted != 1 {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
		}
		linked, linkErr := queries.LinkExecutionOutputArtifact(ctx, postgresdb.LinkExecutionOutputArtifactParams{
			TenantID:   storedPlan.Job.TenantID,
			JobID:      storedPlan.Job.ID,
			AttemptID:  storedPlan.Attempt.ID,
			ArtifactID: reservation.ArtifactID,
			Position:   int32(reservation.Position),
			CreatedAt:  timestamptz(request.Now),
		})
		if linkErr != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("link output Artifact for handoff", linkErr)
		}
		if linked != 1 {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
		}
		payload, marshalErr := json.Marshal(artifactReservationEvent{
			Position:  reservation.Position,
			Store:     reservation.Store,
			ObjectKey: reservation.ObjectKey,
			MediaType: reservation.MediaType,
		})
		if marshalErr != nil {
			return artifactapp.CompletionHandoff{}, fmt.Errorf("encode Artifact handoff reservation event: %w", marshalErr)
		}
		if eventErr := queries.InsertArtifactEvent(ctx, postgresdb.InsertArtifactEventParams{
			ID:              reservation.EventID,
			TenantID:        storedPlan.Job.TenantID,
			JobID:           storedPlan.Job.ID,
			AttemptID:       storedPlan.Attempt.ID,
			ArtifactID:      reservation.ArtifactID,
			ArtifactVersion: 1,
			Type:            "ARTIFACT_RESERVED",
			Payload:         payload,
			OccurredAt:      timestamptz(request.Now),
		}); eventErr != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("insert Artifact handoff reservation event", eventErr)
		}
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             request.AttemptEventID,
		TenantID:       storedPlan.Job.TenantID,
		JobID:          storedPlan.Job.ID,
		AttemptID:      storedPlan.Attempt.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_COMPLETION_PENDING",
		Payload:        handoffPayload,
		OccurredAt:     timestamptz(request.Now),
	}); err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("insert handoff Completion pending Attempt event", err)
	}
	// A Completion reached directly from Submit is the durable success outcome
	// for Provider Health. Poll and Reconciliation completions deliberately do
	// not clear health established by independent Submit observations.
	if request.Plan.Action == execution.PlanSubmit {
		healthRecord, err := providerhealth.RecoveredRecord(
			request.AttemptEventID,
			storedPlan.Job.TenantID,
			storedPlan.Job.ID,
			storedPlan.Attempt.ID,
			storedPlan.Attempt.Route.ChannelID,
			storedPlan.Attempt.Route.CredentialID,
			request.Now,
		)
		if err != nil {
			return artifactapp.CompletionHandoff{}, fmt.Errorf("derive completed Submit Provider Health Observation: %w", err)
		}
		if err := insertProviderHealthObservation(ctx, queries, healthRecord); err != nil {
			return artifactapp.CompletionHandoff{}, err
		}
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         request.JobEventID,
		TenantID:   storedPlan.Job.TenantID,
		JobID:      storedPlan.Job.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_STORING_ARTIFACTS",
		OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("insert handoff storing Artifacts Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 request.OutboxID,
		TenantID:           storedPlan.Job.TenantID,
		JobID:              storedPlan.Job.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: storedPlan.Job.SchedulingDomainID,
		Priority:           storedPlan.Priority,
		AvailableAt:        request.RecoveryNotBefore,
		CreatedAt:          request.Now,
	}); err != nil {
		return artifactapp.CompletionHandoff{}, err
	}

	inserted, err := queries.InsertArtifactCompletionHandoff(ctx, postgresdb.InsertArtifactCompletionHandoffParams{
		TenantID:  storedPlan.Job.TenantID,
		JobID:     storedPlan.Job.ID,
		AttemptID: storedPlan.Attempt.ID,
		Status:    string(artifactapp.CompletionHandoffStaging),
		Version:   1,
		Document:  handoffPayload,
		CreatedAt: timestamptz(request.Now),
		UpdatedAt: timestamptz(request.Now),
	})
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("persist Artifact completion handoff", err)
	}
	if inserted != 1 {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
	}

	storedPlan.Job.Status = job.StatusStoringArtifacts
	storedPlan.Job.Version = uint64(jobTransition.Version)
	storedPlan.Job.UpdatedAt = request.Now.UTC()
	storedPlan.Attempt.Status = attempt.StatusCompletionPending
	storedPlan.Attempt.Version = uint64(attemptTransition.Version)
	storedPlan.Attempt.NextActionAt = request.RecoveryNotBefore.UTC()
	storedPlan.Attempt.UpdatedAt = request.Now.UTC()
	storedPlan.Action = execution.PlanTransfer
	artifacts, err := lockCompletionArtifacts(ctx, queries, storedPlan, request.Manifest)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	handoff, err := decodeArtifactCompletionHandoff(
		postgresdb.ArtifactCompletionHandoff{
			TenantID:  storedPlan.Job.TenantID,
			JobID:     storedPlan.Job.ID,
			AttemptID: storedPlan.Attempt.ID,
			Status:    string(artifactapp.CompletionHandoffStaging),
			Version:   1,
			Document:  handoffPayload,
			CreatedAt: timestamptz(request.Now),
			UpdatedAt: timestamptz(request.Now),
		},
		storedPlan, document, artifacts,
	)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("commit Artifact completion handoff", err)
	}
	return handoff, nil
}

// RecordCompletionHandoffOutput atomically adds validation evidence for one
// deterministic staging object.  The version CAS makes concurrent Workers
// converge without ever replacing a different checksum or metadata record.
func (repository *ArtifactRepository) RecordCompletionHandoffOutput(
	ctx context.Context,
	request artifactapp.RecordCompletionHandoffOutputRequest,
) (artifactapp.CompletionHandoff, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("invalid Artifact completion handoff output: %w", err)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	storedPlan, _, err := lockArtifactCompletionPlan(ctx, queries, request.Plan)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if completionIdentityDiffers(storedPlan, request.Plan) || storedPlan.Job.Status != job.StatusStoringArtifacts ||
		storedPlan.Attempt.Status != attempt.StatusCompletionPending {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	row, err := queries.LockArtifactCompletionHandoff(ctx, postgresdb.LockArtifactCompletionHandoffParams{
		TenantID:  storedPlan.Job.TenantID,
		AttemptID: storedPlan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrCompletionHandoffIncomplete
	}
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("lock Artifact completion handoff output", err)
	}
	if row.JobID != storedPlan.Job.ID || row.AttemptID != storedPlan.Attempt.ID {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	document, err := decodeArtifactCompletionHandoffDocument(row.Document, storedPlan.Job.Request.Kind)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	artifacts, err := lockCompletionArtifacts(ctx, queries, storedPlan, document.Manifest)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	handoff, err := decodeArtifactCompletionHandoff(row, storedPlan, document, artifacts)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if request.ExpectedVersion != handoff.Version {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
	}
	if request.Position >= len(handoff.Outputs) {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
	}
	descriptor := handoff.Outputs[request.Position]
	if request.Evidence.Position != request.Position || request.Evidence.Store != descriptor.Store ||
		request.Evidence.ObjectKey != descriptor.StagingObjectKey {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
	}
	declaredMediaType := handoff.Manifest.OutputMediaTypes[request.Position]
	if declaredMediaType != request.Evidence.Metadata.MediaType {
		// A provider may supply a suffixless image URL with no MIME. Its
		// unmaterialized reservation is resolved only after byte validation,
		// atomically with the corresponding evidence and handoff manifest.
		canonical, mimeErr := artifactapp.CanonicalOutputImageMediaType(request.Evidence.Metadata.MediaType)
		if declaredMediaType != artifactapp.UnresolvedImageMediaType || descriptor.Evidence != nil ||
			storedPlan.Job.Request.Kind != media.KindImage || mimeErr != nil || canonical != request.Evidence.Metadata.MediaType {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
		}
		reserved := artifacts[request.Position]
		mediaType := request.Evidence.Metadata.MediaType
		updatedArtifact, updateErr := queries.ResolveReservedOutputArtifactMediaType(ctx, postgresdb.ResolveReservedOutputArtifactMediaTypeParams{
			MediaType:       &mediaType,
			UpdatedAt:       timestamptz(request.Now),
			TenantID:        storedPlan.Job.TenantID,
			JobID:           &storedPlan.Job.ID,
			ArtifactID:      reserved.ID,
			ExpectedVersion: int64(reserved.Version),
		})
		if errors.Is(updateErr, pgx.ErrNoRows) {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
		}
		if updateErr != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("resolve reserved output Artifact media type", updateErr)
		}
		artifacts[request.Position], err = decodeArtifact(updatedArtifact, storedPlan.Attempt.ID, request.Position)
		if err != nil {
			return artifactapp.CompletionHandoff{}, err
		}
		document.Manifest.OutputMediaTypes[request.Position] = mediaType
	}
	if descriptor.Evidence != nil {
		if !sameStagedOutput(*descriptor.Evidence, request.Evidence) {
			return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("commit idempotent Artifact handoff output read", err)
		}
		return handoff, nil
	}
	evidence := request.Evidence
	document.Outputs[request.Position].Evidence = &evidence
	nextStatus := artifactapp.CompletionHandoffStaging
	if allCompletionHandoffOutputsRecorded(document.Outputs) {
		nextStatus = artifactapp.CompletionHandoffReady
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("encode updated Artifact completion handoff: %w", err)
	}
	updated, err := queries.UpdateArtifactCompletionHandoff(ctx, postgresdb.UpdateArtifactCompletionHandoffParams{
		Status:          string(nextStatus),
		Document:        payload,
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        storedPlan.Job.TenantID,
		AttemptID:       storedPlan.Attempt.ID,
		ExpectedVersion: int64(request.ExpectedVersion),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrStateConflict
	}
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("record Artifact completion handoff output", err)
	}
	updatedHandoff, err := decodeArtifactCompletionHandoff(updated, storedPlan, document, artifacts)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("commit Artifact completion handoff output", err)
	}
	return updatedHandoff, nil
}

// LoadCompletionHandoff returns the durable handoff even when it is still
// STAGING.  That is intentional: the Processor uses the partial descriptors
// to recover objects already present in the Object Store and fills only the
// missing evidence.
func (repository *ArtifactRepository) LoadCompletionHandoff(
	ctx context.Context,
	requested execution.Plan,
) (artifactapp.CompletionHandoff, error) {
	if err := requested.Validate(); err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("invalid Artifact completion handoff recovery plan: %w", err)
	}
	if requested.Action != execution.PlanTransfer {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("execution plan action %s cannot load Artifact completion handoff", requested.Action)
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	storedPlan, _, err := lockArtifactCompletionPlan(ctx, queries, requested)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if completionIdentityDiffers(storedPlan, requested) {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	row, err := queries.LockArtifactCompletionHandoff(ctx, postgresdb.LockArtifactCompletionHandoffParams{
		TenantID:  storedPlan.Job.TenantID,
		AttemptID: storedPlan.Attempt.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactapp.CompletionHandoff{}, artifactapp.ErrCompletionHandoffIncomplete
	}
	if err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("load Artifact completion handoff", err)
	}
	if storedPlan.Job.Status == job.StatusStoringArtifacts &&
		(storedPlan.Job.Version != requested.Job.Version || storedPlan.Attempt.Version != requested.Attempt.Version) {
		return artifactapp.CompletionHandoff{}, execution.ErrStateConflict
	}
	document, err := decodeArtifactCompletionHandoffDocument(row.Document, storedPlan.Job.Request.Kind)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	artifacts, err := lockCompletionArtifacts(ctx, queries, storedPlan, document.Manifest)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	handoff, err := decodeArtifactCompletionHandoff(row, storedPlan, document, artifacts)
	if err != nil {
		return artifactapp.CompletionHandoff{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactapp.CompletionHandoff{}, translateExecutionDatabaseError("commit Artifact completion handoff recovery load", err)
	}
	return handoff, nil
}

const artifactCompletionHandoffSchemaVersion = 1

type artifactCompletionHandoffDocument struct {
	SchemaVersion int                                   `json:"schema_version"`
	Manifest      artifactapp.CompletionManifest        `json:"manifest"`
	Outputs       []artifactapp.CompletionHandoffOutput `json:"outputs"`
}

func newArtifactCompletionHandoffDocument(
	request artifactapp.BeginHandoffRequest,
) (artifactCompletionHandoffDocument, error) {
	document := artifactCompletionHandoffDocument{
		SchemaVersion: artifactCompletionHandoffSchemaVersion,
		Manifest:      request.Manifest.Clone(),
		Outputs:       make([]artifactapp.CompletionHandoffOutput, len(request.Reservations)),
	}
	for position, reservation := range request.Reservations {
		stagingKey, err := artifactapp.CompletionStagingObjectKey(request.Plan, position)
		if err != nil {
			return artifactCompletionHandoffDocument{}, fmt.Errorf("build Artifact completion staging key %d: %w", position, err)
		}
		document.Outputs[position] = artifactapp.CompletionHandoffOutput{
			Position:         position,
			ArtifactID:       reservation.ArtifactID,
			Store:            reservation.Store,
			StagingObjectKey: stagingKey,
		}
	}
	return document, nil
}

func decodeArtifactCompletionHandoffDocument(
	payload []byte,
	kind media.Kind,
) (artifactCompletionHandoffDocument, error) {
	if len(payload) == 0 {
		return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff has no document")
	}
	var document artifactCompletionHandoffDocument
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return artifactCompletionHandoffDocument{}, fmt.Errorf("decode stored Artifact completion handoff: %w", err)
	}
	if document.SchemaVersion != artifactCompletionHandoffSchemaVersion {
		return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff schema version %d is unsupported", document.SchemaVersion)
	}
	if err := document.Manifest.Validate(); err != nil {
		return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff manifest is invalid: %w", err)
	}
	if len(document.Outputs) != len(document.Manifest.OutputMediaTypes) {
		return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff output count differs from manifest")
	}
	for position, output := range document.Outputs {
		if err := output.Validate(kind, document.Manifest.OutputMediaTypes[position]); err != nil {
			return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff output %d is invalid: %w", position, err)
		}
		if output.Position != position {
			return artifactCompletionHandoffDocument{}, fmt.Errorf("stored Artifact completion handoff output %d has position %d", position, output.Position)
		}
	}
	return document, nil
}

func decodeArtifactCompletionHandoff(
	row postgresdb.ArtifactCompletionHandoff,
	plan execution.Plan,
	document artifactCompletionHandoffDocument,
	artifacts []artifactapp.Snapshot,
) (artifactapp.CompletionHandoff, error) {
	if row.TenantID != plan.Job.TenantID || row.JobID != plan.Job.ID || row.AttemptID != plan.Attempt.ID ||
		!artifactapp.CompletionHandoffStatus(row.Status).Valid() || row.Version < 1 ||
		!row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("stored Artifact completion handoff scalar values are invalid")
	}
	storedPlan := cloneExecutionPlan(plan)
	storedPlan.Action = execution.PlanTransfer
	handoff := artifactapp.CompletionHandoff{
		Plan:      storedPlan,
		Manifest:  document.Manifest.Clone(),
		Outputs:   cloneCompletionHandoffOutputs(document.Outputs),
		Artifacts: append([]artifactapp.Snapshot(nil), artifacts...),
		Status:    artifactapp.CompletionHandoffStatus(row.Status),
		Version:   uint64(row.Version),
		CreatedAt: row.CreatedAt.Time.UTC(),
		UpdatedAt: row.UpdatedAt.Time.UTC(),
	}
	if err := handoff.Validate(); err != nil {
		return artifactapp.CompletionHandoff{}, fmt.Errorf("stored Artifact completion handoff is invalid: %w", err)
	}
	return handoff, nil
}

func cloneCompletionHandoffOutputs(source []artifactapp.CompletionHandoffOutput) []artifactapp.CompletionHandoffOutput {
	clone := make([]artifactapp.CompletionHandoffOutput, len(source))
	for position, output := range source {
		clone[position] = output
		if output.Evidence != nil {
			evidence := *output.Evidence
			clone[position].Evidence = &evidence
		}
	}
	return clone
}

func allCompletionHandoffOutputsRecorded(outputs []artifactapp.CompletionHandoffOutput) bool {
	for _, output := range outputs {
		if output.Evidence == nil {
			return false
		}
	}
	return true
}

func sameStagedOutput(left, right artifactapp.StagedOutput) bool {
	leftPayload, leftErr := json.Marshal(left)
	rightPayload, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftPayload, rightPayload)
}
