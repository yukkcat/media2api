package jobcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	artifactstore "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

const (
	defaultMaxBase64ArtifactBytes int64 = 8 << 20
	defaultMaxBase64TotalBytes    int64 = 16 << 20
	defaultMaxBase64InFlightBytes int64 = 64 << 20
	defaultSignedURLTTL                 = 15 * time.Minute
	minimumSignedURLTTL                 = time.Second
	maximumSignedURLTTL                 = 7 * 24 * time.Hour
	artifactSigningTimeout              = 5 * time.Second
	artifactReadTimeout                 = 30 * time.Second
)

type Config struct {
	ObjectStoreName string
	ExternalImages  interface {
		Open(context.Context, string) (artifactfetch.Result, error)
	}
	ImageValidator artifactstore.Validator
	URLSigner      artifactstore.URLSigner
	SignedURLTTL   time.Duration
	// SignedURLTTLResolver is evaluated for every URL projection so an
	// operator change to the persisted system setting takes effect without
	// rebuilding the Job Control module. When nil, SignedURLTTL is used.
	SignedURLTTLResolver   func(context.Context) (time.Duration, error)
	MaxBase64ArtifactBytes int64
	MaxBase64TotalBytes    int64
	MaxBase64InFlightBytes int64
}

type Module struct {
	repository Repository
	objects    ObjectReader
	ids        idgen.Generator
	clock      clock.Clock
	config     Config
	base64     *semaphore.Weighted
}

func NewModule(repository Repository, objects ObjectReader, ids idgen.Generator, source clock.Clock, config Config) (*Module, error) {
	if repository == nil || objects == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Job Control Repository, Object Reader, ID generator, and clock are required")
	}
	if config.ObjectStoreName == "" {
		config.ObjectStoreName = "local"
	}
	if config.SignedURLTTL == 0 {
		config.SignedURLTTL = defaultSignedURLTTL
	}
	if config.SignedURLTTL < minimumSignedURLTTL || config.SignedURLTTL > maximumSignedURLTTL {
		return nil, fmt.Errorf("signed Artifact URL TTL must be between %s and %s", minimumSignedURLTTL, maximumSignedURLTTL)
	}
	if config.MaxBase64ArtifactBytes == 0 {
		config.MaxBase64ArtifactBytes = defaultMaxBase64ArtifactBytes
	}
	if config.MaxBase64TotalBytes == 0 {
		config.MaxBase64TotalBytes = defaultMaxBase64TotalBytes
	}
	if config.MaxBase64InFlightBytes == 0 {
		config.MaxBase64InFlightBytes = defaultMaxBase64InFlightBytes
	}
	if config.MaxBase64ArtifactBytes < 1 || config.MaxBase64TotalBytes < config.MaxBase64ArtifactBytes ||
		config.MaxBase64InFlightBytes < config.MaxBase64TotalBytes {
		return nil, fmt.Errorf("Base64 Artifact limits are invalid")
	}
	return &Module{
		repository: repository,
		objects:    objects,
		ids:        ids,
		clock:      source,
		config:     config,
		base64:     semaphore.NewWeighted(config.MaxBase64InFlightBytes),
	}, nil
}

