package routing

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestRoutingFreezesEffectiveImageRulesWithoutChangingCaller(t *testing.T) {
	candidate := routeCandidate(0, 1)
	candidate.Protocol = "OPENAI"
	candidate.ImageRules = &media.ImageRuleSnapshot{Version: 2, Rules: []media.ImageRule{{Action: "set", Path: "generation.negative_prompt", Value: json.RawMessage(`"blurry"`)}}}
	repository := &candidateRepositoryStub{channels: []ChannelCandidate{candidate}, credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}}}
	request := simulationRequest()
	if err := request.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Route == nil || result.Route.ImageRules == nil || *result.Route.ImageRules.ImageRequest.Generation.NegativePrompt != "blurry" {
		t.Fatalf("missing effective snapshot: %+v", result)
	}
	if candidate.ImageRules.ImageRequest != nil || request.Request.NegativePrompt != "" {
		t.Fatal("changed candidate/caller")
	}
}
