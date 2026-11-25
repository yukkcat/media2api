package routing

import (
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func (module *Module) planCandidate(candidate ChannelCandidate, request SimulationRequest, defaults channelpolicy.Media) (ChannelCandidate, *provider.CapabilityDecision, bool) {
	effective := request.Request
	if policy := candidate.ImageRules; policy != nil {
		var err error
		var changes []media.ImageRuleChange
		effective, changes, err = media.ApplyImageRules(request.Request, policy.Rules)
		if err == nil && len(policy.Rules) > 0 && candidate.ModelCapabilities != nil {
			err = intake.ValidateEffectiveRequest(effective, *candidate.ModelCapabilities)
		}
		if err != nil {
			decision := provider.UnsupportedCapability("channel.image_rules", err.Error())
			return resolveCandidateMedia(candidate, request, defaults), &decision, false
		}
		frozen := *policy
		frozen.ImageRequest = media.CloneImageRequest(effective.ImageContract)
		frozen.Changes = changes
		candidate.ImageRules = &frozen
	}
	candidate = resolveCandidateMedia(candidate, request, defaults)
	if total := candidate.ProcessingPolicy.Media.LocalImageTotal; total > 0 && candidate.ModelCapabilities != nil && total > candidate.ModelCapabilities.MaxOutputs {
		decision := provider.UnsupportedCapability("output.count", "Local image count exceeds the public model output limit")
		return candidate, &decision, false
	}
	effective = channelpolicy.SupplierImageRequest(effective, candidate.ProcessingPolicy.Media)
	decision, unavailable := module.planCapability(candidate.CapabilitySnapshot(effective))
	return candidate, decision, unavailable
}
