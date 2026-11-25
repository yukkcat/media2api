package media

import (
	"encoding/json"
	"fmt"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/sdk/imagecontract"
)

type Kind string

const (
	KindImage Kind = "image"
	KindVideo Kind = "video"
)

func (k Kind) Valid() bool {
	return k == KindImage || k == KindVideo
}

func (k Kind) OutputUsageUnit() string {
	switch k {
	case KindImage:
		return "image"
	case KindVideo:
		return "video"
	default:
		return ""
	}
}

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

type ArtifactReference struct {
	ArtifactID string
	MediaType  string `json:",omitempty"`
	// SourceFormat records URL versus embedded bytes without retaining a
	// caller-controlled URL. Worker transport policies use it after preparation.
	SourceFormat string `json:",omitempty"`
}

type OutputOptions struct {
	Count           int
	Width           int
	Height          int
	AspectRatio     string
	Quality         string
	DurationSeconds float64
}

// Request is the protocol-independent input persisted with a Job.
type Request struct {
	// SynchronousOutput is set by the native bridge for one live response.
	// Async submissions never opt into request-local output delivery.
	SynchronousOutput bool `json:"synchronous_output,omitempty"`
	// TargetChannelID restricts execution to an existing active model route.
	// It is persisted for retries and never encoded as a provider parameter.
	TargetChannelID string `json:"target_channel_id,omitempty"`
	// Execution-only mask: built-in codecs must not restore native copies of
	// fields explicitly governed by the frozen channel rules. IR holds values.
	ImageRulePaths []string `json:"-"`
	// LocalImageIndex identifies the single-image unit for native array controls.
	LocalImageIndex int `json:"-"`
	RequestID       string
	Kind            Kind
	Operation       Operation
	PublicModelID   string
	Prompt          string
	NegativePrompt  string
	Inputs          []ArtifactReference
	Mask            *ArtifactReference
	Output          OutputOptions
	// CountExplicit is ingress-only context while binding the image contract.
	// The persisted contract records omitted counts as auto and explicit counts
	// as exact.
	CountExplicit      bool `json:"-"`
	ProviderOptions    map[string]json.RawMessage
	ExtraParameters    *ProtocolExtras        `json:"extra_parameters,omitempty"`
	NativeRequest      *ProtocolPayload       `json:",omitempty"`
	ImageContract      *imagecontract.Request `json:"image_contract,omitempty"`
	ImageCodecRevision string                 `json:"image_codec_revision,omitempty"`
	// Empty means the caller omitted response_format; server defaults must not
	// be folded into caller intent or its idempotency fingerprint.
	RequestedDelivery string `json:"requested_delivery,omitempty"`
	// ImageSemantics describes the client adapter's mapping, not the provider.
	// Nil is valid for older jobs and adapters that have not opted in.
	ImageSemantics *ImageSemantics `json:"image_semantics,omitempty"`
}

func (r Request) Validate() error {
	if r.RequestID == "" {
		return fmt.Errorf("request ID is required")
	}
	return r.ValidatePayload()
}

