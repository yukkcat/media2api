package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

var ErrRemoteSourceUnsupported = errors.New("remote provider output source is not configured")

type RemoteFetcher = artifactfetch.Reader

type ProcessorConfig struct {
	StoreName      string
	MaxObjectBytes int64
	// SourceAcquisitionTimeout bounds completion source reads for callers that
	// do not provide their own action deadline. When the caller does provide a
	// deadline, that deadline is authoritative.
	SourceAcquisitionTimeout time.Duration
	PersistenceTimeout       time.Duration
	TransientOutputs         provider.TransientOutputPublisher
}

type Processor struct {
	repository Repository
	store      StagingStore
	remote     RemoteFetcher
	validator  Validator
	ids        idgen.Generator
	clock      clock.Clock
	config     ProcessorConfig
}

func NewProcessor(
	repository Repository,
	store StagingStore,
	remote RemoteFetcher,
	validator Validator,
	ids idgen.Generator,
	source clock.Clock,
	config ProcessorConfig,
) (*Processor, error) {
	if repository == nil || store == nil || validator == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Artifact Repository, Object Store, Validator, ID generator, and clock are required")
	}
	if config.SourceAcquisitionTimeout == 0 {
		config.SourceAcquisitionTimeout = 5 * time.Minute
	}
	if config.StoreName == "" || config.MaxObjectBytes < 1 || config.SourceAcquisitionTimeout < time.Millisecond || config.PersistenceTimeout < time.Millisecond {
		return nil, fmt.Errorf("Artifact Processor configuration is invalid")
	}
	return &Processor{
		repository: repository,
		store:      store,
		remote:     remote,
		validator:  validator,
		ids:        ids,
		clock:      source,
		config:     config,
	}, nil
}

func (processor *Processor) Process(
	ctx context.Context,
	plan execution.Plan,
	completion provider.Completion,
) (execution.CompletionProcessingResult, error) {
	ctx, cancelSource, sourceDeadline := processor.sourceAcquisitionContext(ctx)
	defer cancelSource()
	if err := plan.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if local := plan.Attempt.Route.ProcessingPolicy.Media; local.LocalImageTotal > 0 && local.LocalCountOverflowMode != "KEEP_ALL" {
		remaining := max(1, local.LocalImageTotal-max(0, local.LocalImageIndex-1))
		truncateCompletionOutputs(&completion, remaining)
	}
	if err := completion.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("invalid provider Completion: %w", err)
	}
	if err := plan.ValidateOutputCount(len(completion.Outputs), completion.NativeResponse, completion.ImageTarget); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := plan.Attempt.Route.ProcessingPolicy.Media.ValidateResolved(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("media policy is not resolved: %w", err)
	}
	manifest, managed, err := processor.prepareCompletionOutputs(ctx, plan, completion)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if len(managed) > 0 {
		selected, err := processor.withOutputStore(ctx, plan)
		if err != nil {
			return execution.CompletionProcessingResult{}, err
		}
		processor = selected
	}
	return processor.processWithHandoff(ctx, processor.repository, plan, manifest, managed, sourceDeadline)
}

func (processor *Processor) sourceAcquisitionContext(parent context.Context) (context.Context, context.CancelFunc, time.Time) {
	if deadline, ok := parent.Deadline(); ok {
		return parent, func() {}, deadline.UTC()
	}
	ctx, cancel := context.WithTimeout(parent, processor.config.SourceAcquisitionTimeout)
	deadline, _ := ctx.Deadline()
	return ctx, cancel, deadline.UTC()
}

