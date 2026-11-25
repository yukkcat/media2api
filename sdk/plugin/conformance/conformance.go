// Package conformance contains host-independent checks for Media2API public
// plugins. It deliberately imports only sdk/media and sdk/plugin, so an
// extension author can run the same checks from a separate Go module.
package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

// ProviderFixture supplies bounded, deterministic inputs for a provider probe.
// The fixture contains no credentials, network clients, or Core handles.
type ProviderFixture struct {
	Plan      plugin.PlanInput
	Attempt   plugin.Attempt
	Reconcile plugin.ReconcileRequest
}

// ProviderReport records the outcomes observed by RunProvider. A nil optional
// outcome means that the provider disposition did not require that lifecycle
// call (for example, a completed Submit has no Poll call, or a completed Poll
// has no cancellation call).
type ProviderReport struct {
	Manifest       plugin.Manifest
	Plan           plugin.CapabilityDecision
	Submission     *plugin.Submission
	Poll           *plugin.PollResult
	Cancellation   *plugin.Cancellation
	Reconciliation *plugin.Reconciliation
}

// ClientFixture supplies bounded, deterministic inputs for a client probe.
// The host remains responsible for authenticating and bounding the inbound
// stream before it reaches the Client implementation.
type ClientFixture struct {
	Inbound plugin.InboundRequest
	Render  plugin.RenderInput
}

// ClientReport records the two observations made by RunClient. The response
// body is deliberately left open: a host owns response limits and closing the
// stream, while a conformance test may use ReadBoundedResponse when it wants
// to inspect the bytes.
type ClientReport struct {
	Manifest plugin.Manifest
	Decoded  plugin.DecodedRequest
	Response plugin.OutboundResponse
}

// RunClient validates a client manifest and exercises Decode followed by
// Render. It does not authenticate, create a Job, or apply response policy;
// those are host responsibilities. A client must return a valid canonical
// request and a bounded-stream response for the supplied render input.
func RunClient(ctx context.Context, client plugin.Client, fixture ClientFixture) (ClientReport, error) {
	if ctx == nil {
		return ClientReport{}, fmt.Errorf("client conformance context is nil")
	}
	if client == nil {
		return ClientReport{}, fmt.Errorf("client conformance client is nil")
	}
	manifest := client.Manifest()
	if err := ValidateManifest(manifest, plugin.PluginKindClient); err != nil {
		return ClientReport{}, err
	}
	if err := fixture.Inbound.Validate(); err != nil {
		return ClientReport{}, fmt.Errorf("client fixture inbound request: %w", err)
	}
	if err := fixture.Render.Validate(); err != nil {
		return ClientReport{}, fmt.Errorf("client fixture render input: %w", err)
	}
	report := ClientReport{Manifest: manifest}
	decoded, err := client.Decode(ctx, fixture.Inbound)
	if err != nil {
		return report, fmt.Errorf("client decode: %w", err)
	}
	if err := ValidateClientDecode(decoded); err != nil {
		return report, err
	}
	report.Decoded = decoded
	response, err := client.Render(ctx, fixture.Render)
	if err != nil {
		closeResponseBody(response)
		return report, fmt.Errorf("client render: %w", err)
	}
	if err := ValidateClientRender(response); err != nil {
		closeResponseBody(response)
		return report, err
	}
	report.Response = response
	return report, nil
}

