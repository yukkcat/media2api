package artifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	domainartifact "github.com/yukkcat/media2api/internal/domain/artifact"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
)

var (
	ErrStateConflict                      = errors.New("Artifact state changed concurrently")
	ErrCompletionAlreadyBegun             = errors.New("Artifact completion was already begun with different evidence")
	ErrCompletionHandoffIncomplete        = errors.New("Artifact completion handoff is incomplete")
	ErrCompletionHandoffNotReady          = errors.New("Artifact completion handoff is not ready for recovery")
	ErrCompletionHandoffSourceUnavailable = errors.New("Artifact completion handoff has no recoverable staging source")
	ErrInvalidStagedOutput                = errors.New("staged output content is invalid")
)

type ContentStatus = domainartifact.ContentStatus

const (
	ContentReserved     = domainartifact.ContentReserved
	ContentTransferring = domainartifact.ContentTransferring
	ContentVerifying    = domainartifact.ContentVerifying
	ContentAvailable    = domainartifact.ContentAvailable
	ContentFailed       = domainartifact.ContentFailed
	ContentQuarantined  = domainartifact.ContentQuarantined
)

type Snapshot struct {
	ID             string
	TenantID       string
	JobID          string
	AttemptID      string
	Position       int
	Status         ContentStatus
	Version        uint64
	Store          string
	ObjectKey      string
	MediaType      string
	SizeBytes      int64
	ChecksumSHA256 [32]byte
	Width          int
	Height         int
	DurationMillis int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (snapshot Snapshot) Validate() error {
	for name, value := range map[string]string{
		"Artifact ID": snapshot.ID,
		"Tenant ID":   snapshot.TenantID,
		"Job ID":      snapshot.JobID,
		"Attempt ID":  snapshot.AttemptID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if snapshot.Position < 0 || snapshot.Version < 1 {
		return fmt.Errorf("Artifact position must be nonnegative and version must be positive")
	}
	if !snapshot.Status.Valid() {
		return fmt.Errorf("Artifact content status %q is invalid", snapshot.Status)
	}
	if snapshot.Store == "" {
		return fmt.Errorf("Artifact store is required")
	}
	if err := ValidateObjectKey(snapshot.ObjectKey); err != nil {
		return err
	}
	if snapshot.MediaType == "" {
		return fmt.Errorf("Artifact media type is required")
	}
	if snapshot.SizeBytes < 0 || snapshot.Width < 0 || snapshot.Height < 0 || snapshot.DurationMillis < 0 {
		return fmt.Errorf("Artifact media metadata cannot be negative")
	}
	if snapshot.Status == ContentVerifying || snapshot.Status == ContentAvailable || snapshot.Status == ContentQuarantined {
		if snapshot.SizeBytes < 1 || snapshot.ChecksumSHA256 == ([32]byte{}) {
			return fmt.Errorf("materialized Artifact requires size and checksum")
		}
	}
	if snapshot.Status == ContentAvailable && strings.HasPrefix(snapshot.MediaType, "image/") &&
		(snapshot.Width < 1 || snapshot.Height < 1) {
		return fmt.Errorf("available image Artifact requires positive dimensions")
	}
	if snapshot.MediaType == UnresolvedImageMediaType && (snapshot.Status != ContentReserved ||
		snapshot.SizeBytes != 0 || snapshot.ChecksumSHA256 != ([32]byte{}) ||
		snapshot.Width != 0 || snapshot.Height != 0 || snapshot.DurationMillis != 0) {
		return fmt.Errorf("unresolved image MIME is only valid for an unmaterialized Artifact reservation")
	}
	if snapshot.CreatedAt.IsZero() || snapshot.UpdatedAt.Before(snapshot.CreatedAt) {
		return fmt.Errorf("Artifact timestamps are invalid")
	}
	return nil
}

type CompletionManifest struct {
	ExternalOutputs   []ExternalOutput           `json:"external_outputs,omitempty"`
	OutputMediaTypes  []string                   `json:"output_media_types"`
	RevisedPrompt     string                     `json:"revised_prompt,omitempty"`
	ProviderRequestID string                     `json:"provider_request_id,omitempty"`
	Usage             media.Usage                `json:"usage"`
	TokenUsage        *media.TokenUsage          `json:"token_usage,omitempty"`
	UsageMeasurements []media.UsageMeasurement   `json:"usage_measurements,omitempty"`
	Warnings          []string                   `json:"warnings,omitempty"`
	ImageExtensions   []media.ImageExtension     `json:"image_extensions,omitempty"`
	NativeResponse    *media.ProtocolPayload     `json:"native_response,omitempty"`
	ImageTarget       *media.ImageTargetEvidence `json:"image_target,omitempty"`
}

func (manifest CompletionManifest) Clone() CompletionManifest {
	clone := manifest
	clone.ExternalOutputs = append([]ExternalOutput(nil), manifest.ExternalOutputs...)
	clone.OutputMediaTypes = append([]string(nil), manifest.OutputMediaTypes...)
	clone.UsageMeasurements = append([]media.UsageMeasurement(nil), manifest.UsageMeasurements...)
	clone.TokenUsage = media.CloneTokenUsage(manifest.TokenUsage)
	clone.Warnings = append([]string(nil), manifest.Warnings...)
	clone.ImageExtensions = media.CloneImageExtensions(manifest.ImageExtensions)
	clone.NativeResponse = manifest.NativeResponse.Clone()
	clone.ImageTarget = media.CloneImageTargetEvidence(manifest.ImageTarget)
	return clone
}

// MatchesSource compares a repeated provider completion with its durable
// handoff. An initially unknown image MIME may already have been resolved from
// verified bytes; known but different declarations never match.
func (manifest CompletionManifest) MatchesSource(source CompletionManifest) bool {
	if len(manifest.OutputMediaTypes) != len(source.OutputMediaTypes) {
		return false
	}
	comparable := source.Clone()
	for position, declared := range comparable.OutputMediaTypes {
		if declared == UnresolvedImageMediaType && manifest.OutputMediaTypes[position] != UnresolvedImageMediaType {
			if _, err := CanonicalOutputImageMediaType(manifest.OutputMediaTypes[position]); err != nil {
				return false
			}
			comparable.OutputMediaTypes[position] = manifest.OutputMediaTypes[position]
		}
	}
	decode := func(value CompletionManifest) (any, error) {
		payload, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(payload))
		decoder.UseNumber()
		var document any
		err = decoder.Decode(&document)
		return document, err
	}
	left, leftErr := decode(manifest)
	right, rightErr := decode(comparable)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}

// StagedOutput is the durable hand-off between a transient provider response
// and Artifact publication. The completion handoff reserves deterministic
// staging identities before the Attempt enters COMPLETION_PENDING; each
// output's Object Store bytes and validation evidence are then recorded before
// a later Worker is allowed to publish the Artifact without the provider
// stream or URL.
type StagedOutput struct {
	Position       int              `json:"position"`
	Store          string           `json:"store"`
	ObjectKey      string           `json:"object_key"`
	SizeBytes      int64            `json:"size_bytes"`
	ChecksumSHA256 [32]byte         `json:"checksum_sha256"`
	Metadata       VerifiedMetadata `json:"metadata"`
}

// CompletionHandoffStatus describes the durable bridge between a transient
// provider Completion and the normal Artifact transfer state machine.
type CompletionHandoffStatus string

const (
	CompletionHandoffStaging   CompletionHandoffStatus = "STAGING"
	CompletionHandoffReady     CompletionHandoffStatus = "READY"
	CompletionHandoffCommitted CompletionHandoffStatus = "COMMITTED"
)

func (status CompletionHandoffStatus) Valid() bool {
	switch status {
	case CompletionHandoffStaging, CompletionHandoffReady, CompletionHandoffCommitted:
		return true
	default:
		return false
	}
}

// CompletionHandoffOutput contains only durable identities and validation
// evidence. Evidence is nil while the corresponding staging object is still
// being written; the staging key is always persisted before any provider
// bytes are read.
type CompletionHandoffOutput struct {
	Position         int           `json:"position"`
	ArtifactID       string        `json:"artifact_id"`
	Store            string        `json:"store"`
	StagingObjectKey string        `json:"staging_object_key"`
	Evidence         *StagedOutput `json:"evidence,omitempty"`
}

func (output CompletionHandoffOutput) Validate(kind media.Kind, mediaType string) error {
	if output.Position < 0 || !canonicalULID(output.ArtifactID) || strings.TrimSpace(output.Store) == "" {
		return fmt.Errorf("completion handoff output identity is invalid")
	}
	if err := ValidateObjectKey(output.StagingObjectKey); err != nil {
		return fmt.Errorf("completion handoff staging key: %w", err)
	}
	if output.Evidence == nil {
		return nil
	}
	if err := output.Evidence.Validate(kind); err != nil {
		return fmt.Errorf("completion handoff output evidence: %w", err)
	}
	if output.Evidence.Position != output.Position || output.Evidence.Store != output.Store ||
		output.Evidence.ObjectKey != output.StagingObjectKey || output.Evidence.Metadata.MediaType != mediaType {
		return fmt.Errorf("completion handoff output evidence does not match its descriptor")
	}
	return nil
}

// CompletionHandoff is the durable state needed to resume Artifact transfer
// without the original provider response stream. Artifacts are the source of
// truth for reservation status and final object keys; Outputs hold the
// deterministic staging identities and optional object evidence.
type CompletionHandoff struct {
	Plan      execution.Plan
	Manifest  CompletionManifest
	Outputs   []CompletionHandoffOutput
	Artifacts []Snapshot
	Status    CompletionHandoffStatus
	Version   uint64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (handoff CompletionHandoff) Validate() error {
	if err := handoff.Plan.Validate(); err != nil {
		return err
	}
	if handoff.Plan.Action != execution.PlanTransfer {
		return fmt.Errorf("completion handoff plan must be a Transfer plan")
	}
	if err := handoff.Manifest.Validate(); err != nil {
		return err
	}
	if !handoff.Status.Valid() || handoff.Version < 1 || handoff.CreatedAt.IsZero() || handoff.UpdatedAt.Before(handoff.CreatedAt) {
		return fmt.Errorf("completion handoff status, version, or timestamps are invalid")
	}
	if len(handoff.Outputs) != len(handoff.Manifest.OutputMediaTypes) ||
		len(handoff.Outputs) != len(handoff.Artifacts) {
		return fmt.Errorf("completion handoff output and Artifact counts differ")
	}
	for position, output := range handoff.Outputs {
		if handoff.Manifest.OutputMediaTypes[position] == UnresolvedImageMediaType &&
			(handoff.Plan.Job.Request.Kind != media.KindImage || handoff.Status != CompletionHandoffStaging || output.Evidence != nil) {
			return fmt.Errorf("unresolved output MIME requires an unverified image staging handoff")
		}
		if err := output.Validate(handoff.Plan.Job.Request.Kind, handoff.Manifest.OutputMediaTypes[position]); err != nil {
			return fmt.Errorf("completion handoff output %d: %w", position, err)
		}
		artifact := handoff.Artifacts[position]
		if err := artifact.Validate(); err != nil {
			return fmt.Errorf("completion handoff Artifact %d: %w", position, err)
		}
		if output.Position != position || artifact.Position != position || output.ArtifactID != artifact.ID ||
			artifact.TenantID != handoff.Plan.Job.TenantID || artifact.JobID != handoff.Plan.Job.ID ||
			artifact.AttemptID != handoff.Plan.Attempt.ID || artifact.Store != output.Store ||
			artifact.MediaType != handoff.Manifest.OutputMediaTypes[position] {
			return fmt.Errorf("completion handoff output %d does not match its Artifact reservation", position)
		}
	}
	if handoff.Status == CompletionHandoffReady || handoff.Status == CompletionHandoffCommitted {
		for position, output := range handoff.Outputs {
			if output.Evidence == nil {
				return fmt.Errorf("completion handoff output %d has no evidence in %s state", position, handoff.Status)
			}
		}
	}
	return nil
}

func (handoff CompletionHandoff) Ready() bool {
	if handoff.Status == CompletionHandoffCommitted || handoff.Status == CompletionHandoffReady {
		return true
	}
	if handoff.Status != CompletionHandoffStaging {
		return false
	}
	if len(handoff.Outputs) == 0 {
		return (len(handoff.Manifest.ExternalOutputs) > 0 || handoff.Manifest.NativeResponse.VariableImageOutputs()) && handoff.Manifest.Validate() == nil
	}
	for _, output := range handoff.Outputs {
		if output.Evidence == nil {
			return false
		}
	}
	return true
}

func (handoff CompletionHandoff) BeginResult() (BeginResult, error) {
	if err := handoff.Validate(); err != nil {
		return BeginResult{}, err
	}
	if !handoff.Ready() {
		return BeginResult{}, ErrCompletionHandoffIncomplete
	}
	staged := make([]StagedOutput, len(handoff.Outputs))
	for position, output := range handoff.Outputs {
		if output.Evidence == nil {
			return BeginResult{}, ErrCompletionHandoffIncomplete
		}
		staged[position] = *output.Evidence
	}
	return BeginResult{
		Plan:          handoff.Plan,
		Manifest:      handoff.Manifest.Clone(),
		StagedOutputs: staged,
		Artifacts:     append([]Snapshot(nil), handoff.Artifacts...),
	}, nil
}

func (output StagedOutput) Validate(kind media.Kind) error {
	if output.Position < 0 || strings.TrimSpace(output.Store) == "" {
		return fmt.Errorf("staged output position and store are invalid")
	}
	if err := ValidateObjectKey(output.ObjectKey); err != nil {
		return err
	}
	if output.SizeBytes < 1 || output.ChecksumSHA256 == ([32]byte{}) {
		return fmt.Errorf("staged output requires positive size and checksum")
	}
	if err := output.Metadata.Validate(kind); err != nil {
		return fmt.Errorf("staged output metadata: %w", err)
	}
	if kind == media.KindImage {
		if _, err := CanonicalOutputImageMediaType(output.Metadata.MediaType); err != nil {
			return fmt.Errorf("staged output requires a verified image MIME: %w", err)
		}
	}
	return nil
}

func (output StagedOutput) StoredObject() StoredObject {
	return StoredObject{
		Key:            output.ObjectKey,
		SizeBytes:      output.SizeBytes,
		ChecksumSHA256: output.ChecksumSHA256,
	}
}

func (manifest CompletionManifest) Validate() error {
	if err := manifest.TokenUsage.Validate(); err != nil {
		return fmt.Errorf("Completion manifest token usage: %w", err)
	}
	if err := media.ValidateImageExtensions(manifest.ImageExtensions); err != nil {
		return err
	}
	if err := manifest.validateExternalOutputs(); err != nil {
		return err
	}
	if err := manifest.NativeResponse.Validate(len(manifest.OutputMediaTypes) + len(manifest.ExternalOutputs)); err != nil {
		return fmt.Errorf("native Completion manifest: %w", err)
	}
	if len(manifest.OutputMediaTypes) == 0 && len(manifest.ExternalOutputs) == 0 && !manifest.NativeResponse.VariableImageOutputs() {
		return fmt.Errorf("Completion manifest requires output media types")
	}
	for position, mediaType := range manifest.OutputMediaTypes {
		if mediaType == "" {
			return fmt.Errorf("Completion manifest output %d requires a media type", position)
		}
	}
	for index, measurement := range manifest.UsageMeasurements {
		if err := measurement.Validate(); err != nil {
			return fmt.Errorf("Completion manifest usage measurement %d: %w", index, err)
		}
	}
	return nil
}

type Reservation struct {
	ArtifactID string
	Position   int
	Store      string
	ObjectKey  string
	MediaType  string
	EventID    string
}

func (reservation Reservation) Validate() error {
	if !canonicalULID(reservation.ArtifactID) || !canonicalULID(reservation.EventID) {
		return fmt.Errorf("Artifact reservation identities must be canonical ULIDs")
	}
	if reservation.Position < 0 || reservation.Store == "" || reservation.MediaType == "" {
		return fmt.Errorf("Artifact reservation fields are invalid")
	}
	return ValidateObjectKey(reservation.ObjectKey)
}

// BeginHandoffRequest creates the durable completion association before any
// provider output stream is consumed. Artifact reservations are created in
// the same PostgreSQL transaction as the Attempt/Job state transition.
type BeginHandoffRequest struct {
	Plan              execution.Plan
	Manifest          CompletionManifest
	Reservations      []Reservation
	JobEventID        string
	AttemptEventID    string
	OutboxID          string
	Now               time.Time
	RecoveryNotBefore time.Time
}

func (request BeginHandoffRequest) Validate() error {
	if err := request.Plan.Validate(); err != nil {
		return err
	}
	if request.Plan.Action != execution.PlanSubmit && request.Plan.Action != execution.PlanPoll &&
		request.Plan.Action != execution.PlanReconcile && request.Plan.Action != execution.PlanTransfer {
		return fmt.Errorf("execution plan action %s cannot begin an Artifact completion handoff", request.Plan.Action)
	}
	if err := request.Manifest.Validate(); err != nil {
		return err
	}
	if len(request.Reservations) != len(request.Manifest.OutputMediaTypes) {
		return fmt.Errorf("Artifact reservation count must match Completion output count")
	}
	for position, reservation := range request.Reservations {
		if err := reservation.Validate(); err != nil {
			return fmt.Errorf("Artifact reservation %d: %w", position, err)
		}
		if reservation.Position != position || reservation.MediaType != request.Manifest.OutputMediaTypes[position] {
			return fmt.Errorf("Artifact reservation %d does not match Completion manifest", position)
		}
	}
	for name, value := range map[string]string{
		"Job event ID":     request.JobEventID,
		"Attempt event ID": request.AttemptEventID,
		"Outbox ID":        request.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if request.Now.IsZero() || request.RecoveryNotBefore.IsZero() || request.RecoveryNotBefore.Before(request.Now) {
		return fmt.Errorf("Artifact completion handoff time and valid recovery boundary are required")
	}
	return nil
}

type RecordCompletionHandoffOutputRequest struct {
	Plan            execution.Plan
	Position        int
	Evidence        StagedOutput
	ExpectedVersion uint64
	Now             time.Time
}

func (request RecordCompletionHandoffOutputRequest) Validate() error {
	if err := request.Plan.Validate(); err != nil {
		return err
	}
	if request.Plan.Action != execution.PlanTransfer {
		return fmt.Errorf("completion handoff output recording requires a Transfer plan")
	}
	if request.Position < 0 || request.ExpectedVersion < 1 || request.Now.IsZero() {
		return fmt.Errorf("completion handoff output position, version, and time are required")
	}
	if err := request.Evidence.Validate(request.Plan.Job.Request.Kind); err != nil {
		return fmt.Errorf("completion handoff output evidence: %w", err)
	}
	return nil
}

// CompletionStagingObjectKey is deliberately deterministic. It lets a
// restarted Worker find an object that was written immediately before a
// process crash even if the evidence update had not committed yet.
func CompletionStagingObjectKey(plan execution.Plan, position int) (string, error) {
	if err := plan.Validate(); err != nil {
		return "", err
	}
	if position < 0 {
		return "", fmt.Errorf("completion staging output position must be nonnegative")
	}
	key := fmt.Sprintf(
		"staging/provider-completions/tenants/%s/jobs/%s/attempts/%s/outputs/%04d",
		plan.Job.TenantID,
		plan.Job.ID,
		plan.Attempt.ID,
		position,
	)
	if err := ValidateObjectKey(key); err != nil {
		return "", err
	}
	return key, nil
}

type BeginResult struct {
	Plan          execution.Plan
	Manifest      CompletionManifest
	StagedOutputs []StagedOutput
	Artifacts     []Snapshot
}

func (result BeginResult) Validate() error {
	if err := result.Plan.Validate(); err != nil {
		return err
	}
	if result.Plan.Action != execution.PlanTransfer {
		return fmt.Errorf("begun Completion must produce a Transfer plan")
	}
	if err := result.Manifest.Validate(); err != nil {
		return err
	}
	if len(result.StagedOutputs) != len(result.Artifacts) {
		return fmt.Errorf("begun Completion requires matching staged outputs and reserved Artifacts")
	}
	if len(result.Manifest.OutputMediaTypes) != len(result.Artifacts) {
		return fmt.Errorf("begun Completion manifest and Artifact counts differ")
	}
	for position, artifact := range result.Artifacts {
		if err := artifact.Validate(); err != nil {
			return fmt.Errorf("reserved Artifact %d: %w", position, err)
		}
		if artifact.Position != position || artifact.TenantID != result.Plan.Job.TenantID ||
			artifact.JobID != result.Plan.Job.ID || artifact.AttemptID != result.Plan.Attempt.ID {
			return fmt.Errorf("reserved Artifact %d does not belong to the Completion plan", position)
		}
		if err := result.StagedOutputs[position].Validate(result.Plan.Job.Request.Kind); err != nil {
			return fmt.Errorf("staged output %d: %w", position, err)
		}
		if result.StagedOutputs[position].Position != position ||
			result.StagedOutputs[position].Store != artifact.Store ||
			result.StagedOutputs[position].Metadata.MediaType != artifact.MediaType ||
			result.Manifest.OutputMediaTypes[position] != artifact.MediaType {
			return fmt.Errorf("staged output %d does not match its reserved Artifact", position)
		}
	}
	return nil
}

type TransitionRequest struct {
	Artifact Snapshot
	EventID  string
	Now      time.Time
}

func (request TransitionRequest) Validate() error {
	if err := request.Artifact.Validate(); err != nil {
		return err
	}
	if !canonicalULID(request.EventID) || request.Now.IsZero() {
		return fmt.Errorf("Artifact transition identity and time are required")
	}
	return nil
}

type MarkVerifyingRequest struct {
	TransitionRequest
	Stored StoredObject
}

type MarkAvailableRequest struct {
	TransitionRequest
	Metadata VerifiedMetadata
	// ExpiresAt is the durable output retention deadline. A zero value means
	// the generated output is retained indefinitely. The expiry is decided by
	// the platform retention policy when the bytes have been verified, rather
	// than when the completion was first reserved.
	ExpiresAt time.Time
}

func (request MarkAvailableRequest) Validate() error {
	if err := request.TransitionRequest.Validate(); err != nil {
		return err
	}
	if request.ExpiresAt.IsZero() {
		return nil
	}
	if !request.ExpiresAt.After(request.Now) {
		return fmt.Errorf("Artifact expiry must be after the transition time")
	}
	return nil
}

func imageCompletionPolicyForPlan(plan execution.Plan) media.ImageCompletionPolicy {
	if plan.Attempt == nil {
		return media.ImageCompletionPolicy{}
	}
	mediaPolicy := plan.Attempt.Route.ProcessingPolicy.Media
	return media.ImageCompletionPolicy{
		OutputMIME:  mediaPolicy.OutputMIME(),
		RelaxCount:  mediaPolicy.CountMode == "NATIVE" || mediaPolicy.LocalImageTotal > 0,
		RelaxFormat: mediaPolicy.OutputFormatMode == "NATIVE",
	}
}

type MarkFailedRequest struct {
	TransitionRequest
	Code    string
	Message string
}

type CommitRequest struct {
	Plan           execution.Plan
	Artifacts      []Snapshot
	Result         media.Result
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	Now            time.Time
}

func (request CommitRequest) Validate() error {
	if target := request.Result.ImageTarget; target != nil && !target.MatchesRoute(request.Plan.Attempt.Route.Protocol, request.Plan.Attempt.Route.AdapterRevision, request.Plan.Attempt.Route.TemplateRevision, request.Plan.Job.Request.ImageCodecRevision) {
		return fmt.Errorf("image target evidence does not match the frozen route")
	}
	effective, err := request.Plan.EffectiveRequest()
	if err != nil {
		return err
	}
	if err := effective.ValidateProcessedImageCompletionWithPolicy(request.Result, request.Plan.Attempt.Route.Protocol, imageCompletionPolicyForPlan(request.Plan)); err != nil {
		return fmt.Errorf("image result contract: %w", err)
	}
	if err := request.Plan.Validate(); err != nil {
		return err
	}
	if request.Plan.Action != execution.PlanTransfer {
		return fmt.Errorf("Artifact Completion commit requires a Transfer plan")
	}
	if err := request.Result.NativeResponse.Validate(len(request.Result.Artifacts)); err != nil {
		return fmt.Errorf("native Artifact Completion result: %w", err)
	}
	managed := make([]media.ArtifactResult, 0, len(request.Result.Artifacts))
	for _, a := range request.Result.Artifacts {
		if a.External {
			if !request.Plan.AllowsDirectImageOutput() || !canonicalULID(a.ArtifactID) || a.SizeBytes != 0 || a.Height != 0 || a.Width != 0 {
				return fmt.Errorf("invalid external image result")
			}
		} else {
			managed = append(managed, a)
		}
	}
	if len(request.Result.Artifacts) == 0 && !request.Result.NativeResponse.VariableImageOutputs() || len(request.Artifacts) != len(managed) {
		return fmt.Errorf("Artifact Completion result count is invalid")
	}
	for position, snapshot := range request.Artifacts {
		if err := snapshot.Validate(); err != nil {
			return fmt.Errorf("completed Artifact %d: %w", position, err)
		}
		if snapshot.Status != ContentAvailable || snapshot.Position != position ||
			managed[position].ArtifactID != snapshot.ID {
			return fmt.Errorf("completed Artifact %d is not available in result order", position)
		}
	}
	for name, value := range map[string]string{
		"Job event ID":     request.JobEventID,
		"Attempt event ID": request.AttemptEventID,
		"Outbox ID":        request.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if request.Now.IsZero() {
		return fmt.Errorf("Artifact Completion commit time is required")
	}
	return nil
}

type Repository interface {
	CompletionHandoffRepository
	StartTransfer(context.Context, TransitionRequest) (Snapshot, error)
	MarkVerifying(context.Context, MarkVerifyingRequest) (Snapshot, error)
	MarkAvailable(context.Context, MarkAvailableRequest) (Snapshot, error)
	MarkFailed(context.Context, MarkFailedRequest) (Snapshot, error)
	CommitCompletion(context.Context, CommitRequest) (execution.CompletionProcessingResult, error)
}

// CompletionHandoffRepository is required so provider output is durably
// associated with the Attempt before a transient provider stream is consumed.
type CompletionHandoffRepository interface {
	BeginCompletionHandoff(context.Context, BeginHandoffRequest) (CompletionHandoff, error)
	RecordCompletionHandoffOutput(context.Context, RecordCompletionHandoffOutputRequest) (CompletionHandoff, error)
	LoadCompletionHandoff(context.Context, execution.Plan) (CompletionHandoff, error)
}

func canonicalULID(value string) bool {
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}
