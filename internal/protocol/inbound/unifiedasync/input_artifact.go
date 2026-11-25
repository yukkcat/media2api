package unifiedasyncin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/yukkcat/media2api/internal/artifactingress"
	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const (
	defaultMaxInlineArtifactBytes int64 = 8 << 20
	defaultMaxInlineTotalBytes    int64 = 16 << 20
	defaultMaxInlineInFlightBytes int64 = 64 << 20
	inlineArtifactScope                 = "/v1/jobs#inline-input-v1"
	inputRoleImage                      = "image"
	inputRoleMask                       = "mask"
)

var errArtifactIngressUnavailable = errors.New("Artifact Ingress Module is unavailable")

type inputArtifactKind uint8

const (
	inputArtifactID inputArtifactKind = iota + 1
	inputArtifactURL
	inputArtifactInline
)

type inputArtifactSource struct {
	kind          inputArtifactKind
	artifactID    string
	url           string
	inlineEncoded string
	inline        []byte
	inlineSize    int64
	mediaType     string
	param         string
	role          string
	position      int
}

type inputArtifactResolver struct {
	manager          artifactingress.Manager
	maxArtifactBytes int64
	maxTotalBytes    int64
	inFlight         *semaphore.Weighted
}

type inlineInputTooLargeError struct {
	message string
	param   string
	cause   error
}

func (err *inlineInputTooLargeError) Error() string {
	if err == nil {
		return "<nil>"
	}
	return err.message
}

func (err *inlineInputTooLargeError) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.cause
}

func newInputArtifactResolver(
	manager artifactingress.Manager,
	maxArtifactBytes, maxTotalBytes, maxInFlightBytes int64,
) (*inputArtifactResolver, error) {
	if maxArtifactBytes == 0 {
		maxArtifactBytes = defaultMaxInlineArtifactBytes
	}
	if maxTotalBytes == 0 {
		maxTotalBytes = defaultMaxInlineTotalBytes
	}
	if maxInFlightBytes == 0 {
		maxInFlightBytes = defaultMaxInlineInFlightBytes
	}
	if maxArtifactBytes < 1 || maxTotalBytes < maxArtifactBytes || maxInFlightBytes < maxTotalBytes {
		return nil, fmt.Errorf("Unified Async inline Input Artifact limits are invalid")
	}
	return &inputArtifactResolver{
		manager: manager, maxArtifactBytes: maxArtifactBytes, maxTotalBytes: maxTotalBytes,
		inFlight: semaphore.NewWeighted(maxInFlightBytes),
	}, nil
}

func toInputArtifactSource(
	input generated.InputArtifact,
	param, role string,
	position int,
) (inputArtifactSource, error) {
	if param == "" || (role != inputRoleImage && role != inputRoleMask) || position < 0 {
		return inputArtifactSource{}, fmt.Errorf("invalid canonical input source position")
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return inputArtifactSource{}, fmt.Errorf("marshal %s: %w", param, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_input_artifact", "Input artifact is invalid", param)
	}
	source := inputArtifactSource{param: param, role: role, position: position}
	sources := 0
	if artifactID, found := fields["artifact_id"]; found {
		sources++
		if err := json.Unmarshal(artifactID, &source.artifactID); err != nil || strings.TrimSpace(source.artifactID) == "" {
			return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_artifact_id", "Artifact ID is invalid", param+".artifact_id")
		}
		source.artifactID = strings.TrimSpace(source.artifactID)
		source.kind = inputArtifactID
	}
	if rawURL, found := fields["url"]; found {
		sources++
		if err := json.Unmarshal(rawURL, &source.url); err != nil || strings.TrimSpace(source.url) == "" {
			return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_input_url", "Input artifact URL is invalid", param+".url")
		}
		source.url = strings.TrimSpace(source.url)
		source.kind = inputArtifactURL
	}
	if _, found := fields["b64_json"]; found {
		sources++
		var inline struct {
			B64JSON   string `json:"b64_json"`
			MediaType string `json:"media_type"`
		}
		if err := json.Unmarshal(raw, &inline); err != nil || inline.B64JSON == "" {
			return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_inline_input", "Input artifact Base64 is invalid", param+".b64_json")
		}
		size, err := standardBase64DecodedSize(inline.B64JSON)
		if err != nil {
			return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_inline_input", "Input artifact Base64 is invalid", param+".b64_json")
		}
		source.inlineEncoded = inline.B64JSON
		source.inlineSize = size
		source.mediaType = strings.TrimSpace(inline.MediaType)
		if source.mediaType == "" {
			return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "missing_media_type", "Inline input media type is required", param+".media_type")
		}
		source.kind = inputArtifactInline
	}
	if sources != 1 {
		return inputArtifactSource{}, intake.NewFault(intake.FaultBadRequest, "invalid_input_artifact", "Input artifact must contain exactly one source", param)
	}
	return source, nil
}

