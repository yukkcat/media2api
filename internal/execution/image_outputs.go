package execution

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// ValidateOutputCount uses the frozen provider projection both before storage
// and after durable recovery. Auxiliary native images are not final images.
func (plan Plan) ValidateOutputCount(actual int, native *media.ProtocolPayload, target *media.ImageTargetEvidence) error {
	if err := plan.Validate(); err != nil {
		return err
	}
	if native != nil && native.Protocol != plan.Attempt.Route.Protocol {
		return fmt.Errorf("native response protocol does not match the frozen Provider route")
	}
	final, err := native.FinalImageCount(actual)
	if err != nil {
		return err
	}
	mediaPolicy := plan.Attempt.Route.ProcessingPolicy.Media
	if mediaPolicy.CountMode == "NATIVE" {
		if native.VariableImageOutputs() {
			return nil
		}
		if final < 1 || actual < 1 {
			return fmt.Errorf("provider returned no image outputs")
		}
		return nil
	}
	if mediaPolicy.LocalImageTotal > 0 {
		if final < 1 || actual < 1 {
			return fmt.Errorf("local image unit returned %d final images, expected at least 1", final)
		}
		return nil
	}
	effective, err := plan.EffectiveRequest()
	if err != nil {
		return err
	}
	intent, _ := effective.ImageTargetIntent(plan.Attempt.Route.Protocol)
	if target != nil {
		if intent == nil || !target.MatchesRoute(plan.Attempt.Route.Protocol, plan.Attempt.Route.AdapterRevision, plan.Attempt.Route.TemplateRevision, plan.Job.Request.ImageCodecRevision) {
			return fmt.Errorf("image target evidence does not match the frozen route")
		}
		copy := intent.Clone()
		copy.Output = target.Output
		intent = &copy
	}
	if intent != nil {
		if err := media.ValidateImageCount(intent.Output.Count, final); err != nil {
			return err
		}
	}
	if native.VariableImageOutputs() {
		return nil
	}
	expected := effective.Output.Count
	if expected < 1 {
		expected = plan.Job.ExpectedOutputs
	}
	if actual < 1 {
		return fmt.Errorf("provider returned no image outputs")
	}
	if actual > expected {
		return fmt.Errorf("provider returned %d outputs, exceeding expected count %d", actual, expected)
	}
	// Older snapshots retain their accepted-count contract. Current snapshots
	// already checked the actual encoded count above, including exact targets.
	if plan.Job.PartialOutputPolicy == media.PartialRequireAll && actual != expected &&
		(intent == nil || plan.Job.Request.ImageCodecRevision != media.ImageCodecRevision) {
		return fmt.Errorf("provider returned %d outputs but REQUIRE_ALL expects %d", actual, expected)
	}
	return nil
}

func (plan Plan) completionCountFailure(completion *provider.Completion) *provider.Failure {
	if completion == nil {
		return nil
	}
	if err := plan.ValidateOutputCount(len(completion.Outputs), completion.NativeResponse, completion.ImageTarget); err != nil {
		return &provider.Failure{
			Class: provider.FailureProvider, Code: "invalid_output_count", Message: err.Error(),
			Retry: provider.RetryNone, RetrySuppressed: true,
			Liability: provider.LiabilityPossible, Stage: provider.ExchangeResponseCompleted,
			PublicStatus: 502, PublicMessage: "The upstream image output did not match the request: " + err.Error(),
		}
	}
	return nil
}
