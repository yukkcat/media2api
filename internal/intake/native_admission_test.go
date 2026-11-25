package intake_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/intake/memory"
	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeCapabilityRejectionCannotCreatePaidIntent(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol string
		body     string
		param    string
	}{
		{"OpenAI external inputs exceed model maximum", "OPENAI", `{"images":[{"file_id":"file-1"},{"file_id":"file-2"},{"file_id":"file-3"},{"file_id":"file-4"},{"file_id":"file-5"}]}`, "input.artifacts"},
		{"Gemini file inputs exceed model maximum", "GEMINI", `{"contents":[{"parts":[{"fileData":{"fileUri":"https://example.test/1"}},{"fileData":{"fileUri":"https://example.test/2"}},{"fileData":{"fileUri":"https://example.test/3"}},{"fileData":{"fileUri":"https://example.test/4"}},{"fileData":{"fileUri":"https://example.test/5"}}]}]}`, "input.artifacts"},
		{"Gemini native resolution exceeds model maximum", "GEMINI", `{"generationConfig":{"responseFormat":{"image":{"imageSize":"IMAGE_SIZE_FOUR_K","aspectRatio":"ASPECT_RATIO_ONE_BY_ONE"}}}}`, "output.width"},
	} {
		t.Run(test.name, func(t *testing.T) {
			module, repository, client := newFixture(t)
			command := validCommand("native-policy-no-paid-intent", "draw")
			command.CanonicalRequest.NativeRequest = &media.ProtocolPayload{Protocol: test.protocol, Body: json.RawMessage(test.body)}
			_, err := module.CreateJob(context.Background(), client, command)
			assertFault(t, err, intake.FaultUnprocessable, "unsupported_model_capability")
			fault, _ := intake.FaultFrom(err)
			if fault.Param != test.param {
				t.Fatalf("rejected field = %s, expected %s", fault.Param, test.param)
			}
			assertStats(t, repository.Stats(), memory.Stats{})

		})
	}
}
