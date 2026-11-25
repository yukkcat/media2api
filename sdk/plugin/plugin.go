// Package plugin contains the versioned public extension contract for
// Media2API. It intentionally depends only on the standard library and the
// protocol-neutral sdk/media package; it cannot access Core storage, queues,
// credentials, or HTTP implementation details.
package plugin

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/yukkcat/media2api/sdk/media"
)

const (
	APIVersionV1    = "v1"
	SchemaVersionV1 = "v1"
)

// PluginKind separates the two protocol directions. A key always has one
// exact kind, ID, and version; there is no implicit latest lookup.
type PluginKind string

const (
	PluginKindClient   PluginKind = "client"
	PluginKindProvider PluginKind = "provider"
)

func (k PluginKind) Valid() bool { return k == PluginKindClient || k == PluginKindProvider }

// PluginKey is the immutable identity used by catalogs and frozen routes.
type PluginKey struct {
	Kind    PluginKind `json:"kind"`
	ID      string     `json:"id"`
	Version string     `json:"version"`
}

func (k PluginKey) Validate() error {
	if !k.Kind.Valid() {
		return fmt.Errorf("invalid plugin kind %q", k.Kind)
	}
	if err := nonBlankToken("plugin ID", k.ID); err != nil {
		return err
	}
	if err := nonBlankToken("plugin version", k.Version); err != nil {
		return err
	}
	if strings.EqualFold(k.ID, "latest") || strings.EqualFold(k.Version, "latest") {
		return fmt.Errorf("plugin identity cannot use latest")
	}
	if strings.ContainsAny(k.Version, "^~*<>=,|") {
		return fmt.Errorf("plugin version must be exact")
	}
	return nil
}

func (k PluginKey) String() string {
	// Quote each field so this diagnostic/catalog key remains injective even
	// when an operator uses a separator in an otherwise valid identifier.
	return fmt.Sprintf("%q/%q@%q", string(k.Kind), k.ID, k.Version)
}

func (k PluginKey) Equal(other PluginKey) bool {
	return k.Kind == other.Kind && k.ID == other.ID && k.Version == other.Version
}

// Lifecycle is host-owned publication state. A retired revision remains
// discoverable for historical Jobs but cannot be selected for new work.
type Lifecycle string

const (
	LifecycleDraft     Lifecycle = "draft"
	LifecyclePublished Lifecycle = "published"
	LifecycleRetired   Lifecycle = "retired"
)

func (l Lifecycle) Valid() bool {
	return l == LifecycleDraft || l == LifecyclePublished || l == LifecycleRetired
}

