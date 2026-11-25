// Package pluginbridge connects the public v1 Provider contract to the
// trusted, process-local provider Executor seam.
//
// The bridge is deliberately conservative. Provider output bytes cross into
// Core only through bounded streams and are persisted by the host Artifact
// Processor; plugins never mint Artifact IDs, URLs, or storage keys.
package pluginbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

var (
	// ErrNilProvider is returned by New when a delegate is absent, including a
	// typed-nil implementation hidden inside a plugin.Provider interface.
	ErrNilProvider = errors.New("plugin bridge provider is nil")

	// ErrArtifactHostUnavailable means an Artifact-aware Provider could not be
	// given the host capability required for this lifecycle call. No provider
	// exchange has started when this is returned from Submit.
	ErrArtifactHostUnavailable = errors.New("plugin artifact host is unavailable")

	// ErrArtifactOutputTooLarge is returned by a mapped output stream when the
	// provider produces more bytes than the host policy permits. The stream is
	// closed before the error is returned.
	ErrArtifactOutputTooLarge = errors.New("plugin artifact output exceeds host limit")

	// ErrArtifactOutputEmpty identifies a provider output stream that reaches
	// EOF without yielding a byte. Empty image Artifacts are never handed to
	// Core's Artifact Transfer path.
	ErrArtifactOutputEmpty = errors.New("plugin artifact output is empty")

	// ErrArtifactTransferUnavailable identifies a metadata-only public result.
	// A public completion carrying bounded output bytes is mapped to the
	// internal Artifact Transfer seam instead.
	ErrArtifactTransferUnavailable = errors.New("plugin result has no host artifact transfer")
)

// ArtifactTransferUnavailableCode is the stable internal evidence code used
// whenever a public completed result cannot yet be transferred into a
// host-owned Artifact.
const ArtifactTransferUnavailableCode = "plugin_completed_requires_artifact_transfer"

const (
	artifactOutputInvalidCode = "plugin_artifact_output_invalid"
	defaultMaxOutputBytes     = int64(64 << 20)
)

// Public plugin values cross a trust boundary even when the plugin is loaded
// in-process. Keep identifiers and diagnostic text bounded before they reach
// durable state, logs, or scheduler timestamps. The retry limit is a safety
// ceiling; the execution module may still apply a smaller policy-specific
// delay.
const (
	maxPluginTokenBytes = 256
	maxPluginTextBytes  = 4096
	maxPluginRetryAfter = 24 * time.Hour
)

// Provider wraps one validated public SDK Provider. It contains no host
// handles and is safe to share for concurrent lifecycle calls as long as the
// delegate itself is safe, which is the Provider contract's responsibility.
type Provider struct {
	delegate plugin.Provider
	manifest plugin.Manifest
	config   ProviderConfig
}

// ProviderConfig controls the host capabilities exposed to a public Provider.
// The factory is called for each lifecycle operation with the frozen execution
// identity, so a host can authorize input Artifacts against that Attempt.
// MaxOutputBytes is a hard per-output byte limit; zero uses the same 64 MiB
// default as the built-in image adapters.
type ProviderConfig struct {
	ArtifactHostFactory func(context.Context, provider.ExecutionSnapshot) (plugin.ArtifactHost, error)
	MaxOutputBytes      int64
}

var _ provider.Executor = (*Provider)(nil)
var _ provider.EvidenceReconciler = (*Provider)(nil)

// New validates a public Provider manifest and returns its trusted in-process
// bridge. Lifecycle publication is intentionally left to the host catalog;
// retired revisions may still be needed to recover historical Attempts.
func New(delegate plugin.Provider) (*Provider, error) {
	return NewWithConfig(delegate, ProviderConfig{})
}

// NewWithConfig validates a public Provider and binds the host policy used for
// Artifact-aware lifecycle calls. It remains a trusted in-process bridge; the
// config is not a dynamic plugin permission grant.
func NewWithConfig(delegate plugin.Provider, config ProviderConfig) (*Provider, error) {
	if isNilProvider(delegate) {
		return nil, ErrNilProvider
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = defaultMaxOutputBytes
	}
	if config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("plugin max output bytes must be positive")
	}
	manifest := delegate.Manifest()
	if err := manifest.Validate(); err != nil {
		return nil, fmt.Errorf("provider manifest: %w", err)
	}
	if err := validatePluginManifestBoundary(manifest); err != nil {
		return nil, fmt.Errorf("provider manifest: %w", err)
	}
	if manifest.Key.Kind != plugin.PluginKindProvider {
		return nil, fmt.Errorf("provider manifest has non-provider kind %q", manifest.Key.Kind)
	}
	manifest = plugin.CloneManifest(manifest)
	return &Provider{delegate: delegate, manifest: manifest, config: config}, nil
}

// Wrap is an alias for New that reads naturally at trusted registration sites.
func Wrap(delegate plugin.Provider) (*Provider, error) { return New(delegate) }

// Delegate returns the wrapped public Provider. The returned value is the
// exact delegate supplied to New; callers must not use it to bypass the host
// bridge's lifecycle and result checks.
func (p *Provider) Delegate() plugin.Provider {
	if p == nil {
		return nil
	}
	return p.delegate
}

func (p *Provider) artifactHost(ctx context.Context, snapshot provider.ExecutionSnapshot) (plugin.ArtifactHost, error) {
	if p == nil || p.config.ArtifactHostFactory == nil {
		return nil, ErrArtifactHostUnavailable
	}
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	host, err := p.config.ArtifactHostFactory(ctx, snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrArtifactHostUnavailable, err)
	}
	if isNilArtifactHost(host) {
		return nil, ErrArtifactHostUnavailable
	}
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	return newScopedArtifactHost(host, snapshot), nil
}

