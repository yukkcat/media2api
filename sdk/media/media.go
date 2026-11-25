// Package media contains the protocol-neutral, image-first data contract for
// Media2API extensions. It deliberately does not expose delivery locations,
// credentials, tenant identity, or host implementation details.
package media

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/sdk/imagecontract"
)

// Kind identifies the media family handled by a request. The public v1 SDK is
// intentionally image-only; video is not part of this contract yet.
type Kind string

const KindImage Kind = "image"

func (k Kind) Valid() bool { return k == KindImage }

// Operation identifies the image operation requested from a provider.
type Operation string

const (
	OperationGenerate  Operation = "generate"
	OperationEdit      Operation = "edit"
	OperationVariation Operation = "variation"
	OperationUpscale   Operation = "upscale"
)

func (o Operation) Valid() bool {
	switch o {
	case OperationGenerate, OperationEdit, OperationVariation, OperationUpscale:
		return true
	default:
		return false
	}
}

// ArtifactRef refers to an Artifact owned by the host. ArtifactID is opaque:
// an extension must not infer a URL, path, storage provider, or encoding from
// it.
type ArtifactRef struct {
	ArtifactID string `json:"artifact_id"`
}

func (r ArtifactRef) Validate() error {
	if strings.TrimSpace(r.ArtifactID) == "" {
		return fmt.Errorf("artifact ID is required")
	}
	return nil
}

// OutputOptions describes image output constraints. A zero width and height
// means that the provider chooses dimensions. Explicit dimensions must be
// supplied as a pair.
type OutputOptions struct {
	Count       int    `json:"count"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
	Quality     string `json:"quality,omitempty"`
}

func (o OutputOptions) Validate() error {
	if o.Count < 1 {
		return fmt.Errorf("output count must be positive")
	}
	if o.Width < 0 || o.Height < 0 {
		return fmt.Errorf("output dimensions cannot be negative")
	}
	if (o.Width == 0) != (o.Height == 0) {
		return fmt.Errorf("output width and height must be supplied together")
	}
	if o.AspectRatio != "" {
		if _, _, ok := parseRatio(o.AspectRatio); !ok {
			return fmt.Errorf("output aspect ratio must be positive WIDTH:HEIGHT")
		}
	}
	return nil
}

// Request is the protocol-neutral input supplied to a Client or Provider
// extension. Authentication, idempotency, routing, and response delivery are
// host concerns and intentionally have no fields here.
type Request struct {
	Kind            Kind                       `json:"kind"`
	Operation       Operation                  `json:"operation"`
	PublicModelID   string                     `json:"public_model_id"`
	Prompt          string                     `json:"prompt,omitempty"`
	NegativePrompt  string                     `json:"negative_prompt,omitempty"`
	Inputs          []ArtifactRef              `json:"inputs,omitempty"`
	Mask            *ArtifactRef               `json:"mask,omitempty"`
	Output          OutputOptions              `json:"output"`
	ProviderOptions map[string]json.RawMessage `json:"provider_options,omitempty"`
	ImageContract   *imagecontract.Request     `json:"image_contract,omitempty"`
}

// Validate checks only the stable public contract. Provider-specific option
// names and limits are evaluated by the selected Provider adapter.
func (r Request) Validate() error {
	if !r.Kind.Valid() {
		return fmt.Errorf("invalid media kind %q", r.Kind)
	}
	if !r.Operation.Valid() {
		return fmt.Errorf("invalid media operation %q", r.Operation)
	}
	if strings.TrimSpace(r.PublicModelID) == "" {
		return fmt.Errorf("public model ID is required")
	}
	if strings.TrimSpace(r.Prompt) == "" && len(r.Inputs) == 0 && r.ImageContract == nil {
		return fmt.Errorf("prompt or input artifact is required")
	}
	for index, input := range r.Inputs {
		if err := input.Validate(); err != nil {
			return fmt.Errorf("input artifact %d: %w", index, err)
		}
	}
	if r.Mask != nil {
		if err := r.Mask.Validate(); err != nil {
			return fmt.Errorf("mask: %w", err)
		}
	}
	if err := r.Output.Validate(); err != nil {
		return err
	}
	if err := validateProviderOptions(r.ProviderOptions); err != nil {
		return err
	}
	if r.ImageContract != nil {
		if err := imagecontract.BuiltinValidator().ValidateRequest(*r.ImageContract); err != nil {
			return err
		}
		if r.ImageContract.Model != r.PublicModelID || r.ImageContract.Operation != string(r.Operation) {
			return fmt.Errorf("image contract identity differs from request")
		}
	}
	return nil
}

// Clone returns a fully independent copy of the request, including raw JSON
// option bytes and optional input/mask values.
func (r Request) Clone() Request {
	clone := r
	if r.ImageContract != nil {
		contract := r.ImageContract.Clone()
		clone.ImageContract = &contract
	}
	clone.Inputs = append([]ArtifactRef(nil), r.Inputs...)
	if r.Mask != nil {
		mask := *r.Mask
		clone.Mask = &mask
	}
	if r.ProviderOptions != nil {
		clone.ProviderOptions = make(map[string]json.RawMessage, len(r.ProviderOptions))
		for key, value := range r.ProviderOptions {
			clone.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	return clone
}

// Artifact contains host-owned metadata for one completed image. It has no
// delivery URL or encoded payload; those are selected by the client protocol.
type Artifact struct {
	ArtifactID string `json:"artifact_id"`
	MediaType  string `json:"media_type"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	SizeBytes  int64  `json:"size_bytes"`
}

