package execution

import (
	"strings"

	"github.com/yukkcat/media2api/internal/media"
)

// DirectImageDelivery is the actual downstream representation. Fixed native
// contracts (including streams) take precedence over configurable delivery.
func (plan Plan) DirectImageDelivery() string {
	if plan.Attempt == nil || plan.Job.Request.Kind != media.KindImage || !plan.Job.Request.SynchronousOutput ||
		plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode != "ON_DEMAND" {
		return ""
	}
	r := plan.Job.Request
	if (plan.Job.ClientProtocol == "GEMINI" && r.ImageSemantics == nil) || (r.NativeRequest != nil && r.NativeRequest.Stream) {
		return "BASE64"
	}
	semantics := r.DownstreamImageSemantics(plan.Job.ClientProtocol)
	if semantics.Delivery {
		return strings.TrimPrefix(plan.Attempt.Route.ProcessingPolicy.Media.Delivery, "FORCE_")
	}
	if semantics.Base64Result {
		return "BASE64"
	}
	if semantics.URLResult {
		return "URL"
	}
	return ""
}

func (plan Plan) AllowsDirectImageOutput() bool {
	delivery := plan.DirectImageDelivery()
	return delivery == "URL" || delivery == "BASE64"
}

func (plan Plan) AllowsDirectImageURL() bool { return plan.DirectImageDelivery() == "URL" }

func (plan Plan) AllowsDirectImageBase64() bool { return plan.DirectImageDelivery() == "BASE64" }
