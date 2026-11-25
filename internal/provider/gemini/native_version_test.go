package gemini

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeAPIVersionSurvivesProviderDefault(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t, "https://example.test", Config{APIVersion: "v1beta"})
	for _, version := range []string{"v1", "v1beta"} {
		for _, stream := range []bool{false, true} {
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.UpstreamModelID = "gemini-image"
			snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", APIVersion: version, Stream: stream, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
			endpoint, err := executor.generateURL(snapshot)
			want := "https://example.test/" + version + "/models/gemini-image:generateContent"
			if stream {
				want = "https://example.test/" + version + "/models/gemini-image:streamGenerateContent?alt=sse"
			}
			if err != nil || endpoint != want {
				t.Fatalf("version=%s stream=%t endpoint=%s err=%v", version, stream, endpoint, err)
			}
		}
	}
}
