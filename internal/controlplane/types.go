package controlplane

import (
	"context"
	"errors"
	"time"

	"github.com/yukkcat/media2api/internal/intake"
)

const (
	DefaultPageLimit = 50
	MaxPageLimit     = 100
)

var ErrInvalidArgument = errors.New("invalid control-plane argument")

type PageRequest struct {
	After string
	Limit int
}

type ScopedPageRequest struct {
	TenantID string
	After    string
	Limit    int
	// Channel-only filters identify an exact durable Provider plugin binding.
	AdapterRevision string
	Protocol        string
}

type ChildPageRequest struct {
	TenantID string
	ParentID string
	After    string
	Limit    int
}

type Page[T any] struct {
	Data       []T
	NextAfter  string
	TotalCount int64
}

type ListQuery struct {
	TenantID        string
	ParentID        string
	AfterID         string
	Limit           int
	AdapterRevision string
	Protocol        string
}

type TenantRecord struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ClientKeyRecord struct {
	ProtocolMode     string
	AllowedProtocols []string
	ID               string
	TenantID         string

	KeyPrefix     string
	Status        string
	ConfigVersion int64

	AllowedModels []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LastUsedAt    *time.Time
}

type PublicModelRecord struct {
	ID               string
	TenantID         string
	PublicID         string
	Status           string
	ActiveRevisionID *string

	CreatedAt time.Time
	UpdatedAt time.Time
}

type ModelRevisionRecord struct {
	ID                 string
	TenantID           string
	PublicModelID      string
	Revision           int
	Status             string
	SchedulingDomainID string
	Capabilities       intake.Capabilities

	PartialOutputPolicy string

	CreatedAt time.Time
}