// ValidatePayload checks client-controlled Canonical Request fields before
// Intake assigns the durable Request ID.
func (r Request) ValidatePayload() error {
	if r.TargetChannelID != "" {
		if id, err := ulid.ParseStrict(r.TargetChannelID); err != nil || id.String() != r.TargetChannelID {
			return fmt.Errorf("invalid target channel ID")
		}
	}
	if r.RequestedDelivery != "" && r.RequestedDelivery != "URL" && r.RequestedDelivery != "BASE64" {
		return fmt.Errorf("invalid requested delivery %q", r.RequestedDelivery)
	}
	if !r.Kind.Valid() {
		return fmt.Errorf("invalid media kind %q", r.Kind)
	}
	if !r.Operation.Valid() {
		return fmt.Errorf("invalid media operation %q", r.Operation)
	}
	if r.PublicModelID == "" {
		return fmt.Errorf("public model ID is required")
	}
	if r.Prompt == "" && len(r.Inputs) == 0 && r.NativeRequest == nil && r.ImageContract == nil {
		return fmt.Errorf("prompt or input artifact is required")
	}
	if r.Output.Count < 1 {
		return fmt.Errorf("output count must be positive")
	}
	if r.Output.Width < 0 || r.Output.Height < 0 {
		return fmt.Errorf("output dimensions cannot be negative")
	}
	if r.Output.DurationSeconds < 0 {
		return fmt.Errorf("output duration cannot be negative")
	}
	for index, input := range r.Inputs {
		if input.ArtifactID == "" {
			return fmt.Errorf("input artifact %d requires an artifact ID", index)
		}
		if !validSourceFormat(input.SourceFormat) {
			return fmt.Errorf("input artifact %d has an invalid source format", index)
		}
	}
	if r.Mask != nil && r.Mask.ArtifactID == "" {
		return fmt.Errorf("mask requires an artifact ID")
	}
	if r.Mask != nil && !validSourceFormat(r.Mask.SourceFormat) {
		return fmt.Errorf("mask has an invalid source format")
	}
	if err := r.ExtraParameters.Validate(); err != nil {
		return err
	}
	if err := r.NativeRequest.Validate(len(r.Inputs)); err != nil {
		return fmt.Errorf("native request: %w", err)
	}
	if r.ImageContract != nil {
		if r.NativeRequest != nil && r.NativeRequest.Stream {
			return fmt.Errorf("this image codec revision does not translate streaming requests")
		}
		if !SupportsImageCodec(r.ImageCodecRevision, r.ImageContract) {
			return fmt.Errorf("unsupported frozen image codec revision %q", r.ImageCodecRevision)
		}
		if err := ValidateImageRequest(*r.ImageContract); err != nil {
			return err
		}
		if r.Kind != KindImage || r.ImageContract.Model != r.PublicModelID || r.ImageContract.Operation != string(r.Operation) {
			return fmt.Errorf("image contract identity differs from admission request")
		}
		allowed := map[string]bool{}
		for _, ref := range r.Inputs {
			allowed[ref.ArtifactID] = true
		}
		if r.Mask != nil {
			allowed[r.Mask.ArtifactID] = true
		}
		for _, a := range r.ImageContract.Assets {
			if a.Source.Kind == "artifact" && !allowed[a.Source.ArtifactID] {
				return fmt.Errorf("image contract references an artifact outside admitted inputs")
			}
		}
	}
	return nil
}

type ArtifactResult struct {
	External   bool   `json:"external,omitempty"`
	ArtifactID string `json:"artifact_id"`
	MediaType  string `json:"media_type"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	SizeBytes  int64  `json:"size_bytes"`
}

type Usage struct {
	InputUnits  int64 `json:"input_units"`
	OutputUnits int64 `json:"output_units"`
}

// TokenUsage contains token counts explicitly reported by a provider. Pointers
// distinguish a reported zero from a count the provider did not return.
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

func CloneTokenUsage(usage *TokenUsage) *TokenUsage {
	if usage == nil {
		return nil
	}
	clone := *usage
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
	return &clone
}

// UsageMeasurement is raw provider usage. It is never a monetary amount;
// The gateway retains it for request usage and diagnostics.
type UsageMeasurement struct {
	Unit     string `json:"unit"`
	Quantity int64  `json:"quantity"`
}

func (m UsageMeasurement) Validate() error {
	if m.Unit == "" {
		return fmt.Errorf("usage measurement unit is required")
	}
	if m.Quantity < 0 {
		return fmt.Errorf("usage measurement quantity cannot be negative")
	}
	return nil
}

// Result is the durable provider-independent result after Artifact Transfer.
type Result struct {
	Artifacts         []ArtifactResult `json:"artifacts"`
	RevisedPrompt     string           `json:"revised_prompt,omitempty"`
	ProviderRequestID string           `json:"provider_request_id,omitempty"`
	ProviderTaskID    string           `json:"provider_task_id,omitempty"`
	Usage             Usage            `json:"usage"`
	TokenUsage        *TokenUsage      `json:"token_usage,omitempty"`
	// The legacy JSON name is retained for durable Completion compatibility.
	UsageMeasurements []UsageMeasurement    `json:"usage_measurements,omitempty"`
	Warnings          []string              `json:"warnings,omitempty"`
	NativeResponse    *ProtocolPayload      `json:"native_response,omitempty"`
	ImageContract     *imagecontract.Result `json:"image_contract,omitempty"`
	ImageTarget       *ImageTargetEvidence  `json:"image_target,omitempty"`
}
