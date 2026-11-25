package gemini

import (
	"errors"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/imagecapability"
)

// AdapterRevision is the immutable behavior identity for the built-in Gemini
// generateContent Provider Protocol Adapter.
const AdapterRevision = "gemini-native/v1"

var geminiProviderOptionNames = []string{"temperature", "topP", "topK", "maxOutputTokens", "seed"}

var geminiProviderOptions = map[string]imagecapability.OptionRule{
	"temperature":     {Kind: imagecapability.OptionNumber},
	"topP":            {Kind: imagecapability.OptionNumber},
	"topK":            {Kind: imagecapability.OptionInteger},
	"maxOutputTokens": {Kind: imagecapability.OptionInteger},
	"seed":            {Kind: imagecapability.OptionInteger},
}

var geminiImageProfile = imagecapability.Profile{Operations: map[media.Operation]imagecapability.OperationProfile{
	media.OperationGenerate: {
		MaximumInputs:       -1,
		SupportsAspectRatio: true,
		ProviderOptions:     geminiProviderOptions,
	},
	media.OperationEdit: {
		MaximumInputs:       -1,
		SupportsAspectRatio: true,
		ProviderOptions:     geminiProviderOptions,
	},
}}

// PlanSubmission is the credential-free capability planner for the built-in
// Gemini generateContent Provider Adapter. It can be used while selecting a
// Route candidate, before Credential resolution.
func PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Request.ImageContract != nil {
		projected, err := snapshot.Request.ProjectImageProtocol("GEMINI", snapshot.UpstreamModelID)
		if err != nil {
			var issue *media.ImageConversionError
			if errors.As(err, &issue) {
				return provider.UnsupportedCapability(issue.Path, issue.Message)
			}
			return provider.UnsupportedCapability("image_contract", err.Error())
		}
		snapshot.Request = projected
	}
	if snapshot.Request.NativeRequest != nil && snapshot.Request.NativeRequest.Protocol != "GEMINI" {
		return provider.UnsupportedCapability("native_request", "This request requires its matching native Provider protocol")
	}
	if snapshot.Protocol != "" && snapshot.Protocol != "GEMINI" {
		return provider.UnsupportedCapability("provider.protocol", "The frozen Provider Route does not use the Gemini Adapter")
	}
	if snapshot.AdapterRevision != AdapterRevision {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen Provider Route does not use a deployed Gemini Adapter revision")
	}
	if snapshot.TemplateRevision != "" {
		return provider.UnsupportedCapability("provider.template_revision", "The built-in Gemini Adapter does not use a Protocol Template")
	}
	return imagecapability.Evaluate(geminiImageProfile, snapshot.Request)
}

func (executor *Executor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	return PlanSubmission(snapshot)
}
