package routing

import (
	"context"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	provideropenai "github.com/yukkcat/media2api/internal/provider/openai"
)

func TestModuleSimulateDoesNotExcludeOpenAIByModelSizeTable(t *testing.T) {
	t.Parallel()

	for _, publicModelID := range []string{"image-pro", "gpt-image-1.5"} {
		t.Run(publicModelID, func(t *testing.T) {
			t.Parallel()

			strict := openAIRouteCandidate(0, "gpt-image-1.5")
			compatible := openAIRouteCandidate(1, "dall-e-2")
			credential := credentialCandidate(0, 1)
			repository := &candidateRepositoryStub{
				channels: []ChannelCandidate{strict, compatible},
				credentials: map[string][]CredentialCandidate{
					strict.ChannelID:     {credential},
					compatible.ChannelID: {credential},
				},
			}
			request := simulationRequest()
			request.Request.PublicModelID = publicModelID
			request.Request.Output.Width = 512
			request.Request.Output.Height = 512

			result, err := newRoutingModule(t, openAIPlannerResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
			if err != nil {
				t.Fatalf("Simulate() error = %v", err)
			}
			if result.Outcome != SimulationSelected || result.Route == nil ||
				result.Route.ChannelID != strict.ChannelID || result.Route.CredentialID != credential.ID ||
				result.Route.UpstreamModelID != "gpt-image-1.5" {
				t.Fatalf("simulation = %+v, want a compatible upstream model despite public alias %q", result, publicModelID)
			}
			if len(result.Exclusions) != 0 || len(result.Evaluations) != 1 || result.Evaluations[0].Outcome != EvaluationSelected {
				t.Fatalf("encodable request was excluded: %+v", result)
			}
			if !reflect.DeepEqual(repository.credentialReads, []string{strict.ChannelID}) {
				t.Fatalf("Credential reads = %v, want preferred channel", repository.credentialReads)
			}
		})
	}
}

func TestModuleSimulateOpenAISelectsSupportedGPTImage15Request(t *testing.T) {
	t.Parallel()

	channel := openAIRouteCandidate(0, "gpt-image-1.5")
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{channel},
		credentials: map[string][]CredentialCandidate{channel.ChannelID: {credential}},
	}
	request := simulationRequest()
	request.Request.PublicModelID = "image-pro"
	request.Request.Output.Width = 1536
	request.Request.Output.Height = 1024
	request.Request.Output.Quality = "high"

	result, err := newRoutingModule(t, openAIPlannerResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != channel.ChannelID ||
		result.Route.CredentialID != credential.ID || result.Route.UpstreamModelID != "gpt-image-1.5" || len(result.Exclusions) != 0 {
		t.Fatalf("simulation = %+v, want supported GPT Image 1.5 route", result)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{channel.ChannelID}) {
		t.Fatalf("Credential reads = %v, want supported Channel only", repository.credentialReads)
	}
}

func openAIRouteCandidate(priority int, upstreamModelID string) ChannelCandidate {
	candidate := routeCandidate(priority, 1)
	candidate.Protocol = "OPENAI"
	candidate.AdapterRevision = provideropenai.AdapterRevision
	candidate.UpstreamModelID = upstreamModelID
	return candidate
}

func openAIPlannerResolver() provider.CapabilityPlannerResolver {
	return provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		if snapshot.Protocol != "OPENAI" || snapshot.AdapterRevision != provideropenai.AdapterRevision || snapshot.TemplateRevision != "" {
			return nil, false
		}
		return provider.CapabilityPlannerFunc(provideropenai.PlanSubmission), true
	})
}
