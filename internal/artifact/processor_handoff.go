package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// processWithHandoff makes the provider completion durable before consuming
// any provider-owned stream. The returned handoff is the only source of
// Artifact identities and staging keys used by the rest of the transfer.
func (processor *Processor) processWithHandoff(
	ctx context.Context,
	handoffs CompletionHandoffRepository,
	plan execution.Plan,
	manifest CompletionManifest,
	managed []provider.OutputSource,
	sourceDeadline time.Time,
) (execution.CompletionProcessingResult, error) {
	identities, err := processor.newBeginIdentities(len(manifest.OutputMediaTypes))
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	reservations := make([]Reservation, len(manifest.OutputMediaTypes))
	for position, mediaType := range manifest.OutputMediaTypes {
		artifactID := identities.artifacts[position]
		objectKey := fmt.Sprintf(
			"tenants/%s/jobs/%s/attempts/%s/outputs/%04d-%s",
			plan.Job.TenantID,
			plan.Job.ID,
			plan.Attempt.ID,
			position,
			artifactID,
		)
		reservations[position] = Reservation{
			ArtifactID: artifactID,
			Position:   position,
			Store:      processor.config.StoreName,
			ObjectKey:  objectKey,
			MediaType:  mediaType,
			EventID:    identities.artifactEvents[position],
		}
	}
	now := processor.clock.Now().UTC()
	completionBoundary := sourceDeadline.UTC()
	if completionBoundary.Before(now) {
		completionBoundary = now
	}
	// Source staging and its evidence update are separate detached persistence
	// operations. Reserve one bounded persistence window for each so a recovery
	// Worker cannot begin while the original Worker can still publish evidence.
	recoveryNotBefore := completionBoundary.Add(2 * processor.config.PersistenceTimeout)
	request := BeginHandoffRequest{
		Plan:              plan,
		Manifest:          manifest,
		Reservations:      reservations,
		JobEventID:        identities.jobEvent,
		AttemptEventID:    identities.attemptEvent,
		OutboxID:          identities.outbox,
		Now:               now,
		RecoveryNotBefore: recoveryNotBefore,
	}
	if err := request.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("invalid Artifact completion handoff start: %w", err)
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	handoff, err := handoffs.BeginCompletionHandoff(persistContext, request)
	cancel()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := handoff.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("Artifact Repository returned an invalid Completion handoff: %w", err)
	}
	if handoff.Plan.Job.TenantID != plan.Job.TenantID || handoff.Plan.Job.ID != plan.Job.ID ||
		handoff.Plan.Attempt.ID != plan.Attempt.ID {
		return execution.CompletionProcessingResult{}, ErrStateConflict
	}
	var outputErrors []error
	for position, source := range managed {
		updated, err := processor.ensureHandoffOutput(ctx, handoffs, plan, handoff, position, source, true, recoveryNotBefore)
		if err != nil {
			outputErrors = append(outputErrors, fmt.Errorf("process provider output %d: %w", position, err))
			if !canContinueOutputs(err) {
				return execution.CompletionProcessingResult{}, errors.Join(outputErrors...)
			}
			continue
		}
		handoff = updated
	}
	if err := errors.Join(outputErrors...); err != nil {
		var outErr *outputProcessingError
		if errors.As(err, &outErr) {
			return execution.CompletionProcessingResult{Plan: handoff.Plan}, fmt.Errorf("%w: %w", execution.ErrCompletionTransferIrrecoverable, err)
		}
		return execution.CompletionProcessingResult{}, err
	}
	begin, err := handoff.BeginResult()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	return processor.complete(ctx, begin)
}

// recoverHandoff fills missing evidence exclusively from deterministic
// staging objects. It intentionally has no RemoteFetcher dependency in this
// path: a missing object is an operator/provider reconciliation condition,
// never permission to submit the provider request again.
func (processor *Processor) recoverHandoff(
	ctx context.Context,
	handoffs CompletionHandoffRepository,
	handoff CompletionHandoff,
) (CompletionHandoff, error) {
	if err := handoff.Validate(); err != nil {
		return CompletionHandoff{}, fmt.Errorf("invalid durable Artifact completion handoff: %w", err)
	}
	if handoff.Status == CompletionHandoffCommitted && handoffArtifactsAvailable(handoff.Artifacts) {
		return handoff, nil
	}
	for position := range handoff.Outputs {
		updated, err := processor.ensureHandoffOutput(ctx, handoffs, handoff.Plan, handoff, position, provider.OutputSource{}, false, time.Time{})
		if err != nil {
			return CompletionHandoff{}, fmt.Errorf("recover provider output %d: %w", position, err)
		}
		handoff = updated
	}
	return handoff, nil
}

