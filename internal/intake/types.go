package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
)

type AuthenticatedClient struct {
	ProtocolMode     string
	AllowedProtocols []string
	TenantID         string
	ClientKeyID      string
}

func (c AuthenticatedClient) Validate() error {
	if _, _, err := NormalizeProtocolPolicy(c.ProtocolMode, c.AllowedProtocols); err != nil {
		return err
	}
	if c.TenantID == "" {
		return fmt.Errorf("Tenant ID is required")
	}
	if c.ClientKeyID == "" {
		return fmt.Errorf("Client Key ID is required")
	}
	return nil
}

type Delivery string

const (
	DeliveryArtifact Delivery = "artifact"
	DeliveryURL      Delivery = "url"
	DeliveryBase64   Delivery = "base64"
	DeliveryAuto     Delivery = "auto"
)

func (d Delivery) Valid() bool {
	switch d {
	case DeliveryArtifact, DeliveryURL, DeliveryBase64, DeliveryAuto:
		return true
	default:
		return false
	}
}

type Webhook struct {
	URL       string
	SecretRef string
}

type CreateCommand struct {
	// BeforeAcceptance registers request-local delivery after IDs are allocated
	// and before the durable Job can be picked up by a worker.
	BeforeAcceptance func(context.Context, string, string) error `json:"-"`
	// SubmissionID is unique to one inbound request and only associates its
	// input Artifact preparation. It never controls Job admission or reuse.
	SubmissionID     string
	ClientProtocol   ClientProtocolIdentity
	CanonicalRequest media.Request
	// InputPreparations are URL-backed input slots. They are accepted only by
	// an explicitly enabled protocol adapter; Intake turns each placeholder
	// into a durable Artifact ID before the Job is persisted.
	InputPreparations []InputPreparationRequest
	Delivery          Delivery
	Webhook           *Webhook
	Metadata          map[string]string
}

const (
	InputPreparationRoleInput = "INPUT"
	InputPreparationRoleMask  = "MASK"
)

// InputPreparationRequest describes an input that must be fetched by a
// Worker. PlaceholderArtifactID is request-local and is replaced before the
// canonical Job is committed; SourceURL is never sent to a Provider adapter.
type InputPreparationRequest struct {
	PlaceholderArtifactID string
	SourceURL             string
	DeclaredMediaType     string
	Role                  string
	Position              int
}

func (request InputPreparationRequest) Validate() error {
	if strings.TrimSpace(request.PlaceholderArtifactID) == "" {
		return fmt.Errorf("Input preparation placeholder Artifact ID is required")
	}
	if strings.TrimSpace(request.SourceURL) == "" || len(request.SourceURL) > 8192 || strings.TrimSpace(request.SourceURL) != request.SourceURL {
		return fmt.Errorf("Input preparation URL is invalid")
	}
	parsed, err := url.ParseRequestURI(request.SourceURL)
	if err != nil || parsed == nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return fmt.Errorf("Input preparation URL must be an HTTPS URL without credentials or fragments")
	}
	if request.Role != InputPreparationRoleInput && request.Role != InputPreparationRoleMask {
		return fmt.Errorf("Input preparation role %q is invalid", request.Role)
	}
	if request.Position < 0 || request.Role == InputPreparationRoleMask && request.Position != 0 {
		return fmt.Errorf("Input preparation position is invalid")
	}
	if mediaType := strings.TrimSpace(request.DeclaredMediaType); mediaType != "" {
		canonical, _, mediaErr := mime.ParseMediaType(mediaType)
		if mediaErr != nil || !strings.HasPrefix(strings.ToLower(canonical), "image/") {
			return fmt.Errorf("Input preparation media type must be an image MIME")
		}
	}
	return nil
}

// InputPreparation is the durable form of InputPreparationRequest. The URL
// remains scoped to the preparation record and is cleared after completion;
// canonical Job/Provider data contains only ArtifactID.
type InputPreparation struct {
	ArtifactID        string
	SourceURL         string
	DeclaredMediaType string
	Role              string
	Position          int
}

