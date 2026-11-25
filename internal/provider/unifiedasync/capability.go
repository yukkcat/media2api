package unifiedasync

import (
	"errors"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// AdapterRevision identifies the Provider implementation for the platform's
// Unified Async Jobs API. It shares the MEDIA2API channel protocol with the
// Images adapter while keeping its route behavior independently versioned.
const AdapterRevision = "media2api-unified-async-v1"

var errUnrepresentableImageContract = errors.New("image contract contains fields Unified Async Jobs cannot represent")

// PlanSubmission validates that the canonical request can be represented by
// the Unified Async Jobs request contract without touching credentials or
// stored Artifact bytes.
func PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Protocol != "MEDIA2API" || snapshot.AdapterRevision != AdapterRevision || snapshot.TemplateRevision != "" {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen route does not use the deployed Unified Async Provider adapter")
	}
	request, err := normalizeRequest(snapshot.Request)
	if err != nil {
		return provider.UnsupportedCapability("image_contract", "The image request contains fields that Unified Async Jobs cannot represent")
	}
	if request.NativeRequest != nil {
		return provider.UnsupportedCapability("native_request", "Unified Async Jobs requires a canonical request")
	}
	if request.ExtraParameters != nil {
		return provider.UnsupportedCapability("extra_parameters", "Unified Async Jobs cannot preserve protocol-specific extra parameters")
	}
	switch request.Kind {
	case media.KindImage:
		switch request.Operation {
		case media.OperationGenerate:
			if len(request.Inputs) > 0 || request.Mask != nil {
				return provider.UnsupportedCapability("inputs", "Image generation cannot include source images")
			}
		case media.OperationEdit:
			if len(request.Inputs) == 0 {
				return provider.UnsupportedCapability("inputs", "Image editing requires at least one source image")
			}
		case media.OperationVariation, media.OperationUpscale:
			if len(request.Inputs) == 0 {
				return provider.UnsupportedCapability("inputs", "This image operation requires at least one source image")
			}
		default:
			return provider.UnsupportedCapability("operation", "Unified Async Jobs does not support this image operation")
		}
		if request.Mask != nil && request.Operation != media.OperationEdit {
			return provider.UnsupportedCapability("mask", "Image masks are only supported for editing")
		}
		if request.Output.DurationSeconds != 0 {
			return provider.UnsupportedCapability("output.duration_seconds", "Image jobs cannot request a video duration")
		}
	case media.KindVideo:
		if request.Operation != media.OperationGenerate {
			return provider.UnsupportedCapability("operation", "Unified Async Jobs currently supports video generation only")
		}
		if request.Mask != nil {
			return provider.UnsupportedCapability("mask", "Video generation does not support image masks")
		}
	default:
		return provider.UnsupportedCapability("media_kind", "Unified Async Jobs supports image and video requests only")
	}
	if len(request.Inputs) > 16 {
		return provider.UnsupportedCapability("inputs", "Unified Async Jobs accepts at most 16 input Artifacts")
	}
	if request.Output.Count > 16 {
		return provider.UnsupportedCapability("output.count", "Unified Async Jobs accepts at most 16 outputs")
	}
	if (request.Output.Width == 0) != (request.Output.Height == 0) {
		return provider.UnsupportedCapability("output.dimensions", "Output width and height must be supplied together")
	}
	return provider.LosslessCapability()
}

func normalizeRequest(request media.Request) (media.Request, error) {
	contract := request.ImageContract
	if contract == nil {
		return request, nil
	}
	if !media.SupportsImageCodec(request.ImageCodecRevision, contract) || len(contract.Extensions) > 0 ||
		(contract.Generation != nil && contract.Generation.Seed != nil) ||
		contract.Output.Count.Mode == "at_most" || contract.Output.MediaType != nil || contract.Output.Background != nil ||
		(contract.Output.TextMode != nil && *contract.Output.TextMode != "forbid") {
		return media.Request{}, errUnrepresentableImageContract
	}
	if geometry := contract.Output.Geometry; geometry != nil {
		if geometry.Resolution != nil || (geometry.RatioLabel != nil && !ic.IsPlatformGeometry(geometry)) {
			return media.Request{}, errUnrepresentableImageContract
		}
	}
	if contract.Generation != nil && contract.Generation.Quality != nil {
		quality := contract.Generation.Quality
		if quality.Version != "1.0.0" {
			return media.Request{}, errUnrepresentableImageContract
		}
		if quality.Profile != "media2api.unified_async.quality" &&
			(quality.Profile != "openai.images.quality" ||
				(quality.Value != "auto" && quality.Value != "low" && quality.Value != "medium" && quality.Value != "high")) {
			return media.Request{}, errUnrepresentableImageContract
		}
	}
	if len(contract.Messages) != 1 || contract.Messages[0].Role != "user" {
		return media.Request{}, errUnrepresentableImageContract
	}
	textParts, imageSeen := 0, false
	for _, part := range contract.Messages[0].Parts {
		if part.Extension != nil || len(part.Extensions) > 0 {
			return media.Request{}, errUnrepresentableImageContract
		}
		switch part.Type {
		case "text":
			textParts++
			if textParts > 1 || imageSeen {
				return media.Request{}, errUnrepresentableImageContract
			}
		case "image":
			imageSeen = true
		default:
			return media.Request{}, errUnrepresentableImageContract
		}
	}
	for _, binding := range contract.Bindings {
		if len(binding.Extensions) > 0 || (binding.Role != "source" && binding.Role != "mask") {
			return media.Request{}, errUnrepresentableImageContract
		}
		if binding.Role == "mask" && (binding.Mask == nil || binding.Mask.Purpose != "editable_region" || binding.Mask.Channel != "alpha" || binding.Mask.Selected != "zero" || binding.Mask.CoordinateSpace != "target_pixels") {
			return media.Request{}, errUnrepresentableImageContract
		}
	}
	projected, err := media.RequestFromImageContract(*contract)
	if err != nil {
		return media.Request{}, err
	}
	projected.RequestID = request.RequestID
	projected.TargetChannelID = request.TargetChannelID
	projected.RequestedDelivery = request.RequestedDelivery
	projected.ProviderOptions = request.ProviderOptions
	projected.ImageRulePaths = request.ImageRulePaths
	return projected, nil
}