// Transfer resumes a completion exclusively from durable PostgreSQL and
// Object Store evidence. It performs no provider call and needs no original
// provider response stream.
func (processor *Processor) Transfer(
	ctx context.Context,
	plan execution.Plan,
) (execution.CompletionProcessingResult, error) {
	if err := plan.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if plan.Action != execution.PlanTransfer {
		return execution.CompletionProcessingResult{}, fmt.Errorf("execution plan action %s cannot resume Artifact Transfer", plan.Action)
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	handoff, err := processor.repository.LoadCompletionHandoff(persistContext, plan)
	cancel()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := handoff.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("invalid durable Artifact completion handoff: %w", err)
	}
	if handoff.Status != CompletionHandoffCommitted && !handoff.Plan.Attempt.NextActionAt.IsZero() &&
		processor.clock.Now().UTC().Before(handoff.Plan.Attempt.NextActionAt) {
		return execution.CompletionProcessingResult{}, fmt.Errorf("completion handoff can be recovered after %s: %w",
			handoff.Plan.Attempt.NextActionAt.UTC().Format(time.RFC3339Nano), ErrCompletionHandoffNotReady)
	}
	// Request-local outputs were acknowledged before the handoff was written.
	// Recovery completes their source-free metadata and any managed outputs;
	// it never needs to repeat the provider call or persist transient bytes.
	handoff, err = processor.recoverHandoff(ctx, processor.repository, handoff)
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	begin, err := handoff.BeginResult()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	return processor.complete(ctx, begin)
}

func (processor *Processor) complete(
	ctx context.Context,
	begin BeginResult,
) (execution.CompletionProcessingResult, error) {
	if err := begin.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("Artifact Repository returned an invalid Completion start: %w", err)
	}
	available := make([]Snapshot, len(begin.Artifacts))
	var outputErrors []error
	for position := range begin.Artifacts {
		selected, err := processor.withRecordedStore(ctx, begin.Artifacts[position].Store)
		if err != nil {
			return execution.CompletionProcessingResult{}, err
		}
		stored, transferErr := selected.transfer(ctx, begin.Plan, begin.Artifacts[position], begin.StagedOutputs[position])
		if transferErr != nil {
			outputErrors = append(outputErrors, fmt.Errorf("transfer provider output %d: %w", position, transferErr))
			if !canContinueOutputs(transferErr) {
				return execution.CompletionProcessingResult{}, errors.Join(outputErrors...)
			}
			continue
		}
		available[position] = stored
	}
	if err := errors.Join(outputErrors...); err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	result := resultFromManifest(begin.Plan, begin.Manifest, available)
	effective, err := begin.Plan.EffectiveRequest()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := effective.ValidateProcessedImageCompletionWithPolicy(result, begin.Plan.Attempt.Route.Protocol, imageCompletionPolicyForPlan(begin.Plan)); err != nil {
		// Both the verified image metadata and the requirements are now frozen.
		return execution.CompletionProcessingResult{Plan: begin.Plan}, fmt.Errorf("%w: %w", execution.ErrImageOutputContract, err)
	}
	identities, err := processor.newCommitIdentities()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	request := CommitRequest{
		Plan:           begin.Plan,
		Artifacts:      available,
		Result:         result,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		Now:            processor.clock.Now().UTC(),
	}
	if err := request.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("invalid Artifact Completion commit: %w", err)
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	processed, err := processor.repository.CommitCompletion(persistContext, request)
	cancel()
	if err != nil {
		return execution.CompletionProcessingResult{}, err
	}
	if err := processed.Validate(); err != nil {
		return execution.CompletionProcessingResult{}, fmt.Errorf("Artifact Repository returned an invalid Completion result: %w", err)
	}
	return processed, nil
}

