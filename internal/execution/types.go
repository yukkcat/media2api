package execution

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

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/retrypolicy"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/scheduling"
)

var (
	ErrWorkSuperseded             = errors.New("execution work was superseded")
	ErrStateConflict              = errors.New("execution state changed concurrently")
	ErrRouteUnavailable           = errors.New("no active provider route is available")
	ErrRoutesCooling              = errors.New("all compatible provider routes are cooling")
	ErrCompletionTransferRequired = errors.New("provider completion requires durable Artifact Transfer")
	// ErrCompletionTransferIrrecoverable marks a completion transfer failure
	// which cannot recover by retrying its durable transfer evidence.
	ErrCompletionTransferIrrecoverable = errors.New("provider completion transfer is irrecoverable")
	ErrImageOutputContract             = fmt.Errorf("%w: image output contract", ErrCompletionTransferIrrecoverable)
	ErrProviderReviewNotRequired       = errors.New("provider evidence review is not required")
	ErrProviderReviewUnavailable       = errors.New("provider evidence review recovery is unavailable")
	ErrCapabilityRejectionUnavailable  = errors.New("provider capability rejection persistence is unavailable")
)

type RouteCooldownError struct {
	RetryAt time.Time
}

func (failure *RouteCooldownError) Error() string {
	if failure == nil {
		return ErrRoutesCooling.Error()
	}
	return fmt.Sprintf("%s until %s", ErrRoutesCooling, failure.RetryAt.UTC().Format(time.RFC3339Nano))
}

func (failure *RouteCooldownError) Unwrap() error { return ErrRoutesCooling }

func NewRouteCooldownError(retryAt time.Time) error {
	return &RouteCooldownError{RetryAt: retryAt.UTC()}
}

func RouteCooldownRetryAt(err error) (time.Time, bool) {
	var failure *RouteCooldownError
	if !errors.As(err, &failure) || failure == nil || failure.RetryAt.IsZero() {
		return time.Time{}, false
	}
	return failure.RetryAt.UTC(), true
}

type PlanAction string

const (
	PlanConsumed  PlanAction = "CONSUMED"
	PlanSubmit    PlanAction = "SUBMIT"
	PlanPoll      PlanAction = "POLL"
	PlanCancel    PlanAction = "CANCEL"
	PlanTransfer  PlanAction = "TRANSFER"
	PlanReconcile PlanAction = "RECONCILE"
	PlanFinalize  PlanAction = "FINALIZE"
	PlanWait      PlanAction = "WAIT"
)

func (action PlanAction) valid() bool {
	switch action {
	case PlanConsumed, PlanSubmit, PlanPoll, PlanCancel, PlanTransfer, PlanReconcile, PlanFinalize, PlanWait:
		return true
	default:
		return false
	}
}

