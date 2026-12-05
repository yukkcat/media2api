package openai

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/imagecapability"
)

// AdapterRevision is the immutable behavior identity for the built-in OpenAI
// Images Provider Protocol Adapter.
const AdapterRevision = "openai-images-v1"

const Media2APIAdapterRevision = "media2api-images-v1"

var openAIProviderOptionNames = []string{
	"response_format", "style", "background", "output_format",
	"output_compression", "frame_count", "frame_duration_ms", "moderation", "user", "input_fidelity",
}

var openAIEditProviderOptions = map[string]imagecapability.OptionRule{
	"response_format":    {Kind: imagecapability.OptionString},
	"style":              {Kind: imagecapability.OptionString},
	"background":         {Kind: imagecapability.OptionString},
	"output_format":      {Kind: imagecapability.OptionString},
	"output_compression": {Kind: imagecapability.OptionInteger, Minimum: 0, Maximum: 100, HasMinimum: true, HasMaximum: true},
	"moderation":         {Kind: imagecapability.OptionString},
	"user":               {Kind: imagecapability.OptionString},
	"input_fidelity":     {Kind: imagecapability.OptionString},
}

var openAIProviderOptions = map[string]imagecapability.OptionRule{
	"response_format":    {Kind: imagecapability.OptionString},
	"style":              {Kind: imagecapability.OptionString},
	"background":         {Kind: imagecapability.OptionString},
	"output_format":      {Kind: imagecapability.OptionString},
	"output_compression": {Kind: imagecapability.OptionInteger, Minimum: 0, Maximum: 100, HasMinimum: true, HasMaximum: true},
	"frame_count":        {Kind: imagecapability.OptionInteger, Minimum: 2, Maximum: 16, HasMinimum: true, HasMaximum: true},
	"frame_duration_ms":  {Kind: imagecapability.OptionInteger, Minimum: 20, Maximum: 2000, HasMinimum: true, HasMaximum: true},
	"moderation":         {Kind: imagecapability.OptionString},
	"user":               {Kind: imagecapability.OptionString},
	"input_fidelity":     {Kind: imagecapability.OptionString},
}

var openAIImageProfile = imagecapability.Profile{Operations: map[media.Operation]imagecapability.OperationProfile{
	media.OperationGenerate: {
		MaximumInputs:      0,
		SupportsDimensions: true,
		SupportsQuality:    true,
		ProviderOptions:    openAIProviderOptions,
	},
	media.OperationEdit: {
		MinimumInputs:      1,
		MaximumInputs:      -1,
		SupportsMask:       true,
		SupportsDimensions: true,
		SupportsQuality:    true,
		ProviderOptions:    openAIEditProviderOptions,
	},
	media.OperationVariation: {
		MinimumInputs:      1,
		MaximumInputs:      -1,
		SupportsDimensions: true,
		SupportsQuality:    true,
		ProviderOptions:    openAIEditProviderOptions,
	},
}}