func (processor *Processor) transfer(
	ctx context.Context,
	plan execution.Plan,
	artifact Snapshot,
	staged StagedOutput,
) (Snapshot, error) {
	current := artifact
	switch current.Status {
	case ContentAvailable:
		processor.cleanupStaging(ctx, staged)
		return current, nil
	case ContentReserved, ContentFailed:
		next, err := processor.startTransfer(ctx, current)
		if err != nil {
			return Snapshot{}, err
		}
		current = next
	case ContentTransferring, ContentVerifying:
	default:
		return Snapshot{}, fmt.Errorf("Artifact %s cannot transfer from %s", current.ID, current.Status)
	}
	if current.Status == ContentVerifying {
		available, err := processor.verify(ctx, plan, current)
		if err == nil {
			processor.cleanupStaging(ctx, staged)
		}
		return available, err
	}

	storageContext, storageCancel := processor.persistenceContext(ctx)
	stored, err := processor.store.Publish(storageContext, staged.StoredObject(), current.ObjectKey)
	storageCancel()
	if err != nil {
		return Snapshot{}, processor.fail(ctx, current, "object_publish_failed", err)
	}
	eventID, err := processor.newRawID("evt")
	if err != nil {
		return Snapshot{}, err
	}
	request := MarkVerifyingRequest{
		TransitionRequest: TransitionRequest{Artifact: current, EventID: eventID, Now: processor.clock.Now().UTC()},
		Stored:            stored,
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	verifying, err := processor.repository.MarkVerifying(persistContext, request)
	cancel()
	if err != nil {
		return Snapshot{}, err
	}
	available, err := processor.verify(ctx, plan, verifying)
	if err == nil {
		processor.cleanupStaging(ctx, staged)
	}
	return available, err
}

func (processor *Processor) validateStored(
	ctx context.Context,
	kind media.Kind,
	declaredMediaType string,
	stored StoredObject,
) (VerifiedMetadata, error) {
	_, metadata, err := processor.scanAndValidate(ctx, kind, declaredMediaType, stored.Key, &stored)
	if err != nil {
		return VerifiedMetadata{}, err
	}
	return metadata, nil
}

// scanAndValidate consumes an object once while calculating its integrity
// evidence and validating its media structure. When expected is non-nil, the
// returned bytes must match the persisted size and checksum exactly. The
// validator may stop after a header, so the remainder is drained before the
// evidence is accepted.
func (processor *Processor) scanAndValidate(
	ctx context.Context,
	kind media.Kind,
	declaredMediaType string,
	key string,
	expected *StoredObject,
) (StoredObject, VerifiedMetadata, error) {
	if err := ValidateObjectKey(key); err != nil {
		return StoredObject{}, VerifiedMetadata{}, err
	}
	if expected != nil {
		if expected.Key != key {
			return StoredObject{}, VerifiedMetadata{}, fmt.Errorf("stored Object key does not match validation key")
		}
		if err := expected.Validate(); err != nil {
			return StoredObject{}, VerifiedMetadata{}, err
		}
	}
	reader, err := processor.store.Open(ctx, key)
	if err != nil {
		return StoredObject{}, VerifiedMetadata{}, err
	}
	integrity := newIntegrityReader(ctx, reader, processor.config.MaxObjectBytes)
	validationSize := processor.config.MaxObjectBytes
	if expected != nil {
		validationSize = expected.SizeBytes
	}
	declared, declarationErr := outputDeclaration(kind, declaredMediaType)
	if declarationErr != nil {
		_ = reader.Close()
		return StoredObject{}, VerifiedMetadata{}, declarationErr
	}
	metadata, validationErr := processor.validator.Validate(ctx, kind, declared, integrity, validationSize)
	if validationErr != nil {
		closeErr := reader.Close()
		if errors.Is(validationErr, context.Canceled) || errors.Is(validationErr, context.DeadlineExceeded) {
			return StoredObject{}, VerifiedMetadata{}, errors.Join(validationErr, closeErr)
		}
		if closeErr != nil {
			validationErr = errors.Join(validationErr, closeErr)
		}
		return StoredObject{}, VerifiedMetadata{}, fmt.Errorf("%w: %w", ErrInvalidStagedOutput, validationErr)
	}
	_, drainErr := io.Copy(io.Discard, integrity)
	closeErr := reader.Close()
	if drainErr != nil {
		return StoredObject{}, VerifiedMetadata{}, drainErr
	}
	if closeErr != nil {
		return StoredObject{}, VerifiedMetadata{}, closeErr
	}
	if integrity.size < 1 {
		return StoredObject{}, VerifiedMetadata{}, fmt.Errorf("%w: Object Store object is empty", ErrInvalidStagedOutput)
	}
	if integrity.size > processor.config.MaxObjectBytes {
		return StoredObject{}, VerifiedMetadata{}, fmt.Errorf("%w: %w", ErrInvalidStagedOutput, ErrObjectTooLarge)
	}
	var checksum [sha256.Size]byte
	copy(checksum[:], integrity.hash.Sum(nil))
	actual := StoredObject{Key: key, SizeBytes: integrity.size, ChecksumSHA256: checksum}
	if expected != nil && (actual.SizeBytes != expected.SizeBytes || actual.ChecksumSHA256 != expected.ChecksumSHA256) {
		return StoredObject{}, VerifiedMetadata{}, fmt.Errorf(
			"%w for %q: expected size=%d checksum=%x, got size=%d checksum=%x",
			ErrObjectEvidenceChanged,
			key,
			expected.SizeBytes,
			expected.ChecksumSHA256,
			actual.SizeBytes,
			actual.ChecksumSHA256,
		)
	}
	if err := metadata.Validate(kind); err != nil {
		return StoredObject{}, VerifiedMetadata{}, fmt.Errorf("validator returned invalid metadata: %w", err)
	}
	return actual, metadata, nil
}

// integrityReader bounds the amount read from an Object Store and hashes the
// bytes that were actually observed. One extra byte is allowed so callers can
// distinguish an object larger than the configured limit from an exact-size
// object without buffering it.
type integrityReader struct {
	ctx       context.Context
	reader    io.Reader
	hash      hash.Hash
	maxBytes  int64
	readLimit int64
	size      int64
}

func newIntegrityReader(ctx context.Context, reader io.Reader, maxBytes int64) *integrityReader {
	readLimit := maxBytes
	if maxBytes < math.MaxInt64 {
		readLimit++
	}
	return &integrityReader{
		ctx:       ctx,
		reader:    reader,
		hash:      sha256.New(),
		maxBytes:  maxBytes,
		readLimit: readLimit,
	}
}

func (reader *integrityReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	if reader.size >= reader.readLimit {
		return 0, io.EOF
	}
	remaining := reader.readLimit - reader.size
	if remaining < int64(len(buffer)) {
		buffer = buffer[:int(remaining)]
	}
	if len(buffer) == 0 {
		return 0, io.EOF
	}
	count, err := reader.reader.Read(buffer)
	if count > 0 {
		_, _ = reader.hash.Write(buffer[:count])
		reader.size += int64(count)
	}
	return count, err
}

func (processor *Processor) cleanupStaging(ctx context.Context, staged StagedOutput) {
	cleanupContext, cancel := processor.persistenceContext(ctx)
	_ = processor.store.Delete(cleanupContext, staged.ObjectKey)
	cancel()
}

func (processor *Processor) startTransfer(ctx context.Context, current Snapshot) (Snapshot, error) {
	eventID, err := processor.newRawID("evt")
	if err != nil {
		return Snapshot{}, err
	}
	request := TransitionRequest{Artifact: current, EventID: eventID, Now: processor.clock.Now().UTC()}
	persistContext, cancel := processor.persistenceContext(ctx)
	result, err := processor.repository.StartTransfer(persistContext, request)
	cancel()
	return result, err
}

func (processor *Processor) verify(ctx context.Context, plan execution.Plan, current Snapshot) (Snapshot, error) {
	expected := StoredObject{
		Key:            current.ObjectKey,
		SizeBytes:      current.SizeBytes,
		ChecksumSHA256: current.ChecksumSHA256,
	}
	metadata, validationErr := processor.validateStored(ctx, plan.Job.Request.Kind, current.MediaType, expected)
	if validationErr != nil {
		return Snapshot{}, processor.fail(ctx, current, "object_validation_failed", validationErr)
	}
	eventID, err := processor.newRawID("evt")
	if err != nil {
		return Snapshot{}, err
	}
	now := processor.clock.Now().UTC()
	expiresAt, err := outputExpiry(plan, now)
	if err != nil {
		// Do not publish the Artifact until its frozen retention policy applies.
		return Snapshot{}, err
	}
	request := MarkAvailableRequest{
		TransitionRequest: TransitionRequest{Artifact: current, EventID: eventID, Now: now},
		Metadata:          metadata,
		ExpiresAt:         expiresAt,
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	available, err := processor.repository.MarkAvailable(persistContext, request)
	cancel()
	return available, err
}

func (processor *Processor) fail(ctx context.Context, current Snapshot, code string, cause error) error {
	if current.Status != ContentTransferring && current.Status != ContentVerifying {
		return cause
	}
	eventID, identityErr := processor.newRawID("evt")
	if identityErr != nil {
		return errors.Join(cause, identityErr)
	}
	request := MarkFailedRequest{
		TransitionRequest: TransitionRequest{Artifact: current, EventID: eventID, Now: processor.clock.Now().UTC()},
		Code:              code,
		Message:           "Artifact transfer failed",
	}
	persistContext, cancel := processor.persistenceContext(ctx)
	_, persistErr := processor.repository.MarkFailed(persistContext, request)
	cancel()
	if persistErr != nil {
		return errors.Join(cause, fmt.Errorf("persist Artifact failure: %w", persistErr))
	}
	return &outputProcessingError{cause: cause}
}

func (processor *Processor) persistenceContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), processor.config.PersistenceTimeout)
}