func isNilArtifactHost(host plugin.ArtifactHost) bool {
	if host == nil {
		return true
	}
	value := reflect.ValueOf(host)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// scopedArtifactHost adds a second authorization check at the bridge
// boundary. The concrete host remains responsible for tenant/Attempt
// authorization, while this wrapper prevents a Provider from asking for an
// Artifact reference that was not present in the frozen request at all.
type scopedArtifactHost struct {
	delegate plugin.ArtifactHost
	allowed  map[string]struct{}
}

func newScopedArtifactHost(delegate plugin.ArtifactHost, snapshot provider.ExecutionSnapshot) plugin.ArtifactHost {
	allowed := make(map[string]struct{}, len(snapshot.Request.Inputs)+1)
	for _, input := range snapshot.Request.Inputs {
		allowed[input.ArtifactID] = struct{}{}
	}
	if snapshot.Request.Mask != nil {
		allowed[snapshot.Request.Mask.ArtifactID] = struct{}{}
	}
	return &scopedArtifactHost{delegate: delegate, allowed: allowed}
}

func (host *scopedArtifactHost) OpenInput(ctx context.Context, reference media.ArtifactRef) (plugin.ArtifactInput, error) {
	if host == nil || isNilArtifactHost(host.delegate) {
		return plugin.ArtifactInput{}, ErrArtifactHostUnavailable
	}
	if err := reference.Validate(); err != nil {
		return plugin.ArtifactInput{}, err
	}
	if _, ok := host.allowed[reference.ArtifactID]; !ok {
		return plugin.ArtifactInput{}, fmt.Errorf("artifact %q is not an input of this Attempt", reference.ArtifactID)
	}
	input, err := host.delegate.OpenInput(ctx, reference)
	if err != nil {
		return plugin.ArtifactInput{}, err
	}
	if err := input.Validate(); err != nil {
		if !isNilReadCloser(input.Reader) {
			_ = input.Reader.Close()
		}
		return plugin.ArtifactInput{}, fmt.Errorf("invalid host Artifact input: %w", err)
	}
	if input.Ref.ArtifactID != reference.ArtifactID {
		_ = input.Reader.Close()
		return plugin.ArtifactInput{}, fmt.Errorf("host Artifact input reference does not match requested Artifact")
	}
	return input, nil
}

func (host *scopedArtifactHost) WriteOutput(ctx context.Context, spec plugin.ArtifactOutputSpec, source io.Reader) (plugin.ArtifactOutput, error) {
	if host == nil || isNilArtifactHost(host.delegate) {
		return plugin.ArtifactOutput{}, ErrArtifactHostUnavailable
	}
	if err := spec.Validate(); err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if source == nil {
		return plugin.ArtifactOutput{}, fmt.Errorf("Artifact output source is required")
	}
	output, err := host.delegate.WriteOutput(ctx, spec, source)
	if err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if err := output.Validate(); err != nil {
		if !isNilReadCloser(output.Reader) {
			_ = output.Reader.Close()
		}
		return plugin.ArtifactOutput{}, fmt.Errorf("invalid host Artifact output: %w", err)
	}
	return output, nil
}

func (p *Provider) submit(ctx context.Context, snapshot provider.ExecutionSnapshot, attempt plugin.Attempt) (plugin.Submission, error) {
	if artifactProvider, ok := p.delegate.(plugin.ArtifactProvider); ok {
		host, err := p.artifactHost(ctx, snapshot)
		if err != nil {
			return plugin.Submission{}, err
		}
		return artifactProvider.SubmitWithHost(ctx, attempt, host), nil
	}
	return p.delegate.Submit(ctx, attempt), nil
}

func (p *Provider) poll(ctx context.Context, operation provider.OperationContext) (plugin.PollResult, error) {
	if artifactProvider, ok := p.delegate.(plugin.ArtifactProvider); ok {
		host, err := p.artifactHost(ctx, operation.Execution)
		if err != nil {
			return plugin.PollResult{}, err
		}
		return artifactProvider.PollWithHost(ctx, toPluginRemote(operation.Remote), host), nil
	}
	return p.delegate.Poll(ctx, toPluginRemote(operation.Remote)), nil
}

func (p *Provider) reconcile(ctx context.Context, request provider.ReconciliationRequest, input plugin.ReconcileRequest) (plugin.Reconciliation, error) {
	if artifactProvider, ok := p.delegate.(plugin.ArtifactProvider); ok {
		host, err := p.artifactHost(ctx, request.Execution)
		if err != nil {
			return plugin.Reconciliation{}, err
		}
		return artifactProvider.ReconcileWithHost(ctx, input, host), nil
	}
	return p.delegate.Reconcile(ctx, input), nil
}

// Manifest returns the immutable descriptor advertised by the wrapped public
// Provider. New has already validated this descriptor; the method is exposed
// so a trusted catalog can bind the bridge to the exact plugin revision.
func (p *Provider) Manifest() plugin.Manifest {
	if p == nil {
		return plugin.Manifest{}
	}
	manifest := p.manifest
	manifest = plugin.CloneManifest(manifest)
	return manifest
}

// PlanSubmission maps the internal credential-free capability snapshot to the
// public Plan contract. A malformed or unsupported request is reported as an
// explicit unsupported capability; Plan has no error return by design.
func (p *Provider) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if p == nil || isNilProvider(p.delegate) {
		return provider.UnsupportedCapability("provider.plugin", "No public Provider is configured")
	}
	if err := validateCapabilitySnapshot(snapshot); err != nil {
		return provider.UnsupportedCapability("provider.snapshot", err.Error())
	}
	if snapshot.Request.ImageContract != nil && !p.manifest.HasCapability(plugin.CapabilityImageRequest) {
		return provider.UnsupportedCapability("image_contract", "The selected plugin has not declared this image request contract version")
	}
	input, err := toPluginPlanInput(snapshot)
	if err != nil {
		return provider.UnsupportedCapability("provider.request", err.Error())
	}
	decision := p.delegate.Plan(input)
	if err := decision.Validate(); err != nil {
		return provider.UnsupportedCapability("provider.capability", fmt.Sprintf("public Provider returned invalid capability decision: %v", err))
	}
	if err := validatePluginCapabilityDecision(decision); err != nil {
		return provider.UnsupportedCapability("provider.capability", fmt.Sprintf("public Provider returned invalid capability decision: %v", err))
	}
	if decision.Lossless {
		return provider.LosslessCapability()
	}
	return provider.UnsupportedCapability(decision.Param, decision.Message)
}