// Resolve materializes every inline source sequentially. Requests run in
// parallel under the handler admission gate, while one request never creates
// an unbounded goroutine fan-out for multi-image input.
func (resolver *inputArtifactResolver) Resolve(
	ctx context.Context,
	client intake.AuthenticatedClient,
	submissionID string,
	sources []inputArtifactSource,
) ([]media.ArtifactReference, error) {
	result, err := resolver.resolve(ctx, client, submissionID, sources, false)
	if err != nil {
		return nil, err
	}
	return result.references, nil
}

// ResolveWithPreparations keeps URL sources as request-local placeholders and
// returns descriptors for Intake. It performs no URL network I/O. Callers
// must enable this path explicitly; the legacy Resolve method remains
// fail-closed for URL sources.
func (resolver *inputArtifactResolver) ResolveWithPreparations(
	ctx context.Context,
	client intake.AuthenticatedClient,
	submissionID string,
	sources []inputArtifactSource,
) ([]media.ArtifactReference, []intake.InputPreparationRequest, error) {
	result, err := resolver.resolve(ctx, client, submissionID, sources, true)
	if err != nil {
		return nil, nil, err
	}
	return result.references, result.preparations, nil
}

type resolvedInputArtifacts struct {
	references   []media.ArtifactReference
	preparations []intake.InputPreparationRequest
}