func (a Artifact) Validate() error {
	if err := (ArtifactRef{ArtifactID: a.ArtifactID}).Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(a.MediaType) == "" {
		return fmt.Errorf("artifact media type is required")
	}
	if a.Width < 0 || a.Height < 0 {
		return fmt.Errorf("artifact dimensions cannot be negative")
	}
	if (a.Width == 0) != (a.Height == 0) {
		return fmt.Errorf("artifact width and height must be supplied together")
	}
	if a.SizeBytes < 0 {
		return fmt.Errorf("artifact size cannot be negative")
	}
	return nil
}

// Usage contains provider-neutral, non-monetary unit measurements.
type Usage struct {
	InputUnits  int64 `json:"input_units"`
	OutputUnits int64 `json:"output_units"`
}

// TokenUsage contains counts explicitly reported by the upstream provider.
// Pointers preserve the difference between a reported zero and an absent count.
type TokenUsage struct {
	InputTokens  *int64 `json:"input_tokens,omitempty"`
	OutputTokens *int64 `json:"output_tokens,omitempty"`
	TotalTokens  *int64 `json:"total_tokens,omitempty"`
}

func (usage *TokenUsage) Validate() error {
	if usage == nil {
		return nil
	}
	for name, value := range map[string]*int64{
		"input_tokens":  usage.InputTokens,
		"output_tokens": usage.OutputTokens,
		"total_tokens":  usage.TotalTokens,
	} {
		if value != nil && *value < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
	}
	return nil
}

func (u Usage) Validate() error {
	if u.InputUnits < 0 || u.OutputUnits < 0 {
		return fmt.Errorf("usage units cannot be negative")
	}
	return nil
}

// UsageMeasurement preserves a provider's raw, non-monetary unit evidence.
// The gateway retains these quantities for request usage and diagnostics;
// a plugin never supplies a monetary amount through this type.
type UsageMeasurement struct {
	Unit     string `json:"unit"`
	Quantity int64  `json:"quantity"`
}

func (m UsageMeasurement) Validate() error {
	if strings.TrimSpace(m.Unit) == "" {
		return fmt.Errorf("usage measurement unit is required")
	}
	if m.Quantity < 0 {
		return fmt.Errorf("usage measurement quantity cannot be negative")
	}
	return nil
}

// Result is the provider-neutral completed result. Delivery representations
// such as URL and Base64 are rendered by the selected Client adapter.
type Result struct {
	Artifacts     []Artifact            `json:"artifacts"`
	Usage         Usage                 `json:"usage"`
	TokenUsage    *TokenUsage           `json:"token_usage,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
	ImageContract *imagecontract.Result `json:"image_contract,omitempty"`
}

func (r Result) Validate() error {
	if len(r.Artifacts) == 0 && r.ImageContract == nil {
		return fmt.Errorf("at least one artifact is required")
	}
	for index, artifact := range r.Artifacts {
		if err := artifact.Validate(); err != nil {
			return fmt.Errorf("artifact %d: %w", index, err)
		}
	}
	if err := r.Usage.Validate(); err != nil {
		return err
	}
	if err := r.TokenUsage.Validate(); err != nil {
		return err
	}
	for index, warning := range r.Warnings {
		if strings.TrimSpace(warning) == "" {
			return fmt.Errorf("warning %d cannot be empty", index)
		}
	}
	if r.ImageContract != nil {
		if err := imagecontract.BuiltinValidator().ValidateResult(*r.ImageContract); err != nil {
			return err
		}
		known := make(map[string]Artifact, len(r.Artifacts))
		for _, a := range r.Artifacts {
			known[a.ArtifactID] = a
		}
		for _, a := range r.ImageContract.Assets {
			verified, ok := known[a.Source.ArtifactID]
			if !ok || a.Source.Kind != "artifact" || verified.MediaType != a.MediaType ||
				(a.SizeBytes != nil && *a.SizeBytes != verified.SizeBytes) ||
				(a.Pixels != nil && (a.Pixels.Width != int64(verified.Width) || a.Pixels.Height != int64(verified.Height))) {
				return fmt.Errorf("image result asset differs from verified Artifact metadata")
			}
		}
	}
	return nil
}

func (r Result) Clone() Result {
	clone := r
	if r.ImageContract != nil {
		contract := r.ImageContract.Clone()
		clone.ImageContract = &contract
	}
	clone.Artifacts = append([]Artifact(nil), r.Artifacts...)
	clone.Warnings = append([]string(nil), r.Warnings...)
	return clone
}

func validateProviderOptions(options map[string]json.RawMessage) error {
	// A nil map is the canonical representation of "no provider options".
	for name, value := range options {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("provider option name is required")
		}
		if len(value) == 0 || !json.Valid(value) {
			return fmt.Errorf("provider option %q must contain valid JSON", name)
		}
	}
	return nil
}

func parseRatio(value string) (int, int, bool) {
	leftText, rightText, found := strings.Cut(strings.TrimSpace(value), ":")
	if !found || strings.Contains(rightText, ":") {
		return 0, 0, false
	}
	left, leftErr := strconv.Atoi(strings.TrimSpace(leftText))
	right, rightErr := strconv.Atoi(strings.TrimSpace(rightText))
	if leftErr != nil || rightErr != nil || left < 1 || right < 1 {
		return 0, 0, false
	}
	return left, right, true
}