// RunProvider validates a provider manifest and exercises only the safe
// lifecycle implied by its returned disposition. It does not retry Submit or
// issue cancellation after a terminal Poll. A provider may reject the fixture
// as unsupported; that is a valid, observable Plan result and stops the probe
// before Submit.
func RunProvider(ctx context.Context, provider plugin.Provider, fixture ProviderFixture) (ProviderReport, error) {
	if ctx == nil {
		return ProviderReport{}, fmt.Errorf("provider conformance context is nil")
	}
	if provider == nil {
		return ProviderReport{}, fmt.Errorf("provider conformance provider is nil")
	}
	manifest := provider.Manifest()
	if err := ValidateManifest(manifest, plugin.PluginKindProvider); err != nil {
		return ProviderReport{}, err
	}
	if err := fixture.Plan.Validate(); err != nil {
		return ProviderReport{}, fmt.Errorf("provider fixture plan: %w", err)
	}
	if err := fixture.Attempt.Validate(); err != nil {
		return ProviderReport{}, fmt.Errorf("provider fixture attempt: %w", err)
	}
	if !requestsEqual(fixture.Plan.Request, fixture.Attempt.Request) {
		return ProviderReport{}, fmt.Errorf("provider fixture plan and attempt requests disagree")
	}
	if fixture.Plan.UpstreamModelID != fixture.Attempt.UpstreamModelID {
		return ProviderReport{}, fmt.Errorf("provider fixture plan and attempt models disagree")
	}
	report := ProviderReport{Manifest: manifest}
	report.Plan = provider.Plan(fixture.Plan)
	if err := report.Plan.Validate(); err != nil {
		return report, fmt.Errorf("provider plan: %w", err)
	}
	if !report.Plan.Lossless {
		return report, nil
	}

	submission := provider.Submit(ctx, fixture.Attempt)
	report.Submission = &submission
	if err := submission.Validate(); err != nil {
		return report, fmt.Errorf("provider submission: %w", err)
	}

	switch submission.Disposition {
	case plugin.SubmissionAccepted:
		if submission.Remote == nil {
			return report, fmt.Errorf("accepted provider submission has no remote operation")
		}
		poll := provider.Poll(ctx, *submission.Remote)
		report.Poll = &poll
		if err := poll.Validate(); err != nil {
			return report, fmt.Errorf("provider poll: %w", err)
		}
		if poll.Disposition == plugin.PollAmbiguous {
			reconcile, err := normalizeReconcile(fixture.Reconcile, fixture.Attempt, submission.Remote)
			if err != nil {
				return report, fmt.Errorf("provider fixture reconciliation: %w", err)
			}
			result, err := RunProviderReconciliation(ctx, provider, reconcile)
			if err != nil {
				return report, err
			}
			report.Reconciliation = &result
		}
	case plugin.SubmissionAmbiguous:
		reconcile, err := normalizeReconcile(fixture.Reconcile, fixture.Attempt, submission.Remote)
		if err != nil {
			return report, fmt.Errorf("provider fixture reconciliation: %w", err)
		}
		result, err := RunProviderReconciliation(ctx, provider, reconcile)
		if err != nil {
			return report, err
		}
		report.Reconciliation = &result
	}
	return report, nil
}

// RunProviderCancellation is an explicit, side-effecting cancellation probe.
// Callers decide when cancellation is valid for their remote lifecycle; the
// generic RunProvider probe never invents this operation.
func RunProviderCancellation(ctx context.Context, provider plugin.Provider, remote plugin.RemoteOperation) (plugin.Cancellation, error) {
	if ctx == nil {
		return plugin.Cancellation{}, fmt.Errorf("provider conformance context is nil")
	}
	if provider == nil {
		return plugin.Cancellation{}, fmt.Errorf("provider conformance provider is nil")
	}
	if err := ValidateManifest(provider.Manifest(), plugin.PluginKindProvider); err != nil {
		return plugin.Cancellation{}, err
	}
	if err := remote.Validate(); err != nil {
		return plugin.Cancellation{}, fmt.Errorf("provider remote: %w", err)
	}
	result := provider.Cancel(ctx, remote)
	if err := result.Validate(); err != nil {
		return result, fmt.Errorf("provider cancellation: %w", err)
	}
	return result, nil
}

// RunProviderReconciliation is an explicit reconciliation probe. It validates
// the evidence first so a fixture cannot accidentally reconcile an unrelated
// remote operation or idempotency key.
func RunProviderReconciliation(ctx context.Context, provider plugin.Provider, request plugin.ReconcileRequest) (plugin.Reconciliation, error) {
	if ctx == nil {
		return plugin.Reconciliation{}, fmt.Errorf("provider conformance context is nil")
	}
	if provider == nil {
		return plugin.Reconciliation{}, fmt.Errorf("provider conformance provider is nil")
	}
	if err := ValidateManifest(provider.Manifest(), plugin.PluginKindProvider); err != nil {
		return plugin.Reconciliation{}, err
	}
	if err := request.Validate(); err != nil {
		return plugin.Reconciliation{}, fmt.Errorf("provider reconciliation request: %w", err)
	}
	result := provider.Reconcile(ctx, request)
	if err := result.Validate(); err != nil {
		return result, fmt.Errorf("provider reconciliation: %w", err)
	}
	return result, nil
}