type JobSnapshot struct {
	ID          string
	TenantID    string
	ClientKeyID string
	// ClientProtocol is the caller-facing protocol frozen at intake. Route
	// policy uses it to avoid applying Media2API response overrides to native
	// protocol contracts.
	ClientProtocol string

	PublicModelID      string
	ModelRevisionID    string
	SchedulingDomainID string
	Request            media.Request
	Delivery           string
	Status             job.Status
	Version            uint64
	CancelRequested    bool

	// Frozen by the first Route. SubmitCount counts durable authorizations,
	// including the initial call, across all Attempts and Channels.
	RetryPolicyFrozen    bool
	RetryEnabled         bool
	RetryLimit           *int
	RetryStatusCodes     string
	RetryRoutePreference string
	CooldownEnabled      bool
	CooldownStatusCodes  string
	CooldownSeconds      int
	SubmitCount          int64

	PartialOutputPolicy media.PartialOutputPolicy
	ExpectedOutputs     int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (snapshot JobSnapshot) Validate() error {
	for name, value := range map[string]string{
		"Job ID":            snapshot.ID,
		"Tenant ID":         snapshot.TenantID,
		"Client Key ID":     snapshot.ClientKeyID,
		"Public Model ID":   snapshot.PublicModelID,
		"Model Revision ID": snapshot.ModelRevisionID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if _, err := scheduling.ParseDomain(snapshot.SchedulingDomainID); err != nil {
		return err
	}

	if err := snapshot.Request.Validate(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	if snapshot.Version < 1 {
		return fmt.Errorf("Job version must be positive")
	}
	if snapshot.SubmitCount < 0 || snapshot.RetryLimit != nil &&
		(!snapshot.RetryPolicyFrozen || *snapshot.RetryLimit < 0 || *snapshot.RetryLimit > 100) {
		return fmt.Errorf("Job submission retry budget is invalid")
	}
	if snapshot.RetryPolicyFrozen {
		policy := retrypolicy.Policy{Enabled: snapshot.RetryEnabled, StatusCodes: snapshot.RetryStatusCodes}
		if snapshot.RetryLimit != nil {
			policy.MaxRetries = *snapshot.RetryLimit
		}
		if err := policy.Validate(); err != nil {
			return fmt.Errorf("Job submission retry policy is invalid: %w", err)
		}
		if snapshot.RetryRoutePreference != "ORIGINAL_CHANNEL_FIRST" && snapshot.RetryRoutePreference != "OTHER_CHANNELS_FIRST" && snapshot.RetryRoutePreference != "PRIORITY_WEIGHT" {
			return fmt.Errorf("Job retry route preference is invalid")
		}
		if snapshot.CooldownSeconds < 0 || snapshot.CooldownSeconds > 86400 || len(snapshot.CooldownStatusCodes) > 512 {
			return fmt.Errorf("Job cooldown policy is invalid")
		}
		if snapshot.CooldownStatusCodes != "" {
			if err := retrypolicy.ValidateStatusCodes(snapshot.CooldownStatusCodes); err != nil {
				return fmt.Errorf("Job cooldown policy is invalid: %w", err)
			}
		}
	}

	if snapshot.PartialOutputPolicy != media.PartialRequireAll && snapshot.PartialOutputPolicy != media.PartialAllowAvailable {
		return fmt.Errorf("Job partial output policy %q is invalid", snapshot.PartialOutputPolicy)
	}
	if snapshot.ExpectedOutputs < 1 {
		return fmt.Errorf("Job expected outputs must be positive")
	}

	if snapshot.CreatedAt.IsZero() || snapshot.UpdatedAt.Before(snapshot.CreatedAt) {
		return fmt.Errorf("Job timestamps are invalid")
	}
	return nil
}

// SubmitBudgetExhausted treats an unfrozen or nil retry policy as unlimited.
// Only a proven safe resubmission may be stopped using this predicate.
func (snapshot JobSnapshot) SubmitBudgetExhausted() bool {
	return snapshot.RetryPolicyFrozen && snapshot.RetryLimit != nil &&
		snapshot.SubmitCount > int64(*snapshot.RetryLimit)
}

// Each finished local image was a planned first submission rather than a
// retry. Only those completed units receive credit, so a failing first unit
// cannot consume the planned calls for the rest of the batch.
func (plan Plan) CompletedLocalUnits() int64 {
	if plan.Attempt == nil {
		return 0
	}
	return int64(max(plan.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex-1, 0))
}

func (plan Plan) SubmitBudgetExhausted() bool {
	budget := plan.Job
	budget.SubmitCount -= plan.CompletedLocalUnits()
	return budget.SubmitBudgetExhausted()
}

func (snapshot JobSnapshot) RetryAllowed(upstreamStatus int) bool {
	if !snapshot.RetryPolicyFrozen {
		return true
	}
	if !snapshot.RetryEnabled || upstreamStatus < 100 || upstreamStatus > 599 {
		return false
	}
	return (retrypolicy.Policy{Enabled: true, StatusCodes: snapshot.RetryStatusCodes}).Matches(upstreamStatus)
}

func failureStatus(failure *provider.Failure) int {
	if failure == nil {
		return 0
	}
	return failure.UpstreamStatus
}

type RouteSnapshot = routing.Snapshot

type AttemptSnapshot struct {
	ID                     string
	JobID                  string
	Sequence               int
	Status                 attempt.Status
	FailureRetry           provider.RetryScope
	Failure                *provider.Failure
	Version                uint64
	ReconciliationAttempts int
	Route                  RouteSnapshot
	ProviderIdempotencyKey string
	RemoteOperationID      string
	ProviderRequestID      string
	NextActionAt           time.Time
	SubmittedAt            time.Time
	TerminalAt             time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

func (snapshot AttemptSnapshot) Validate() error {
	if !canonicalULID(snapshot.ID) || !canonicalULID(snapshot.JobID) {
		return fmt.Errorf("Attempt and Job IDs must be canonical ULIDs")
	}
	if snapshot.Sequence < 1 || snapshot.Version < 1 {
		return fmt.Errorf("Attempt sequence and version must be positive")
	}
	if snapshot.ReconciliationAttempts < 0 {
		return fmt.Errorf("Attempt reconciliation count cannot be negative")
	}
	if err := snapshot.Route.Validate(); err != nil {
		return err
	}
	if snapshot.ProviderIdempotencyKey == "" {
		return fmt.Errorf("provider idempotency key is required")
	}
	if snapshot.Status == attempt.StatusAccepted && snapshot.RemoteOperationID == "" {
		return fmt.Errorf("accepted Attempt requires a Remote Operation ID")
	}
	if snapshot.Status == attempt.StatusReviewRequired && !snapshot.NextActionAt.IsZero() {
		return fmt.Errorf("review-required Attempt cannot have an automatic next action")
	}
	if snapshot.Status.IsTerminal() != !snapshot.TerminalAt.IsZero() {
		return fmt.Errorf("Attempt terminal status and timestamp disagree")
	}
	if snapshot.CreatedAt.IsZero() || snapshot.UpdatedAt.Before(snapshot.CreatedAt) {
		return fmt.Errorf("Attempt timestamps are invalid")
	}
	return nil
}

type Plan struct {
	Action   PlanAction
	Priority int
	Job      JobSnapshot
	Attempt  *AttemptSnapshot
}

func (plan Plan) Validate() error {
	if !plan.Action.valid() {
		return fmt.Errorf("execution plan action %q is invalid", plan.Action)
	}
	if plan.Priority < scheduling.MinimumPriority || plan.Priority > scheduling.MaximumPriority {
		return fmt.Errorf("execution plan priority is invalid")
	}
	if err := plan.Job.Validate(); err != nil {
		return err
	}
	if plan.Action == PlanConsumed {
		if plan.Attempt != nil {
			return fmt.Errorf("consumed execution plan cannot carry an Attempt")
		}
		return nil
	}
	if plan.Attempt == nil {
		return fmt.Errorf("execution plan %s requires an Attempt", plan.Action)
	}
	if err := plan.Attempt.Validate(); err != nil {
		return err
	}
	if plan.Attempt.JobID != plan.Job.ID {
		return fmt.Errorf("Attempt belongs to another Job")
	}
	return nil
}

func (plan Plan) ProviderExecution() (provider.ExecutionSnapshot, error) {
	if err := plan.Validate(); err != nil {
		return provider.ExecutionSnapshot{}, err
	}
	if plan.Action != PlanSubmit {
		return provider.ExecutionSnapshot{}, fmt.Errorf("execution plan action %s cannot submit", plan.Action)
	}
	return plan.providerExecutionSnapshot()
}

func (plan Plan) providerExecutionSnapshot() (provider.ExecutionSnapshot, error) {
	snapshot := provider.ExecutionSnapshot{
		DirectImageURL:         plan.AllowsDirectImageURL(),
		ProcessingPolicy:       plan.Attempt.Route.ProcessingPolicy.Clone(),
		TenantID:               plan.Job.TenantID,
		JobID:                  plan.Job.ID,
		AttemptID:              plan.Attempt.ID,
		Protocol:               plan.Attempt.Route.Protocol,
		ChannelID:              plan.Attempt.Route.ChannelID,
		CredentialID:           plan.Attempt.Route.CredentialID,
		UpstreamModelID:        plan.Attempt.Route.UpstreamModelID,
		AdapterRevision:        plan.Attempt.Route.AdapterRevision,
		TemplateRevision:       plan.Attempt.Route.TemplateRevision,
		ProviderIdempotencyKey: plan.Attempt.ProviderIdempotencyKey,
		Request:                plan.Job.Request,
		ResponseRules:          plan.Attempt.Route.ResponseRules,
	}
	effective, err := plan.EffectiveRequest()
	if err != nil {
		return provider.ExecutionSnapshot{}, err
	}
	snapshot.Request = effective
	if err := snapshot.Validate(); err != nil {
		return provider.ExecutionSnapshot{}, err
	}
	return snapshot, nil
}

// EffectiveRequest is the frozen supplier intent. The Job retains caller intent.
func (plan Plan) EffectiveRequest() (media.Request, error) {
	applyPolicy := func(effective media.Request) (media.Request, error) {
		return channelpolicy.SupplierImageRequest(effective, plan.Attempt.Route.ProcessingPolicy.Media), nil
	}

	if frozen := plan.Attempt.Route.ImageRules; frozen != nil && len(frozen.Rules) > 0 {
		effective, _, err := media.ApplyImageRules(plan.Job.Request, frozen.Rules)
		if err != nil {
			return media.Request{}, err
		}
		if frozen.ImageRequest == nil {
			return media.Request{}, fmt.Errorf("missing effective image rule snapshot")
		}
		normalize := func(value any) any {
			raw, _ := json.Marshal(value)
			var decoded any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			_ = decoder.Decode(&decoded)
			return decoded
		}
		if !reflect.DeepEqual(normalize(effective.ImageContract), normalize(frozen.ImageRequest)) {
			return media.Request{}, fmt.Errorf("inconsistent effective image rule snapshot")
		}
		return applyPolicy(effective)
	}
	return applyPolicy(plan.Job.Request)
}

func (plan Plan) ProviderOperation() (provider.OperationContext, error) {
	if err := plan.Validate(); err != nil {
		return provider.OperationContext{}, err
	}
	if plan.Action != PlanPoll && plan.Action != PlanCancel && plan.Action != PlanReconcile {
		return provider.OperationContext{}, fmt.Errorf("execution plan action %s cannot address a Remote Operation", plan.Action)
	}
	if plan.Attempt.RemoteOperationID == "" {
		return provider.OperationContext{}, fmt.Errorf("execution plan has no Remote Operation ID")
	}
	execution, err := plan.providerExecutionSnapshot()
	if err != nil {
		return provider.OperationContext{}, err
	}
	operation := provider.OperationContext{
		Execution: execution,
		Remote: provider.RemoteOperation{
			ID:                plan.Attempt.RemoteOperationID,
			ProviderRequestID: plan.Attempt.ProviderRequestID,
		},
	}
	if err := operation.Validate(); err != nil {
		return provider.OperationContext{}, err
	}
	return operation, nil
}

// ProviderReconciliation exposes only the immutable identity and evidence of
// the current Attempt. Unlike ProviderExecution it can never authorize Submit.
func (plan Plan) ProviderReconciliation() (provider.ReconciliationRequest, error) {
	if err := plan.Validate(); err != nil {
		return provider.ReconciliationRequest{}, err
	}
	if plan.Action != PlanReconcile {
		return provider.ReconciliationRequest{}, fmt.Errorf("execution plan action %s cannot reconcile", plan.Action)
	}
	execution, err := plan.providerExecutionSnapshot()
	if err != nil {
		return provider.ReconciliationRequest{}, err
	}
	request := provider.ReconciliationRequest{
		Execution:         execution,
		ProviderRequestID: plan.Attempt.ProviderRequestID,
	}
	if plan.Attempt.RemoteOperationID != "" {
		request.Remote = &provider.RemoteOperation{
			ID:                plan.Attempt.RemoteOperationID,
			ProviderRequestID: plan.Attempt.ProviderRequestID,
		}
	}
	if err := request.Validate(); err != nil {
		return provider.ReconciliationRequest{}, err
	}
	return request, nil
}

func (plan Plan) PermitRequest() (scheduling.PermitRequest, error) {
	if err := plan.Validate(); err != nil {
		return scheduling.PermitRequest{}, err
	}
	if plan.Action != PlanSubmit {
		return scheduling.PermitRequest{}, fmt.Errorf("execution plan action %s cannot acquire submit permits", plan.Action)
	}
	return plan.permitRequest()
}

func (plan Plan) PermitRequestForActiveAttempt() (scheduling.PermitRequest, error) {
	if err := plan.Validate(); err != nil {
		return scheduling.PermitRequest{}, err
	}
	switch plan.Action {
	case PlanPoll, PlanCancel, PlanTransfer, PlanReconcile:
	default:
		return scheduling.PermitRequest{}, fmt.Errorf("execution plan action %s has no active remote permits", plan.Action)
	}
	if plan.Attempt.Status.IsTerminal() {
		return scheduling.PermitRequest{}, fmt.Errorf("terminal Attempt has no active remote permits")
	}
	return plan.permitRequest()
}

func (plan Plan) permitRequest() (scheduling.PermitRequest, error) {
	route := plan.Attempt.Route
	request := scheduling.PermitRequest{
		Domain:    plan.Job.SchedulingDomainID,
		AttemptID: plan.Attempt.ID,
		Permits:   scheduling.ChannelPermits(route.ChannelID, plan.Job.PublicModelID, route.UpstreamModelID, route.MaxChannelRemoteOperations),
	}
	if err := request.Validate(); err != nil {
		return scheduling.PermitRequest{}, err
	}
	return request, nil
}

type PrepareRequest struct {
	Work                              scheduling.WorkItem
	AttemptID                         string
	JobEventID                        string
	AttemptEventID                    string
	CapabilityRejectionJobEventID     string
	CapabilityRejectionAttemptEventID string
	OutboxID                          string
	Now                               time.Time
}

func (request PrepareRequest) Validate() error {
	if err := request.Work.Validate(); err != nil {
		return err
	}
	if request.Work.Action != scheduling.ActionExecute {
		return fmt.Errorf("Execution Module only accepts EXECUTE Work Items")
	}
	for name, value := range map[string]string{
		"Attempt ID":       request.AttemptID,
		"Job event ID":     request.JobEventID,
		"Attempt event ID": request.AttemptEventID,
		"Outbox ID":        request.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if request.Now.IsZero() {
		return fmt.Errorf("execution preparation time is required")
	}
	for name, value := range map[string]string{
		"capability rejection Job event ID":     request.CapabilityRejectionJobEventID,
		"capability rejection Attempt event ID": request.CapabilityRejectionAttemptEventID,
	} {
		if value != "" && !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID when provided", name)
		}
	}
	return nil
}

type SubmitAuthorization struct {
	Plan           Plan
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	Now            time.Time
}

func (authorization SubmitAuthorization) Validate() error {
	if err := authorization.Plan.Validate(); err != nil {
		return err
	}
	if authorization.Plan.Action != PlanSubmit {
		return fmt.Errorf("only a Submit plan can be authorized")
	}
	for name, value := range map[string]string{
		"Job event ID":     authorization.JobEventID,
		"Attempt event ID": authorization.AttemptEventID,
		"Outbox ID":        authorization.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if authorization.Now.IsZero() {
		return fmt.Errorf("submit authorization time is required")
	}
	return nil
}

type SubmissionCommit struct {
	Plan           Plan
	Submission     provider.Submission
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	NextActionAt   time.Time
	Now            time.Time
}

func (commit SubmissionCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanSubmit || commit.Plan.Attempt.Status != attempt.StatusSubmitting {
		return fmt.Errorf("submission commit requires an authorized submitting Attempt")
	}
	if err := commit.Submission.Validate(); err != nil {
		return fmt.Errorf("provider submission: %w", err)
	}
	if commit.Submission.Disposition == provider.SubmissionCompleted {
		return ErrCompletionTransferRequired
	}
	for name, value := range map[string]string{
		"Job event ID":     commit.JobEventID,
		"Attempt event ID": commit.AttemptEventID,
		"Outbox ID":        commit.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() || commit.NextActionAt.IsZero() || commit.NextActionAt.Before(commit.Now) {
		return fmt.Errorf("submission commit timestamps are invalid")
	}
	return nil
}

type SubmissionResult struct {
	Plan           Plan
	ReleasePermits bool
	NextActionAt   time.Time
}

// CapabilityRejectionCommit persists a local planning rejection from CREATED
// directly to the terminal Attempt/Job finalization path. It is deliberately
// separate from SubmissionNotSent: no remote permits were acquired, no Submit
// authorization occurred, and retrying the same frozen Route cannot help.
type CapabilityRejectionCommit struct {
	Plan           Plan
	Issue          provider.CapabilityIssue
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	Now            time.Time
}

func (commit CapabilityRejectionCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanSubmit || commit.Plan.Attempt.Status != attempt.StatusCreated {
		return fmt.Errorf("capability rejection requires a created Submit Attempt")
	}
	if err := commit.Issue.Validate(); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"Job event ID": commit.JobEventID, "Attempt event ID": commit.AttemptEventID, "Outbox ID": commit.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() {
		return fmt.Errorf("capability rejection time is required")
	}
	return nil
}

type CapabilityRejectionRepository interface {
	CommitCapabilityRejection(context.Context, CapabilityRejectionCommit) (SubmissionResult, error)
}

type PollCommit struct {
	Plan           Plan
	Poll           provider.PollResult
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	NextActionAt   time.Time
	Now            time.Time
}

func (commit PollCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanPoll || commit.Plan.Attempt.Status != attempt.StatusAccepted ||
		commit.Plan.Job.Status != job.StatusProviderPending {
		return fmt.Errorf("poll commit requires an accepted Provider Pending plan")
	}
	if err := commit.Poll.Validate(); err != nil {
		return fmt.Errorf("provider poll: %w", err)
	}
	if commit.Poll.Disposition == provider.PollCompleted {
		return ErrCompletionTransferRequired
	}
	for name, value := range map[string]string{
		"Job event ID":     commit.JobEventID,
		"Attempt event ID": commit.AttemptEventID,
		"Outbox ID":        commit.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() || commit.NextActionAt.IsZero() || commit.NextActionAt.Before(commit.Now) {
		return fmt.Errorf("poll commit timestamps are invalid")
	}
	return nil
}

type PollCommitResult struct {
	Plan           Plan
	ReleasePermits bool
	NextActionAt   time.Time
}

// CancellationCommit persists one classified provider cancellation exchange.
// The provider call has already returned, but remote permits remain held until
// this commit proves that the Remote Operation is durably terminal.
type CancellationCommit struct {
	Plan           Plan
	Cancellation   provider.Cancellation
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	NextActionAt   time.Time
	Now            time.Time
}

func (commit CancellationCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanCancel || commit.Plan.Attempt.Status != attempt.StatusCancelRequested ||
		commit.Plan.Job.Status != job.StatusCancelRequested || !commit.Plan.Job.CancelRequested {
		return fmt.Errorf("cancellation commit requires a cancel-requested Job and Attempt")
	}
	if commit.Plan.Attempt.RemoteOperationID == "" {
		return fmt.Errorf("cancellation commit requires a Remote Operation ID")
	}
	if err := commit.Cancellation.Validate(); err != nil {
		return fmt.Errorf("provider cancellation: %w", err)
	}
	for name, value := range map[string]string{
		"Job event ID":     commit.JobEventID,
		"Attempt event ID": commit.AttemptEventID,
		"Outbox ID":        commit.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() || commit.NextActionAt.IsZero() || commit.NextActionAt.Before(commit.Now) {
		return fmt.Errorf("cancellation commit timestamps are invalid")
	}
	return nil
}

type CancellationResult struct {
	Plan           Plan
	ReleasePermits bool
	NextActionAt   time.Time
}

// ReconciliationCommit persists one evidence lookup for an existing Attempt.
// It never creates an Attempt and never authorizes a provider submission.
type ReconciliationCommit struct {
	Plan           Plan
	Reconciliation provider.Reconciliation
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	NextActionAt   time.Time
	Now            time.Time
}

func (commit ReconciliationCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanReconcile {
		return fmt.Errorf("reconciliation commit requires a Reconcile plan")
	}
	switch commit.Plan.Attempt.Status {
	case attempt.StatusSubmitting, attempt.StatusAmbiguous, attempt.StatusCancelRequested:
	default:
		return fmt.Errorf("Attempt status %s cannot be reconciled", commit.Plan.Attempt.Status)
	}
	if err := commit.Reconciliation.Validate(); err != nil {
		return fmt.Errorf("provider reconciliation: %w", err)
	}
	if commit.Reconciliation.Disposition == provider.ReconciliationCompleted {
		return ErrCompletionTransferRequired
	}
	for name, value := range map[string]string{
		"Job event ID":     commit.JobEventID,
		"Attempt event ID": commit.AttemptEventID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() {
		return fmt.Errorf("reconciliation commit timestamps are invalid")
	}
	if commit.Reconciliation.Disposition == provider.ReconciliationReviewRequired {
		if commit.OutboxID != "" || !commit.NextActionAt.IsZero() {
			return fmt.Errorf("review-required reconciliation must be parked without an Outbox or next action")
		}
		return nil
	}
	if !canonicalULID(commit.OutboxID) {
		return fmt.Errorf("Outbox ID must be a canonical ULID")
	}
	if commit.NextActionAt.IsZero() || commit.NextActionAt.Before(commit.Now) {
		return fmt.Errorf("reconciliation commit timestamps are invalid")
	}
	return nil
}

type ReconciliationResult struct {
	Plan           Plan
	ReleasePermits bool
	NextActionAt   time.Time
}

// ReconcileRepository is optional so lightweight Repository Adapters remain
// useful while production persistence can provide the atomic recovery path.
type ReconcileRepository interface {
	CommitReconciliation(context.Context, ReconciliationCommit) (ReconciliationResult, error)
}

// ProviderReviewResume reactivates one parked evidence review. It authorizes
// another Reconciliation lookup, never another provider submission.
type ProviderReviewResume struct {
	TenantID       string
	JobID          string
	Actor          string
	Reason         string
	Priority       int
	JobEventID     string
	AttemptEventID string
	OutboxID       string
	Now            time.Time
}

func (request ProviderReviewResume) Validate() error {
	if !canonicalULID(request.TenantID) || !canonicalULID(request.JobID) {
		return fmt.Errorf("Provider Review Tenant and Job IDs must be canonical ULIDs")
	}
	for name, value := range map[string]string{
		"Actor":  request.Actor,
		"Reason": request.Reason,
	} {
		if strings.TrimSpace(value) != value || value == "" {
			return fmt.Errorf("Provider Review %s must be non-empty and trimmed", name)
		}
	}
	if len(request.Actor) > 128 || len(request.Reason) > 1024 {
		return fmt.Errorf("Provider Review Actor or Reason is too long")
	}
	if request.Priority < scheduling.MinimumPriority || request.Priority > scheduling.MaximumPriority {
		return fmt.Errorf("Provider Review priority is invalid")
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
		return fmt.Errorf("Provider Review resume time is required")
	}
	return nil
}

type ProviderReviewResumeResult struct {
	JobID           string
	AttemptID       string
	JobStatus       job.Status
	AttemptStatus   attempt.Status
	JobVersion      uint64
	AttemptVersion  uint64
	CancelRequested bool
	ResumedAt       time.Time
}

type ProviderReviewRepository interface {
	ResumeProviderReview(context.Context, ProviderReviewResume) (ProviderReviewResumeResult, error)
}

type CompletionProcessingResult struct {
	Plan           Plan
	Result         media.Result
	ReleasePermits bool
}

const (
	CompletionTransferFailureCode     = "artifact_completion_source_unavailable"
	CompletionTransferFailureMessage  = "completion staging source is no longer available"
	ImageOutputContractFailureCode    = "image_output_contract_mismatch"
	ImageOutputContractFailureMessage = "The generated image does not meet the requested output requirements"
)

// CompletionTransferFailureCommit closes an irrecoverable Artifact transfer.
// It transitions the Attempt to FAILED and
// leaves the Job in FINALIZING so the normal finalizer can publish the Job's
// terminal status and audit events.
type CompletionTransferFailureCommit struct {
	Plan                   Plan
	OutputContractMismatch bool
	Diagnostic             string
	JobEventID             string
	AttemptEventID         string
	OutboxID               string
	Now                    time.Time
}

func (commit CompletionTransferFailureCommit) Validate() error {
	if err := commit.Plan.Validate(); err != nil {
		return err
	}
	if commit.Plan.Action != PlanTransfer || commit.Plan.Job.Status != job.StatusStoringArtifacts ||
		commit.Plan.Attempt.Status != attempt.StatusCompletionPending {
		return fmt.Errorf("irrecoverable completion transfer requires a storing-artifacts Job and pending Attempt")
	}
	for name, value := range map[string]string{
		"Job event ID": commit.JobEventID, "Attempt event ID": commit.AttemptEventID, "Outbox ID": commit.OutboxID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if commit.Now.IsZero() {
		return fmt.Errorf("irrecoverable completion transfer time is required")
	}
	return nil
}

type CompletionTransferFailureResult struct {
	Plan           Plan
	ReleasePermits bool
}

func (result CompletionTransferFailureResult) Validate() error {
	if err := result.Plan.Validate(); err != nil {
		return err
	}
	if result.Plan.Action != PlanFinalize || result.Plan.Job.Status != job.StatusFinalizing ||
		result.Plan.Attempt.Status != attempt.StatusFailed {
		return fmt.Errorf("irrecoverable completion transfer must produce a failed finalization plan")
	}
	if !result.ReleasePermits {
		return fmt.Errorf("irrecoverable completion transfer must release remote permits")
	}
	return nil
}

type CompletionTransferFailureRepository interface {
	CommitCompletionTransferFailure(context.Context, CompletionTransferFailureCommit) (CompletionTransferFailureResult, error)
}

func (result CompletionProcessingResult) Validate() error {
	if err := result.Plan.Validate(); err != nil {
		return err
	}
	local := result.Plan.Attempt.Route.ProcessingPolicy.Media
	continuing := local.LocalImageIndex > 0 && local.LocalImageIndex < local.LocalImageTotal &&
		result.Plan.Action == PlanWait && result.Plan.Job.Status == job.StatusRunning
	finalizing := result.Plan.Action == PlanFinalize && result.Plan.Job.Status == job.StatusFinalizing
	if (!continuing && !finalizing) || result.Plan.Attempt.Status != attempt.StatusSucceeded {
		return fmt.Errorf("durable Completion must finalize a successful Attempt")
	}
	if !result.ReleasePermits {
		return fmt.Errorf("durable Completion must release remote permits")
	}
	actual := len(result.Result.Artifacts)
	native := result.Result.NativeResponse
	if finalizing && local.LocalImageTotal > 0 {
		count, err := native.FinalImageCount(actual)
		if contract := result.Result.ImageContract; contract != nil {
			count = 0
			for _, group := range contract.Groups {
				for _, part := range group.Parts {
					if part.Type == "image" && part.Role == "final" {
						count++
					}
				}
			}
		}
		if err != nil {
			return fmt.Errorf("count durable local Completion images: %w", err)
		}
		if !result.Plan.Job.CancelRequested || count >= local.LocalImageTotal || local.LocalImageIndex == local.LocalImageTotal {
			if local.LocalCountOverflowMode == "KEEP_ALL" {
				if count < local.LocalImageTotal {
					return fmt.Errorf("durable local Completion has %d final images, expected at least %d", count, local.LocalImageTotal)
				}
			} else if count != local.LocalImageTotal {
				return fmt.Errorf("durable local Completion has %d final images, expected %d", count, local.LocalImageTotal)
			}
		} else if err := result.Plan.ValidateOutputCount(actual, native, result.Result.ImageTarget); err != nil {
			return fmt.Errorf("durable Completion output count: %w", err)
		}
	} else if err := result.Plan.ValidateOutputCount(actual, native, result.Result.ImageTarget); err != nil {
		return fmt.Errorf("durable Completion output count: %w", err)
	}
	seen := make(map[string]struct{}, actual)
	for position, artifact := range result.Result.Artifacts {
		if !canonicalULID(artifact.ArtifactID) || strings.TrimSpace(artifact.MediaType) == "" || (!artifact.External && artifact.SizeBytes < 1) ||
			artifact.Width < 0 || artifact.Height < 0 {
			return fmt.Errorf("durable Completion Artifact %d is invalid", position)
		}
		if artifact.External && (result.Plan.Job.Request.Kind != media.KindImage || artifact.SizeBytes != 0 || artifact.Width != 0 || artifact.Height != 0) {
			return fmt.Errorf("external image output cannot claim verified bytes or dimensions")
		}
		if !artifact.External && result.Plan.Job.Request.Kind == media.KindImage && (artifact.Width < 1 || artifact.Height < 1) {
			return fmt.Errorf("durable Completion image Artifact %d requires positive dimensions", position)
		}
		if _, duplicate := seen[artifact.ArtifactID]; duplicate {
			return fmt.Errorf("durable Completion contains duplicate Artifact %q", artifact.ArtifactID)
		}
		seen[artifact.ArtifactID] = struct{}{}
	}
	if result.Result.Usage.InputUnits < 0 || result.Result.Usage.OutputUnits < 0 {
		return fmt.Errorf("durable Completion usage cannot be negative")
	}
	if err := result.Result.TokenUsage.Validate(); err != nil {
		return fmt.Errorf("durable Completion token usage: %w", err)
	}
	for index, measurement := range result.Result.UsageMeasurements {
		if err := measurement.Validate(); err != nil {
			return fmt.Errorf("durable Completion usage measurement %d: %w", index, err)
		}
	}
	return nil
}

// CompletionProcessor stages transient provider output, persists the durable
// transfer hand-off, and may finish the transfer in the same action. Process
// is synchronous and must consume no OutputSource after it returns; the
// Execution Module closes all inline streams.
type CompletionProcessor interface {
	Process(context.Context, Plan, provider.Completion) (CompletionProcessingResult, error)
}

// CompletionTransferProcessor resumes only from durable staging evidence. It
// must never query or submit to the provider.
type CompletionTransferProcessor interface {
	Transfer(context.Context, Plan) (CompletionProcessingResult, error)
}

// FinalizeRequest atomically commits the terminal Job and its events after
// provider execution and durable Artifact Transfer have completed.
type FinalizeRequest struct {
	Plan           Plan
	JobEventID     string
	AttemptEventID string

	Now time.Time
}

func (request FinalizeRequest) Validate() error {
	if err := request.Plan.Validate(); err != nil {
		return err
	}
	if request.Plan.Action != PlanFinalize || request.Plan.Job.Status != job.StatusFinalizing ||
		request.Plan.Attempt == nil || !request.Plan.Attempt.Status.IsTerminal() {
		return fmt.Errorf("finalization requires a terminal Attempt and FINALIZING Job")
	}
	for name, value := range map[string]string{
		"Job event ID":     request.JobEventID,
		"Attempt event ID": request.AttemptEventID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if request.Now.IsZero() {
		return fmt.Errorf("finalization time is required")
	}
	return nil
}

type FinalizeResult struct {
	JobStatus job.Status
}

func (result FinalizeResult) Validate() error {
	if result.JobStatus != job.StatusSucceeded && result.JobStatus != job.StatusFailed &&
		result.JobStatus != job.StatusCanceled {
		return fmt.Errorf("invalid finalization Job status %q", result.JobStatus)
	}
	return nil
}

// FinalizerRepository is optional to keep the provider execution seam useful
// for lightweight adapters and unit tests. Production PostgreSQL repositories
// implement it so FINALIZE is never left as an unhandled Work Item.
type FinalizerRepository interface {
	Finalize(context.Context, FinalizeRequest) (FinalizeResult, error)
}

type Repository interface {
	Prepare(context.Context, PrepareRequest) (Plan, error)
	AuthorizeSubmit(context.Context, SubmitAuthorization) (Plan, error)
	CommitSubmission(context.Context, SubmissionCommit) (SubmissionResult, error)
	CommitPoll(context.Context, PollCommit) (PollCommitResult, error)
	CommitCancellation(context.Context, CancellationCommit) (CancellationResult, error)
}

func SubmissionTransition(submission provider.Submission) (attempt.Status, job.Status, bool, error) {
	if err := submission.Validate(); err != nil {
		return "", "", false, err
	}
	switch submission.Disposition {
	case provider.SubmissionNotSent:
		if submission.Failure.RetrySuppressed {
			return attempt.StatusRejected, job.StatusFinalizing, true, nil
		}
		return attempt.StatusSubmitRetryWait, job.StatusRetryWait, true, nil
	case provider.SubmissionAccepted:
		return attempt.StatusAccepted, job.StatusProviderPending, false, nil
	case provider.SubmissionRejected:
		if submission.Failure.Retry == provider.RetryNone || submission.Failure.RetrySuppressed {
			return attempt.StatusRejected, job.StatusFinalizing, true, nil
		}
		return attempt.StatusRetryableFailed, job.StatusRetryWait, true, nil
	case provider.SubmissionAmbiguous:
		return attempt.StatusAmbiguous, job.StatusReconciling, false, nil
	case provider.SubmissionCompleted:
		return "", "", false, ErrCompletionTransferRequired
	default:
		return "", "", false, fmt.Errorf("unsupported submission disposition %q", submission.Disposition)
	}
}

func PollTransition(result provider.PollResult) (attempt.Status, job.Status, bool, error) {
	if err := result.Validate(); err != nil {
		return "", "", false, err
	}
	switch result.Disposition {
	case provider.PollPending:
		return attempt.StatusAccepted, job.StatusProviderPending, false, nil
	case provider.PollFailed:
		if result.Failure.Class == provider.FailureCanceled {
			return attempt.StatusCanceled, job.StatusFinalizing, true, nil
		}
		return attempt.StatusFailed, job.StatusFinalizing, true, nil
	case provider.PollAmbiguous:
		return attempt.StatusAmbiguous, job.StatusReconciling, false, nil
	case provider.PollCompleted:
		return "", "", false, ErrCompletionTransferRequired
	default:
		return "", "", false, fmt.Errorf("unsupported poll disposition %q", result.Disposition)
	}
}

// CancellationTransition deliberately distinguishes cancellation delivery
// from Remote Operation termination. A delivered request that is merely
// requested, unsupported, or too late resumes Poll; only confirmed termination
// is safe to finalize and release remote permits.
func CancellationTransition(result provider.Cancellation) (attempt.Status, job.Status, bool, error) {
	if err := result.Validate(); err != nil {
		return "", "", false, err
	}
	switch result.Disposition {
	case provider.CancellationNotSent:
		return attempt.StatusCancelRequested, job.StatusCancelRequested, false, nil
	case provider.CancellationRequested, provider.CancellationNotSupported, provider.CancellationTooLate:
		return attempt.StatusAccepted, job.StatusProviderPending, false, nil
	case provider.CancellationConfirmed:
		return attempt.StatusCanceled, job.StatusFinalizing, true, nil
	case provider.CancellationAmbiguous:
		return attempt.StatusAmbiguous, job.StatusReconciling, false, nil
	default:
		return "", "", false, fmt.Errorf("unsupported cancellation disposition %q", result.Disposition)
	}
}

// ReconciliationTransition is the sole policy that can turn external
// evidence into recovery state. In particular, only NotAccepted authorizes
// another Submit for the same immutable Attempt identity.
func ReconciliationTransition(plan Plan, result provider.Reconciliation) (attempt.Status, job.Status, bool, error) {
	if err := plan.Validate(); err != nil {
		return "", "", false, err
	}
	if plan.Action != PlanReconcile {
		return "", "", false, fmt.Errorf("execution plan action %s cannot reconcile", plan.Action)
	}
	if err := result.Validate(); err != nil {
		return "", "", false, err
	}
	if plan.Attempt.RemoteOperationID != "" && result.Remote != nil &&
		plan.Attempt.RemoteOperationID != result.Remote.ID {
		return "", "", false, fmt.Errorf("reconciliation Remote Operation does not belong to the Attempt")
	}
	if plan.Attempt.ProviderRequestID != "" && result.Remote != nil &&
		result.Remote.ProviderRequestID != "" && plan.Attempt.ProviderRequestID != result.Remote.ProviderRequestID {
		return "", "", false, fmt.Errorf("reconciliation provider request does not belong to the Attempt")
	}
	switch result.Disposition {
	case provider.ReconciliationAccepted, provider.ReconciliationPending:
		if plan.Job.CancelRequested {
			return attempt.StatusCancelRequested, job.StatusCancelRequested, false, nil
		}
		return attempt.StatusAccepted, job.StatusProviderPending, false, nil
	case provider.ReconciliationNotAccepted:
		if plan.Job.CancelRequested {
			return attempt.StatusCanceled, job.StatusFinalizing, true, nil
		}
		if !plan.Job.RetryAllowed(failureStatus(result.Failure)) || plan.SubmitBudgetExhausted() {
			return attempt.StatusRejected, job.StatusFinalizing, true, nil
		}
		return attempt.StatusSubmitRetryWait, job.StatusRetryWait, true, nil
	case provider.ReconciliationFailed:
		return attempt.StatusFailed, job.StatusFinalizing, true, nil
	case provider.ReconciliationCanceled:
		return attempt.StatusCanceled, job.StatusFinalizing, true, nil
	case provider.ReconciliationUnknown:
		return attempt.StatusAmbiguous, job.StatusReconciling, false, nil
	case provider.ReconciliationReviewRequired:
		return attempt.StatusReviewRequired, job.StatusReviewRequired, false, nil
	case provider.ReconciliationCompleted:
		return "", "", false, ErrCompletionTransferRequired
	default:
		return "", "", false, fmt.Errorf("unsupported reconciliation disposition %q", result.Disposition)
	}
}

func PlanActionFor(jobStatus job.Status, attemptStatus attempt.Status) (PlanAction, error) {
	switch attemptStatus {
	case attempt.StatusCreated, attempt.StatusSubmitRetryWait:
		return PlanSubmit, nil
	case attempt.StatusAccepted:
		return PlanPoll, nil
	case attempt.StatusCompletionPending:
		return PlanTransfer, nil
	case attempt.StatusCancelRequested:
		return PlanCancel, nil
	case attempt.StatusSubmitting, attempt.StatusAmbiguous:
		return PlanReconcile, nil
	case attempt.StatusReviewRequired:
		return PlanWait, nil
	case attempt.StatusSucceeded, attempt.StatusRejected, attempt.StatusRetryableFailed,
		attempt.StatusFailed, attempt.StatusCanceled:
		return PlanFinalize, nil
	default:
		return "", fmt.Errorf("Attempt status %q has no execution action for Job status %q", attemptStatus, jobStatus)
	}
}

func canonicalULID(value string) bool {
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}
