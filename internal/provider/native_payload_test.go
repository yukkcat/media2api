package provider

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestExecutionSnapshotRejectsNativeProtocolMismatch(t *testing.T) {
	snapshot := ExecutionSnapshot{
		TenantID: "tenant", JobID: "job", AttemptID: "attempt", ChannelID: "channel", CredentialID: "credential",
		UpstreamModelID: "image", AdapterRevision: "images/v1", ProviderIdempotencyKey: "idempotency",
		Protocol: "GEMINI", Request: plannerSnapshot("GEMINI", "images/v1", "").Request,
	}
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"hello"}]}]}`)}
	if err := snapshot.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"OPENAI", "CUSTOM", "FAKE", ""} {
		snapshot.Protocol = protocol
		if snapshot.Validate() == nil {
			t.Fatalf("native request accepted for protocol %q", protocol)
		}
	}
}

func TestCompletionRequiresValidatedGeminiEnvelopeForZeroImages(t *testing.T) {
	for name, completion := range map[string]Completion{
		"canonical":      {},
		"openai":         {NativeResponse: &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"data":[]}`)}},
		"invalid gemini": {NativeResponse: &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[]}`), Images: []media.ProtocolImageBinding{{Pointer: "/candidates", Index: 0}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if completion.Validate() == nil {
				t.Fatal("invalid empty completion accepted")
			}
		})
	}
	completion := Completion{NativeResponse: &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"promptFeedback":{"blockReason":"SAFETY"}}`)}}
	if err := completion.Validate(); err != nil {
		t.Fatal(err)
	}
}
