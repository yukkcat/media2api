package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
)

// ErrExecutorUnavailable indicates that a route cannot currently resolve an
// executor. It is intentionally separate from provider outcomes: no provider
// exchange has been attempted when this error is returned.
var ErrExecutorUnavailable = errors.New("provider executor is unavailable")

// ExecutionSnapshot is the immutable provider-facing identity of one Attempt.
// Credential material is resolved by the Adapter and is never stored here.
type ExecutionSnapshot struct {
	// DirectImageURL lets an adapter prefer an upstream link when the same
	// image also arrives as bytes. It does not affect the upstream request.
	DirectImageURL   bool
	ProcessingPolicy channelpolicy.Policy
	ResponseRules    ResponseRules
	TenantID         string
	JobID            string
	AttemptID        string
	// Protocol is copied from the immutable Route snapshot. It is optional at
	// the provider seam for backwards compatibility with older in-process
	// adapters; new resolvers should use it for deterministic dispatch.
	Protocol               string
	ChannelID              string
	CredentialID           string
	UpstreamModelID        string
	AdapterRevision        string
	TemplateRevision       string
	ProviderIdempotencyKey string
	Request                media.Request
}

func (s ExecutionSnapshot) CanReturnImageURL(mediaType string) bool {
	target := s.ProcessingPolicy.Media.OutputMIME()
	return s.DirectImageURL && (target == "" || target == mediaType)
}