// Manifest is the small, versioned descriptor the host can inspect before it
// accepts a plugin revision. Capabilities are descriptive; they do not grant
// permissions or access to host resources.
type Manifest struct {
	Key            PluginKey       `json:"key"`
	APIVersion     string          `json:"api_version"`
	SchemaVersion  string          `json:"schema_version"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	Capabilities   []string        `json:"capabilities,omitempty"`
	Lifecycle      Lifecycle       `json:"lifecycle"`
	Documentation  *Documentation  `json:"documentation,omitempty"`
	ProtocolFamily *ProtocolFamily `json:"protocol_family,omitempty"`
}

func (m Manifest) Validate() error {
	if err := m.Key.Validate(); err != nil {
		return err
	}
	if m.APIVersion != APIVersionV1 {
		return fmt.Errorf("unsupported plugin API version %q", m.APIVersion)
	}
	if m.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("unsupported plugin schema version %q", m.SchemaVersion)
	}
	if err := nonBlankToken("plugin name", m.Name); err != nil {
		return err
	}
	if len(m.Description) > 4096 {
		return fmt.Errorf("plugin description is too long")
	}
	if !m.Lifecycle.Valid() {
		return fmt.Errorf("invalid plugin lifecycle %q", m.Lifecycle)
	}
	seen := make(map[string]struct{}, len(m.Capabilities))
	for _, capability := range m.Capabilities {
		if err := nonBlankToken("plugin capability", capability); err != nil {
			return err
		}
		if _, exists := seen[capability]; exists {
			return fmt.Errorf("plugin capability %q is duplicated", capability)
		}
		seen[capability] = struct{}{}
	}
	if m.ProtocolFamily != nil {
		if err := m.ProtocolFamily.Validate(); err != nil {
			return err
		}
	}
	if m.Documentation != nil {
		if err := m.Documentation.Validate(); err != nil {
			return fmt.Errorf("plugin documentation: %w", err)
		}
	}
	return nil
}

func (m Manifest) HasCapability(capability string) bool {
	for _, candidate := range m.Capabilities {
		if candidate == capability {
			return true
		}
	}
	return false
}

// CatalogSnapshot is an immutable-by-construction view of exact plugin
// revisions. Manifests returns copies, so callers cannot mutate the catalog.
type CatalogSnapshot struct {
	apiVersion    string
	schemaVersion string
	manifests     []Manifest
}

func NewCatalogSnapshot(manifests []Manifest) (CatalogSnapshot, error) {
	snapshot := CatalogSnapshot{apiVersion: APIVersionV1, schemaVersion: SchemaVersionV1}
	snapshot.manifests = make([]Manifest, len(manifests))
	seen := make(map[string]struct{}, len(manifests))
	for index, manifest := range manifests {
		if err := manifest.Validate(); err != nil {
			return CatalogSnapshot{}, fmt.Errorf("manifest %d: %w", index, err)
		}
		identity := manifest.Key.String()
		if _, exists := seen[identity]; exists {
			return CatalogSnapshot{}, fmt.Errorf("duplicate plugin identity %s", identity)
		}
		seen[identity] = struct{}{}
		snapshot.manifests[index] = CloneManifest(manifest)
	}
	return snapshot, nil
}

func (s CatalogSnapshot) Validate() error {
	if s.apiVersion != APIVersionV1 || s.schemaVersion != SchemaVersionV1 {
		return fmt.Errorf("unsupported catalog API/schema version %q/%q", s.apiVersion, s.schemaVersion)
	}
	seen := make(map[string]struct{}, len(s.manifests))
	for index, manifest := range s.manifests {
		if err := manifest.Validate(); err != nil {
			return fmt.Errorf("manifest %d: %w", index, err)
		}
		identity := manifest.Key.String()
		if _, exists := seen[identity]; exists {
			return fmt.Errorf("duplicate plugin identity %s", identity)
		}
		seen[identity] = struct{}{}
	}
	return nil
}

func (s CatalogSnapshot) APIVersion() string    { return s.apiVersion }
func (s CatalogSnapshot) SchemaVersion() string { return s.schemaVersion }
func (s CatalogSnapshot) Len() int              { return len(s.manifests) }

func (s CatalogSnapshot) Manifests() []Manifest {
	manifests := make([]Manifest, len(s.manifests))
	for index, manifest := range s.manifests {
		manifests[index] = CloneManifest(manifest)
	}
	return manifests
}

func (s CatalogSnapshot) Lookup(key PluginKey) (Manifest, bool) {
	if key.Validate() != nil {
		return Manifest{}, false
	}
	for _, manifest := range s.manifests {
		if manifest.Key.Equal(key) {
			return CloneManifest(manifest), true
		}
	}
	return Manifest{}, false
}

// Plugin is the common descriptor contract. The marker methods keep the
// direction explicit while Client and Provider add their lifecycle methods.
type Plugin interface {
	Manifest() Manifest
}

type ClientPlugin interface {
	Plugin
	IsClientPlugin()
}

type ProviderPlugin interface {
	Plugin
	IsProviderPlugin()
}

// Client is the caller-facing protocol seam. Decode and Render receive only
// bounded host projections; the host owns authentication, Jobs, routing,
// Artifact projection, and response limits.
type Client interface {
	ClientPlugin
	Decode(context.Context, InboundRequest) (DecodedRequest, error)
	Render(context.Context, RenderInput) (OutboundResponse, error)
}

// Provider is the upstream protocol seam. Plan is pure; lifecycle methods
// operate only on one host-frozen Attempt and return classified evidence.
type Provider interface {
	ProviderPlugin
	Plan(PlanInput) CapabilityDecision
	Submit(context.Context, Attempt) Submission
	Poll(context.Context, RemoteOperation) PollResult
	Cancel(context.Context, RemoteOperation) Cancellation
	Reconcile(context.Context, ReconcileRequest) Reconciliation
}

// ClientFactory and ProviderFactory are trusted startup-time construction
// seams. They are not a dynamic installer or an authorization mechanism.
type ClientFactory interface {
	Plugin
	NewClient(context.Context) (Client, error)
}

type ProviderFactory interface {
	Plugin
	NewProvider(context.Context) (Provider, error)
}

// Attempt is the provider-facing, host-frozen input. It intentionally omits
// tenant, channel, credential, database, and queue handles.
type Attempt struct {
	JobID                  string        `json:"job_id"`
	AttemptID              string        `json:"attempt_id"`
	Request                media.Request `json:"request"`
	UpstreamModelID        string        `json:"upstream_model_id"`
	ProviderIdempotencyKey string        `json:"provider_idempotency_key"`
}

func (a Attempt) Validate() error {
	for name, value := range map[string]string{
		"Job ID": a.JobID, "Attempt ID": a.AttemptID,
		"upstream model ID":        a.UpstreamModelID,
		"provider idempotency key": a.ProviderIdempotencyKey,
	} {
		if err := nonBlankToken(name, value); err != nil {
			return err
		}
	}
	if err := a.Request.Validate(); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	return nil
}

// PlanInput contains no credential or Artifact bytes. Plan must be pure and
// bounded so the routing module can invoke it before freezing a Route.
type PlanInput struct {
	Request          media.Request
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string
}

func (p PlanInput) Validate() error {
	if err := p.Request.Validate(); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if err := nonBlankToken("upstream model ID", p.UpstreamModelID); err != nil {
		return err
	}
	if err := nonBlankToken("adapter revision", p.AdapterRevision); err != nil {
		return err
	}
	return nil
}

type CapabilityDecision struct {
	Lossless bool   `json:"lossless"`
	Param    string `json:"param,omitempty"`
	Message  string `json:"message,omitempty"`
}

func LosslessCapability() CapabilityDecision { return CapabilityDecision{Lossless: true} }

func UnsupportedCapability(param, message string) CapabilityDecision {
	return CapabilityDecision{Param: param, Message: message}
}

func (d CapabilityDecision) Validate() error {
	if d.Lossless {
		if d.Param != "" || d.Message != "" {
			return fmt.Errorf("lossless capability cannot contain an issue")
		}
		return nil
	}
	if strings.TrimSpace(d.Param) == "" || strings.TrimSpace(d.Message) == "" {
		return fmt.Errorf("unsupported capability requires parameter and message")
	}
	return nil
}

// InboundRequest and the rendering DTOs are intentionally small here. The
// separate ArtifactHost seam is the only way an Artifact-aware Provider gets
// media bytes; no public type in this package grants direct database, queue,
// credential, URL, or object-store access.
type InboundRequest struct {
	Method      string
	Path        string
	ContentType string
	// Body is bounded by the host before Decode is called. The adapter must
	// consume it once and must not close it.
	Body io.Reader
}

func (r InboundRequest) Validate() error {
	if err := nonBlankToken("inbound method", r.Method); err != nil {
		return err
	}
	if r.Path == "" || !strings.HasPrefix(r.Path, "/") {
		return fmt.Errorf("inbound path must begin with /")
	}
	if isNilReader(r.Body) {
		return fmt.Errorf("inbound body reader is required")
	}
	return nil
}

type DecodedRequest struct {
	Request      media.Request
	ResponseMode string
}

func (r DecodedRequest) Validate() error {
	if err := r.Request.Validate(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	if err := nonBlankToken("response mode", r.ResponseMode); err != nil {
		return err
	}
	return nil
}

type RenderInput struct {
	JobID   string
	Status  string
	Result  *media.Result
	Problem *Problem
}

func (r RenderInput) Validate() error {
	if err := nonBlankToken("render Job ID", r.JobID); err != nil {
		return err
	}
	if err := nonBlankToken("render status", r.Status); err != nil {
		return err
	}
	if (r.Result == nil) == (r.Problem == nil) {
		return fmt.Errorf("render input requires exactly one result or problem")
	}
	if r.Result != nil {
		if err := r.Result.Validate(); err != nil {
			return fmt.Errorf("render result: %w", err)
		}
	}
	if r.Problem != nil {
		if err := r.Problem.Validate(); err != nil {
			return fmt.Errorf("render problem: %w", err)
		}
	}
	return nil
}

type OutboundResponse struct {
	StatusCode int
	// Body is closed by the host after response-size policy is applied.
	Body io.ReadCloser
}

func (r OutboundResponse) Validate() error {
	if r.StatusCode < 100 || r.StatusCode > 599 {
		return fmt.Errorf("outbound status code is invalid")
	}
	if isNilReadCloser(r.Body) {
		return fmt.Errorf("outbound body reader is required")
	}
	return nil
}

func isNilReader(reader io.Reader) bool {
	if reader == nil {
		return true
	}
	value := reflect.ValueOf(reader)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func isNilReadCloser(reader io.ReadCloser) bool {
	if reader == nil {
		return true
	}
	value := reflect.ValueOf(reader)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

type Problem struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (p Problem) Validate() error {
	if err := nonBlankToken("problem code", p.Code); err != nil {
		return err
	}
	if strings.TrimSpace(p.Message) == "" {
		return fmt.Errorf("problem message is required")
	}
	if len(p.Message) > 4096 {
		return fmt.Errorf("problem message is too long")
	}
	return nil
}

type RemoteOperation struct {
	ID                string `json:"id"`
	ProviderRequestID string `json:"provider_request_id,omitempty"`
}

func (o RemoteOperation) Validate() error {
	return nonBlankToken("remote operation ID", o.ID)
}

type FailureClass string

const (
	FailureCanceled       FailureClass = "canceled"
	FailureTransport      FailureClass = "transport"
	FailureRateLimited    FailureClass = "rate_limited"
	FailureAuthentication FailureClass = "authentication"
	FailureInvalidRequest FailureClass = "invalid_request"
	FailureProvider       FailureClass = "provider"
	FailureInternal       FailureClass = "internal"
)

func (c FailureClass) valid() bool {
	switch c {
	case FailureCanceled, FailureTransport, FailureRateLimited,
		FailureAuthentication, FailureInvalidRequest, FailureProvider,
		FailureInternal:
		return true
	default:
		return false
	}
}

type RetryScope string

const (
	RetryNone            RetryScope = "none"
	RetrySameAttempt     RetryScope = "same_attempt"
	RetryNewAttemptRoute RetryScope = "new_attempt_same_route"
	RetryNewAttemptAny   RetryScope = "new_attempt_any_route"
	RetryReconcile       RetryScope = "reconcile"
)

func (s RetryScope) valid() bool {
	switch s {
	case RetryNone, RetrySameAttempt, RetryNewAttemptRoute, RetryNewAttemptAny, RetryReconcile:
		return true
	default:
		return false
	}
}

type ProviderLiability string

const (
	LiabilityNone      ProviderLiability = "none"
	LiabilityPossible  ProviderLiability = "possible"
	LiabilityConfirmed ProviderLiability = "confirmed"
)

func (l ProviderLiability) valid() bool {
	return l == LiabilityNone || l == LiabilityPossible || l == LiabilityConfirmed
}

type ExchangeStage string

const (
	ExchangeBeforeRequestWrite  ExchangeStage = "before_request_write"
	ExchangeRequestWriteStarted ExchangeStage = "request_write_started"
	ExchangeResponseStarted     ExchangeStage = "response_started"
	ExchangeResponseCompleted   ExchangeStage = "response_completed"
)

func (s ExchangeStage) valid() bool {
	switch s {
	case ExchangeBeforeRequestWrite, ExchangeRequestWriteStarted,
		ExchangeResponseStarted, ExchangeResponseCompleted:
		return true
	default:
		return false
	}
}

type Failure struct {
	Class      FailureClass      `json:"class"`
	Code       string            `json:"code"`
	Param      string            `json:"param,omitempty"`
	Message    string            `json:"message,omitempty"`
	Retry      RetryScope        `json:"retry"`
	RetryAfter time.Duration     `json:"retry_after"`
	Liability  ProviderLiability `json:"liability"`
	Stage      ExchangeStage     `json:"stage"`
	ExchangeID string            `json:"exchange_id,omitempty"`
}

func (f Failure) Validate() error {
	if !f.Class.valid() {
		return fmt.Errorf("invalid failure class %q", f.Class)
	}
	if err := nonBlankToken("failure code", f.Code); err != nil {
		return err
	}
	if len(f.Message) > 4096 {
		return fmt.Errorf("failure message is too long")
	}
	if !f.Retry.valid() {
		return fmt.Errorf("invalid retry scope %q", f.Retry)
	}
	if f.RetryAfter < 0 {
		return fmt.Errorf("failure retry after cannot be negative")
	}
	if !f.Liability.valid() {
		return fmt.Errorf("invalid provider liability %q", f.Liability)
	}
	if !f.Stage.valid() {
		return fmt.Errorf("invalid exchange stage %q", f.Stage)
	}
	return nil
}

type SubmissionDisposition string

const (
	SubmissionNotSent   SubmissionDisposition = "not_sent"
	SubmissionCompleted SubmissionDisposition = "completed"
	SubmissionAccepted  SubmissionDisposition = "accepted"
	SubmissionRejected  SubmissionDisposition = "rejected"
	SubmissionAmbiguous SubmissionDisposition = "ambiguous"
)

// Submission may carry a Completion with bounded output streams. The host
// transfers those streams into durable Artifacts before exposing a Result to
// a Client. Result remains for the metadata-only v1 compatibility shape and
// is deliberately treated conservatively by the Host Bridge.
type Submission struct {
	Disposition SubmissionDisposition `json:"disposition"`
	Remote      *RemoteOperation      `json:"remote,omitempty"`
	Completion  *Completion           `json:"-"`
	Result      *media.Result         `json:"result,omitempty"`
	Failure     *Failure              `json:"failure,omitempty"`
}

func (s Submission) Validate() error {
	switch s.Disposition {
	case SubmissionNotSent:
		if err := validateFailure(s.Failure, RetrySameAttempt, LiabilityNone); err != nil {
			return fmt.Errorf("not-sent submission: %w", err)
		}
		if s.Failure.Stage != ExchangeBeforeRequestWrite || s.Remote != nil || s.Result != nil {
			return fmt.Errorf("not-sent submission must prove no provider exchange")
		}
	case SubmissionCompleted:
		if s.Completion == nil && s.Result == nil {
			return fmt.Errorf("completed submission requires a completion or result")
		}
		if s.Completion != nil {
			if err := s.Completion.Validate(); err != nil {
				return fmt.Errorf("completed submission: %w", err)
			}
			if s.Result != nil {
				return fmt.Errorf("completed submission cannot contain both completion and result")
			}
		} else if err := validateResult(s.Result); err != nil {
			return fmt.Errorf("completed submission: %w", err)
		}
		if s.Remote != nil || s.Failure != nil {
			return fmt.Errorf("completed submission cannot contain remote or failure")
		}
	case SubmissionAccepted:
		if err := validateRemote(s.Remote); err != nil {
			return fmt.Errorf("accepted submission: %w", err)
		}
		if s.Completion != nil || s.Result != nil || s.Failure != nil {
			return fmt.Errorf("accepted submission cannot contain result or failure")
		}
	case SubmissionRejected:
		if err := validateFailure(s.Failure, "", LiabilityNone); err != nil {
			return fmt.Errorf("rejected submission: %w", err)
		}
		if s.Failure.Stage != ExchangeResponseCompleted || s.Failure.Retry == RetrySameAttempt || s.Failure.Retry == RetryReconcile {
			return fmt.Errorf("rejected submission must be complete and cannot retry the same exchange")
		}
		if s.Remote != nil || s.Completion != nil || s.Result != nil {
			return fmt.Errorf("rejected submission cannot contain remote or result")
		}
	case SubmissionAmbiguous:
		if err := validateAmbiguousFailure(s.Failure); err != nil {
			return fmt.Errorf("ambiguous submission: %w", err)
		}
		if s.Completion != nil || s.Result != nil {
			return fmt.Errorf("ambiguous submission cannot contain a completion or result")
		}
		if s.Remote != nil {
			if err := s.Remote.Validate(); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown submission disposition %q", s.Disposition)
	}
	return nil
}

type PollDisposition string

const (
	PollPending   PollDisposition = "pending"
	PollCompleted PollDisposition = "completed"
	PollFailed    PollDisposition = "failed"
	PollAmbiguous PollDisposition = "ambiguous"
)

type PollResult struct {
	Disposition PollDisposition `json:"disposition"`
	Completion  *Completion     `json:"-"`
	Result      *media.Result   `json:"result,omitempty"`
	Failure     *Failure        `json:"failure,omitempty"`
	RetryAfter  time.Duration   `json:"retry_after"`
}

func (r PollResult) Validate() error {
	if r.RetryAfter < 0 {
		return fmt.Errorf("poll retry after cannot be negative")
	}
	switch r.Disposition {
	case PollPending:
		if r.Completion != nil || r.Result != nil || r.Failure != nil {
			return fmt.Errorf("pending poll cannot contain result or failure")
		}
	case PollCompleted:
		if r.Completion == nil && r.Result == nil {
			return fmt.Errorf("completed poll requires a completion or result")
		}
		if r.Completion != nil {
			if err := r.Completion.Validate(); err != nil {
				return fmt.Errorf("completed poll: %w", err)
			}
			if r.Result != nil {
				return fmt.Errorf("completed poll cannot contain both completion and result")
			}
		} else if err := validateResult(r.Result); err != nil {
			return fmt.Errorf("completed poll: %w", err)
		}
		if r.Failure != nil {
			return fmt.Errorf("completed poll cannot contain failure")
		}
	case PollFailed:
		if err := validateFailure(r.Failure, RetryNone, ""); err != nil {
			return fmt.Errorf("failed poll: %w", err)
		}
		if r.Completion != nil || r.Result != nil {
			return fmt.Errorf("failed poll cannot contain result")
		}
	case PollAmbiguous:
		if err := validateAmbiguousFailure(r.Failure); err != nil {
			return fmt.Errorf("ambiguous poll: %w", err)
		}
		if r.Completion != nil || r.Result != nil {
			return fmt.Errorf("ambiguous poll cannot contain a completion or result")
		}
	default:
		return fmt.Errorf("unknown poll disposition %q", r.Disposition)
	}
	return nil
}

type ReconcileRequest struct {
	Remote            *RemoteOperation `json:"remote,omitempty"`
	ProviderRequestID string           `json:"provider_request_id,omitempty"`
	IdempotencyKey    string           `json:"idempotency_key,omitempty"`
}

func (r ReconcileRequest) Validate() error {
	if r.Remote == nil && strings.TrimSpace(r.ProviderRequestID) == "" && strings.TrimSpace(r.IdempotencyKey) == "" {
		return fmt.Errorf("reconciliation requires remote operation, provider request ID, or idempotency key")
	}
	if r.Remote != nil {
		if err := r.Remote.Validate(); err != nil {
			return err
		}
		if r.ProviderRequestID != "" && r.Remote.ProviderRequestID != "" && r.ProviderRequestID != r.Remote.ProviderRequestID {
			return fmt.Errorf("reconciliation provider request IDs disagree")
		}
	}
	return nil
}

type ReconciliationDisposition string

const (
	ReconciliationAccepted       ReconciliationDisposition = "accepted"
	ReconciliationPending        ReconciliationDisposition = "pending"
	ReconciliationCompleted      ReconciliationDisposition = "completed"
	ReconciliationNotAccepted    ReconciliationDisposition = "not_accepted"
	ReconciliationFailed         ReconciliationDisposition = "failed"
	ReconciliationCanceled       ReconciliationDisposition = "canceled"
	ReconciliationUnknown        ReconciliationDisposition = "unknown"
	ReconciliationReviewRequired ReconciliationDisposition = "review_required"
)

type Reconciliation struct {
	Disposition ReconciliationDisposition `json:"disposition"`
	Remote      *RemoteOperation          `json:"remote,omitempty"`
	Completion  *Completion               `json:"-"`
	Result      *media.Result             `json:"result,omitempty"`
	Failure     *Failure                  `json:"failure,omitempty"`
	RetryAfter  time.Duration             `json:"retry_after"`
}

func (r Reconciliation) Validate() error {
	if r.RetryAfter < 0 {
		return fmt.Errorf("reconciliation retry after cannot be negative")
	}
	if r.Remote != nil {
		if err := r.Remote.Validate(); err != nil {
			return err
		}
	}
	switch r.Disposition {
	case ReconciliationAccepted, ReconciliationPending:
		if err := validateRemote(r.Remote); err != nil {
			return fmt.Errorf("%s reconciliation: %w", r.Disposition, err)
		}
		if r.Completion != nil || r.Result != nil || r.Failure != nil {
			return fmt.Errorf("%s reconciliation cannot contain result or failure", r.Disposition)
		}
	case ReconciliationCompleted:
		if r.Completion == nil && r.Result == nil {
			return fmt.Errorf("completed reconciliation requires a completion or result")
		}
		if r.Completion != nil {
			if err := r.Completion.Validate(); err != nil {
				return fmt.Errorf("completed reconciliation: %w", err)
			}
			if r.Result != nil {
				return fmt.Errorf("completed reconciliation cannot contain both completion and result")
			}
		} else if err := validateResult(r.Result); err != nil {
			return fmt.Errorf("completed reconciliation: %w", err)
		}
		if r.Failure != nil {
			return fmt.Errorf("completed reconciliation cannot contain failure")
		}
	case ReconciliationNotAccepted:
		if err := validateFailure(r.Failure, RetrySameAttempt, LiabilityNone); err != nil {
			return fmt.Errorf("not-accepted reconciliation: %w", err)
		}
		if r.Failure.Stage != ExchangeResponseCompleted || r.Remote != nil || r.Completion != nil || r.Result != nil {
			return fmt.Errorf("not-accepted reconciliation requires complete no-liability evidence")
		}
	case ReconciliationFailed:
		if err := validateFailure(r.Failure, RetryNone, ""); err != nil {
			return fmt.Errorf("failed reconciliation: %w", err)
		}
		if r.Completion != nil || r.Result != nil {
			return fmt.Errorf("failed reconciliation cannot contain a completion or result")
		}
	case ReconciliationCanceled:
		if r.Completion != nil || r.Result != nil {
			return fmt.Errorf("canceled reconciliation cannot contain a completion or result")
		}
		if r.Failure != nil {
			if err := r.Failure.Validate(); err != nil {
				return err
			}
			if r.Failure.Class != FailureCanceled || r.Failure.Retry != RetryNone {
				return fmt.Errorf("canceled reconciliation failure must be terminal cancellation evidence")
			}
		}
	case ReconciliationUnknown, ReconciliationReviewRequired:
		if err := validateAmbiguousFailure(r.Failure); err != nil {
			return fmt.Errorf("%s reconciliation: %w", r.Disposition, err)
		}
		if r.Completion != nil || r.Result != nil {
			return fmt.Errorf("%s reconciliation cannot contain a completion or result", r.Disposition)
		}
	default:
		return fmt.Errorf("unknown reconciliation disposition %q", r.Disposition)
	}
	return nil
}

type CancellationDisposition string

const (
	CancellationNotSent      CancellationDisposition = "not_sent"
	CancellationRequested    CancellationDisposition = "requested"
	CancellationConfirmed    CancellationDisposition = "confirmed"
	CancellationNotSupported CancellationDisposition = "not_supported"
	CancellationTooLate      CancellationDisposition = "too_late"
	CancellationAmbiguous    CancellationDisposition = "ambiguous"
)

type Cancellation struct {
	Disposition CancellationDisposition `json:"disposition"`
	Failure     *Failure                `json:"failure,omitempty"`
	RetryAfter  time.Duration           `json:"retry_after"`
}

func (c Cancellation) Validate() error {
	if c.RetryAfter < 0 {
		return fmt.Errorf("cancellation retry after cannot be negative")
	}
	switch c.Disposition {
	case CancellationNotSent:
		if err := validateFailure(c.Failure, RetrySameAttempt, LiabilityNone); err != nil {
			return fmt.Errorf("not-sent cancellation: %w", err)
		}
		if c.Failure.Stage != ExchangeBeforeRequestWrite {
			return fmt.Errorf("not-sent cancellation must be before request write")
		}
	case CancellationRequested, CancellationConfirmed, CancellationNotSupported, CancellationTooLate:
		if c.Failure != nil {
			return fmt.Errorf("%s cancellation cannot contain failure", c.Disposition)
		}
	case CancellationAmbiguous:
		if err := validateAmbiguousFailure(c.Failure); err != nil {
			return fmt.Errorf("ambiguous cancellation: %w", err)
		}
	default:
		return fmt.Errorf("unknown cancellation disposition %q", c.Disposition)
	}
	return nil
}

func validateRemote(remote *RemoteOperation) error {
	if remote == nil {
		return fmt.Errorf("remote operation is required")
	}
	return remote.Validate()
}

func validateResult(result *media.Result) error {
	if result == nil {
		return fmt.Errorf("result is required")
	}
	return result.Validate()
}

func validateFailure(failure *Failure, retry RetryScope, liability ProviderLiability) error {
	if failure == nil {
		return fmt.Errorf("failure evidence is required")
	}
	if err := failure.Validate(); err != nil {
		return err
	}
	if retry != "" && failure.Retry != retry {
		return fmt.Errorf("retry scope must be %s", retry)
	}
	if liability != "" && failure.Liability != liability {
		return fmt.Errorf("provider liability must be %s", liability)
	}
	return nil
}

func validateAmbiguousFailure(failure *Failure) error {
	if err := validateFailure(failure, RetryReconcile, ""); err != nil {
		return err
	}
	if failure.Liability == LiabilityNone {
		return fmt.Errorf("provider liability must be possible or confirmed")
	}
	if failure.Stage == ExchangeBeforeRequestWrite {
		return fmt.Errorf("ambiguous exchange cannot be before request write")
	}
	return nil
}

func nonBlankToken(name, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%s cannot have surrounding whitespace", name)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("%s cannot contain line breaks", name)
	}
	if len(value) > 256 {
		return fmt.Errorf("%s is too long", name)
	}
	return nil
}
