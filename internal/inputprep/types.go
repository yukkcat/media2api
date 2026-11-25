// Package inputprep turns request-local remote media descriptors into durable
// Input Artifacts.  It is deliberately independent from provider execution:
// no provider adapter is called while a preparation is in progress.
package inputprep

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
)

var (
	// ErrMoreWork means the current preparation was completed but another
	// preparation for the same Job remains.  The Worker should delay the
	// current Work Item so another reservation can process the next slot.
	ErrMoreWork = errors.New("more Input Artifact preparations remain")
	// ErrStateConflict is returned when a durable preparation or Artifact was
	// changed by another Worker.  It is retryable; the caller must not ACK the
	// Work Item based on this error.
	ErrStateConflict = errors.New("Input Artifact preparation state changed concurrently")
)

type Status string

const (
	StatusPending   Status = "PENDING"
	StatusFetching  Status = "FETCHING"
	StatusCompleted Status = "COMPLETED"
	StatusRetryWait Status = "RETRY_WAIT"
	StatusFailed    Status = "FAILED"
	StatusCanceled  Status = "CANCELED"
)

func (status Status) Valid() bool {
	switch status {
	case StatusPending, StatusFetching, StatusCompleted, StatusRetryWait, StatusFailed, StatusCanceled:
		return true
	default:
		return false
	}
}

// Preparation is the scoped durable row plus the Artifact evidence needed by
// the preparation state machine. IDs are database-format ULIDs (without the
// public prefixes used by HTTP responses).
type Preparation struct {
	TenantID          string
	JobID             string
	ArtifactID        string
	Role              string
	Position          int
	SourceURL         string
	DeclaredMediaType string
	Status            Status
	AttemptCount      int
	NextAttemptAt     time.Time
	LeaseOwner        string
	LeaseExpiresAt    time.Time
	Version           uint64
	Store             string
	ObjectKey         string
	ArtifactStatus    artifact.ContentStatus
	ArtifactVersion   uint64
	ArtifactExpiresAt time.Time
	SizeBytes         int64
	ChecksumSHA256    [sha256.Size]byte
	MediaType         string
	Width             int
	Height            int
	DurationMillis    int64
	LastErrorCode     string
	LastErrorMessage  string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	CompletedAt       time.Time
}

func (preparation Preparation) Validate() error {
	for name, value := range map[string]string{
		"Tenant ID":   preparation.TenantID,
		"Job ID":      preparation.JobID,
		"Artifact ID": preparation.ArtifactID,
	} {
		if parsed, err := ulid.ParseStrict(value); err != nil || parsed.String() != value {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if preparation.Role != "INPUT" && preparation.Role != "MASK" {
		return fmt.Errorf("Input preparation role %q is invalid", preparation.Role)
	}
	if preparation.Position < 0 || (preparation.Role == "MASK" && preparation.Position != 0) {
		return fmt.Errorf("Input preparation position is invalid")
	}
	if strings.TrimSpace(preparation.SourceURL) == "" || len(preparation.SourceURL) > 8192 ||
		strings.TrimSpace(preparation.SourceURL) != preparation.SourceURL {
		return fmt.Errorf("Input preparation source URL is invalid")
	}
	if err := validateHTTPSURL(preparation.SourceURL); err != nil {
		return err
	}
	if preparation.DeclaredMediaType != "" {
		if _, err := artifact.CanonicalImageMediaType(preparation.DeclaredMediaType); err != nil {
			return fmt.Errorf("Input preparation declared media type: %w", err)
		}
	}
	if !preparation.Status.Valid() || preparation.Version < 1 || preparation.ArtifactVersion < 1 {
		return fmt.Errorf("Input preparation state or version is invalid")
	}
	if preparation.Store == "" {
		return fmt.Errorf("Input preparation Object Store is required")
	}
	if err := artifact.ValidateObjectKey(preparation.ObjectKey); err != nil {
		return fmt.Errorf("Input preparation Object Key: %w", err)
	}
	if !preparation.ArtifactStatus.Valid() {
		return fmt.Errorf("Input preparation Artifact status %q is invalid", preparation.ArtifactStatus)
	}
	if preparation.CreatedAt.IsZero() || preparation.UpdatedAt.Before(preparation.CreatedAt) {
		return fmt.Errorf("Input preparation timestamps are invalid")
	}
	if preparation.Status == StatusFetching && preparation.LeaseOwner == "" {
		return fmt.Errorf("fetching Input preparation requires a lease owner")
	}
	if preparation.LeaseOwner == "" && !preparation.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("Input preparation lease owner and expiry must be paired")
	}
	if preparation.LeaseOwner != "" && preparation.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("Input preparation lease expiry is required")
	}
	if preparation.SizeBytes < 0 || preparation.Width < 0 || preparation.Height < 0 || preparation.DurationMillis < 0 {
		return fmt.Errorf("Input preparation media metadata cannot be negative")
	}
	return nil
}

type ClaimRequest struct {
	TenantID       string
	JobID          string
	LeaseOwner     string
	LeaseExpiresAt time.Time
	Now            time.Time
}

