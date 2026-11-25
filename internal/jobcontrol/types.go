package jobcontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

var (
	ErrNotFound                 = errors.New("Job was not found")
	ErrProjectionTooLarge       = errors.New("Artifact projection exceeds the byte limit")
	ErrProjectionUnavailable    = errors.New("Artifact projection is temporarily unavailable")
	ErrURLProjectionUnavailable = errors.New("signed Artifact URL projection is unavailable")
)

type Projection string

const (
	ProjectionMetadata Projection = "metadata"
	ProjectionBase64   Projection = "base64"
	ProjectionURL      Projection = "url"
)

func (projection Projection) Valid() bool {
	switch projection {
	case ProjectionMetadata, ProjectionBase64, ProjectionURL:
		return true
	default:
		return false
	}
}

// PublicError is deliberately independent from provider response bodies.
// Repository implementations return only a closed failure class and the
// Module maps it to stable client-safe text.
type PublicError struct {
	Status            int
	Code              string
	Message           string
	Type              string
	Param             string
	Retryable         bool
	RetryAfterSeconds int
}

type FailureEvidence struct {
	PublicStatus      int
	PublicMessage     string
	Class             string
	Code              string
	Param             string
	Message           string
	Retryable         bool
	RetryAfterSeconds int
}

type Artifact struct {
	// External marks an image delivered only to the live request, without a platform object.
	External        bool
	transientBase64 string
	ID              string
	TenantID        string
	JobID           string
	Kind            string
	ContentStatus   string
	RetentionStatus string
	Store           string
	ObjectKey       string
	MediaType       string
	SizeBytes       int64
	ChecksumSHA256  [32]byte
	Width           int
	Height          int
	DurationMillis  int64
	Bytes           []byte
	URL             string
	URLExpiresAt    time.Time
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

// ArtifactProjectionResult owns any process-wide resources reserved while
// materializing a projection. Call Release after the response has been fully
// written. Release is safe to call more than once.
type ArtifactProjectionResult struct {
	Artifacts []Artifact
	release   func()
}

func NewArtifactProjectionResult(artifacts []Artifact, release func()) ArtifactProjectionResult {
	if release != nil {
		release = sync.OnceFunc(release)
	}
	return ArtifactProjectionResult{
		Artifacts: artifacts,
		release:   release,
	}
}

func (result ArtifactProjectionResult) Release() {
	if result.release != nil {
		result.release()
	}
}

type Job struct {
	Snapshot    intake.JobSnapshot
	MediaPolicy channelpolicy.Media
	Result      *media.Result
	Failure     *FailureEvidence
	Error       *PublicError
	Artifacts   []Artifact
}

// ImageProjection uses the delivery policy frozen with the selected channel.
// Only use it where the downstream response can represent both URL and Base64.
func (value Job) ImageProjection(fallback Projection) Projection {
	switch value.MediaPolicy.Delivery {
	case "FORCE_URL":
		return ProjectionURL
	case "FORCE_BASE64":
		return ProjectionBase64
	default:
		return fallback
	}
}

type CancelRequest struct {
	Client         intake.AuthenticatedClient
	ClientProtocol intake.ClientProtocolIdentity
	JobID          string
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	Now            time.Time
}

func (request CancelRequest) Validate() error {
	if err := request.Client.Validate(); err != nil {
		return err
	}
	if err := request.ClientProtocol.Validate(); err != nil {
		return fmt.Errorf("Client Protocol identity: %w", err)
	}
	if request.JobID == "" {
		return fmt.Errorf("Job ID is required")
	}
	for name, value := range map[string]string{
		"Job event ID":     request.JobEventID,
		"Attempt event ID": request.AttemptEventID,
		"Outbox ID":        request.OutboxID,
	} {
		if value == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	if request.Now.IsZero() {
		return fmt.Errorf("cancellation time is required")
	}
	return nil
}

type Repository interface {
	GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (Job, error)
	ListArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) ([]Artifact, error)
	ListProjectedArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, Projection) ([]Artifact, Projection, error)
	Cancel(context.Context, CancelRequest) error
}

type ObjectReader interface {
	Open(context.Context, string) (io.ReadCloser, error)
}

type Controller interface {
	GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (Job, error)
	ListArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, Projection) (ArtifactProjectionResult, error)
	CancelJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (Job, error)
}
