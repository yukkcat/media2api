package plugin

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/yukkcat/media2api/sdk/media"
)

// Artifact capability names are descriptive manifest declarations. They do
// not grant a plugin access by themselves; the host only supplies the
// corresponding ArtifactHost to a trusted or separately-authorized Provider.
const (
	CapabilityArtifactInput  = "artifact.input.v1"
	CapabilityArtifactOutput = "artifact.output.v1"
)

// ArtifactInput is a host-authorized, bounded stream for one canonical input
// Artifact. The Provider must close Reader before returning from its lifecycle
// method. ArtifactID is opaque and must not be interpreted as a path or URL.
type ArtifactInput struct {
	Ref       media.ArtifactRef
	Reader    io.ReadCloser
	MediaType string
	Filename  string
	SizeBytes int64
}

func (input ArtifactInput) Validate() error {
	if err := input.Ref.Validate(); err != nil {
		return err
	}
	if isNilReadCloser(input.Reader) {
		return fmt.Errorf("Artifact input reader is required")
	}
	if strings.TrimSpace(input.MediaType) == "" {
		return fmt.Errorf("Artifact input media type is required")
	}
	if input.SizeBytes < 0 {
		return fmt.Errorf("Artifact input size cannot be negative")
	}
	return nil
}

// ArtifactOutput describes one provider-produced byte stream. The host owns
// the stream after the Provider returns and transfers it through the normal
// Artifact Processor; a plugin must not expose a URL or a storage path here.
type ArtifactOutput struct {
	MediaType string
	Reader    io.ReadCloser
	SizeBytes int64
}

func (output ArtifactOutput) Validate() error {
	if strings.TrimSpace(output.MediaType) == "" {
		return fmt.Errorf("Artifact output media type is required")
	}
	if isNilReadCloser(output.Reader) {
		return fmt.Errorf("Artifact output reader is required")
	}
	if output.SizeBytes < 0 {
		return fmt.Errorf("Artifact output size cannot be negative")
	}
	return nil
}

// ArtifactOutputSpec describes the media type expected from WriteOutput.
type ArtifactOutputSpec struct {
	MediaType string
}

func (spec ArtifactOutputSpec) Validate() error {
	if strings.TrimSpace(spec.MediaType) == "" {
		return fmt.Errorf("Artifact output media type is required")
	}
	return nil
}

// ArtifactHost is the only host capability exposed to an Artifact-aware
// Provider. OpenInput is authorized against the frozen Attempt by the host.
// WriteOutput copies a provider response into a bounded host-owned staging
// stream and returns a handle that may be placed in Completion.Outputs.
// Implementations must not expose PostgreSQL, Valkey, credentials, URLs, or
// object-store keys through this interface.
type ArtifactHost interface {
	OpenInput(context.Context, media.ArtifactRef) (ArtifactInput, error)
	WriteOutput(context.Context, ArtifactOutputSpec, io.Reader) (ArtifactOutput, error)
}

// ArtifactProvider is an optional extension of Provider. It preserves the v1
// lifecycle and lets a Provider use the host Artifact seam when it needs input
// bytes or wants the host to spool an upstream response. A Provider that does
// not implement this interface remains valid and can still return a
// Completion with its own bounded output reader.
type ArtifactProvider interface {
	Provider
	SubmitWithHost(context.Context, Attempt, ArtifactHost) Submission
	PollWithHost(context.Context, RemoteOperation, ArtifactHost) PollResult
	ReconcileWithHost(context.Context, ReconcileRequest, ArtifactHost) Reconciliation
}

// Completion is a provider result whose bytes can be handed to the host
// Artifact Processor. It intentionally contains no Artifact IDs: the host
// reserves stable identities and persists them transactionally after the
// provider exchange.
type Completion struct {
	Outputs           []ArtifactOutput         `json:"-"`
	RevisedPrompt     string                   `json:"revised_prompt,omitempty"`
	ProviderRequestID string                   `json:"provider_request_id,omitempty"`
	Usage             media.Usage              `json:"usage"`
	TokenUsage        *media.TokenUsage        `json:"token_usage,omitempty"`
	UsageMeasurements []media.UsageMeasurement `json:"usage_measurements,omitempty"`
	Warnings          []string                 `json:"warnings,omitempty"`
}

func (completion Completion) Validate() error {
	if len(completion.Outputs) == 0 {
		return fmt.Errorf("completion requires at least one Artifact output")
	}
	for index, output := range completion.Outputs {
		if err := output.Validate(); err != nil {
			return fmt.Errorf("Artifact output %d: %w", index, err)
		}
	}
	if err := completion.Usage.Validate(); err != nil {
		return fmt.Errorf("completion usage: %w", err)
	}
	if err := completion.TokenUsage.Validate(); err != nil {
		return fmt.Errorf("completion token usage: %w", err)
	}
	for index, measurement := range completion.UsageMeasurements {
		if err := measurement.Validate(); err != nil {
			return fmt.Errorf("completion usage measurement %d: %w", index, err)
		}
	}
	if completion.ProviderRequestID != "" {
		if err := nonBlankToken("completion provider request ID", completion.ProviderRequestID); err != nil {
			return err
		}
	}
	if len(completion.RevisedPrompt) > 4096 {
		return fmt.Errorf("completion revised prompt is too long")
	}
	for index, warning := range completion.Warnings {
		if strings.TrimSpace(warning) == "" {
			return fmt.Errorf("completion warning %d cannot be empty", index)
		}
	}
	return nil
}