type ChannelRecord struct {
	TotalCount          int64
	ModelCount          int64
	ID                  string
	TenantID            string
	Name                string
	Protocol            string
	AdapterRevision     string
	TemplateRevision    string
	PluginID            string
	PluginVersion       string
	BaseURL             *string
	Status              string
	ConfigVersion       int64
	Priority            int
	Weight              int
	MaxRemoteOperations int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type CredentialRecord struct {
	ID               string
	TenantID         string
	ChannelID        string
	Name             string
	SecretConfigured bool
	KeyVersion       *string
	Status           string
	ConfigVersion    int64
	Priority         int
	Weight           int

	CreatedAt time.Time
	UpdatedAt time.Time
}

type RouteRecord struct {
	TenantID         string
	ModelRevisionID  string
	ChannelID        string
	Priority         int
	Weight           int
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string

	Status    string
	CreatedAt time.Time
}

// ClientKeyCreate describes one operator-issued caller credential. The
// manager normalizes public IDs and generates the secret; the persistence
// adapter receives only the prefix and keyed verifier.
type ClientKeyCreate struct {
	ProtocolMode     string
	AllowedProtocols []string
	TenantID         string

	Status string

	AllowedPublicModelIDs []string
}

type CreatedClientKey struct {
	Record ClientKeyRecord
	Token  string
}

// ClientKeyStatusUpdate changes admission for future requests. Config versions
// belong to operator policy and are unaffected by task execution.
type ClientKeyStatusUpdate struct {
	TenantID        string
	ClientKeyID     string
	Status          string
	ExpectedVersion int64
	Actor           string
	Reason          string
}

// ClientKeyDelete checks the current configuration version before retiring a
// caller credential while preserving its historical Job references.
type ClientKeyDelete struct {
	TenantID        string
	ClientKeyID     string
	ExpectedVersion int64
	Actor           string
	Reason          string
}

// ClientKeyConfigStore is the durable write-side seam for caller credentials.
// Implementations must never persist Token or plaintext secret material. The
// optional ClientKeySecretStore below receives only an encrypted envelope.
type ClientKeyConfigStore interface {
	CreateClientKey(context.Context, ClientKeyCreate, string, string, []byte, []string) (ClientKeyRecord, error)
	SetClientKeyStatus(context.Context, ClientKeyStatusUpdate) (ClientKeyRecord, error)
	DeleteClientKey(context.Context, ClientKeyDelete) error
}

// ClientKeySecretStore is implemented by stores that support the reversible,
// operator-only Key reveal flow. Keeping it separate preserves compatibility
// with small read/write stores used by control-plane tests and migrations.
type ClientKeySecretStore interface {
	CreateClientKeyWithSecret(context.Context, ClientKeyCreate, string, string, []byte, []byte, string, []string) (ClientKeyRecord, error)
	GetClientKeySecret(context.Context, string, string) ([]byte, string, error)
}

var ErrClientKeySecretUnavailable = errors.New("Client Key plaintext is unavailable")

type ClientKeySecretRequest struct {
	TenantID    string
	ClientKeyID string
}

type ClientKeyConfigManager interface {
	CreateClientKey(context.Context, ClientKeyCreate) (CreatedClientKey, error)
	SetClientKeyStatus(context.Context, ClientKeyStatusUpdate) (ClientKeyRecord, error)
	DeleteClientKey(context.Context, ClientKeyDelete) error
}

// ClientKeySecretManager is deliberately separate from mutation methods so a
// future read/reveal authorization policy can be tightened independently.
type ClientKeySecretManager interface {
	RevealClientKey(context.Context, ClientKeySecretRequest) (string, error)
}

type Tenant struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ClientKey struct {
	ProtocolMode     string
	AllowedProtocols []string
	ID               string
	TenantID         string

	KeyPrefix     string
	Status        string
	ConfigVersion int64

	AllowedModels []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LastUsedAt    *time.Time
}

type PublicModel struct {
	ID               string
	TenantID         string
	PublicID         string
	Status           string
	ActiveRevisionID *string

	CreatedAt time.Time
	UpdatedAt time.Time
}

type ModelRevision struct {
	ID                 string
	TenantID           string
	PublicModelID      string
	Revision           int
	Status             string
	SchedulingDomainID string
	Capabilities       intake.Capabilities

	PartialOutputPolicy string

	CreatedAt time.Time
}

type Channel struct {
	ModelCount          *int64
	ID                  string
	TenantID            string
	Name                string
	Protocol            string
	AdapterRevision     string
	TemplateRevision    string
	PluginID            string
	PluginVersion       string
	BaseURL             *string
	Status              string
	ConfigVersion       int64
	Priority            int
	Weight              int
	MaxRemoteOperations int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type Credential struct {
	ID               string
	TenantID         string
	ChannelID        string
	Name             string
	SecretConfigured bool
	KeyVersion       *string
	Status           string
	ConfigVersion    int64
	Priority         int
	Weight           int

	CreatedAt time.Time
	UpdatedAt time.Time
}

type Route struct {
	TenantID         string
	ModelRevisionID  string
	ChannelID        string
	Priority         int
	Weight           int
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string

	Status    string
	CreatedAt time.Time
}

// UsageLogRecord is the durable one-row-per-client-request view of a Job.
// Provider attempts and output artifacts are aggregated into this record so
// scheduler steps do not appear as separate user-facing log entries.
type UsageLogRecord struct {
	ID                     string
	TenantID               string
	ClientKeyID            string
	ClientKeyPrefix        string
	PublicModelID          string
	RequestID              string
	ClientProtocol         string
	MediaKind              string
	Operation              string
	IsStream               bool
	Status                 string
	CreatedAt              time.Time
	UpdatedAt              time.Time
	TerminalAt             *time.Time
	ExpectedOutputs        int
	ArtifactCount          int
	DeliveredOutputs       *int
	ClientStatusCode       *int
	UpstreamStatusCode     *int
	InputTokens            *string
	OutputTokens           *string
	ResponseFormat         string
	DeliveryMode           string
	UpstreamDeliveryFormat string
	StorageProfileName     string
	ChannelID              *string
	ChannelName            *string
	ProviderProtocol       *string
	UpstreamModelID        *string
}

type CatalogRepository interface {
	ListTenants(context.Context, ListQuery) ([]TenantRecord, error)
	ListClientKeys(context.Context, ListQuery) ([]ClientKeyRecord, error)
	ListPublicModels(context.Context, ListQuery) ([]PublicModelRecord, error)
	ListModelRevisions(context.Context, ListQuery) ([]ModelRevisionRecord, error)
	ListChannels(context.Context, ListQuery) ([]ChannelRecord, error)
	ListCredentials(context.Context, ListQuery) ([]CredentialRecord, error)
	ListRoutes(context.Context, ListQuery) ([]RouteRecord, error)
}

type UsageLogRepository interface {
	ListUsageLogs(context.Context, UsageLogQuery) ([]UsageLogRecord, error)
	GetUsageLog(context.Context, string, string) (UsageLogDetailRecord, error)
}

// UsageLogHideRepository stores a tenant-scoped visibility marker. Hiding a
// usage row never deletes the Job, attempts, or output artifacts.
type UsageLogHideRepository interface {
	HideUsageLogs(context.Context, string, []string) (int, error)
}

// UsageArtifactDeleteRepository removes exact output images from the media list.
// Managed files are queued for cleanup; external URL metadata is deleted.
type UsageArtifactDeleteRepository interface {
	DeleteUsageArtifacts(context.Context, string, []UsageArtifactIdentity) (int, error)
}

// UsageArtifactListRepository is an optional batch projection used by list
// pages such as the Media Center. Keeping it separate preserves the small
// UsageLogRepository seam used by lightweight catalog tests and adapters.
type UsageArtifactListRepository interface {
	ListUsageArtifacts(context.Context, string, []string, bool) (map[string][]UsageArtifact, error)
}

// UsagePreviewURLListRepository extracts bounded, sanitized image URLs from
// recorded exchanges for succeeded direct-URL Jobs without stored artifacts.
type UsagePreviewURLListRepository interface {
	ListUsagePreviewURLs(context.Context, string, []string) (map[string][]string, error)
}

type CatalogReader interface {
	ListTenants(context.Context, PageRequest) (Page[Tenant], error)
	ListClientKeys(context.Context, ScopedPageRequest) (Page[ClientKey], error)
	ListPublicModels(context.Context, ScopedPageRequest) (Page[PublicModel], error)
	ListModelRevisions(context.Context, ChildPageRequest) (Page[ModelRevision], error)
	ListChannels(context.Context, ScopedPageRequest) (Page[Channel], error)
	ListCredentials(context.Context, ChildPageRequest) (Page[Credential], error)
	ListRoutes(context.Context, ChildPageRequest) (Page[Route], error)
}

// UsageLogReader remains a separate seam from configuration CatalogReader so
// read-only catalog adapters do not need Job persistence to compile.
type UsageLogReader interface {
	ListUsageLogs(context.Context, UsageLogPageRequest) (Page[UsageLog], error)
	GetUsageLog(context.Context, UsageLogDetailRequest) (UsageLogDetail, error)
}

type UsageLog struct {
	ID                     string
	TenantID               string
	ClientKeyID            string
	ClientKeyPrefix        string
	PublicModelID          string
	RequestID              string
	ClientProtocol         string
	MediaKind              string
	Operation              string
	IsStream               bool
	Status                 string
	CreatedAt              time.Time
	UpdatedAt              time.Time
	TerminalAt             *time.Time
	ExpectedOutputs        int
	ArtifactCount          int
	DeliveredOutputs       *int
	ClientStatusCode       *int
	UpstreamStatusCode     *int
	InputTokens            *string
	OutputTokens           *string
	ResponseFormat         string
	DeliveryMode           string
	UpstreamDeliveryFormat string
	StorageProfileName     string
	ChannelID              *string
	ChannelName            *string
	ProviderProtocol       *string
	UpstreamModelID        *string
	// Artifacts is populated only when a list request explicitly asks for
	// output metadata. Ordinary usage pages remain compact.
	Artifacts   []UsageArtifact
	PreviewURLs []string
}

type ClientKeyPolicyUpdate struct {
	TenantID         string
	ClientKeyID      string
	ProtocolMode     string
	AllowedProtocols []string
	ExpectedVersion  int64
	Actor            string
	Reason           string

	AllowedPublicModelIDs []string
}

type ClientKeyPolicyStore interface {
	SetClientKeyPolicy(context.Context, ClientKeyPolicyUpdate) (ClientKeyRecord, error)
}
