package postgres

import (
	"encoding/json"

	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// cloneExecutionPlan keeps repository result snapshots independent from caller-owned input.
func cloneExecutionPlan(source execution.Plan) execution.Plan {
	clone := source
	clone.Job.Request = cloneMediaRequest(source.Job.Request)
	if source.Job.RetryLimit != nil {
		limit := *source.Job.RetryLimit
		clone.Job.RetryLimit = &limit
	}
	if source.Attempt != nil {
		attempt := *source.Attempt
		attempt.Failure = cloneExecutionFailure(source.Attempt.Failure)
		if source.Attempt.Route.ImageRules != nil {
			raw, _ := json.Marshal(source.Attempt.Route.ImageRules)
			attempt.Route.ImageRules = nil
			_ = json.Unmarshal(raw, &attempt.Route.ImageRules)
		}
		clone.Attempt = &attempt
	}
	return clone
}

func cloneExecutionFailure(source *provider.Failure) *provider.Failure {
	if source == nil {
		return nil
	}
	clone := *source
	return &clone
}

func cloneMediaRequest(source media.Request) media.Request {
	clone := source
	if source.ImageSemantics != nil {
		semantics := *source.ImageSemantics
		clone.ImageSemantics = &semantics
	}
	clone.NativeRequest = source.NativeRequest.Clone()
	clone.ExtraParameters = source.ExtraParameters.Clone()
	clone.ImageContract = media.CloneImageRequest(source.ImageContract)
	clone.Inputs = append([]media.ArtifactReference(nil), source.Inputs...)
	if source.Mask != nil {
		mask := *source.Mask
		clone.Mask = &mask
	}
	if source.ProviderOptions != nil {
		clone.ProviderOptions = make(map[string]json.RawMessage, len(source.ProviderOptions))
		for key, value := range source.ProviderOptions {
			clone.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	return clone
}