func (module *Module) GetJob(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (Job, error) {
	if err := validateLookup(ctx, client, clientProtocol, jobID); err != nil {
		return Job{}, err
	}
	result, err := module.repository.GetJob(ctx, client, clientProtocol, jobID)
	if err != nil {
		return Job{}, err
	}
	result = cloneJob(result)
	if result.Snapshot.Status == job.StatusFailed {
		result.Error = publicError(result.Failure)
	}
	if result.Result != nil {
		artifacts, err := module.repository.ListArtifacts(ctx, client, clientProtocol, jobID)
		if err != nil {
			return Job{}, err
		}
		result.Artifacts = cloneArtifacts(artifacts)
	}
	return result, nil
}

func (module *Module) ListArtifacts(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, projection Projection) (ArtifactProjectionResult, error) {
	if err := validateLookup(ctx, client, clientProtocol, jobID); err != nil {
		return ArtifactProjectionResult{}, err
	}
	if projection == "" && clientProtocol.Protocol != "UNIFIED_ASYNC" {
		projection = ProjectionMetadata
	}
	if projection != "" && !projection.Valid() {
		return ArtifactProjectionResult{}, fmt.Errorf("invalid Artifact projection %q", projection)
	}
	artifacts, projection, err := module.repository.ListProjectedArtifacts(ctx, client, clientProtocol, jobID, projection)
	if err != nil {
		return ArtifactProjectionResult{}, err
	}
	artifacts = cloneArtifacts(artifacts)
	if err := injectTransientOutputs(ctx, client.TenantID, jobID, artifacts); err != nil {
		return ArtifactProjectionResult{}, err
	}
	switch projection {
	case ProjectionMetadata:
		return NewArtifactProjectionResult(artifacts, nil), nil
	case ProjectionURL:
		return module.materializeURLs(ctx, client, clientProtocol, jobID, artifacts)
	case ProjectionBase64:
		return module.materializeBase64(ctx, client, clientProtocol, jobID, artifacts)
	default:
		return ArtifactProjectionResult{}, fmt.Errorf("invalid Artifact projection %q", projection)
	}
}

func (module *Module) materializeURLs(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, artifacts []Artifact) (result ArtifactProjectionResult, err error) {
	managed := 0
	for _, a := range artifacts {
		if !a.External {
			managed++
			continue
		}
		if !media.ValidDirectImageURL(a.URL) {
			return ArtifactProjectionResult{}, ErrURLProjectionUnavailable
		}
	}
	if managed == 0 {
		return NewArtifactProjectionResult(artifacts, nil), nil
	}
	ttl := module.config.SignedURLTTL
	if module.config.SignedURLTTLResolver != nil {
		ttl, err = module.config.SignedURLTTLResolver(ctx)
		if err != nil {
			return ArtifactProjectionResult{}, fmt.Errorf("resolve signed Artifact URL TTL: %w", err)
		}
	}
	if ttl < minimumSignedURLTTL || ttl > maximumSignedURLTTL {
		return ArtifactProjectionResult{}, fmt.Errorf("signed Artifact URL TTL must be between %s and %s", minimumSignedURLTTL, maximumSignedURLTTL)
	}
	for index := range artifacts {
		value := &artifacts[index]
		if value.External {
			continue
		}
		if value.ContentStatus != "AVAILABLE" || value.RetentionStatus != "RETAINED" || value.SizeBytes < 1 {
			return ArtifactProjectionResult{}, ErrURLProjectionUnavailable
		}
		artifactTTL := ttl
		if !value.ExpiresAt.IsZero() {
			artifactTTL = min(artifactTTL, value.ExpiresAt.Sub(module.clock.Now().UTC()))
			if artifactTTL < minimumSignedURLTTL {
				return ArtifactProjectionResult{}, ErrURLProjectionUnavailable
			}
		}
		projection, signErr := module.signArtifact(ctx, value, artifactTTL)
		if signErr != nil {
			if errors.Is(signErr, context.Canceled) || errors.Is(signErr, context.DeadlineExceeded) {
				return ArtifactProjectionResult{}, signErr
			}
			return ArtifactProjectionResult{}, fmt.Errorf("%w: sign Artifact %s", ErrURLProjectionUnavailable, value.ID)
		}
		if validateErr := projection.Validate(); validateErr != nil || !projection.ExpiresAt.After(module.clock.Now().UTC()) {
			return ArtifactProjectionResult{}, fmt.Errorf("%w: invalid signed URL for Artifact %s", ErrURLProjectionUnavailable, value.ID)
		}
		value.URL = projection.URL
		value.URLExpiresAt = projection.ExpiresAt
		if !value.ExpiresAt.IsZero() && value.ExpiresAt.Before(value.URLExpiresAt) {
			value.URLExpiresAt = value.ExpiresAt
		}
		if !value.URLExpiresAt.After(module.clock.Now().UTC()) {
			return ArtifactProjectionResult{}, ErrURLProjectionUnavailable
		}
	}
	return NewArtifactProjectionResult(artifacts, nil), nil
}

func (module *Module) signArtifact(ctx context.Context, value *Artifact, ttl time.Duration) (artifactstore.SignedURL, error) {
	signContext, cancel := context.WithTimeout(ctx, artifactSigningTimeout)
	defer cancel()
	_, signer, err := module.artifactStore(signContext, value.Store)
	if err != nil || signer == nil {
		return artifactstore.SignedURL{}, ErrURLProjectionUnavailable
	}
	if err := signContext.Err(); err != nil {
		return artifactstore.SignedURL{}, err
	}
	if !value.ExpiresAt.IsZero() {
		ttl = min(ttl, value.ExpiresAt.Sub(module.clock.Now().UTC()))
		if ttl < minimumSignedURLTTL {
			return artifactstore.SignedURL{}, ErrURLProjectionUnavailable
		}
	}
	projection, err := signer.PresignGet(signContext, value.ObjectKey, ttl)
	if contextErr := signContext.Err(); contextErr != nil {
		return artifactstore.SignedURL{}, contextErr
	}
	return projection, err
}

func (module *Module) CancelJob(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (Job, error) {
	if err := validateLookup(ctx, client, clientProtocol, jobID); err != nil {
		return Job{}, err
	}
	identities, err := module.newCancellationIdentities()
	if err != nil {
		return Job{}, err
	}
	request := CancelRequest{
		Client:         client,
		ClientProtocol: clientProtocol,
		JobID:          jobID,
		JobEventID:     identities.jobEvent,
		AttemptEventID: identities.attemptEvent,
		OutboxID:       identities.outbox,
		Now:            module.clock.Now().UTC(),
	}
	if err := module.repository.Cancel(ctx, request); err != nil {
		return Job{}, err
	}
	return module.GetJob(ctx, client, clientProtocol, jobID)
}

func (module *Module) materializeBase64(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, artifacts []Artifact) (result ArtifactProjectionResult, err error) {
	var known, external int64
	for _, artifact := range artifacts {
		if artifact.External {
			if artifact.transientBase64 != "" {
				size := transientDecodedSize(artifact.transientBase64)
				if size > module.config.MaxBase64ArtifactBytes || known > module.config.MaxBase64TotalBytes-size {
					return ArtifactProjectionResult{}, ErrProjectionTooLarge
				}
				known += size
				continue
			}
			if module.config.ExternalImages == nil || module.config.ImageValidator == nil || !media.ValidDirectImageURL(artifact.URL) {
				return ArtifactProjectionResult{}, ErrProjectionUnavailable
			}
			external++
			continue
		}
		if artifact.ContentStatus != "AVAILABLE" || artifact.RetentionStatus != "RETAINED" || artifact.SizeBytes < 1 {
			return ArtifactProjectionResult{}, ErrProjectionUnavailable
		}
		if !artifact.ExpiresAt.IsZero() && !artifact.ExpiresAt.After(module.clock.Now().UTC()) {
			return ArtifactProjectionResult{}, ErrProjectionUnavailable
		}
		if artifact.SizeBytes > module.config.MaxBase64ArtifactBytes || known > module.config.MaxBase64TotalBytes-artifact.SizeBytes {
			return ArtifactProjectionResult{}, ErrProjectionTooLarge
		}
		known += artifact.SizeBytes
	}
	// Remote sizes are unknown. Reserve their maximum combined footprint
	// without rejecting a batch of small links on an estimated size.
	reserved := known
	for i := int64(0); i < external && reserved < module.config.MaxBase64TotalBytes; i++ {
		reserved += min(module.config.MaxBase64ArtifactBytes, module.config.MaxBase64TotalBytes-reserved)
	}
	if reserved == 0 {
		return NewArtifactProjectionResult(artifacts, nil), nil
	}
	if !module.base64.TryAcquire(reserved) {
		return ArtifactProjectionResult{}, ErrProjectionUnavailable
	}
	release := func() {
		module.base64.Release(reserved)
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	for index := range artifacts {
		if a := &artifacts[index]; a.External {
			if a.transientBase64 != "" {
				payload, decodeErr := base64.StdEncoding.DecodeString(a.transientBase64)
				if decodeErr != nil || int64(len(payload)) != transientDecodedSize(a.transientBase64) {
					return ArtifactProjectionResult{}, ErrProjectionUnavailable
				}
				a.Bytes, a.SizeBytes = payload, int64(len(payload))
				a.transientBase64 = ""
				continue
			}
			if err := module.readExternalImage(ctx, a, min(module.config.MaxBase64ArtifactBytes, module.config.MaxBase64TotalBytes-known)); err != nil {
				return ArtifactProjectionResult{}, err
			}
			known += a.SizeBytes
			continue
		}
		payload, err := module.readArtifact(ctx, &artifacts[index])
		if err != nil {
			return ArtifactProjectionResult{}, err
		}
		artifacts[index].Bytes = payload
	}
	if reserved > known {
		module.base64.Release(reserved - known)
		reserved = known
	}
	return NewArtifactProjectionResult(artifacts, release), nil
}

func transientDecodedSize(encoded string) int64 {
	size := int64(base64.StdEncoding.DecodedLen(len(encoded)))
	if len(encoded) > 0 && encoded[len(encoded)-1] == '=' {
		size--
		if len(encoded) > 1 && encoded[len(encoded)-2] == '=' {
			size--
		}
	}
	return max(0, size)
}

func (module *Module) readArtifact(ctx context.Context, value *Artifact) ([]byte, error) {
	readContext, cancel := context.WithTimeout(ctx, artifactReadTimeout)
	defer cancel()
	objects, _, err := module.artifactStore(readContext, value.Store)
	if err != nil {
		return nil, ErrProjectionUnavailable
	}
	stream, err := objects.Open(readContext, value.ObjectKey)
	if err != nil {
		return nil, fmt.Errorf("%w: open Artifact %s", ErrProjectionUnavailable, value.ID)
	}
	var closeOnce sync.Once
	var closeErr error
	closeStream := func() { closeOnce.Do(func() { closeErr = stream.Close() }) }
	stopClose := context.AfterFunc(readContext, closeStream)
	payload, readErr := io.ReadAll(io.LimitReader(stream, value.SizeBytes+1))
	stopClose()
	closeStream()
	if readContext.Err() != nil || readErr != nil || closeErr != nil || int64(len(payload)) != value.SizeBytes {
		return nil, fmt.Errorf("%w: read Artifact %s", ErrProjectionUnavailable, value.ID)
	}
	if value.ChecksumSHA256 != ([32]byte{}) && sha256.Sum256(payload) != value.ChecksumSHA256 {
		return nil, fmt.Errorf("%w: verify Artifact %s", ErrProjectionUnavailable, value.ID)
	}
	return payload, nil
}

func (module *Module) artifactStore(ctx context.Context, name string) (ObjectReader, artifactstore.URLSigner, error) {
	if resolver, ok := module.objects.(artifactstore.StoreResolver); ok {
		store, err := resolver.ResolveStore(ctx, name)
		if err != nil {
			return nil, nil, err
		}
		signer, _ := store.(artifactstore.URLSigner)
		return store, signer, nil
	}
	if name != module.config.ObjectStoreName {
		return nil, nil, ErrProjectionUnavailable
	}
	return module.objects, module.config.URLSigner, nil
}

func validateLookup(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := client.Validate(); err != nil {
		return fmt.Errorf("invalid authenticated Client: %w", err)
	}
	if err := clientProtocol.Validate(); err != nil {
		return fmt.Errorf("invalid Client Protocol identity: %w", err)
	}
	if !client.ProtocolAllowed(clientProtocol.Protocol) {
		return ErrNotFound
	}
	if jobID == "" {
		return ErrNotFound
	}
	return nil
}

type cancellationIdentities struct {
	jobEvent     string
	attemptEvent string
	outbox       string
}

func (module *Module) newCancellationIdentities() (cancellationIdentities, error) {
	var result cancellationIdentities
	targets := []struct {
		prefix string
		value  *string
	}{
		{"evt", &result.jobEvent},
		{"evt", &result.attemptEvent},
		{"out", &result.outbox},
	}
	for _, target := range targets {
		value, err := module.ids.New(target.prefix)
		if err != nil {
			return cancellationIdentities{}, fmt.Errorf("generate cancellation %s identity: %w", target.prefix, err)
		}
		*target.value = value
	}
	return result, nil
}

func publicError(evidence *FailureEvidence) *PublicError {
	result := &PublicError{
		Code:      "media_execution_failed",
		Message:   "Media execution failed",
		Type:      "provider_error",
		Retryable: false,
	}
	if evidence == nil {
		result.Type = "server_error"
		return result
	}
	if evidence.PublicStatus >= 400 && evidence.PublicStatus <= 599 && evidence.PublicMessage != "" {
		defer func() { result.Status, result.Message = evidence.PublicStatus, evidence.PublicMessage }()
	}
	result.Retryable = evidence.Retryable
	result.RetryAfterSeconds = evidence.RetryAfterSeconds
	if evidence.Code == provider.UnsupportedProviderCapabilityCode {
		result.Code = evidence.Code
		result.Message = "The selected Provider Route cannot represent the requested capability"
		if evidence.Message != "" {
			result.Message = evidence.Message
		}
		result.Type = "invalid_request_error"
		result.Param = evidence.Param
		return result
	}
	if evidence.Code == execution.ImageOutputContractFailureCode {
		result.Code = evidence.Code
		result.Message = execution.ImageOutputContractFailureMessage
		result.Type = "server_error"
		result.Retryable = false
		return result
	}
	if evidence.Code == execution.CompletionTransferFailureCode {
		result.Code = evidence.Code
		result.Message = "The generated image could not be retrieved or saved; check media download connectivity and storage"
		result.Type = "server_error"
		result.Retryable = false
		return result
	}
	result.Retryable = evidence.Retryable
	result.RetryAfterSeconds = evidence.RetryAfterSeconds
	switch evidence.Class {
	case "authentication":
		result.Code = "upstream_authentication_failed"
		result.Message = "The configured upstream channel could not authenticate"
	case "invalid_request":
		result.Code = "upstream_rejected_request"
		result.Message = "The upstream channel rejected the translated request"
	case "rate_limited":
		result.Code = "upstream_rate_limited"
		result.Message = "The upstream channel could not complete the request in time"
	case "transport":
		result.Code = "upstream_transport_failed"
		result.Message = "The upstream channel could not be reached reliably"
	case "canceled":
		result.Code = "provider_cancellation_failed"
		result.Message = "The upstream operation could not be canceled safely"
	case "internal":
		result.Type = "server_error"
	}
	return result
}

func cloneJob(source Job) Job {
	clone := source
	clone.MediaPolicy = source.MediaPolicy.Clone()
	clone.Snapshot = cloneSnapshot(source.Snapshot)
	if source.Result != nil {
		result := *source.Result
		result.NativeResponse = source.Result.NativeResponse.Clone()
		result.ImageContract = media.CloneImageResult(source.Result.ImageContract)
		result.ImageTarget = media.CloneImageTargetEvidence(source.Result.ImageTarget)
		result.Artifacts = append([]media.ArtifactResult(nil), source.Result.Artifacts...)
		result.UsageMeasurements = append([]media.UsageMeasurement(nil), source.Result.UsageMeasurements...)
		result.Warnings = append([]string(nil), source.Result.Warnings...)
		clone.Result = &result
	}
	if source.Failure != nil {
		value := *source.Failure
		clone.Failure = &value
	}
	if source.Error != nil {
		value := *source.Error
		clone.Error = &value
	}
	clone.Artifacts = cloneArtifacts(source.Artifacts)
	return clone
}

func cloneSnapshot(source intake.JobSnapshot) intake.JobSnapshot {
	clone := source
	clone.CanonicalRequest.NativeRequest = source.CanonicalRequest.NativeRequest.Clone()
	clone.CanonicalRequest.ImageContract = media.CloneImageRequest(source.CanonicalRequest.ImageContract)
	clone.Metadata = make(map[string]string, len(source.Metadata))
	for key, value := range source.Metadata {
		clone.Metadata[key] = value
	}
	clone.CanonicalRequest.Inputs = append(clone.CanonicalRequest.Inputs[:0:0], source.CanonicalRequest.Inputs...)
	if source.CanonicalRequest.Mask != nil {
		value := *source.CanonicalRequest.Mask
		clone.CanonicalRequest.Mask = &value
	}
	if source.CanonicalRequest.ProviderOptions != nil {
		clone.CanonicalRequest.ProviderOptions = make(map[string]json.RawMessage, len(source.CanonicalRequest.ProviderOptions))
		for key, value := range source.CanonicalRequest.ProviderOptions {
			clone.CanonicalRequest.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	if source.Webhook != nil {
		value := *source.Webhook
		clone.Webhook = &value
	}
	return clone
}

func cloneArtifacts(source []Artifact) []Artifact {
	clone := append([]Artifact(nil), source...)
	for index := range clone {
		clone[index].Bytes = append([]byte(nil), source[index].Bytes...)
	}
	return clone
}

var _ Controller = (*Module)(nil)
