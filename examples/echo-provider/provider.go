// Package echo is an external-plugin-shaped example. It intentionally has no
// dependency on Media2API internal packages or host storage handles.
package echo

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

type Mode string

const (
	ModeCompleted Mode = "completed"
	ModeAccepted  Mode = "accepted"
)

type Provider struct {
	mode Mode
}

// maxEchoOutputs is a defensive ceiling for the executable example. A remote
// operation is durable, untrusted evidence; never let a malformed or manually
// edited operation ID turn its encoded count into an unbounded allocation or
// output loop. Production providers should apply their own model-specific
// capability limits before accepting a request as well.
const maxEchoOutputs = 64

func New(mode Mode) (Provider, error) {
	if mode != ModeCompleted && mode != ModeAccepted {
		return Provider{}, fmt.Errorf("unsupported echo mode %q", mode)
	}
	return Provider{mode: mode}, nil
}

func (Provider) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "echo-images", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Echo Images Provider",
		Description:   "Deterministic external provider example",
		Capabilities:  []string{"image.generate", "poll", plugin.CapabilityArtifactOutput},
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func (Provider) IsProviderPlugin() {}

func (Provider) Plan(input plugin.PlanInput) plugin.CapabilityDecision {
	if err := input.Validate(); err != nil {
		return plugin.UnsupportedCapability("request", err.Error())
	}
	if input.Request.Operation != media.OperationGenerate {
		return plugin.UnsupportedCapability("operation", "echo provider supports image generation only")
	}
	return plugin.LosslessCapability()
}

// Submit is the stream-only compatibility path used by hosts that do not
// expose ArtifactHost yet. The trusted Media2API bridge prefers
// SubmitWithHost for this ArtifactProvider, so no Artifact identity is minted
// here. Keeping this path executable makes the public conformance fixture
// useful to older SDK hosts while preserving the same bounded PNG bytes.
func (p Provider) Submit(ctx context.Context, attempt plugin.Attempt) plugin.Submission {
	if err := attempt.Validate(); err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: beforeExchangeFailure("invalid_attempt", err.Error(), plugin.FailureInvalidRequest)}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: beforeExchangeFailure("context_canceled_before_submit", err.Error(), plugin.FailureCanceled)}
	}
	if p.mode == ModeAccepted {
		return plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{
			ID: remoteID(attempt.AttemptID, attempt.Request.Output.Count), ProviderRequestID: attempt.ProviderIdempotencyKey,
		}}
	}
	completion, err := inlineCompletion(ctx, attempt.Request.Output.Count)
	if err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionAmbiguous, Failure: completedOutputFailure(err)}
	}
	return plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: completion}
}

func (Provider) Poll(ctx context.Context, remote plugin.RemoteOperation) plugin.PollResult {
	if err := remote.Validate(); err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousFailure("invalid_remote", err.Error())}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousFailure("context_canceled_before_poll", err.Error())}
	}
	completion, err := inlineCompletion(ctx, remoteOutputCount(remote))
	if err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: completedOutputFailure(err)}
	}
	return plugin.PollResult{Disposition: plugin.PollCompleted, Completion: completion}
}

func (Provider) Cancel(_ context.Context, remote plugin.RemoteOperation) plugin.Cancellation {
	if err := remote.Validate(); err != nil {
		return plugin.Cancellation{Disposition: plugin.CancellationAmbiguous, Failure: ambiguousFailure("invalid_remote", err.Error())}
	}
	return plugin.Cancellation{Disposition: plugin.CancellationNotSupported}
}

func (Provider) Reconcile(ctx context.Context, request plugin.ReconcileRequest) plugin.Reconciliation {
	if err := request.Validate(); err != nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: ambiguousFailure("invalid_reconciliation", err.Error())}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: ambiguousFailure("context_canceled_before_reconcile", err.Error())}
	}
	if request.Remote != nil {
		completion, err := inlineCompletion(ctx, remoteOutputCount(*request.Remote))
		if err != nil {
			return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Remote: request.Remote, Failure: completedOutputFailure(err)}
		}
		return plugin.Reconciliation{Disposition: plugin.ReconciliationCompleted, Remote: request.Remote, Completion: completion}
	}
	return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: ambiguousFailure("not_found", "echo has no remote lookup without an operation ID")}
}