// PlanSubmission is the credential-free capability planner for the built-in
// OpenAI Images Provider Adapter. It is intentionally package-level so Route
// candidate selection can run before Credential resolution.
func PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Request.ImageContract != nil {
		projected, err := snapshot.Request.ProjectImageProtocol("OPENAI", snapshot.UpstreamModelID)
		if err != nil {
			var issue *media.ImageConversionError
			if errors.As(err, &issue) {
				return provider.UnsupportedCapability(issue.Path, issue.Message)
			}
			return provider.UnsupportedCapability("image_contract", err.Error())
		}
		snapshot.Request = projected
	}
	if snapshot.Protocol != "" && snapshot.Protocol != "OPENAI" {
		return provider.UnsupportedCapability("provider.protocol", "The frozen Provider Route does not use the OpenAI Adapter")
	}
	if snapshot.AdapterRevision != AdapterRevision {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen Provider Route does not use a deployed OpenAI Images Adapter revision")
	}
	if snapshot.TemplateRevision != "" {
		return provider.UnsupportedCapability("provider.template_revision", "The built-in OpenAI Images Adapter does not use a Protocol Template")
	}
	request := snapshot.Request
	if request.NativeRequest != nil && request.NativeRequest.Protocol != "OPENAI" {
		if !request.NativeRequestCompatibleWith("OPENAI") {
			return provider.UnsupportedCapability("native_request", "Native image parameters require their matching provider protocol")
		}
		// The shared compatibility check proves that this simple Gemini
		// envelope exactly matches the canonical fields encoded by OpenAI.
		// Keep the persisted native envelope untouched for other routes.
		request.NativeRequest = nil
	}
	if request.NativeRequest != nil {
		var native nativeImageRequest
		decoder := json.NewDecoder(strings.NewReader(string(request.NativeRequest.Body)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&native); err != nil {
			return provider.UnsupportedCapability("native_request", "Native image parameters are invalid")
		}
		if (native.Stream != nil && *native.Stream) != request.NativeRequest.Stream || (native.PartialImages != nil && (*native.PartialImages < 0 || *native.PartialImages > 3 || !request.NativeRequest.Stream)) {
			return provider.UnsupportedCapability("native_request", "Image stream flags are invalid")
		}
		if len(native.Images) > 16 {
			return provider.UnsupportedCapability("images", "At most 16 image references are supported")
		}
		for _, reference := range native.Images {
			if err := validateNativeReference(reference, snapshot.Request, false); err != nil {
				return provider.UnsupportedCapability("images", err.Error())
			}
		}
		if native.Mask != nil {
			if err := validateNativeReference(*native.Mask, snapshot.Request, true); err != nil {
				return provider.UnsupportedCapability("mask", err.Error())
			}
		}
		if len(native.Images) > 0 {
			if request.Operation != media.OperationEdit {
				return provider.UnsupportedCapability("images", "Image references require an editing operation")
			}
			request.Inputs = make([]media.ArtifactReference, len(native.Images))
		}
		if native.Mask != nil && request.Mask == nil {
			request.Mask = &media.ArtifactReference{ArtifactID: "native-mask"}
		}
	}
	if issue := validateGenerationOnlyFormatOptions(request); issue != nil {
		return *issue
	}
	// The planner checks encoding only. Model availability and vendor parameter
	// ranges are decided by the upstream, including OpenAI-compatible relays.
	return imagecapability.Evaluate(openAIImageProfile, request)
}

func (executor *Executor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if executor.protocol == "MEDIA2API" {
		return PlanMedia2APISubmission(snapshot)
	}
	return PlanSubmission(snapshot)
}