// ensureHandoffOutput either verifies an already durable staging object or,
// only during the original Process call, consumes the supplied transient
// provider source to create it. Existing evidence is never replaced.
func (processor *Processor) ensureHandoffOutput(
	ctx context.Context,
	handoffs CompletionHandoffRepository,
	sourcePlan execution.Plan,
	handoff CompletionHandoff,
	position int,
	source provider.OutputSource,
	allowSource bool,
	persistenceDeadline time.Time,
) (CompletionHandoff, error) {
	if position < 0 || position >= len(handoff.Outputs) {
		return CompletionHandoff{}, ErrStateConflict
	}
	descriptor := handoff.Outputs[position]
	selected, err := processor.withRecordedStore(ctx, descriptor.Store)
	if err != nil {
		return CompletionHandoff{}, err
	}
	processor = selected

	// A committed/available Artifact no longer needs its staging object. Keep
	// the durable evidence as-is and avoid failing recovery because cleanup ran.
	if descriptor.Evidence != nil {
		if handoff.Artifacts[position].Status == ContentAvailable && handoff.Status == CompletionHandoffCommitted {
			return handoff, nil
		}
		staged, inspectErr := processor.inspectStagingObject(ctx, handoff.Plan.Job.Request.Kind,
			handoff.Manifest.OutputMediaTypes[position], descriptor.StagingObjectKey, position)
		if inspectErr != nil {
			if isObjectNotFound(inspectErr) && handoff.Artifacts[position].Status == ContentAvailable {
				return handoff, nil
			}
			if isObjectNotFound(inspectErr) {
				return CompletionHandoff{}, fmt.Errorf("output %d staging object %q is unavailable: %w: %w", position,
					descriptor.StagingObjectKey, ErrCompletionHandoffSourceUnavailable, execution.ErrCompletionTransferIrrecoverable)
			}
			if errors.Is(inspectErr, ErrInvalidStagedOutput) || errors.Is(inspectErr, ErrObjectEvidenceChanged) {
				return CompletionHandoff{}, fmt.Errorf("output %d staging object %q is invalid: %w: %w", position,
					descriptor.StagingObjectKey, ErrCompletionHandoffSourceUnavailable, execution.ErrCompletionTransferIrrecoverable)
			}
			return CompletionHandoff{}, inspectErr
		}
		if !sameStagedOutput(*descriptor.Evidence, staged) {
			return CompletionHandoff{}, fmt.Errorf("staging evidence for output %d changed after persistence", position)
		}
		return handoff, nil
	}

	staged, inspectErr := processor.inspectStagingObject(ctx, handoff.Plan.Job.Request.Kind,
		handoff.Manifest.OutputMediaTypes[position], descriptor.StagingObjectKey, position)
	if inspectErr == nil {
		return processor.recordHandoffEvidence(ctx, handoffs, handoff, position, staged, persistenceDeadline)
	}
	if errors.Is(inspectErr, ErrInvalidStagedOutput) || errors.Is(inspectErr, ErrObjectEvidenceChanged) {
		return CompletionHandoff{}, fmt.Errorf("output %d staging object %q is invalid: %w: %w", position,
			descriptor.StagingObjectKey, ErrCompletionHandoffSourceUnavailable, execution.ErrCompletionTransferIrrecoverable)
	}
	if !isObjectNotFound(inspectErr) {
		return CompletionHandoff{}, inspectErr
	}
	if !allowSource {
		return CompletionHandoff{}, fmt.Errorf("output %d staging object %q is unavailable: %w: %w", position,
			descriptor.StagingObjectKey, ErrCompletionHandoffSourceUnavailable, execution.ErrCompletionTransferIrrecoverable)
	}
	if err := ctx.Err(); err != nil {
		return CompletionHandoff{}, &outputProcessingError{cause: err}
	}
	opened, err := processor.openProcessedSource(ctx, sourcePlan, source)
	if err != nil {
		return CompletionHandoff{}, &outputProcessingError{cause: fmt.Errorf("open provider source: %w", err)}
	}
	if err := ctx.Err(); err != nil {
		if opened.owned {
			_ = opened.body.Close()
		}
		return CompletionHandoff{}, &outputProcessingError{cause: err}
	}
	storageContext, storageCancel := processor.persistenceContextUntil(ctx, persistenceDeadline)
	stored, putErr := processor.store.Put(storageContext, PutRequest{
		Key:      descriptor.StagingObjectKey,
		Body:     contextBoundReader{ctx: ctx, reader: opened.body},
		MaxBytes: processor.config.MaxObjectBytes,
	})
	storageCancel()
	if putErr == nil && opened.verify != nil {
		putErr = opened.verify()
	}
	if opened.owned {
		putErr = errors.Join(putErr, opened.body.Close())
	}
	if putErr != nil {
		return CompletionHandoff{}, &outputProcessingError{cause: fmt.Errorf("stage provider output: %w", putErr)}
	}
	if stored.Key != descriptor.StagingObjectKey {
		return CompletionHandoff{}, fmt.Errorf("Object Store returned a different staging key")
	}
	metadata, validationErr := processor.validateStored(ctx, handoff.Plan.Job.Request.Kind,
		opened.mediaType, stored)
	if validationErr != nil {
		processor.cleanupStaging(ctx, StagedOutput{ObjectKey: stored.Key})
		return CompletionHandoff{}, &outputProcessingError{cause: fmt.Errorf("validate staged provider output: %w", validationErr)}
	}
	evidence := StagedOutput{
		Position:       position,
		Store:          descriptor.Store,
		ObjectKey:      stored.Key,
		SizeBytes:      stored.SizeBytes,
		ChecksumSHA256: stored.ChecksumSHA256,
		Metadata:       metadata,
	}
	return processor.recordHandoffEvidence(ctx, handoffs, handoff, position, evidence, persistenceDeadline)
}