func (s ExecutionSnapshot) Validate() error {
	if err := s.ProcessingPolicy.Validate(); err != nil {
		return err
	}
	if err := s.ResponseRules.Validate(); err != nil {
		return err
	}
	required := []struct {
		name  string
		value string
	}{
		{name: "tenant ID", value: s.TenantID},
		{name: "job ID", value: s.JobID},
		{name: "attempt ID", value: s.AttemptID},
		{name: "channel ID", value: s.ChannelID},
		{name: "credential ID", value: s.CredentialID},
		{name: "upstream model ID", value: s.UpstreamModelID},
		{name: "adapter revision", value: s.AdapterRevision},
		{name: "provider idempotency key", value: s.ProviderIdempotencyKey},
	}
	for _, field := range required {
		if field.value == "" {
			return fmt.Errorf("%s is required", field.name)
		}
	}
	if s.Protocol != "" && s.Protocol != "FAKE" && s.Protocol != "OPENAI" && s.Protocol != "MEDIA2API" && s.Protocol != "GEMINI" && s.Protocol != "CUSTOM" {
		return fmt.Errorf("provider protocol %q is invalid", s.Protocol)
	}
	if err := s.Request.Validate(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	if !s.Request.NativeRequestCompatibleWith(s.Protocol) {
		return fmt.Errorf("native request protocol does not match Provider execution protocol")
	}
	return nil
}

// Capability returns the credential-free planning view of this immutable
// execution identity. Provider Adapters use it for the defensive pre-Submit
// capability check as well as pre-freeze Routing.
func (s ExecutionSnapshot) Capability() CapabilitySnapshot {
	return CapabilitySnapshot{
		Protocol:         s.Protocol,
		ChannelID:        s.ChannelID,
		UpstreamModelID:  s.UpstreamModelID,
		AdapterRevision:  s.AdapterRevision,
		TemplateRevision: s.TemplateRevision,
		Request:          s.Request,
	}
}

type RemoteOperation struct {
	ID                string
	ProviderRequestID string
}

func (o RemoteOperation) Validate() error {
	if o.ID == "" {
		return fmt.Errorf("remote operation ID is required")
	}
	return nil
}

type OperationContext struct {
	Execution ExecutionSnapshot
	Remote    RemoteOperation
}

func (c OperationContext) Validate() error {
	if err := c.Execution.Validate(); err != nil {
		return err
	}
	return c.Remote.Validate()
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
	case RetryNone, RetrySameAttempt, RetryNewAttemptRoute, RetryNewAttemptAny,
		RetryReconcile:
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

// Failure contains internal provider evidence. Message is safe for audit logs
// only after the Adapter has removed credentials, signed URLs, and response
// bodies; it is not a public client error.
type Failure struct {
	Class      FailureClass
	Code       string
	Param      string
	Message    string
	Retry      RetryScope
	RetryAfter time.Duration
	Liability  ProviderLiability
	Stage      ExchangeStage
	ExchangeID string
	// Public overrides never replace the original classification or retry evidence.
	UpstreamStatus  int
	PublicStatus    int
	PublicMessage   string
	RetrySuppressed bool
}

func (f Failure) Validate() error {
	if f.UpstreamStatus != 0 && (f.UpstreamStatus < 100 || f.UpstreamStatus > 599) {
		return fmt.Errorf("invalid upstream failure status")
	}
	if f.PublicStatus != 0 && (f.PublicStatus < 400 || f.PublicStatus > 599 || strings.TrimSpace(f.PublicMessage) == "") {
		return fmt.Errorf("invalid public failure override")
	}
	if !f.Class.valid() {
		return fmt.Errorf("invalid failure class %q", f.Class)
	}
	if f.Code == "" {
		return fmt.Errorf("failure code is required")
	}
	if !f.Retry.valid() {
		return fmt.Errorf("invalid retry scope %q", f.Retry)
	}
	if f.RetryAfter < 0 {
		return fmt.Errorf("retry after cannot be negative")
	}
	if !f.Liability.valid() {
		return fmt.Errorf("invalid provider liability %q", f.Liability)
	}
	if !f.Stage.valid() {
		return fmt.Errorf("invalid exchange stage %q", f.Stage)
	}
	return nil
}

type OutputSourceKind string

const (
	OutputSourceInline    OutputSourceKind = "inline"
	OutputSourceRemoteURL OutputSourceKind = "remote_url"
)

// OutputSource is a transient provider result consumed by Artifact Transfer.
// The caller owns Inline and must close it on every path.
type OutputSource struct {
	Kind      OutputSourceKind
	MediaType string
	Inline    io.ReadCloser
	URL       string
}

func (s OutputSource) Validate() error {
	if s.MediaType == "" {
		return fmt.Errorf("output source media type is required")
	}
	switch s.Kind {
	case OutputSourceInline:
		if s.Inline == nil {
			return fmt.Errorf("inline output source requires a stream")
		}
		if s.URL != "" {
			return fmt.Errorf("inline output source cannot contain a URL")
		}
	case OutputSourceRemoteURL:
		if s.URL == "" {
			return fmt.Errorf("remote output source requires a URL")
		}
		if s.Inline != nil {
			return fmt.Errorf("remote output source cannot contain a stream")
		}
	default:
		return fmt.Errorf("invalid output source kind %q", s.Kind)
	}
	return nil
}

type Completion struct {
	Outputs           []OutputSource
	RevisedPrompt     string
	ProviderRequestID string
	Usage             media.Usage
	TokenUsage        *media.TokenUsage
	UsageMeasurements []media.UsageMeasurement
	Warnings          []string
	ImageExtensions   []media.ImageExtension
	NativeResponse    *media.ProtocolPayload
	ImageTarget       *media.ImageTargetEvidence
}

func (c Completion) Validate() error {
	if err := c.TokenUsage.Validate(); err != nil {
		return fmt.Errorf("completion token usage: %w", err)
	}
	if err := media.ValidateImageExtensions(c.ImageExtensions); err != nil {
		return err
	}
	if err := c.NativeResponse.Validate(len(c.Outputs)); err != nil {
		return fmt.Errorf("native completion: %w", err)
	}
	if len(c.Outputs) == 0 && !c.NativeResponse.VariableImageOutputs() {
		return fmt.Errorf("completion requires at least one output source")
	}
	for index, output := range c.Outputs {
		if err := output.Validate(); err != nil {
			return fmt.Errorf("output source %d: %w", index, err)
		}
	}
	for index, measurement := range c.UsageMeasurements {
		if err := measurement.Validate(); err != nil {
			return fmt.Errorf("usage measurement %d: %w", index, err)
		}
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

type Submission struct {
	Disposition SubmissionDisposition
	Remote      *RemoteOperation
	Completion  *Completion
	Failure     *Failure
}

func (s Submission) Validate() error {
	switch s.Disposition {
	case SubmissionNotSent:
		if err := validateFailure(s.Failure, RetrySameAttempt, LiabilityNone); err != nil {
			return fmt.Errorf("not-sent submission: %w", err)
		}
		if s.Failure.Stage != ExchangeBeforeRequestWrite {
			return fmt.Errorf("not-sent submission must fail before request write")
		}
		if s.Remote != nil || s.Completion != nil {
			return fmt.Errorf("not-sent submission cannot contain a remote operation or completion")
		}
	case SubmissionCompleted:
		if s.Completion == nil {
			return fmt.Errorf("completed submission requires a completion")
		}
		if err := s.Completion.Validate(); err != nil {
			return err
		}
		if s.Remote != nil || s.Failure != nil {
			return fmt.Errorf("completed submission cannot contain a remote operation or failure")
		}
	case SubmissionAccepted:
		if s.Remote == nil {
			return fmt.Errorf("accepted submission requires a remote operation")
		}
		if err := s.Remote.Validate(); err != nil {
			return err
		}
		if s.Completion != nil || s.Failure != nil {
			return fmt.Errorf("accepted submission cannot contain a completion or failure")
		}
	case SubmissionRejected:
		if s.Failure == nil {
			return fmt.Errorf("rejected submission requires failure evidence")
		}
		if err := s.Failure.Validate(); err != nil {
			return err
		}
		if s.Failure.Liability != LiabilityNone {
			return fmt.Errorf("rejected submission must prove no provider liability")
		}
		if s.Failure.Stage != ExchangeResponseCompleted {
			return fmt.Errorf("rejected submission requires a complete provider response")
		}
		if s.Failure.Retry == RetrySameAttempt || s.Failure.Retry == RetryReconcile {
			return fmt.Errorf("rejected submission requires no retry or a new Attempt")
		}
		if s.Remote != nil || s.Completion != nil {
			return fmt.Errorf("rejected submission cannot contain a remote operation or completion")
		}
	case SubmissionAmbiguous:
		if s.Failure == nil {
			return fmt.Errorf("ambiguous submission requires failure evidence")
		}
		if err := s.Failure.Validate(); err != nil {
			return err
		}
		if s.Failure.Retry != RetryReconcile {
			return fmt.Errorf("ambiguous submission must require reconciliation")
		}
		if s.Failure.Liability == LiabilityNone {
			return fmt.Errorf("ambiguous submission cannot prove zero provider liability")
		}
		if s.Failure.Stage == ExchangeBeforeRequestWrite {
			return fmt.Errorf("ambiguous submission requires an exchange that might have reached the provider")
		}
		if s.Completion != nil {
			return fmt.Errorf("ambiguous submission cannot contain a completion")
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
	Disposition PollDisposition
	Completion  *Completion
	Failure     *Failure
	RetryAfter  time.Duration
}

func (r PollResult) Validate() error {
	if r.RetryAfter < 0 {
		return fmt.Errorf("poll retry after cannot be negative")
	}
	switch r.Disposition {
	case PollPending:
		if r.Completion != nil || r.Failure != nil {
			return fmt.Errorf("pending poll cannot contain a completion or failure")
		}
	case PollCompleted:
		if r.Completion == nil {
			return fmt.Errorf("completed poll requires a completion")
		}
		if err := r.Completion.Validate(); err != nil {
			return err
		}
		if r.Failure != nil {
			return fmt.Errorf("completed poll cannot contain a failure")
		}
	case PollFailed:
		if r.Failure == nil {
			return fmt.Errorf("failed poll requires failure evidence")
		}
		if err := r.Failure.Validate(); err != nil {
			return err
		}
		if r.Failure.Retry != RetryNone {
			return fmt.Errorf("terminal provider failure cannot authorize another submission")
		}
		if r.Completion != nil {
			return fmt.Errorf("failed poll cannot contain a completion")
		}
	case PollAmbiguous:
		if err := validateAmbiguousFailure(r.Failure); err != nil {
			return fmt.Errorf("ambiguous poll: %w", err)
		}
		if r.Completion != nil {
			return fmt.Errorf("ambiguous poll cannot contain a completion")
		}
	default:
		return fmt.Errorf("unknown poll disposition %q", r.Disposition)
	}
	return nil
}

// ReconciliationRequest identifies exactly one durable Attempt whose provider
// outcome must be established without creating another submission. Remote and
// ProviderRequestID contain only evidence already persisted for that Attempt.
type ReconciliationRequest struct {
	Execution         ExecutionSnapshot
	Remote            *RemoteOperation
	ProviderRequestID string
}

func (r ReconciliationRequest) Validate() error {
	if err := r.Execution.Validate(); err != nil {
		return err
	}
	if r.Remote != nil {
		if err := r.Remote.Validate(); err != nil {
			return err
		}
		if r.ProviderRequestID != "" && r.Remote.ProviderRequestID != "" &&
			r.ProviderRequestID != r.Remote.ProviderRequestID {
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

// Reconciliation is evidence about one existing Attempt. It can authorize a
// new exchange for that same Attempt only when NotAccepted proves that the
// original submission never created provider liability.
type Reconciliation struct {
	Disposition ReconciliationDisposition
	Remote      *RemoteOperation
	Completion  *Completion
	Failure     *Failure
	RetryAfter  time.Duration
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
		if r.Remote == nil {
			return fmt.Errorf("%s reconciliation requires a remote operation", r.Disposition)
		}
		if r.Completion != nil || r.Failure != nil {
			return fmt.Errorf("%s reconciliation cannot contain a completion or failure", r.Disposition)
		}
	case ReconciliationCompleted:
		if r.Completion == nil {
			return fmt.Errorf("completed reconciliation requires a completion")
		}
		if err := r.Completion.Validate(); err != nil {
			return err
		}
		if r.Failure != nil {
			return fmt.Errorf("completed reconciliation cannot contain a failure")
		}
	case ReconciliationNotAccepted:
		if err := validateFailure(r.Failure, RetrySameAttempt, LiabilityNone); err != nil {
			return fmt.Errorf("not-accepted reconciliation: %w", err)
		}
		if r.Failure.Stage != ExchangeResponseCompleted {
			return fmt.Errorf("not-accepted reconciliation requires complete provider response evidence")
		}
		if r.Remote != nil || r.Completion != nil {
			return fmt.Errorf("not-accepted reconciliation cannot contain a remote operation or completion")
		}
	case ReconciliationFailed:
		if r.Failure == nil {
			return fmt.Errorf("failed reconciliation requires failure evidence")
		}
		if err := r.Failure.Validate(); err != nil {
			return err
		}
		if r.Failure.Retry != RetryNone {
			return fmt.Errorf("failed reconciliation cannot authorize another submission")
		}
		if r.Completion != nil {
			return fmt.Errorf("failed reconciliation cannot contain a completion")
		}
	case ReconciliationCanceled:
		if r.Completion != nil {
			return fmt.Errorf("canceled reconciliation cannot contain a completion")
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
		if r.Completion != nil {
			return fmt.Errorf("%s reconciliation cannot contain a completion", r.Disposition)
		}
	default:
		return fmt.Errorf("unknown reconciliation disposition %q", r.Disposition)
	}
	return nil
}

// ReconciliationFromPoll reuses a provider's durable Remote Operation lookup
// without treating that lookup as a new submission.
func ReconciliationFromPoll(remote RemoteOperation, result PollResult) Reconciliation {
	if err := remote.Validate(); err != nil {
		closeCompletion(result.Completion)
		return NewReviewRequired("invalid_remote_operation", err.Error())
	}
	if err := result.Validate(); err != nil {
		closeCompletion(result.Completion)
		return NewReviewRequired("invalid_provider_contract", err.Error())
	}
	reconciliation := Reconciliation{Remote: &remote, RetryAfter: result.RetryAfter}
	switch result.Disposition {
	case PollPending:
		reconciliation.Disposition = ReconciliationPending
	case PollCompleted:
		reconciliation.Disposition = ReconciliationCompleted
		reconciliation.Completion = result.Completion
	case PollFailed:
		reconciliation.Disposition = ReconciliationFailed
		if result.Failure.Class == FailureCanceled {
			reconciliation.Disposition = ReconciliationCanceled
		}
		reconciliation.Failure = result.Failure
	case PollAmbiguous:
		reconciliation.Disposition = ReconciliationUnknown
		reconciliation.Failure = result.Failure
	}
	return reconciliation
}

// NewReviewRequired creates the conservative result used when an Adapter
// cannot prove whether an existing Attempt was accepted. It never authorizes
// Submit and deliberately preserves possible provider liability.
func NewReviewRequired(code, message string) Reconciliation {
	if code == "" {
		code = "provider_review_required"
	}
	return Reconciliation{
		Disposition: ReconciliationReviewRequired,
		Failure: &Failure{
			Class:     FailureInternal,
			Code:      code,
			Message:   message,
			Retry:     RetryReconcile,
			Liability: LiabilityPossible,
			Stage:     ExchangeRequestWriteStarted,
		},
	}
}

func closeCompletion(completion *Completion) {
	if completion == nil {
		return
	}
	for _, output := range completion.Outputs {
		if output.Inline != nil {
			_ = output.Inline.Close()
		}
	}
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
	Disposition CancellationDisposition
	Failure     *Failure
	RetryAfter  time.Duration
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
			return fmt.Errorf("not-sent cancellation must fail before request write")
		}
	case CancellationRequested, CancellationConfirmed, CancellationNotSupported,
		CancellationTooLate:
		if c.Failure != nil {
			return fmt.Errorf("%s cancellation cannot contain a failure", c.Disposition)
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

func validateFailure(failure *Failure, retry RetryScope, liability ProviderLiability) error {
	if failure == nil {
		return fmt.Errorf("failure evidence is required")
	}
	if err := failure.Validate(); err != nil {
		return err
	}
	if failure.Retry != retry {
		return fmt.Errorf("retry scope must be %s", retry)
	}
	if failure.Liability != liability {
		return fmt.Errorf("provider liability must be %s", liability)
	}
	return nil
}

func validateAmbiguousFailure(failure *Failure) error {
	if failure == nil {
		return fmt.Errorf("failure evidence is required")
	}
	if err := failure.Validate(); err != nil {
		return err
	}
	if failure.Retry != RetryReconcile {
		return fmt.Errorf("retry scope must be reconciliation")
	}
	if failure.Liability == LiabilityNone {
		return fmt.Errorf("provider liability must be possible or confirmed")
	}
	if failure.Stage == ExchangeBeforeRequestWrite {
		return fmt.Errorf("exchange must have possibly reached the provider")
	}
	return nil
}

// Executor owns one provider protocol. PlanSubmission must be a bounded pure
// calculation: it cannot contact the provider, decrypt a Credential, or read
// Artifact bytes. Submit may only be called for a lossless plan. Provider and
// transport failures are classified separately; raw errors never cross this
// seam. Routing and credential selection happen before this contract is
// invoked.
type Executor interface {
	PlanSubmission(CapabilitySnapshot) CapabilityDecision
	Submit(context.Context, ExecutionSnapshot) Submission
	Poll(context.Context, OperationContext) PollResult
	Cancel(context.Context, OperationContext) Cancellation
}

// EvidenceReconciler is an optional deep Adapter seam for providers that can
// investigate one existing Attempt by Remote Operation, provider request ID,
// or provider idempotency key. Implementations must never call Submit.
type EvidenceReconciler interface {
	Reconcile(context.Context, ReconciliationRequest) Reconciliation
}

// ExecutorResolver selects the immutable adapter/credential implementation
// for one execution snapshot. Resolution happens inside the Worker, after a
// durable Attempt has been prepared, and never changes the stored Route.
// Resolve is the legacy Submit-safe entry point: resolvers that also need to
// recover existing remote operations should implement PurposeAwareExecutorResolver.
type ExecutorResolver interface {
	Resolve(context.Context, ExecutionSnapshot) (Executor, error)
}

// ExecutorResolverFunc adapts a function to ExecutorResolver.
type ExecutorResolverFunc func(context.Context, ExecutionSnapshot) (Executor, error)

func (resolver ExecutorResolverFunc) Resolve(ctx context.Context, snapshot ExecutionSnapshot) (Executor, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: resolver is nil", ErrExecutorUnavailable)
	}
	return resolver(ctx, snapshot)
}

// ResolutionPurpose tells a resolver whether credential material will be used
// for a new provider Submit or only to inspect/control an already prepared
// Attempt. A disabled Channel or Credential must never be accepted for Submit,
// while existing remote work still needs Poll, Cancel, and Reconciliation.
type ResolutionPurpose string

const (
	ResolutionSubmit    ResolutionPurpose = "SUBMIT"
	ResolutionPoll      ResolutionPurpose = "POLL"
	ResolutionCancel    ResolutionPurpose = "CANCEL"
	ResolutionReconcile ResolutionPurpose = "RECONCILE"
)

func (purpose ResolutionPurpose) valid() bool {
	switch purpose {
	case ResolutionSubmit, ResolutionPoll, ResolutionCancel, ResolutionReconcile:
		return true
	default:
		return false
	}
}

// ResolutionRequest binds one immutable Attempt snapshot to the operation the
// Worker is about to perform. Purpose is mandatory so a purpose-aware resolver
// cannot accidentally treat a new Submit as recovery work.
type ResolutionRequest struct {
	Purpose   ResolutionPurpose
	Execution ExecutionSnapshot
}

func (request ResolutionRequest) Validate() error {
	if !request.Purpose.valid() {
		return fmt.Errorf("invalid provider resolution purpose %q", request.Purpose)
	}
	if err := request.Execution.Validate(); err != nil {
		return fmt.Errorf("provider execution snapshot: %w", err)
	}
	return nil
}

// PurposeAwareExecutorResolver can distinguish new provider submissions from
// recovery of an existing Attempt. It is optional so older in-process
// resolvers remain source compatible; they receive the same immutable snapshot
// through ExecutorResolver.Resolve.
type PurposeAwareExecutorResolver interface {
	ExecutorResolver
	ResolveFor(context.Context, ResolutionRequest) (Executor, error)
}

// PurposeAwareExecutorResolverFunc adapts a function to the purpose-aware
// resolver seam. Its legacy Resolve entry point is deliberately Submit-safe.
type PurposeAwareExecutorResolverFunc func(context.Context, ResolutionRequest) (Executor, error)

func (resolver PurposeAwareExecutorResolverFunc) Resolve(ctx context.Context, snapshot ExecutionSnapshot) (Executor, error) {
	return resolver.ResolveFor(ctx, ResolutionRequest{Purpose: ResolutionSubmit, Execution: snapshot})
}

func (resolver PurposeAwareExecutorResolverFunc) ResolveFor(ctx context.Context, request ResolutionRequest) (Executor, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: purpose-aware resolver is nil", ErrExecutorUnavailable)
	}
	return resolver(ctx, request)
}

// ResolveExecutor validates the explicit operation purpose and selects the
// strongest resolver contract available. Legacy resolvers remain usable, but
// only purpose-aware resolvers can apply different lifecycle policy to Submit
// and existing remote operations.
func ResolveExecutor(ctx context.Context, resolver ExecutorResolver, request ResolutionRequest) (Executor, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: resolver is nil", ErrExecutorUnavailable)
	}
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrExecutorUnavailable, err)
	}
	if purposeAware, ok := resolver.(PurposeAwareExecutorResolver); ok {
		return purposeAware.ResolveFor(ctx, request)
	}
	return resolver.Resolve(ctx, request.Execution)
}

// UnavailableResolver is the explicit default until a real provider adapter
// is configured. It prevents a running Worker from ever pretending that a
// request succeeded merely because the process is healthy.
type UnavailableResolver struct{}

func (UnavailableResolver) Resolve(context.Context, ExecutionSnapshot) (Executor, error) {
	return nil, ErrExecutorUnavailable
}