func (resolver *inputArtifactResolver) resolve(
	ctx context.Context,
	client intake.AuthenticatedClient,
	submissionID string,
	sources []inputArtifactSource,
	allowURL bool,
) (resolvedInputArtifacts, error) {
	if resolver == nil || resolver.inFlight == nil {
		return resolvedInputArtifacts{}, errArtifactIngressUnavailable
	}
	if err := ctx.Err(); err != nil {
		return resolvedInputArtifacts{}, err
	}
	for _, source := range sources {
		if source.kind == inputArtifactURL && !allowURL {
			// URL fetch is intentionally a later, independently bounded Worker
			// action. It must never perform network I/O in Job intake.
			return resolvedInputArtifacts{}, errArtifactIngressUnavailable
		}
	}

	var inlineTotal int64
	for _, source := range sources {
		if source.kind != inputArtifactInline {
			continue
		}
		size := source.inlineSize
		if size > resolver.maxArtifactBytes {
			return resolvedInputArtifacts{}, &inlineInputTooLargeError{
				message: "Inline Input Artifact exceeds the per-artifact byte limit",
				param:   source.param + ".b64_json",
			}
		}
		if inlineTotal > resolver.maxTotalBytes-size {
			return resolvedInputArtifacts{}, &inlineInputTooLargeError{
				message: "Inline Input Artifacts exceed the per-request byte limit",
				param:   "input.artifacts",
			}
		}
		inlineTotal += size
	}
	if inlineTotal > 0 {
		if !resolver.inFlight.TryAcquire(inlineTotal) {
			fault := intake.NewFault(
				intake.FaultUnavailable,
				"inline_input_capacity_exhausted",
				"Inline Input Artifact processing is temporarily at capacity",
				"",
			)
			fault.RetryAfter = time.Second
			return resolvedInputArtifacts{}, fault
		}
		defer resolver.inFlight.Release(inlineTotal)
	}
	// Decode only after the process-wide byte permit is held. Validate every
	// inline source first so malformed Base64 cannot leave partially
	// materialized Artifacts from earlier positions in the same request.
	for index := range sources {
		if sources[index].kind != inputArtifactInline {
			continue
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(sources[index].inlineEncoded)
		if err != nil || int64(len(decoded)) != sources[index].inlineSize {
			return resolvedInputArtifacts{}, intake.NewFault(
				intake.FaultBadRequest,
				"invalid_inline_input",
				"Input artifact Base64 is invalid",
				sources[index].param+".b64_json",
			)
		}
		sources[index].inline = decoded
	}

	result := resolvedInputArtifacts{references: make([]media.ArtifactReference, len(sources))}
	for index, source := range sources {
		switch source.kind {
		case inputArtifactID:
			result.references[index] = media.ArtifactReference{ArtifactID: source.artifactID}
		case inputArtifactInline:
			if resolver.manager == nil {
				return resolvedInputArtifacts{}, errArtifactIngressUnavailable
			}
			reference, err := resolver.materialize(ctx, client, submissionID, source)
			if err != nil {
				return resolvedInputArtifacts{}, err
			}
			result.references[index] = reference
		case inputArtifactURL:
			placeholder := pendingArtifactID(submissionID, source)
			role := intake.InputPreparationRoleInput
			if source.role == inputRoleMask {
				role = intake.InputPreparationRoleMask
			}
			preparation := intake.InputPreparationRequest{
				PlaceholderArtifactID: placeholder,
				SourceURL:             source.url,
				DeclaredMediaType:     source.mediaType,
				Role:                  role,
				Position:              source.position,
			}
			if err := preparation.Validate(); err != nil {
				return resolvedInputArtifacts{}, intake.NewFault(intake.FaultBadRequest, "invalid_input_url", "Input artifact URL is invalid", source.param+".url")
			}
			// Preserve the caller's source metadata while the URL is being
			// materialized.  The source URL never crosses the durable provider
			// boundary, but this marker lets the frozen intermediate request
			// retain accurate provenance for legacy snapshots and previews.
			result.references[index] = media.ArtifactReference{ArtifactID: placeholder, MediaType: source.mediaType, SourceFormat: "URL"}
			result.preparations = append(result.preparations, preparation)
		default:
			return resolvedInputArtifacts{}, intake.NewFault(intake.FaultBadRequest, "invalid_input_artifact", "Input artifact source is invalid", source.param)
		}
	}
	return result, nil
}

func (resolver *inputArtifactResolver) materialize(
	ctx context.Context,
	client intake.AuthenticatedClient,
	submissionID string,
	source inputArtifactSource,
) (media.ArtifactReference, error) {
	derivedKey := inlineArtifactSubmissionKey(submissionID, source.role, source.position)
	reference, err := artifactingress.MaterializeInline(ctx, resolver.manager, client, artifactingress.CreateCommand{
		IdempotencyScope: inlineArtifactScope,
		IdempotencyKey:   derivedKey,
		Encoding:         artifactingress.EncodingRaw,
		MediaKind:        media.KindImage,
		MediaType:        source.mediaType,
	}, source.inline)
	if err != nil {
		return media.ArtifactReference{}, translateInlineIngressError(err, source.param)
	}
	return reference, nil
}

func inlineArtifactSubmissionKey(submissionID, role string, position int) string {
	payload := fmt.Sprintf("unified-async-inline-input-v1\x00%s\x00%s\x00%d", submissionID, role, position)
	digest := sha256.Sum256([]byte(payload))
	return "inl_" + hex.EncodeToString(digest[:])
}

func pendingArtifactID(submissionID string, source inputArtifactSource) string {
	payload := fmt.Sprintf("unified-async-url-input-v1\x00%s\x00%s\x00%s\x00%d", submissionID, source.role, source.url, source.position)
	digest := sha256.Sum256([]byte(payload))
	return "pending_" + hex.EncodeToString(digest[:])
}

func standardBase64DecodedSize(value string) (int64, error) {
	if value == "" || len(value)%4 != 0 {
		return 0, errors.New("standard Base64 must be non-empty and padded to four-byte blocks")
	}
	padding := 0
	if strings.HasSuffix(value, "=") {
		padding++
	}
	if strings.HasSuffix(value, "==") {
		padding++
	}
	for index, current := range []byte(value) {
		isAlphabet := current >= 'A' && current <= 'Z' || current >= 'a' && current <= 'z' ||
			current >= '0' && current <= '9' || current == '+' || current == '/'
		if isAlphabet {
			if index >= len(value)-padding {
				return 0, errors.New("Base64 data follows padding")
			}
			continue
		}
		if current != '=' || index < len(value)-padding {
			return 0, errors.New("Base64 contains an unsupported character")
		}
	}
	size := int64(len(value)/4*3 - padding)
	if size < 1 {
		return 0, errors.New("Base64 decodes to an empty body")
	}
	return size, nil
}

func translateInlineIngressError(err error, param string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, artifactingress.ErrExpired) {
		fault := intake.NewFault(
			intake.FaultConflict,
			"inline_input_session_expired",
			"Inline Input Artifact session expired; submit the image input again",
			param,
		)
		fault.Cause = err
		return fault
	}
	if errors.Is(err, artifactingress.ErrStateConflict) {
		fault := intake.NewFault(intake.FaultUnavailable, "inline_input_state_conflict", "Inline Input Artifact changed concurrently; retry the request", param)
		fault.RetryAfter = time.Second
		fault.Cause = err
		return fault
	}
	if fault, ok := artifactingress.FaultFrom(err); ok {
		switch fault.Kind {
		case artifactingress.FaultBadRequest:
			result := intake.NewFault(intake.FaultBadRequest, fault.Code, fault.Message, param)
			result.Cause = err
			return result
		case artifactingress.FaultConflict, artifactingress.FaultExpired:
			result := intake.NewFault(intake.FaultConflict, fault.Code, fault.Message, param)
			result.Cause = err
			return result
		case artifactingress.FaultTooLarge:
			return &inlineInputTooLargeError{message: fault.Message, param: param + ".b64_json", cause: err}
		case artifactingress.FaultUnprocessable:
			result := intake.NewFault(intake.FaultUnprocessable, fault.Code, fault.Message, param)
			result.Cause = err
			return result
		case artifactingress.FaultUnavailable:
			result := intake.NewFault(intake.FaultUnavailable, fault.Code, fault.Message, param)
			result.RetryAfter = 2 * time.Second
			result.Cause = err
			return result
		}
	}
	fault := intake.NewFault(intake.FaultUnavailable, "artifact_ingress_unavailable", "Artifact Ingress is temporarily unavailable", param)
	fault.RetryAfter = 2 * time.Second
	fault.Cause = err
	return fault
}