// inspectStagingObject computes evidence and validates the media in one
// bounded streaming pass. No media bytes are retained in memory.
func (processor *Processor) inspectStagingObject(
	ctx context.Context,
	kind media.Kind,
	declaredMediaType string,
	key string,
	position int,
) (StagedOutput, error) {
	stored, metadata, err := processor.scanAndValidate(ctx, kind, declaredMediaType, key, nil)
	if err != nil {
		return StagedOutput{}, err
	}
	return StagedOutput{
		Position:       position,
		Store:          processor.config.StoreName,
		ObjectKey:      key,
		SizeBytes:      stored.SizeBytes,
		ChecksumSHA256: stored.ChecksumSHA256,
		Metadata:       metadata,
	}, nil
}

func (processor *Processor) recordHandoffEvidence(
	ctx context.Context,
	handoffs CompletionHandoffRepository,
	handoff CompletionHandoff,
	position int,
	evidence StagedOutput,
	persistenceDeadline time.Time,
) (CompletionHandoff, error) {
	evidence.Position = position
	for retry := 0; retry < 2; retry++ {
		request := RecordCompletionHandoffOutputRequest{
			Plan:            handoff.Plan,
			Position:        position,
			Evidence:        evidence,
			ExpectedVersion: handoff.Version,
			Now:             processor.clock.Now().UTC(),
		}
		persistContext, cancel := processor.persistenceContextUntil(ctx, persistenceDeadline)
		updated, err := handoffs.RecordCompletionHandoffOutput(persistContext, request)
		cancel()
		if err == nil {
			return updated, nil
		}
		if !errors.Is(err, ErrStateConflict) {
			return CompletionHandoff{}, err
		}
		persistContext, cancel = processor.persistenceContextUntil(ctx, persistenceDeadline)
		loaded, loadErr := handoffs.LoadCompletionHandoff(persistContext, handoff.Plan)
		cancel()
		if loadErr != nil {
			return CompletionHandoff{}, loadErr
		}
		if position >= len(loaded.Outputs) {
			return CompletionHandoff{}, ErrStateConflict
		}
		if existing := loaded.Outputs[position].Evidence; existing != nil {
			if sameStagedOutput(*existing, evidence) {
				return loaded, nil
			}
			return CompletionHandoff{}, ErrStateConflict
		}
		handoff = loaded
	}
	return CompletionHandoff{}, ErrStateConflict
}

type contextBoundReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader contextBoundReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.reader.Read(buffer)
}

func isObjectNotFound(err error) bool {
	return errors.Is(err, ErrObjectNotFound) || errors.Is(err, os.ErrNotExist)
}

func handoffArtifactsAvailable(artifacts []Snapshot) bool {
	for _, artifact := range artifacts {
		if artifact.Status != ContentAvailable {
			return false
		}
	}
	return true
}

func sameStagedOutput(left, right StagedOutput) bool {
	return left.Position == right.Position &&
		left.Store == right.Store &&
		left.ObjectKey == right.ObjectKey &&
		left.SizeBytes == right.SizeBytes &&
		left.ChecksumSHA256 == right.ChecksumSHA256 &&
		left.Metadata == right.Metadata
}