// Submit adapts a new frozen Attempt. Artifact-aware Providers receive a
// host-authorized ArtifactHost; ordinary Providers may return bounded output
// streams directly in Completion.
func (p *Provider) Submit(ctx context.Context, snapshot provider.ExecutionSnapshot) provider.Submission {
	if err := contextErr(ctx); err != nil {
		return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeContextFailure("context_canceled_before_submit", err)}
	}
	if p == nil || isNilProvider(p.delegate) {
		return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeFailure("plugin_provider_unavailable", "No public Provider is configured")}
	}
	if snapshot.Request.ImageContract != nil {
		decision := p.PlanSubmission(snapshot.Capability())
		if !decision.IsLossless() {
			return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeFailure("unsupported_image_contract", decision.Issue.Message)}
		}
	}
	attempt, err := toPluginAttempt(snapshot)
	if err != nil {
		return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeFailure("invalid_plugin_attempt", err.Error())}
	}
	raw, err := p.submit(ctx, snapshot, attempt)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeContextFailure("context_canceled_before_submit", err)}
		}
		return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: beforeExchangeFailure("plugin_artifact_host_unavailable", err.Error())}
	}
	if err := raw.Validate(); err != nil {
		return invalidPluginSubmission(raw, err)
	}
	if err := validatePluginSubmissionBoundary(raw); err != nil {
		return invalidPluginSubmission(raw, err)
	}
	switch raw.Disposition {
	case plugin.SubmissionAccepted:
		result := provider.Submission{Disposition: provider.SubmissionAccepted, Remote: toInternalRemote(raw.Remote)}
		if err := result.Validate(); err != nil {
			return ambiguousSubmission("invalid_plugin_submission", err.Error(), nil, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.SubmissionRejected:
		result := provider.Submission{Disposition: provider.SubmissionRejected, Failure: toInternalFailure(raw.Failure)}
		if err := result.Validate(); err != nil {
			return ambiguousSubmission("invalid_plugin_submission", err.Error(), nil, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.SubmissionAmbiguous:
		result := provider.Submission{Disposition: provider.SubmissionAmbiguous, Remote: toInternalRemote(raw.Remote), Failure: toInternalFailure(raw.Failure)}
		if err := result.Validate(); err != nil {
			return ambiguousSubmission("invalid_plugin_submission", err.Error(), nil, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.SubmissionNotSent:
		result := provider.Submission{Disposition: provider.SubmissionNotSent, Failure: toInternalFailure(raw.Failure)}
		if err := result.Validate(); err != nil {
			return ambiguousSubmission("invalid_plugin_submission", err.Error(), nil, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.SubmissionCompleted:
		if raw.Completion == nil {
			return ambiguousSubmission(ArtifactTransferUnavailableCode, ErrArtifactTransferUnavailable.Error(), nil, provider.LiabilityConfirmed, provider.ExchangeResponseCompleted)
		}
		completion, err := toInternalCompletion(*raw.Completion, snapshot.Request.Output.Count, p.config.MaxOutputBytes)
		if err != nil {
			return ambiguousSubmission(artifactOutputInvalidCode, err.Error(), nil, provider.LiabilityConfirmed, provider.ExchangeResponseCompleted)
		}
		result := provider.Submission{Disposition: provider.SubmissionCompleted, Completion: &completion}
		if err := result.Validate(); err != nil {
			closeInternalCompletion(&completion)
			return ambiguousSubmission(artifactOutputInvalidCode, err.Error(), nil, provider.LiabilityConfirmed, provider.ExchangeResponseCompleted)
		}
		return result
	default:
		return ambiguousSubmission("invalid_plugin_submission", "unknown public submission disposition", nil, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
}

// Poll adapts lookup of an existing remote operation. Artifact-aware Providers
// receive a host-authorized ArtifactHost for the same frozen Attempt.
func (p *Provider) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if err := contextErr(ctx); err != nil {
		return ambiguousPoll("context_canceled_before_poll", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	if p == nil || isNilProvider(p.delegate) {
		return ambiguousPoll("plugin_provider_unavailable", "No public Provider is configured", provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	if err := operation.Validate(); err != nil {
		return ambiguousPoll("invalid_plugin_operation", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	raw, err := p.poll(ctx, operation)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ambiguousPoll("context_canceled_before_poll", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return ambiguousPoll("plugin_artifact_host_unavailable", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	if err := raw.Validate(); err != nil {
		return invalidPluginPoll(raw, err)
	}
	if err := validatePluginPollBoundary(raw); err != nil {
		return invalidPluginPoll(raw, err)
	}
	switch raw.Disposition {
	case plugin.PollPending:
		result := provider.PollResult{Disposition: provider.PollPending, RetryAfter: raw.RetryAfter}
		if err := result.Validate(); err != nil {
			return ambiguousPoll("invalid_plugin_poll", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.PollFailed:
		result := provider.PollResult{Disposition: provider.PollFailed, Failure: toInternalFailure(raw.Failure), RetryAfter: raw.RetryAfter}
		if err := result.Validate(); err != nil {
			return ambiguousPoll("invalid_plugin_poll", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.PollAmbiguous:
		result := provider.PollResult{Disposition: provider.PollAmbiguous, Failure: toInternalFailure(raw.Failure), RetryAfter: raw.RetryAfter}
		if err := result.Validate(); err != nil {
			return ambiguousPoll("invalid_plugin_poll", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.PollCompleted:
		if raw.Completion == nil {
			return ambiguousPollWithRetry(ArtifactTransferUnavailableCode, ErrArtifactTransferUnavailable.Error(), provider.LiabilityConfirmed, provider.ExchangeResponseCompleted, raw.RetryAfter)
		}
		completion, err := toInternalCompletion(*raw.Completion, operation.Execution.Request.Output.Count, p.config.MaxOutputBytes)
		if err != nil {
			return ambiguousPollWithRetry(artifactOutputInvalidCode, err.Error(), provider.LiabilityConfirmed, provider.ExchangeResponseCompleted, raw.RetryAfter)
		}
		result := provider.PollResult{Disposition: provider.PollCompleted, Completion: &completion, RetryAfter: raw.RetryAfter}
		if err := result.Validate(); err != nil {
			closeInternalCompletion(&completion)
			return ambiguousPollWithRetry(artifactOutputInvalidCode, err.Error(), provider.LiabilityConfirmed, provider.ExchangeResponseCompleted, raw.RetryAfter)
		}
		return result
	default:
		return ambiguousPoll("invalid_plugin_poll", "unknown public poll disposition", provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
}

// Cancel adapts cancellation control. No result payload is involved, so all
// valid public cancellation dispositions can be passed through directly.
func (p *Provider) Cancel(ctx context.Context, operation provider.OperationContext) provider.Cancellation {
	if err := contextErr(ctx); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: beforeExchangeContextFailure("context_canceled_before_cancel", err)}
	}
	if p == nil || isNilProvider(p.delegate) {
		return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: ambiguousFailure("plugin_provider_unavailable", "No public Provider is configured", provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)}
	}
	if err := operation.Validate(); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: ambiguousFailure("invalid_plugin_operation", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)}
	}
	raw := p.delegate.Cancel(ctx, toPluginRemote(operation.Remote))
	if err := raw.Validate(); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: ambiguousFailure("invalid_plugin_cancellation", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)}
	}
	if err := validatePluginCancellationBoundary(raw); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: ambiguousFailure("invalid_plugin_cancellation", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)}
	}
	result := provider.Cancellation{
		Disposition: provider.CancellationDisposition(raw.Disposition),
		Failure:     toInternalFailure(raw.Failure),
		RetryAfter:  raw.RetryAfter,
	}
	if err := result.Validate(); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: ambiguousFailure("invalid_plugin_cancellation", err.Error(), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)}
	}
	return result
}

// Reconcile adapts evidence lookup for the same frozen Attempt. An
// Artifact-aware Provider receives a host-authorized ArtifactHost so completed
// output can enter the normal Core Artifact Transfer path.
func (p *Provider) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := contextErr(ctx); err != nil {
		return reviewRequiredAtStage("context_canceled_before_reconcile", err.Error(), cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	if p == nil || isNilProvider(p.delegate) {
		return reviewRequiredAtStage("plugin_provider_unavailable", "No public Provider is configured", cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	input, err := toPluginReconcileRequest(request)
	if err != nil {
		return reviewRequiredAtStage("invalid_plugin_reconciliation", err.Error(), cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	raw, err := p.reconcile(ctx, request, input)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return reviewRequiredAtStage("context_canceled_before_reconcile", err.Error(), cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return reviewRequiredAtStage("plugin_artifact_host_unavailable", err.Error(), cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	if err := raw.Validate(); err != nil {
		return invalidPluginReconciliation(raw, err, request)
	}
	if err := validatePluginReconciliationBoundary(raw); err != nil {
		return invalidPluginReconciliation(raw, err, request)
	}
	if err := validateReconcileRemoteBinding(input, raw.Remote); err != nil {
		closePluginCompletion(raw.Completion)
		return reviewRequiredAtStage("invalid_plugin_reconciliation", err.Error(), cloneInternalRemote(request.Remote), provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
	remote := toInternalRemote(raw.Remote)
	switch raw.Disposition {
	case plugin.ReconciliationAccepted, plugin.ReconciliationPending,
		plugin.ReconciliationNotAccepted, plugin.ReconciliationFailed,
		plugin.ReconciliationCanceled, plugin.ReconciliationUnknown,
		plugin.ReconciliationReviewRequired:
		result := provider.Reconciliation{
			Disposition: provider.ReconciliationDisposition(raw.Disposition),
			Remote:      remote,
			Failure:     toInternalFailure(raw.Failure),
			RetryAfter:  raw.RetryAfter,
		}
		if err := result.Validate(); err != nil {
			return reviewRequiredAtStage("invalid_plugin_reconciliation", err.Error(), remote, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
		}
		return result
	case plugin.ReconciliationCompleted:
		if raw.Completion == nil {
			return reviewRequiredWithRetry(ArtifactTransferUnavailableCode, ErrArtifactTransferUnavailable.Error(), remote, provider.LiabilityConfirmed, raw.RetryAfter)
		}
		completion, err := toInternalCompletion(*raw.Completion, request.Execution.Request.Output.Count, p.config.MaxOutputBytes)
		if err != nil {
			return reviewRequiredWithRetry(artifactOutputInvalidCode, err.Error(), remote, provider.LiabilityConfirmed, raw.RetryAfter)
		}
		result := provider.Reconciliation{Disposition: provider.ReconciliationCompleted, Remote: remote, Completion: &completion, RetryAfter: raw.RetryAfter}
		if err := result.Validate(); err != nil {
			closeInternalCompletion(&completion)
			return reviewRequiredWithRetry(artifactOutputInvalidCode, err.Error(), remote, provider.LiabilityConfirmed, raw.RetryAfter)
		}
		return result
	default:
		return reviewRequiredAtStage("invalid_plugin_reconciliation", "unknown public reconciliation disposition", remote, provider.LiabilityPossible, provider.ExchangeRequestWriteStarted)
	}
}

func toPluginPlanInput(snapshot provider.CapabilitySnapshot) (plugin.PlanInput, error) {
	if err := validateCapabilitySnapshot(snapshot); err != nil {
		return plugin.PlanInput{}, err
	}
	request, err := toPluginRequest(snapshot.Request)
	if err != nil {
		return plugin.PlanInput{}, err
	}
	input := plugin.PlanInput{
		Request:          request,
		UpstreamModelID:  snapshot.UpstreamModelID,
		AdapterRevision:  snapshot.AdapterRevision,
		TemplateRevision: snapshot.TemplateRevision,
	}
	if err := input.Validate(); err != nil {
		return plugin.PlanInput{}, err
	}
	return input, nil
}

// validateCapabilitySnapshot mirrors the routing seam's credential-free
// checks without requiring RequestID. Capability planning happens before
// Intake assigns a durable Request ID, and the public Plan contract does not
// carry that host-only field.
func validateCapabilitySnapshot(snapshot provider.CapabilitySnapshot) error {
	switch strings.ToUpper(strings.TrimSpace(snapshot.Protocol)) {
	case "FAKE", "OPENAI", "GEMINI", "CUSTOM":
	default:
		return fmt.Errorf("provider protocol %q is invalid", snapshot.Protocol)
	}
	if strings.TrimSpace(snapshot.ChannelID) == "" || strings.TrimSpace(snapshot.UpstreamModelID) == "" || strings.TrimSpace(snapshot.AdapterRevision) == "" {
		return fmt.Errorf("provider Channel, upstream model, and Adapter revision are required")
	}
	if err := snapshot.Request.ValidatePayload(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	return nil
}

func toPluginAttempt(snapshot provider.ExecutionSnapshot) (plugin.Attempt, error) {
	if err := snapshot.Validate(); err != nil {
		return plugin.Attempt{}, err
	}
	request, err := toPluginRequest(snapshot.Request)
	if err != nil {
		return plugin.Attempt{}, err
	}
	attempt := plugin.Attempt{
		JobID:                  snapshot.JobID,
		AttemptID:              snapshot.AttemptID,
		Request:                request,
		UpstreamModelID:        snapshot.UpstreamModelID,
		ProviderIdempotencyKey: snapshot.ProviderIdempotencyKey,
	}
	if err := attempt.Validate(); err != nil {
		return plugin.Attempt{}, err
	}
	return attempt, nil
}

func toPluginRequest(request coremedia.Request) (media.Request, error) {
	if err := request.ValidatePayload(); err != nil {
		return media.Request{}, fmt.Errorf("canonical request: %w", err)
	}
	if request.Kind != coremedia.KindImage {
		return media.Request{}, fmt.Errorf("public plugin v1 supports image requests only (got %q)", request.Kind)
	}
	if request.Output.DurationSeconds != 0 {
		return media.Request{}, fmt.Errorf("public plugin v1 does not support duration_seconds")
	}
	if request.ImageContract != nil {
		projected, err := coremedia.RequestFromImageContract(*request.ImageContract)
		if err != nil {
			return media.Request{}, err
		}
		request = projected
	}
	inputs := make([]media.ArtifactRef, len(request.Inputs))
	for index, input := range request.Inputs {
		inputs[index] = media.ArtifactRef{ArtifactID: input.ArtifactID}
	}
	var mask *media.ArtifactRef
	if request.Mask != nil {
		mask = &media.ArtifactRef{ArtifactID: request.Mask.ArtifactID}
	}
	converted := media.Request{
		Kind:           media.KindImage,
		Operation:      media.Operation(request.Operation),
		PublicModelID:  request.PublicModelID,
		Prompt:         request.Prompt,
		NegativePrompt: request.NegativePrompt,
		Inputs:         inputs,
		Mask:           mask,
		Output: media.OutputOptions{
			Count:       request.Output.Count,
			Width:       request.Output.Width,
			Height:      request.Output.Height,
			AspectRatio: request.Output.AspectRatio,
			Quality:     request.Output.Quality,
		},
		ProviderOptions: cloneRawOptions(request.ProviderOptions),
		ImageContract:   coremedia.CloneImageRequest(request.ImageContract),
	}
	if err := converted.Validate(); err != nil {
		return media.Request{}, err
	}
	return converted, nil
}

func toPluginReconcileRequest(request provider.ReconciliationRequest) (plugin.ReconcileRequest, error) {
	if err := request.Validate(); err != nil {
		return plugin.ReconcileRequest{}, err
	}
	converted := plugin.ReconcileRequest{
		Remote:            toPluginRemotePtr(request.Remote),
		ProviderRequestID: request.ProviderRequestID,
		IdempotencyKey:    request.Execution.ProviderIdempotencyKey,
	}
	if err := converted.Validate(); err != nil {
		return plugin.ReconcileRequest{}, err
	}
	if err := validatePluginReconcileRequestBoundary(converted); err != nil {
		return plugin.ReconcileRequest{}, err
	}
	return converted, nil
}

func toPluginRemote(remote provider.RemoteOperation) plugin.RemoteOperation {
	return plugin.RemoteOperation{ID: remote.ID, ProviderRequestID: remote.ProviderRequestID}
}

func toPluginRemotePtr(remote *provider.RemoteOperation) *plugin.RemoteOperation {
	if remote == nil {
		return nil
	}
	converted := toPluginRemote(*remote)
	return &converted
}

func toInternalRemote(remote *plugin.RemoteOperation) *provider.RemoteOperation {
	if remote == nil {
		return nil
	}
	converted := &provider.RemoteOperation{ID: remote.ID, ProviderRequestID: remote.ProviderRequestID}
	return converted
}

// toInternalCompletion converts only provider-neutral metadata and transient
// output streams. Artifact IDs, URLs, and storage keys are intentionally
// absent from the public completion; Core's Artifact Processor creates them
// after this bridge returns.
func toInternalCompletion(raw plugin.Completion, expectedOutputs int, maxOutputBytes int64) (provider.Completion, error) {
	if err := raw.Validate(); err != nil {
		closePluginCompletion(&raw)
		return provider.Completion{}, err
	}
	if expectedOutputs < 1 {
		closePluginCompletion(&raw)
		return provider.Completion{}, fmt.Errorf("expected output count must be positive")
	}
	if len(raw.Outputs) > expectedOutputs {
		closePluginCompletion(&raw)
		return provider.Completion{}, fmt.Errorf("plugin returned %d outputs, exceeding expected count %d", len(raw.Outputs), expectedOutputs)
	}
	if maxOutputBytes < 1 {
		closePluginCompletion(&raw)
		return provider.Completion{}, fmt.Errorf("plugin max output bytes must be positive")
	}
	if err := validatePluginToken("completion provider request ID", raw.ProviderRequestID, true); err != nil {
		closePluginCompletion(&raw)
		return provider.Completion{}, err
	}
	if err := validatePluginText("completion revised prompt", raw.RevisedPrompt, true); err != nil {
		closePluginCompletion(&raw)
		return provider.Completion{}, err
	}
	for index, warning := range raw.Warnings {
		if err := validatePluginText(fmt.Sprintf("completion warning %d", index), warning, false); err != nil {
			closePluginCompletion(&raw)
			return provider.Completion{}, err
		}
	}

	completion := provider.Completion{
		RevisedPrompt:     raw.RevisedPrompt,
		ProviderRequestID: raw.ProviderRequestID,
		Usage:             providerUsage(raw.Usage),
		TokenUsage:        pluginTokenUsage(raw.TokenUsage),
		Warnings:          append([]string(nil), raw.Warnings...),
		UsageMeasurements: make([]coremedia.UsageMeasurement, 0, len(raw.UsageMeasurements)),
	}
	for _, measurement := range raw.UsageMeasurements {
		completion.UsageMeasurements = append(completion.UsageMeasurements, coremedia.UsageMeasurement{Unit: measurement.Unit, Quantity: measurement.Quantity})
	}
	completion.Outputs = make([]provider.OutputSource, len(raw.Outputs))
	for index, output := range raw.Outputs {
		mediaType, err := imageMediaType(output.MediaType)
		if err != nil {
			closePluginCompletion(&raw)
			return provider.Completion{}, fmt.Errorf("Artifact output %d: %w", index, err)
		}
		if output.SizeBytes > maxOutputBytes {
			closePluginCompletion(&raw)
			return provider.Completion{}, fmt.Errorf("Artifact output %d claims %d bytes, exceeding max %d", index, output.SizeBytes, maxOutputBytes)
		}
		completion.Outputs[index] = provider.OutputSource{
			Kind:      provider.OutputSourceInline,
			MediaType: mediaType,
			Inline:    &boundedPluginReader{reader: output.Reader, maxBytes: maxOutputBytes},
		}
	}
	return completion, nil
}

// providerUsage and providerUsageMeasurement are kept as small conversion
// helpers so public SDK types never leak into the internal provider package.
func providerUsage(usage media.Usage) coremedia.Usage {
	return coremedia.Usage{InputUnits: usage.InputUnits, OutputUnits: usage.OutputUnits}
}

func pluginTokenUsage(usage *media.TokenUsage) *coremedia.TokenUsage {
	if usage == nil {
		return nil
	}
	clone := &coremedia.TokenUsage{}
	if usage.InputTokens != nil {
		value := *usage.InputTokens
		clone.InputTokens = &value
	}
	if usage.OutputTokens != nil {
		value := *usage.OutputTokens
		clone.OutputTokens = &value
	}
	if usage.TotalTokens != nil {
		value := *usage.TotalTokens
		clone.TotalTokens = &value
	}
	return clone
}

func imageMediaType(value string) (string, error) {
	if err := validatePluginText("Artifact output media type", value, false); err != nil {
		return "", err
	}
	if strings.TrimSpace(value) != value {
		return "", fmt.Errorf("media type cannot have surrounding whitespace")
	}
	parsed, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "", fmt.Errorf("invalid media type: %w", err)
	}
	parsed = strings.ToLower(strings.TrimSpace(parsed))
	if !strings.HasPrefix(parsed, "image/") || len(parsed) == len("image/") || strings.Contains(parsed, "*") {
		return "", fmt.Errorf("media type %q is not an image type", value)
	}
	return parsed, nil
}

// boundedPluginReader enforces the host output limit while retaining
// streaming behavior. It probes one byte after the limit so an exactly-limit
// stream is accepted but an oversized stream fails before any more data can be
// transferred. A zero-byte stream is rejected as an invalid image Artifact.
type boundedPluginReader struct {
	reader   io.ReadCloser
	maxBytes int64
	read     int64
	closed   sync.Once
	done     atomic.Bool
}

func (reader *boundedPluginReader) Read(buffer []byte) (int, error) {
	if reader == nil || reader.reader == nil {
		return 0, io.ErrClosedPipe
	}
	if reader.done.Load() {
		return 0, io.ErrClosedPipe
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	if reader.read >= reader.maxBytes {
		var probe [1]byte
		n, err := reader.reader.Read(probe[:])
		if n > 0 {
			reader.done.Store(true)
			_ = reader.close()
			return 0, ErrArtifactOutputTooLarge
		}
		if err != nil {
			if errors.Is(err, io.EOF) && reader.read == 0 {
				return 0, ErrArtifactOutputEmpty
			}
			if errors.Is(err, io.EOF) {
				reader.done.Store(true)
			}
			return 0, err
		}
		return 0, nil
	}
	remaining := reader.maxBytes - reader.read
	if int64(len(buffer)) > remaining {
		buffer = buffer[:remaining]
	}
	n, err := reader.reader.Read(buffer)
	if n < 0 || n > len(buffer) {
		_ = reader.close()
		return 0, ErrArtifactOutputTooLarge
	}
	reader.read += int64(n)
	if n == 0 && errors.Is(err, io.EOF) && reader.read == 0 {
		reader.done.Store(true)
		_ = reader.close()
		return 0, ErrArtifactOutputEmpty
	}
	// Do not pass EOF through together with the exact limit. Force one probe on
	// the next Read so a reader that has more bytes than its declared limit is
	// rejected instead of silently truncated.
	if errors.Is(err, io.EOF) && reader.read >= reader.maxBytes {
		return n, nil
	}
	return n, err
}

func (reader *boundedPluginReader) Close() error {
	return reader.close()
}

func (reader *boundedPluginReader) close() error {
	var err error
	if reader == nil {
		return nil
	}
	reader.done.Store(true)
	reader.closed.Do(func() { err = reader.reader.Close() })
	return err
}

func closePluginCompletion(completion *plugin.Completion) {
	if completion == nil {
		return
	}
	for index := range completion.Outputs {
		if !isNilReadCloser(completion.Outputs[index].Reader) {
			_ = completion.Outputs[index].Reader.Close()
		}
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

func closeInternalCompletion(completion *provider.Completion) {
	if completion == nil {
		return
	}
	for index := range completion.Outputs {
		if completion.Outputs[index].Inline != nil {
			_ = completion.Outputs[index].Inline.Close()
		}
	}
}

func invalidPluginSubmission(raw plugin.Submission, err error) provider.Submission {
	closePluginCompletion(raw.Completion)
	liability := provider.LiabilityPossible
	stage := provider.ExchangeRequestWriteStarted
	if raw.Disposition == plugin.SubmissionCompleted {
		liability = provider.LiabilityConfirmed
		stage = provider.ExchangeResponseCompleted
	}
	return ambiguousSubmission("invalid_plugin_submission", err.Error(), nil, liability, stage)
}

func invalidPluginPoll(raw plugin.PollResult, err error) provider.PollResult {
	closePluginCompletion(raw.Completion)
	liability := provider.LiabilityPossible
	stage := provider.ExchangeRequestWriteStarted
	if raw.Disposition == plugin.PollCompleted {
		liability = provider.LiabilityConfirmed
		stage = provider.ExchangeResponseCompleted
	}
	return ambiguousPoll("invalid_plugin_poll", err.Error(), liability, stage)
}

func invalidPluginReconciliation(raw plugin.Reconciliation, err error, request provider.ReconciliationRequest) provider.Reconciliation {
	closePluginCompletion(raw.Completion)
	liability := provider.LiabilityPossible
	stage := provider.ExchangeRequestWriteStarted
	if raw.Disposition == plugin.ReconciliationCompleted {
		liability = provider.LiabilityConfirmed
		stage = provider.ExchangeResponseCompleted
	}
	return reviewRequiredAtStage("invalid_plugin_reconciliation", err.Error(), cloneInternalRemote(request.Remote), liability, stage)
}

func cloneInternalRemote(remote *provider.RemoteOperation) *provider.RemoteOperation {
	if remote == nil || remote.Validate() != nil {
		return nil
	}
	clone := *remote
	return &clone
}

// validatePluginReconcileRequestBoundary supplements the public SDK's
// structural validation with the stricter host boundary rules. In particular,
// the SDK deliberately keeps ProviderRequestID optional on RemoteOperation;
// the bridge must still reject whitespace/control-bearing identifiers before
// forwarding them to a trusted provider.
func validatePluginReconcileRequestBoundary(request plugin.ReconcileRequest) error {
	if err := validatePluginRemoteBoundary(request.Remote); err != nil {
		return err
	}
	if err := validatePluginToken("reconciliation provider request ID", request.ProviderRequestID, true); err != nil {
		return err
	}
	if err := validatePluginToken("reconciliation idempotency key", request.IdempotencyKey, false); err != nil {
		return err
	}
	return nil
}

// validateReconcileRemoteBinding prevents a public Provider from returning a
// RemoteOperation belonging to a different Attempt. A durable Remote binds by
// exact operation ID and provider request ID. If the host only has a provider
// request ID, that ID must be repeated by the provider. An idempotency key by
// itself cannot authenticate a newly invented Remote because the public result
// has no idempotency-key field, so such a Remote is rejected.
func validateReconcileRemoteBinding(request plugin.ReconcileRequest, remote *plugin.RemoteOperation) error {
	if remote == nil {
		return nil
	}
	if err := validatePluginRemoteBoundary(remote); err != nil {
		return err
	}
	if request.Remote != nil {
		if remote.ID != request.Remote.ID {
			return fmt.Errorf("reconciliation remote operation does not belong to the Attempt")
		}
		expectedProviderRequestID := request.Remote.ProviderRequestID
		if request.ProviderRequestID != "" {
			expectedProviderRequestID = request.ProviderRequestID
		}
		if remote.ProviderRequestID != expectedProviderRequestID {
			return fmt.Errorf("reconciliation provider request does not belong to the Attempt")
		}
		return nil
	}
	if request.ProviderRequestID != "" {
		if remote.ProviderRequestID != request.ProviderRequestID {
			return fmt.Errorf("reconciliation provider request does not belong to the Attempt")
		}
		return nil
	}
	return fmt.Errorf("reconciliation Remote requires a durable remote or provider request ID")
}

func validatePluginCapabilityDecision(decision plugin.CapabilityDecision) error {
	if err := validatePluginToken("capability parameter", decision.Param, true); err != nil {
		return err
	}
	return validatePluginText("capability message", decision.Message, true)
}

func validatePluginManifestBoundary(manifest plugin.Manifest) error {
	if err := validatePluginToken("plugin ID", manifest.Key.ID, false); err != nil {
		return err
	}
	if err := validatePluginToken("plugin version", manifest.Key.Version, false); err != nil {
		return err
	}
	if err := validatePluginText("plugin name", manifest.Name, false); err != nil {
		return err
	}
	if err := validatePluginText("plugin description", manifest.Description, true); err != nil {
		return err
	}
	for _, capability := range manifest.Capabilities {
		if err := validatePluginToken("plugin capability", capability, false); err != nil {
			return err
		}
	}
	return nil
}

func validatePluginSubmissionBoundary(result plugin.Submission) error {
	if err := validatePluginRemoteBoundary(result.Remote); err != nil {
		return err
	}
	return validatePluginFailureBoundary(result.Failure)
}

func validatePluginPollBoundary(result plugin.PollResult) error {
	if err := validatePluginRetryAfter("poll retry after", result.RetryAfter); err != nil {
		return err
	}
	return validatePluginFailureBoundary(result.Failure)
}

func validatePluginCancellationBoundary(result plugin.Cancellation) error {
	if err := validatePluginRetryAfter("cancellation retry after", result.RetryAfter); err != nil {
		return err
	}
	return validatePluginFailureBoundary(result.Failure)
}

func validatePluginReconciliationBoundary(result plugin.Reconciliation) error {
	if err := validatePluginRetryAfter("reconciliation retry after", result.RetryAfter); err != nil {
		return err
	}
	if err := validatePluginRemoteBoundary(result.Remote); err != nil {
		return err
	}
	return validatePluginFailureBoundary(result.Failure)
}

func validatePluginFailureBoundary(failure *plugin.Failure) error {
	if failure == nil {
		return nil
	}
	if err := validatePluginToken("failure code", failure.Code, false); err != nil {
		return err
	}
	if err := validatePluginToken("failure parameter", failure.Param, true); err != nil {
		return err
	}
	if err := validatePluginText("failure message", failure.Message, true); err != nil {
		return err
	}
	if err := validatePluginRetryAfter("failure retry after", failure.RetryAfter); err != nil {
		return err
	}
	return validatePluginToken("failure exchange ID", failure.ExchangeID, true)
}

func validatePluginRemoteBoundary(remote *plugin.RemoteOperation) error {
	if remote == nil {
		return nil
	}
	if err := validatePluginToken("remote operation ID", remote.ID, false); err != nil {
		return err
	}
	return validatePluginToken("provider request ID", remote.ProviderRequestID, true)
}

func validatePluginRetryAfter(name string, retryAfter time.Duration) error {
	if retryAfter < 0 {
		return fmt.Errorf("%s cannot be negative", name)
	}
	if retryAfter > maxPluginRetryAfter {
		return fmt.Errorf("%s exceeds %s", name, maxPluginRetryAfter)
	}
	return nil
}

func validatePluginToken(name, value string, allowEmpty bool) error {
	if value == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%s is required", name)
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%s cannot have surrounding whitespace", name)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", name)
	}
	if len(value) > maxPluginTokenBytes {
		return fmt.Errorf("%s is too long", name)
	}
	if containsControl(value) {
		return fmt.Errorf("%s cannot contain control characters", name)
	}
	return nil
}

func validatePluginText(name, value string, allowEmpty bool) error {
	if value == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%s is required", name)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", name)
	}
	if len(value) > maxPluginTextBytes {
		return fmt.Errorf("%s is too long", name)
	}
	if containsControl(value) {
		return fmt.Errorf("%s cannot contain control characters", name)
	}
	return nil
}

func containsControl(value string) bool {
	return strings.ContainsAny(value, "\u2028\u2029") || strings.IndexFunc(value, unicode.IsControl) >= 0
}

func toInternalFailure(failure *plugin.Failure) *provider.Failure {
	if failure == nil {
		return nil
	}
	return &provider.Failure{
		Class:      provider.FailureClass(failure.Class),
		Code:       failure.Code,
		Param:      failure.Param,
		Message:    failure.Message,
		Retry:      provider.RetryScope(failure.Retry),
		RetryAfter: failure.RetryAfter,
		Liability:  provider.ProviderLiability(failure.Liability),
		Stage:      provider.ExchangeStage(failure.Stage),
		ExchangeID: failure.ExchangeID,
	}
}

func cloneRawOptions(options map[string]json.RawMessage) map[string]json.RawMessage {
	if options == nil {
		return nil
	}
	clone := make(map[string]json.RawMessage, len(options))
	for key, value := range options {
		clone[key] = append(json.RawMessage(nil), value...)
	}
	return clone
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return errors.New("nil context")
	}
	return ctx.Err()
}

func beforeExchangeContextFailure(code string, err error) *provider.Failure {
	return &provider.Failure{
		Class:     provider.FailureCanceled,
		Code:      code,
		Message:   boundedMessage(err.Error()),
		Retry:     provider.RetrySameAttempt,
		Liability: provider.LiabilityNone,
		Stage:     provider.ExchangeBeforeRequestWrite,
	}
}

func beforeExchangeFailure(code, message string) *provider.Failure {
	return &provider.Failure{
		Class:     provider.FailureInternal,
		Code:      code,
		Message:   boundedMessage(message),
		Retry:     provider.RetrySameAttempt,
		Liability: provider.LiabilityNone,
		Stage:     provider.ExchangeBeforeRequestWrite,
	}
}

func ambiguousFailure(code, message string, liability provider.ProviderLiability, stage provider.ExchangeStage) *provider.Failure {
	return &provider.Failure{
		Class:     provider.FailureInternal,
		Code:      code,
		Message:   boundedMessage(message),
		Retry:     provider.RetryReconcile,
		Liability: liability,
		Stage:     stage,
	}
}

func ambiguousSubmission(code, message string, remote *provider.RemoteOperation, liability provider.ProviderLiability, stage provider.ExchangeStage) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Remote: remote, Failure: ambiguousFailure(code, message, liability, stage)}
}

func ambiguousPoll(code, message string, liability provider.ProviderLiability, stage provider.ExchangeStage) provider.PollResult {
	return ambiguousPollWithRetry(code, message, liability, stage, 0)
}

func ambiguousPollWithRetry(code, message string, liability provider.ProviderLiability, stage provider.ExchangeStage, retryAfter time.Duration) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguousFailure(code, message, liability, stage), RetryAfter: retryAfter}
}

func reviewRequiredWithRetry(code, message string, remote *provider.RemoteOperation, liability provider.ProviderLiability, retryAfter time.Duration) provider.Reconciliation {
	return reviewRequiredAtStageWithRetry(code, message, remote, liability, provider.ExchangeResponseCompleted, retryAfter)
}

func reviewRequiredAtStage(code, message string, remote *provider.RemoteOperation, liability provider.ProviderLiability, stage provider.ExchangeStage) provider.Reconciliation {
	return reviewRequiredAtStageWithRetry(code, message, remote, liability, stage, 0)
}

func reviewRequiredAtStageWithRetry(code, message string, remote *provider.RemoteOperation, liability provider.ProviderLiability, stage provider.ExchangeStage, retryAfter time.Duration) provider.Reconciliation {
	return provider.Reconciliation{
		Disposition: provider.ReconciliationReviewRequired,
		Remote:      remote,
		Failure:     ambiguousFailure(code, message, liability, stage),
		RetryAfter:  retryAfter,
	}
}

func boundedMessage(message string) string {
	message = strings.TrimSpace(message)
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, message)
	if len(message) > maxPluginTextBytes {
		message = message[:maxPluginTextBytes]
		for !utf8.ValidString(message) {
			message = message[:len(message)-1]
		}
	}
	return message
}

func isNilProvider(delegate plugin.Provider) bool {
	if delegate == nil {
		return true
	}
	value := reflect.ValueOf(delegate)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