func (request ClaimRequest) Validate() error {
	for name, value := range map[string]string{"Tenant ID": request.TenantID, "Job ID": request.JobID} {
		parsed, err := ulid.ParseStrict(value)
		if err != nil || parsed.String() != value {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if request.LeaseOwner == "" || len(request.LeaseOwner) > 128 || strings.TrimSpace(request.LeaseOwner) != request.LeaseOwner {
		return fmt.Errorf("Input preparation lease owner is invalid")
	}
	if request.Now.IsZero() || request.LeaseExpiresAt.IsZero() || !request.LeaseExpiresAt.After(request.Now) {
		return fmt.Errorf("Input preparation lease times are invalid")
	}
	return nil
}

func validateHTTPSURL(raw string) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || parsed == nil || !strings.EqualFold(parsed.Scheme, "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return fmt.Errorf("Input preparation source URL must be an HTTPS URL without credentials or fragments")
	}
	return nil
}

type TransitionRequest struct {
	Preparation Preparation
	EventID     string
	Now         time.Time
}

func (request TransitionRequest) Validate() error {
	if err := request.Preparation.Validate(); err != nil {
		return err
	}
	if parsed, err := ulid.ParseStrict(request.EventID); err != nil || parsed.String() != request.EventID {
		return fmt.Errorf("Input preparation event ID must be a canonical ULID")
	}
	if request.Now.IsZero() {
		return fmt.Errorf("Input preparation transition time is required")
	}
	return nil
}

type MarkVerifyingRequest struct {
	TransitionRequest
	Stored artifact.StoredObject
}

type MarkAvailableRequest struct {
	TransitionRequest
	Metadata artifact.VerifiedMetadata
}

type RetryRequest struct {
	Preparation   Preparation
	EventID       string
	Code          string
	Message       string
	NextAttemptAt time.Time
	Now           time.Time
}

func (request RetryRequest) Validate() error {
	if err := request.Preparation.Validate(); err != nil {
		return err
	}
	if request.Preparation.Status != StatusFetching {
		return fmt.Errorf("Input preparation retry requires FETCHING state")
	}
	if parsed, err := ulid.ParseStrict(request.EventID); err != nil || parsed.String() != request.EventID {
		return fmt.Errorf("Input preparation retry event ID must be a canonical ULID")
	}
	if strings.TrimSpace(request.Code) == "" || request.Code != strings.TrimSpace(request.Code) || len(request.Code) > 128 {
		return fmt.Errorf("Input preparation retry code is invalid")
	}
	if request.Message == "" || len(request.Message) > 512 {
		return fmt.Errorf("Input preparation retry message is invalid")
	}
	if request.Now.IsZero() || request.NextAttemptAt.IsZero() || request.NextAttemptAt.Before(request.Now) {
		return fmt.Errorf("Input preparation retry times are invalid")
	}
	return nil
}

type FailureRequest struct {
	Preparation Preparation
	EventID     string
	Code        string
	Message     string
	Now         time.Time
}

func (request FailureRequest) Validate() error {
	if err := request.Preparation.Validate(); err != nil {
		return err
	}
	if request.Preparation.Status != StatusFetching {
		return fmt.Errorf("Input preparation failure requires FETCHING state")
	}
	for name, value := range map[string]string{
		"event": request.EventID,
	} {
		if parsed, err := ulid.ParseStrict(value); err != nil || parsed.String() != value {
			return fmt.Errorf("Input preparation failure %s ID must be a canonical ULID", name)
		}
	}
	if strings.TrimSpace(request.Code) == "" || request.Code != strings.TrimSpace(request.Code) || len(request.Code) > 128 {
		return fmt.Errorf("Input preparation failure code is invalid")
	}
	if request.Message == "" || len(request.Message) > 512 || strings.ContainsAny(request.Message, "\r\n") {
		return fmt.Errorf("Input preparation failure message is invalid")
	}
	if request.Now.IsZero() {
		return fmt.Errorf("Input preparation failure time is required")
	}
	return nil
}

type CompletionRequest struct {
	Preparation Preparation
	EventID     string
	OutboxID    string
	Now         time.Time
}

func (request CompletionRequest) Validate() error {
	if err := request.Preparation.Validate(); err != nil {
		return err
	}
	if request.Preparation.Status != StatusFetching || request.Preparation.ArtifactStatus != artifact.ContentAvailable {
		return fmt.Errorf("Input preparation completion requires an available FETCHING row")
	}
	if parsed, err := ulid.ParseStrict(request.EventID); err != nil || parsed.String() != request.EventID {
		return fmt.Errorf("Input preparation completion event ID must be a canonical ULID")
	}
	if parsed, err := ulid.ParseStrict(request.OutboxID); err != nil || parsed.String() != request.OutboxID {
		return fmt.Errorf("Input preparation completion Outbox ID must be a canonical ULID")
	}
	if request.Now.IsZero() {
		return fmt.Errorf("Input preparation completion time is required")
	}
	return nil
}

type CompletionState struct {
	MorePending bool
	JobQueued   bool
	JobVersion  uint64
}

// Repository is the durable state machine seam. Implementations must scope
// every operation by TenantID + JobID + ArtifactID and use compare-and-swap
// versions. Complete must atomically transition the Job and insert EXECUTE
// Outbox when the final preparation finishes.
type Repository interface {
	ClaimForJob(context.Context, ClaimRequest) (Preparation, bool, error)
	StartTransfer(context.Context, TransitionRequest) (Preparation, error)
	MarkVerifying(context.Context, MarkVerifyingRequest) (Preparation, error)
	MarkAvailable(context.Context, MarkAvailableRequest) (Preparation, error)
	MarkRetry(context.Context, RetryRequest) error
	MarkFailed(context.Context, FailureRequest) error
	Complete(context.Context, CompletionRequest) (CompletionState, error)
}

// Fetcher is intentionally tiny so tests and alternate network stacks can be
// injected without changing the state machine.
type Fetcher interface {
	Open(context.Context, string) (artifactfetch.Result, error)
}