func (processor *Processor) persistenceContextUntil(parent context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(parent)
	if deadline.IsZero() {
		return context.WithTimeout(base, processor.config.PersistenceTimeout)
	}
	bounded, cancel := context.WithTimeout(base, processor.config.PersistenceTimeout)
	if boundedDeadline, ok := bounded.Deadline(); ok && deadline.Before(boundedDeadline) {
		cancel()
		return context.WithDeadline(base, deadline)
	}
	return bounded, cancel
}

func manifestFromCompletion(plan execution.Plan, completion provider.Completion) CompletionManifest {
	mediaTypes := make([]string, len(completion.Outputs))
	for position, output := range completion.Outputs {
		mediaTypes[position] = outputMediaType(plan, output.MediaType)
	}
	return CompletionManifest{
		OutputMediaTypes:  mediaTypes,
		RevisedPrompt:     completion.RevisedPrompt,
		ProviderRequestID: completion.ProviderRequestID,
		Usage:             completion.Usage,
		TokenUsage:        media.CloneTokenUsage(completion.TokenUsage),
		UsageMeasurements: append([]media.UsageMeasurement(nil), completion.UsageMeasurements...),
		Warnings:          append([]string(nil), completion.Warnings...),
		ImageExtensions:   media.CloneImageExtensions(completion.ImageExtensions),
		NativeResponse:    completion.NativeResponse.Clone(),
		ImageTarget:       media.CloneImageTargetEvidence(completion.ImageTarget),
	}
}