// PlanMedia2APISubmission describes only the implemented platform Images
// envelope. Availability and model-specific ranges remain upstream decisions.
func PlanMedia2APISubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Protocol != "MEDIA2API" || snapshot.AdapterRevision != Media2APIAdapterRevision || snapshot.TemplateRevision != "" {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen route does not use the deployed Media2API Images adapter")
	}
	request := snapshot.Request
	if request.ImageContract != nil {
		projected, err := request.ProjectImageProtocol("MEDIA2API", snapshot.UpstreamModelID)
		if err != nil {
			var issue *media.ImageConversionError
			if errors.As(err, &issue) {
				return provider.UnsupportedCapability(issue.Path, issue.Message)
			}
			return provider.UnsupportedCapability("image_contract", err.Error())
		}
		request = projected
	} else if request.NativeRequest != nil {
		if request.NativeRequest.Protocol != "OPENAI" && request.NativeRequest.Protocol != "MEDIA2API" {
			return provider.UnsupportedCapability("native_request", "Media2API Images requires canonical inputs for foreign native envelopes")
		}
		var native nativeImageRequest
		decoder := json.NewDecoder(strings.NewReader(string(request.NativeRequest.Body)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&native); err != nil {
			return provider.UnsupportedCapability("native_request", "Native image parameters are invalid")
		}
		if (native.Stream != nil && *native.Stream) != request.NativeRequest.Stream || (native.PartialImages != nil && (*native.PartialImages < 0 || *native.PartialImages > 3 || !request.NativeRequest.Stream)) {
			return provider.UnsupportedCapability("native_request", "Image stream flags are invalid")
		}
		if len(native.Images) > 16 {
			return provider.UnsupportedCapability("images", "At most 16 image references are supported")
		}
		for _, reference := range native.Images {
			if err := validateNativeReference(reference, snapshot.Request, false); err != nil {
				return provider.UnsupportedCapability("images", err.Error())
			}
		}
		if native.Mask != nil {
			if err := validateNativeReference(*native.Mask, snapshot.Request, true); err != nil {
				return provider.UnsupportedCapability("mask", err.Error())
			}
		}
		if len(native.Images) > 0 {
			if request.Operation != media.OperationEdit {
				return provider.UnsupportedCapability("images", "Image references require an editing operation")
			}
			request.Inputs = make([]media.ArtifactReference, len(native.Images))
		}
		if native.Mask != nil && request.Mask == nil {
			request.Mask = &media.ArtifactReference{ArtifactID: "native-mask"}
		}
	}
	if issue := validateGenerationOnlyFormatOptions(request); issue != nil {
		return *issue
	}
	options := make(map[string]imagecapability.OptionRule, len(openAIProviderOptions)+1)
	for name, rule := range openAIProviderOptions {
		options[name] = rule
	}
	options["image_size"] = imagecapability.OptionRule{Kind: imagecapability.OptionString}
	editOptions := make(map[string]imagecapability.OptionRule, len(openAIEditProviderOptions)+1)
	for name, rule := range openAIEditProviderOptions {
		editOptions[name] = rule
	}
	editOptions["image_size"] = imagecapability.OptionRule{Kind: imagecapability.OptionString}
	operation := imagecapability.OperationProfile{
		MaximumInputs: 0, SupportsNegative: true, SupportsDimensions: true,
		SupportsAspectRatio: true, SupportsQuality: true, ProviderOptions: options,
	}
	edit := operation
	edit.MinimumInputs, edit.MaximumInputs = 1, 16
	edit.SupportsMask = true
	edit.ProviderOptions = editOptions
	return imagecapability.Evaluate(imagecapability.Profile{Operations: map[media.Operation]imagecapability.OperationProfile{
		media.OperationGenerate: operation, media.OperationEdit: edit,
	}}, request)
}

func validateGenerationOnlyFormatOptions(request media.Request) *provider.CapabilityDecision {
	var format string
	if raw, ok := request.ProviderOptions["output_format"]; ok {
		_ = json.Unmarshal(raw, &format)
		format = strings.ToLower(strings.TrimSpace(format))
	}
	if (format == "svg" || format == "gif") && request.Operation != media.OperationGenerate {
		decision := provider.UnsupportedCapability("provider_options.output_format", "output_format "+format+" is supported only for image generation")
		return &decision
	}
	if format == "svg" {
		if request.Output.Count > 1 {
			decision := provider.UnsupportedCapability("output.count", "output_format svg requires n=1")
			return &decision
		}
		if request.NativeRequest != nil && request.NativeRequest.Stream {
			decision := provider.UnsupportedCapability("native_request", "output_format svg does not support streaming")
			return &decision
		}
	}
	if format == "gif" && request.NativeRequest != nil && request.NativeRequest.Stream {
		decision := provider.UnsupportedCapability("native_request", "output_format gif does not support streaming")
		return &decision
	}
	if _, hasFrameCount := request.ProviderOptions["frame_count"]; hasFrameCount && format != "gif" {
		decision := provider.UnsupportedCapability("provider_options.frame_count", "frame_count requires output_format=gif")
		return &decision
	}
	if _, hasFrameDuration := request.ProviderOptions["frame_duration_ms"]; hasFrameDuration && format != "gif" {
		decision := provider.UnsupportedCapability("provider_options.frame_duration_ms", "frame_duration_ms requires output_format=gif")
		return &decision
	}
	return nil
}
