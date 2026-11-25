package routing

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
)

func (module *Module) resolveMediaDefaults(ctx context.Context) (channelpolicy.Media, error) {
	defaults := channelpolicy.Media{}
	if module.mediaDefaults != nil {
		var err error
		defaults, err = module.mediaDefaults(ctx)
		if err != nil {
			return channelpolicy.Media{}, fmt.Errorf("resolve media defaults: %w", err)
		}
	}
	if err := defaults.Validate(); err != nil {
		return channelpolicy.Media{}, fmt.Errorf("invalid media defaults: %w", err)
	}
	return defaults, nil
}

// Resolve before recording evaluation evidence so diagnostics and execution
// freeze the same effective media policy without changing caller intent.
func resolveCandidateMedia(candidate ChannelCandidate, request SimulationRequest, defaults channelpolicy.Media) ChannelCandidate {
	imageRequest := request.Request.ImageContract
	if candidate.ImageRules != nil && candidate.ImageRules.ImageRequest != nil {
		imageRequest = candidate.ImageRules.ImageRequest
	}
	requestedMIME := ""
	if imageRequest != nil && imageRequest.Output.MediaType != nil {
		requestedMIME = *imageRequest.Output.MediaType
	}
	s := request.Request.DownstreamImageSemantics(request.DownstreamProtocol)
	if imageRequest != nil && imageRequest.Output.Count.Mode == "at_most" {
		s.Count = false
	}
	channel := candidate.ProcessingPolicy.Media
	if !s.Count {
		defaults.CountMode, channel.CountMode = "NATIVE", "NATIVE"
	}
	if s.Formats == 0 {
		defaults.OutputFormatMode, channel.OutputFormatMode = "NATIVE", "NATIVE"
	}
	if !s.Delivery {
		defaults.ResponseFormatMode, channel.ResponseFormatMode = "NATIVE", "NATIVE"
	}
	policy := channelpolicy.ResolveMedia(defaults, channel,
		request.Request.RequestedDelivery, string(request.FallbackDelivery), requestedMIME)
	policy.LocalImageTotal, policy.LocalImageIndex = 0, 0
	if s.Count && policy.CountMode == "LOCAL" {
		count := request.Request.Output.Count
		if s.CountDefaulted {
			count = 0
		}
		if imageRequest != nil {
			count = 0
			if value := imageRequest.Output.Count.Value; value != nil && !s.CountDefaulted {
				count = *value
			}
		}
		policy.LocalImageTotal = channelpolicy.EffectiveCount(count, policy.DefaultCount, policy.MaxCount, policy)
		policy.LocalImageIndex = 1
	}
	if mime := policy.OutputMIME(); mime != "" && s.Formats&media.FormatForMIME(mime) == 0 {
		// A channel may serve several client protocols. An incompatible fixed
		// format must not replace the caller's legal requested format.
		policy.OutputFormat = "NONE"
		if s.Formats&media.FormatForMIME(requestedMIME) != 0 {
			policy.OutputFormat = map[string]string{"image/png": "PNG", "image/jpeg": "JPEG", "image/webp": "WEBP"}[requestedMIME]
		}
	}
	candidate.ProcessingPolicy.Media = policy
	return candidate
}