func resultFromManifest(plan execution.Plan, manifest CompletionManifest, artifacts []Snapshot) media.Result {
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
		ProviderTaskID:    plan.Attempt.RemoteOperationID,
		Usage:             manifest.Usage,
		TokenUsage:        media.CloneTokenUsage(manifest.TokenUsage),
		UsageMeasurements: append([]media.UsageMeasurement(nil), manifest.UsageMeasurements...),
		Warnings:          append([]string(nil), manifest.Warnings...),
		NativeResponse:    manifest.NativeResponse.Clone(),
		ImageTarget:       media.CloneImageTargetEvidence(manifest.ImageTarget),
	}
	effective, _ := plan.EffectiveRequest() // Validated by the completion processing boundary.
	_, omissions := effective.ImageTargetIntent(plan.Attempt.Route.Protocol)
	for _, omission := range omissions {
		warning := "省略 " + omission.Path + "：" + omission.Reason
		if !slices.Contains(result.Warnings, warning) {
			result.Warnings = append(result.Warnings, warning)
		}
	}
	if plan.Job.Request.ImageContract != nil {
		result.ImageContract, _ = result.NormalizeImageResult(manifest.ImageExtensions...)
	}
	return result
}

type beginIdentities struct {
	artifacts      []string
	artifactEvents []string
	jobEvent       string
	attemptEvent   string
	outbox         string
}

