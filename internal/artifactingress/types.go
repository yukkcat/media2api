package artifactingress

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

var (
	ErrNotFound      = errors.New("Artifact Ingress Session was not found")
	ErrExpired       = errors.New("Artifact Ingress Session expired")
	ErrStateConflict = errors.New("Artifact Ingress Session changed concurrently")
)

type Encoding string

const (
	EncodingRaw    Encoding = "RAW"
	EncodingBase64 Encoding = "BASE64"
)

func (encoding Encoding) Valid() bool {
	return encoding == EncodingRaw || encoding == EncodingBase64
}

type Status string

const (
	StatusOpen      Status = "OPEN"
	StatusReceiving Status = "RECEIVING"
	StatusVerifying Status = "VERIFYING"
	StatusCompleted Status = "COMPLETED"
	StatusFailed    Status = "FAILED"
	StatusExpired   Status = "EXPIRED"
)

func (status Status) Valid() bool {
	switch status {
	case StatusOpen, StatusReceiving, StatusVerifying, StatusCompleted, StatusFailed, StatusExpired:
		return true
	default:
		return false
	}
}

type Session struct {
	ID                 string
	TenantID           string
	ClientKeyID        string
	ArtifactID         string
	IdempotencyScope   string
	IdempotencyKey     string
	Fingerprint        [sha256.Size]byte
	FingerprintVersion string
	Status             Status
	Encoding           Encoding
	MediaKind          media.Kind
	DeclaredMediaType  string
	Store              string
	StagingObjectKey   string
	ObjectKey          string
	MaxBytes           int64
	ArtifactStatus     artifact.ContentStatus
	Version            uint64
	ArtifactVersion    uint64
	SizeBytes          int64
	ChecksumSHA256     [sha256.Size]byte
	MediaType          string
	Width              int
	Height             int
	DurationMillis     int64
	ErrorCode          string
	ExpiresAt          time.Time
	ArtifactExpiresAt  time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
	CompletedAt        time.Time
}