// SubmitWithHost is the preferred path for the Media2API Host Bridge. The
// provider supplies bytes but the host owns staging, Artifact IDs, storage,
// and all durable metadata. The provider never sees a URL or object key.
func (p Provider) SubmitWithHost(ctx context.Context, attempt plugin.Attempt, host plugin.ArtifactHost) plugin.Submission {
	if err := attempt.Validate(); err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: beforeExchangeFailure("invalid_attempt", err.Error(), plugin.FailureInvalidRequest)}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: beforeExchangeFailure("context_canceled_before_submit", err.Error(), plugin.FailureCanceled)}
	}
	if host == nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: beforeExchangeFailure("artifact_host_required", "echo Artifact Provider requires an ArtifactHost", plugin.FailureInternal)}
	}
	if p.mode == ModeAccepted {
		return plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{
			ID: remoteID(attempt.AttemptID, attempt.Request.Output.Count), ProviderRequestID: attempt.ProviderIdempotencyKey,
		}}
	}
	completion, err := writeCompletion(ctx, host, attempt.Request.Output.Count)
	if err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionAmbiguous, Failure: completedOutputFailure(err)}
	}
	return plugin.Submission{Disposition: plugin.SubmissionCompleted, Completion: completion}
}

// PollWithHost completes the accepted deterministic remote operation and
// transfers its bytes through the host-owned Artifact seam.
func (Provider) PollWithHost(ctx context.Context, remote plugin.RemoteOperation, host plugin.ArtifactHost) plugin.PollResult {
	if err := remote.Validate(); err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousFailure("invalid_remote", err.Error())}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: ambiguousFailure("context_canceled_before_poll", err.Error())}
	}
	if host == nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: completedOutputFailure(errors.New("echo Artifact Provider requires an ArtifactHost"))}
	}
	completion, err := writeCompletion(ctx, host, remoteOutputCount(remote))
	if err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: completedOutputFailure(err)}
	}
	return plugin.PollResult{Disposition: plugin.PollCompleted, Completion: completion}
}

// ReconcileWithHost uses the same deterministic remote evidence as Poll. It
// deliberately does not invent a remote operation from an idempotency key;
// an operator must provide an operation ID before bytes can be materialized.
func (p Provider) ReconcileWithHost(ctx context.Context, request plugin.ReconcileRequest, host plugin.ArtifactHost) plugin.Reconciliation {
	if err := request.Validate(); err != nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: ambiguousFailure("invalid_reconciliation", err.Error())}
	}
	if err := contextErr(ctx); err != nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Remote: request.Remote, Failure: ambiguousFailure("context_canceled_before_reconcile", err.Error())}
	}
	if request.Remote == nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: ambiguousFailure("not_found", "echo has no remote lookup without an operation ID")}
	}
	if host == nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Remote: request.Remote, Failure: completedOutputFailure(errors.New("echo Artifact Provider requires an ArtifactHost"))}
	}
	completion, err := writeCompletion(ctx, host, remoteOutputCount(*request.Remote))
	if err != nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Remote: request.Remote, Failure: completedOutputFailure(err)}
	}
	return plugin.Reconciliation{Disposition: plugin.ReconciliationCompleted, Remote: request.Remote, Completion: completion}
}