func normalizeReconcile(request plugin.ReconcileRequest, attempt plugin.Attempt, submitted *plugin.RemoteOperation) (plugin.ReconcileRequest, error) {
	if request.Remote == nil && strings.TrimSpace(request.ProviderRequestID) == "" && strings.TrimSpace(request.IdempotencyKey) == "" {
		if submitted != nil {
			remote := *submitted
			request.Remote = &remote
		} else {
			request.IdempotencyKey = attempt.ProviderIdempotencyKey
		}
	}
	if request.IdempotencyKey != "" && request.IdempotencyKey != attempt.ProviderIdempotencyKey {
		return plugin.ReconcileRequest{}, fmt.Errorf("reconciliation idempotency key disagrees with attempt")
	}
	if submitted == nil && request.Remote == nil && request.ProviderRequestID != "" && request.IdempotencyKey == "" {
		return plugin.ReconcileRequest{}, fmt.Errorf("provider request ID requires a submitted remote or the attempt idempotency key")
	}
	if submitted != nil {
		if request.Remote != nil && request.Remote.ID != submitted.ID {
			return plugin.ReconcileRequest{}, fmt.Errorf("reconciliation remote operation disagrees with submission")
		}
		if request.ProviderRequestID != "" && submitted.ProviderRequestID != "" && request.ProviderRequestID != submitted.ProviderRequestID {
			return plugin.ReconcileRequest{}, fmt.Errorf("reconciliation provider request ID disagrees with submission")
		}
		if request.Remote != nil && request.Remote.ProviderRequestID != "" && submitted.ProviderRequestID != "" && request.Remote.ProviderRequestID != submitted.ProviderRequestID {
			return plugin.ReconcileRequest{}, fmt.Errorf("reconciliation remote provider request ID disagrees with submission")
		}
	}
	return request, nil
}

// ValidateManifest checks the host-facing identity rules required before a
// plugin can be considered executable. Lifecycle publication is deliberately
// required here: draft and retired revisions belong in catalogs, not runtime
// execution probes.
func ValidateManifest(manifest plugin.Manifest, kind plugin.PluginKind) error {
	if err := manifest.Validate(); err != nil {
		return fmt.Errorf("plugin manifest: %w", err)
	}
	if manifest.Key.Kind != kind {
		return fmt.Errorf("plugin manifest kind is %q, want %q", manifest.Key.Kind, kind)
	}
	if manifest.Lifecycle != plugin.LifecyclePublished {
		return fmt.Errorf("plugin manifest lifecycle is %q, want %q", manifest.Lifecycle, plugin.LifecyclePublished)
	}
	return nil
}

// ValidateClientDecode validates the result at the Client Decode seam. The
// host still owns request size, authentication, idempotency, and Job creation.
func ValidateClientDecode(result plugin.DecodedRequest) error {
	if err := result.Validate(); err != nil {
		return fmt.Errorf("client decode: %w", err)
	}
	return nil
}

// ValidateClientRender validates the result at the Client Render seam without
// reading or closing its body. The host remains responsible for applying the
// response byte limit and closing the stream.
func ValidateClientRender(result plugin.OutboundResponse) error {
	if err := result.Validate(); err != nil {
		return fmt.Errorf("client render: %w", err)
	}
	return nil
}

// ReadBoundedResponse is an optional helper for conformance tests. It consumes
// and closes a plugin response using a caller-provided limit; it is not a host
// transport and must not be used to bypass the host's own response policy.
func ReadBoundedResponse(response plugin.OutboundResponse, maxBytes int64) ([]byte, error) {
	closeBody := response.Body != nil
	if closeBody {
		defer func() { _ = response.Body.Close() }()
	}
	if err := ValidateClientRender(response); err != nil {
		return nil, err
	}
	if maxBytes < 1 {
		return nil, fmt.Errorf("response limit must be positive")
	}
	readLimit := maxBytes
	if maxBytes < math.MaxInt64 {
		readLimit++
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, readLimit))
	if err != nil {
		return nil, fmt.Errorf("read client response: %w", err)
	}
	if maxBytes < math.MaxInt64 && int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("client response exceeds %d bytes", maxBytes)
	}
	return body, nil
}

func closeResponseBody(response plugin.OutboundResponse) {
	if response.Body != nil {
		_ = response.Body.Close()
	}
}

// requestsEqual compares the semantic request value at the Plan/Attempt seam.
// A plugin fixture is allowed to represent omitted optional collections as
// either nil or empty; those forms carry the same canonical meaning.
func requestsEqual(left, right media.Request) bool {
	left = normalizeRequest(left)
	right = normalizeRequest(right)
	return reflect.DeepEqual(left, right)
}

func normalizeRequest(request media.Request) media.Request {
	request = request.Clone()
	if request.Inputs == nil {
		request.Inputs = []media.ArtifactRef{}
	}
	if request.ProviderOptions == nil {
		request.ProviderOptions = map[string]json.RawMessage{}
	}
	return request
}