func (session Session) Validate() error {
	for name, value := range map[string]string{
		"Session ID": session.ID, "Tenant ID": session.TenantID, "Client Key ID": session.ClientKeyID,
		"Artifact ID": session.ArtifactID, "idempotency scope": session.IdempotencyScope,
		"idempotency key": session.IdempotencyKey, "fingerprint version": session.FingerprintVersion,
	} {
		if value == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	if session.Fingerprint == ([sha256.Size]byte{}) || !session.Status.Valid() || !session.Encoding.Valid() ||
		!session.MediaKind.Valid() || session.DeclaredMediaType == "" || session.Store == "" || session.MaxBytes < 1 ||
		session.Version < 1 || session.ArtifactVersion < 1 {
		return fmt.Errorf("Artifact Ingress Session scalar values are invalid")
	}
	if err := artifact.ValidateObjectKey(session.StagingObjectKey); err != nil {
		return fmt.Errorf("staging object key: %w", err)
	}
	if err := artifact.ValidateObjectKey(session.ObjectKey); err != nil {
		return fmt.Errorf("Artifact object key: %w", err)
	}
	if session.StagingObjectKey == session.ObjectKey {
		return fmt.Errorf("staging and Artifact object keys must differ")
	}
	if session.ExpiresAt.IsZero() || !session.ExpiresAt.After(session.CreatedAt) ||
		session.ArtifactExpiresAt.IsZero() || !session.ArtifactExpiresAt.After(session.CreatedAt) ||
		session.UpdatedAt.Before(session.CreatedAt) {
		return fmt.Errorf("Artifact Ingress Session timestamps are invalid")
	}
	switch session.Status {
	case StatusOpen:
		if session.ArtifactStatus != artifact.ContentReserved {
			return fmt.Errorf("open Ingress Session requires a reserved Artifact")
		}
	case StatusReceiving:
		if session.ArtifactStatus != artifact.ContentTransferring {
			return fmt.Errorf("receiving Ingress Session requires a transferring Artifact")
		}
	case StatusVerifying:
		if session.ArtifactStatus != artifact.ContentVerifying || session.SizeBytes < 1 || session.ChecksumSHA256 == ([sha256.Size]byte{}) {
			return fmt.Errorf("verifying Ingress Session requires stored Artifact evidence")
		}
	case StatusCompleted:
		if session.ArtifactStatus != artifact.ContentAvailable || session.SizeBytes < 1 ||
			session.ChecksumSHA256 == ([sha256.Size]byte{}) || session.MediaType == "" ||
			(strings.HasPrefix(session.MediaType, "image/") && (session.Width < 1 || session.Height < 1)) || session.CompletedAt.IsZero() {
			return fmt.Errorf("completed Ingress Session requires an available Artifact")
		}
	case StatusFailed, StatusExpired:
		if session.ArtifactStatus != artifact.ContentFailed || session.ErrorCode == "" {
			return fmt.Errorf("terminal Ingress Session requires a failed Artifact and error code")
		}
	}
	return nil
}

func (session Session) Expired(now time.Time) bool {
	if now.IsZero() || session.ExpiresAt.IsZero() {
		return false
	}
	switch session.Status {
	case StatusOpen, StatusReceiving, StatusVerifying:
		return !now.Before(session.ExpiresAt)
	default:
		return false
	}
}

type CreateCommand struct {
	IdempotencyScope string
	IdempotencyKey   string
	Encoding         Encoding
	MediaKind        media.Kind
	MediaType        string
	AllowMultimodal  bool
}

type CreateResult struct {
	Session  Session
	Replayed bool
}

type UploadCommand struct {
	SessionID string
	Body      io.Reader
}

type Manager interface {
	CreateSession(context.Context, intake.AuthenticatedClient, CreateCommand) (CreateResult, error)
	GetSession(context.Context, intake.AuthenticatedClient, string) (Session, error)
	Upload(context.Context, intake.AuthenticatedClient, UploadCommand) (Session, error)
}

type CreateRequest struct {
	Session Session
	EventID string
	Now     time.Time
}

type TransitionRequest struct {
	Session Session
	EventID string
	Now     time.Time
}

type MarkVerifyingRequest struct {
	TransitionRequest
	Stored artifact.StoredObject
}

type MarkAvailableRequest struct {
	TransitionRequest
	Metadata artifact.VerifiedMetadata
}

type MarkFailedRequest struct {
	TransitionRequest
	Code string
}

// MarkExpiredRequest durably closes an active transfer whose deadline has
// passed. Expiration is a state transition, not merely a read-time decision,
// so every replica observes the same terminal outcome after a restart.
type MarkExpiredRequest struct {
	TransitionRequest
}

type Repository interface {
	CreateSession(context.Context, CreateRequest) (CreateResult, error)
	GetSession(context.Context, intake.AuthenticatedClient, string) (Session, error)
	BeginTransfer(context.Context, intake.AuthenticatedClient, string, string, time.Time) (Session, error)
	MarkVerifying(context.Context, MarkVerifyingRequest) (Session, error)
	MarkAvailable(context.Context, MarkAvailableRequest) (Session, error)
	MarkFailed(context.Context, MarkFailedRequest) (Session, error)
	MarkExpired(context.Context, MarkExpiredRequest) (Session, error)
}

type FaultKind string

const (
	FaultBadRequest    FaultKind = "BAD_REQUEST"
	FaultNotFound      FaultKind = "NOT_FOUND"
	FaultConflict      FaultKind = "CONFLICT"
	FaultTooLarge      FaultKind = "TOO_LARGE"
	FaultUnprocessable FaultKind = "UNPROCESSABLE"
	FaultExpired       FaultKind = "EXPIRED"
	FaultUnavailable   FaultKind = "UNAVAILABLE"
)

type Fault struct {
	Kind    FaultKind
	Code    string
	Message string
	Param   string
	Cause   error
}

func (fault *Fault) Error() string {
	if fault == nil {
		return "<nil>"
	}
	return fault.Message
}

func (fault *Fault) Unwrap() error {
	if fault == nil {
		return nil
	}
	return fault.Cause
}

func FaultFrom(err error) (*Fault, bool) {
	var fault *Fault
	ok := errors.As(err, &fault)
	return fault, ok
}
