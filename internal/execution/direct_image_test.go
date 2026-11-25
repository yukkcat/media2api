package execution

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestDirectImageDeliveryFollowsDownstreamContract(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, policy, want string
		semantics                    *media.ImageSemantics
		stream, async, managed       bool
	}{
		{name: "openai URL", protocol: "OPENAI", policy: "FORCE_URL", want: "URL"},
		{name: "openai base64", protocol: "OPENAI", policy: "FORCE_BASE64", want: "BASE64"},
		{name: "gemini fixed inline", protocol: "GEMINI", policy: "FORCE_URL", want: "BASE64"},
		{name: "stream fixed inline", protocol: "OPENAI", policy: "FORCE_URL", stream: true, want: "BASE64"},
		{name: "fixed vendor URL", protocol: "VENDOR", policy: "FORCE_BASE64", semantics: &media.ImageSemantics{URLResult: true}, want: "URL"},
		{name: "fixed vendor inline", protocol: "VENDOR", policy: "FORCE_URL", semantics: &media.ImageSemantics{Base64Result: true}, want: "BASE64"},
		{name: "custom metadata", protocol: "CUSTOM_CLIENT", policy: "FORCE_URL", semantics: &media.ImageSemantics{}},
		{name: "metadata adapter using Gemini identity", protocol: "GEMINI", policy: "FORCE_BASE64", semantics: &media.ImageSemantics{}},
		{name: "metadata adapter using OpenAI identity", protocol: "OPENAI", policy: "FORCE_URL", semantics: &media.ImageSemantics{}},
		{name: "async same vendor", protocol: "OPENAI", policy: "FORCE_URL", async: true},
		{name: "managed", protocol: "OPENAI", policy: "FORCE_BASE64", managed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := validSubmitPlan()
			plan.Job.ClientProtocol = tc.protocol
			plan.Job.Request.SynchronousOutput = !tc.async
			plan.Job.Request.ImageSemantics = tc.semantics
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = "ON_DEMAND"
			plan.Attempt.Route.ProcessingPolicy.Media.Delivery = tc.policy
			if tc.managed {
				plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = "MANAGED"
			}
			if tc.stream {
				plan.Job.Request.NativeRequest = &media.ProtocolPayload{Stream: true}
			}
			if got := plan.DirectImageDelivery(); got != tc.want {
				t.Fatalf("delivery = %q, want %q", got, tc.want)
			}
			if plan.AllowsDirectImageOutput() != (tc.want != "") || plan.AllowsDirectImageURL() != (tc.want == "URL") || plan.AllowsDirectImageBase64() != (tc.want == "BASE64") {
				t.Fatal("eligibility methods disagree")
			}
		})
	}
}
