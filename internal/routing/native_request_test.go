package routing

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeFieldsCannotRouteThroughDifferentProtocol(t *testing.T) {
	candidate := routeCandidate(0, 1)
	candidate.Protocol = "OPENAI"
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{candidate},
		credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}},
	}
	request := simulationRequest()
	request.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"systemInstruction":{"text":"retain me"}}`)}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != SimulationRejected || len(result.Exclusions) != 1 || result.Exclusions[0].Issue.Param != "native_request" {
		t.Fatalf("native request lost on incompatible route: %+v", result)
	}
	if result.RejectionIssue == nil || result.RejectionIssue.Param != "native_request" {
		t.Fatal("incompatible route did not retain the local rejection evidence")
	}
}

func TestSimpleGeminiEnvelopeCanSelectOpenAIRoute(t *testing.T) {
	t.Parallel()
	candidate := routeCandidate(0, 1)
	candidate.Protocol = "OPENAI"
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{candidate},
		credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}},
	}
	request := simulationRequest()
	request.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw a precise test image"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`)}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != candidate.ChannelID {
		t.Fatalf("lossless Gemini projection did not select OpenAI: %+v", result)
	}
	if request.Request.NativeRequest.Protocol != "GEMINI" {
		t.Fatal("routing changed the original protocol envelope")
	}
}