func (processor *Processor) newBeginIdentities(outputCount int) (beginIdentities, error) {
	identities := beginIdentities{
		artifacts:      make([]string, outputCount),
		artifactEvents: make([]string, outputCount),
	}
	for position := range outputCount {
		artifactID, err := processor.newRawID("art")
		if err != nil {
			return beginIdentities{}, err
		}
		eventID, err := processor.newRawID("evt")
		if err != nil {
			return beginIdentities{}, err
		}
		identities.artifacts[position] = artifactID
		identities.artifactEvents[position] = eventID
	}
	commit, err := processor.newCommitIdentities()
	if err != nil {
		return beginIdentities{}, err
	}
	identities.jobEvent = commit.jobEvent
	identities.attemptEvent = commit.attemptEvent
	identities.outbox = commit.outbox
	return identities, nil
}

type commitIdentities struct {
	jobEvent     string
	attemptEvent string
	outbox       string
}

func (processor *Processor) newCommitIdentities() (commitIdentities, error) {
	jobEvent, err := processor.newRawID("evt")
	if err != nil {
		return commitIdentities{}, err
	}
	attemptEvent, err := processor.newRawID("evt")
	if err != nil {
		return commitIdentities{}, err
	}
	outbox, err := processor.newRawID("out")
	if err != nil {
		return commitIdentities{}, err
	}
	return commitIdentities{jobEvent: jobEvent, attemptEvent: attemptEvent, outbox: outbox}, nil
}

func (processor *Processor) newRawID(prefix string) (string, error) {
	value, err := processor.ids.New(prefix)
	if err != nil {
		return "", fmt.Errorf("generate %s identity: %w", prefix, err)
	}
	raw, found := strings.CutPrefix(value, prefix+"_")
	parsed, parseErr := ulid.ParseStrict(raw)
	if !found || parseErr != nil || parsed.String() != raw {
		return "", fmt.Errorf("ID generator returned an invalid %s identity", prefix)
	}
	return raw, nil
}

