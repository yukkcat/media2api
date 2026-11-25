package intake

import (
	"fmt"
	"slices"

	"github.com/yukkcat/media2api/internal/media"
)

type fieldViolation struct {
	param   string
	message string
}

// ValidateModelRevisionConfiguration exposes the canonical configuration
// validator to control-plane writers. The same invariants used during Intake
// are therefore applied before an immutable Model Revision reaches storage.
func ValidateModelRevisionConfiguration(revision ModelRevision) error {
	return revision.validateConfiguration()
}

func (v *fieldViolation) Error() string {
	return v.message
}

func (r ModelRevision) validateConfiguration() error {
	if r.ID == "" || r.TenantID == "" || r.PublicModelID == "" || r.SchedulingDomainID == "" {
		return fmt.Errorf("Model Revision identity is incomplete")
	}
	if !r.Capabilities.MediaKind.Valid() {
		return fmt.Errorf("Model Revision has invalid media kind %q", r.Capabilities.MediaKind)
	}
	if len(r.Capabilities.Operations) == 0 {
		return fmt.Errorf("Model Revision must allow at least one operation")
	}
	for _, operation := range r.Capabilities.Operations {
		if !operation.Valid() {
			return fmt.Errorf("Model Revision has invalid operation %q", operation)
		}
	}
	if r.Capabilities.MaxOutputs < 1 {
		return fmt.Errorf("Model Revision maximum outputs must be positive")
	}
	if r.Capabilities.MaxInputs < 0 || r.Capabilities.MaxWidth < 0 || r.Capabilities.MaxHeight < 0 || r.Capabilities.MaxDurationSeconds < 0 {
		return fmt.Errorf("Model Revision capability limits cannot be negative")
	}
	if !r.PartialOutputPolicy.Valid() {
		return fmt.Errorf("Model Revision partial output policy is invalid")
	}
	return nil
}

func (r ModelRevision) validateRequest(request media.Request) error {
	capabilities := r.Capabilities
	native, nativeBody, err := requestNativeConstraints(request)
	if err != nil {
		return err
	}
	if request.PublicModelID != r.PublicModelID {
		return &fieldViolation{param: "model", message: "Public Model does not match the resolved Model Revision"}
	}
	if request.Kind != capabilities.MediaKind {
		return &fieldViolation{param: "media_kind", message: "Public Model does not support this media kind"}
	}
	if !slices.Contains(capabilities.Operations, request.Operation) {
		return &fieldViolation{param: "operation", message: "Public Model does not support this operation"}
	}
	if request.Output.Count > capabilities.MaxOutputs {
		return &fieldViolation{param: "output.count", message: fmt.Sprintf("Public Model allows at most %d outputs", capabilities.MaxOutputs)}
	}
	if native.inputs > capabilities.MaxInputs {
		return &fieldViolation{param: "input.artifacts", message: fmt.Sprintf("Public Model allows at most %d input artifacts", capabilities.MaxInputs)}
	}
	if native.mask && !capabilities.SupportsMask {
		return &fieldViolation{param: "input.mask", message: "Public Model does not support masks"}
	}
	if request.Output.Width > 0 && capabilities.MaxWidth > 0 && request.Output.Width > capabilities.MaxWidth {
		return &fieldViolation{param: "output.width", message: fmt.Sprintf("Public Model allows width up to %d", capabilities.MaxWidth)}
	}
	if request.Output.Height > 0 && capabilities.MaxHeight > 0 && request.Output.Height > capabilities.MaxHeight {
		return &fieldViolation{param: "output.height", message: fmt.Sprintf("Public Model allows height up to %d", capabilities.MaxHeight)}
	}
	if err := validateNativeGeminiDimensions(request, native, nativeBody, capabilities); err != nil {
		return err
	}
	if request.Output.DurationSeconds > 0 {
		if capabilities.MaxDurationSeconds == 0 || request.Output.DurationSeconds > capabilities.MaxDurationSeconds {
			return &fieldViolation{param: "output.duration_seconds", message: "Public Model does not support the requested duration"}
		}
	}
	if request.Output.AspectRatio != "" && len(capabilities.AllowedAspectRatios) > 0 && !slices.Contains(capabilities.AllowedAspectRatios, request.Output.AspectRatio) {
		return &fieldViolation{param: "output.aspect_ratio", message: "Public Model does not support the requested aspect ratio"}
	}
	if request.Output.Quality != "" && len(capabilities.AllowedQualities) > 0 && !slices.Contains(capabilities.AllowedQualities, request.Output.Quality) {
		return &fieldViolation{param: "output.quality", message: "Public Model does not support the requested quality"}
	}
	// An empty list means the Public Model does not add an option-level
	// restriction. The selected Provider Route remains responsible for checking
	// whether its adapter can encode each option. A non-empty list is an explicit
	// Public Model allowlist.
	if len(capabilities.AllowedProviderOptions) > 0 {
		for key := range request.ProviderOptions {
			if !slices.Contains(capabilities.AllowedProviderOptions, key) {
				return &fieldViolation{param: "provider_options." + key, message: "Provider option is not allowed by the Public Model"}
			}
		}
	}
	return nil
}

// ValidateEffectiveRequest rechecks channel-transformed intent using the same
// published model constraints as admission.
func ValidateEffectiveRequest(request media.Request, capabilities Capabilities) error {
	return (ModelRevision{PublicModelID: request.PublicModelID, Capabilities: capabilities}).validateRequest(request)
}