// writeCompletion turns deterministic provider bytes into host-owned output
// streams. If a later output fails, already returned streams are closed so a
// host can release any staging resources immediately.
func writeCompletion(ctx context.Context, host plugin.ArtifactHost, count int) (*plugin.Completion, error) {
	if count < 1 {
		return nil, fmt.Errorf("output count must be positive")
	}
	outputs := make([]plugin.ArtifactOutput, 0, count)
	for index := 0; index < count; index++ {
		if err := contextErr(ctx); err != nil {
			closeArtifactOutputs(outputs)
			return nil, err
		}
		output, err := host.WriteOutput(ctx, plugin.ArtifactOutputSpec{MediaType: "image/png"}, bytes.NewReader(echoPNG()))
		if err != nil {
			closeArtifactOutputs(outputs)
			return nil, fmt.Errorf("write Artifact output %d: %w", index, err)
		}
		if err := output.Validate(); err != nil {
			if output.Reader != nil {
				_ = output.Reader.Close()
			}
			closeArtifactOutputs(outputs)
			return nil, fmt.Errorf("host returned invalid Artifact output %d: %w", index, err)
		}
		outputs = append(outputs, output)
	}
	return &plugin.Completion{
		Outputs: outputs,
		Usage:   media.Usage{OutputUnits: int64(count)},
		UsageMeasurements: []media.UsageMeasurement{{
			Unit: "image", Quantity: int64(count),
		}},
	}, nil
}

func inlineCompletion(ctx context.Context, count int) (*plugin.Completion, error) {
	if count < 1 {
		return nil, fmt.Errorf("output count must be positive")
	}
	outputs := make([]plugin.ArtifactOutput, 0, count)
	for index := 0; index < count; index++ {
		if err := contextErr(ctx); err != nil {
			closeArtifactOutputs(outputs)
			return nil, err
		}
		payload := echoPNG()
		outputs = append(outputs, plugin.ArtifactOutput{
			MediaType: "image/png",
			Reader:    io.NopCloser(bytes.NewReader(payload)),
			SizeBytes: int64(len(payload)),
		})
	}
	return &plugin.Completion{
		Outputs: outputs,
		Usage:   media.Usage{OutputUnits: int64(count)},
		UsageMeasurements: []media.UsageMeasurement{{
			Unit: "image", Quantity: int64(count),
		}},
	}, nil
}

func closeArtifactOutputs(outputs []plugin.ArtifactOutput) {
	for index := range outputs {
		if outputs[index].Reader != nil {
			_ = outputs[index].Reader.Close()
		}
	}
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return errors.New("context is nil")
	}
	return ctx.Err()
}

func beforeExchangeFailure(code, message string, class plugin.FailureClass) *plugin.Failure {
	return &plugin.Failure{Class: class, Code: code, Message: message,
		Retry: plugin.RetrySameAttempt, Liability: plugin.LiabilityNone,
		Stage: plugin.ExchangeBeforeRequestWrite}
}

func completedOutputFailure(err error) *plugin.Failure {
	message := "Artifact output transfer failed"
	if err != nil {
		message = err.Error()
	}
	return &plugin.Failure{Class: plugin.FailureInternal, Code: "artifact_output_failed", Message: message,
		Retry: plugin.RetryReconcile, Liability: plugin.LiabilityConfirmed,
		Stage: plugin.ExchangeResponseCompleted}
}

func remoteID(attemptID string, count int) string {
	if count < 1 {
		count = 1
	}
	if count == 1 {
		return "echo-remote-" + attemptID
	}
	return "echo-remote-" + attemptID + "-n" + strconv.Itoa(count)
}

func remoteOutputCount(remote plugin.RemoteOperation) int {
	const marker = "-n"
	index := strings.LastIndex(remote.ID, marker)
	if index >= 0 && index+len(marker) < len(remote.ID) {
		count, err := strconv.Atoi(remote.ID[index+len(marker):])
		if err == nil && count > 0 && count <= maxEchoOutputs {
			return count
		}
	}
	return 1
}

// echoPNG is a deterministic 1x1 PNG used only by the executable example.
// The host still validates and persists it like any other provider output.
func echoPNG() []byte {
	const encoded = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGAAAAAEAAH2FzhVAAAAAElFTkSuQmCC"
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		// The constant is checked by tests; returning nil keeps this helper free
		// of a panic path if it is ever edited incorrectly.
		return nil
	}
	return payload
}

func ambiguousFailure(code, message string) *plugin.Failure {
	return &plugin.Failure{Class: plugin.FailureInternal, Code: code, Message: message,
		Retry: plugin.RetryReconcile, Liability: plugin.LiabilityPossible,
		Stage: plugin.ExchangeRequestWriteStarted}
}

var _ plugin.Provider = Provider{}
var _ plugin.ArtifactProvider = Provider{}