func truncateCompletionOutputs(completion *provider.Completion, limit int) {
	if completion == nil || limit < 1 {
		return
	}
	if completion.NativeResponse != nil && completion.NativeResponse.Protocol == "GEMINI" && !completion.NativeResponse.Stream {
		final, err := completion.NativeResponse.FinalImageCount(len(completion.Outputs))
		if err != nil || final <= limit {
			return
		}
		var body map[string]any
		decoder := json.NewDecoder(bytes.NewReader(completion.NativeResponse.Body))
		decoder.UseNumber()
		if decoder.Decode(&body) != nil {
			return
		}
		bindings := make(map[string]int, len(completion.NativeResponse.Images))
		for _, b := range completion.NativeResponse.Images {
			bindings[b.Pointer] = b.Index
		}
		candidates, _ := body["candidates"].([]any)
		var keptOutputs []provider.OutputSource
		var newImages []media.ProtocolImageBinding
		keptIndices := make(map[int]bool, len(completion.Outputs))
		seenFinals := 0
		for i, candVal := range candidates {
			candidate, ok := candVal.(map[string]any)
			if !ok {
				continue
			}
			content, ok := candidate["content"].(map[string]any)
			if !ok {
				continue
			}
			parts, ok := content["parts"].([]any)
			if !ok {
				continue
			}
			newParts := make([]any, 0, len(parts))
			for j, partVal := range parts {
				part, ok := partVal.(map[string]any)
				if !ok {
					newParts = append(newParts, partVal)
					continue
				}
				imageKey := ""
				for _, key := range []string{"inlineData", "inline_data"} {
					if _, exists := part[key]; exists {
						imageKey = key
						break
					}
				}
				if imageKey == "" {
					newParts = append(newParts, partVal)
					continue
				}
				oldPtr := fmt.Sprintf("/candidates/%d/content/parts/%d/%s/data", i, j, imageKey)
				oldIdx, exists := bindings[oldPtr]
				if !exists || oldIdx < 0 || oldIdx >= len(completion.Outputs) {
					continue
				}
				thought, _ := part["thought"].(bool)
				if !thought {
					if seenFinals >= limit {
						continue
					}
					seenFinals++
				}
				newPartIdx := len(newParts)
				newIdx := len(keptOutputs)
				keptOutputs = append(keptOutputs, completion.Outputs[oldIdx])
				keptIndices[oldIdx] = true
				newParts = append(newParts, partVal)
				newImages = append(newImages, media.ProtocolImageBinding{
					Pointer: fmt.Sprintf("/candidates/%d/content/parts/%d/%s/data", i, newPartIdx, imageKey),
					Index:   newIdx,
				})
			}
			content["parts"] = newParts
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return
		}
		for idx, out := range completion.Outputs {
			if !keptIndices[idx] && out.Inline != nil {
				_ = out.Inline.Close()
			}
		}
		completion.Outputs = keptOutputs
		cloned := completion.NativeResponse.Clone()
		cloned.Body = encoded
		cloned.Images = newImages
		completion.NativeResponse = cloned
		return
	}
	if len(completion.Outputs) <= limit {
		return
	}
	for _, dropped := range completion.Outputs[limit:] {
		if dropped.Inline != nil {
			_ = dropped.Inline.Close()
		}
	}
	completion.Outputs = completion.Outputs[:limit]
	if completion.NativeResponse != nil {
		cloned := completion.NativeResponse.Clone()
		keptBindings := cloned.Images[:0]
		for _, b := range cloned.Images {
			if b.Index < limit {
				keptBindings = append(keptBindings, b)
			}
		}
		cloned.Images = keptBindings
		if cloned.Protocol == "OPENAI" || cloned.Protocol == "MEDIA2API" {
			decoder := json.NewDecoder(bytes.NewReader(cloned.Body))
			decoder.UseNumber()
			if cloned.Stream {
				var events []any
				if decoder.Decode(&events) == nil && len(events) > limit {
					if encoded, err := json.Marshal(events[:limit]); err == nil {
						cloned.Body = encoded
					}
				}
			} else {
				var root map[string]any
				if decoder.Decode(&root) == nil {
					if data, ok := root["data"].([]any); ok && len(data) > limit {
						root["data"] = data[:limit]
						if encoded, err := json.Marshal(root); err == nil {
							cloned.Body = encoded
						}
					}
				}
			}
		}
		completion.NativeResponse = cloned
	}
	for i, ext := range completion.ImageExtensions {
		if !strings.HasPrefix(ext.Namespace, "media2api.") || !strings.HasSuffix(ext.Namespace, ".result") {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(ext.Value, &obj) != nil {
			continue
		}
		rawData, ok := obj["data"]
		if !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(rawData, &items) != nil || len(items) <= limit {
			continue
		}
		if trimmed, err := json.Marshal(items[:limit]); err == nil {
			obj["data"] = trimmed
			if encoded, err := json.Marshal(obj); err == nil {
				completion.ImageExtensions[i].Value = encoded
			}
		}
	}
}

var _ execution.CompletionProcessor = (*Processor)(nil)