func (preparation InputPreparation) Validate() error {
	if preparation.ArtifactID == "" {
		return fmt.Errorf("Input preparation Artifact ID is required")
	}
	request := InputPreparationRequest{
		PlaceholderArtifactID: preparation.ArtifactID,
		SourceURL:             preparation.SourceURL,
		DeclaredMediaType:     preparation.DeclaredMediaType,
		Role:                  preparation.Role,
		Position:              preparation.Position,
	}
	return request.Validate()
}

type JobSnapshot struct {
	PartialOutputPolicy media.PartialOutputPolicy
	ID                  string
	TenantID            string
	ClientKeyID         string
	ClientProtocol      ClientProtocolIdentity

	ModelRevisionID    string
	SchedulingDomainID string
	CanonicalRequest   media.Request
	Delivery           Delivery
	Webhook            *Webhook
	Metadata           map[string]string
	Status             job.Status
	Version            uint64

	CancelRequested bool
	StartedAt       time.Time
	CompletedAt     time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type CreateResult struct {
	Job JobSnapshot
}

type Creator interface {
	CreateJob(context.Context, AuthenticatedClient, CreateCommand) (CreateResult, error)
}

type Capabilities struct {
	MediaKind              media.Kind
	Operations             []media.Operation
	MaxOutputs             int
	MaxInputs              int
	MaxWidth               int
	MaxHeight              int
	MaxDurationSeconds     float64
	SupportsMask           bool
	AllowedAspectRatios    []string
	AllowedQualities       []string
	AllowedProviderOptions []string
}

type ModelRevision struct {
	PartialOutputPolicy media.PartialOutputPolicy
	ID                  string
	TenantID            string
	PublicModelID       string
	SchedulingDomainID  string
	Capabilities        Capabilities
}

type InputResolution struct {
	PreparationNeeded bool
	Preparations      []InputPreparation
	Artifacts         []ResolvedInputArtifact
}

type ResolvedInputArtifact struct {
	ArtifactID string
	MediaType  string
}

type JobEvent struct {
	ID         string
	JobID      string
	JobVersion uint64
	Type       string
	OccurredAt time.Time
}

const EventJobAccepted = "JOB_ACCEPTED"

type OutboxAction string

const (
	OutboxPrepareInputs OutboxAction = "PREPARE_INPUTS"
	OutboxExecute       OutboxAction = "EXECUTE"
)

type OutboxRecord struct {
	ID                 string
	JobID              string
	JobVersion         uint64
	SchedulingDomainID string
	Action             OutboxAction
	AvailableAt        time.Time
}

// Acceptance is the complete fact set that a Repository must commit atomically.
type Acceptance struct {
	Client AuthenticatedClient
	Job    JobSnapshot

	InputPreparations []InputPreparation

	Event  JobEvent
	Outbox OutboxRecord
}

type CommitResult struct {
	Job JobSnapshot
}

type Repository interface {
	ResolveModelRevision(context.Context, AuthenticatedClient, string) (ModelRevision, error)
	ResolveInputArtifacts(context.Context, AuthenticatedClient, []media.ArtifactReference, *media.ArtifactReference) (InputResolution, error)
	CommitAcceptance(context.Context, Acceptance) (CommitResult, error)
}

func cloneJob(source JobSnapshot) JobSnapshot {
	clone := source
	clone.CanonicalRequest = cloneRequest(source.CanonicalRequest)
	clone.Metadata = cloneStringMap(source.Metadata)
	if source.Webhook != nil {
		webhook := *source.Webhook
		clone.Webhook = &webhook
	}
	return clone
}

func cloneRequest(source media.Request) media.Request {
	clone := source
	if source.ImageSemantics != nil {
		semantics := *source.ImageSemantics
		clone.ImageSemantics = &semantics
	}
	clone.NativeRequest = source.NativeRequest.Clone()
	clone.ExtraParameters = source.ExtraParameters.Clone()
	clone.ImageContract = media.CloneImageRequest(source.ImageContract)
	clone.Inputs = append([]media.ArtifactReference(nil), source.Inputs...)
	if source.Mask != nil {
		mask := *source.Mask
		clone.Mask = &mask
	}
	if source.ProviderOptions != nil {
		clone.ProviderOptions = make(map[string]json.RawMessage, len(source.ProviderOptions))
		for key, value := range source.ProviderOptions {
			clone.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	return clone
}

func cloneStringMap(source map[string]string) map[string]string {
	if source == nil {
		return nil
	}
	clone := make(map[string]string, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}
