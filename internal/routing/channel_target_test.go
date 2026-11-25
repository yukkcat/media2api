package routing

import "testing"

func TestTargetChannelNeverFallsBackToAnotherRoute(t *testing.T) {
	selected, other := routeCandidate(10, 1), routeCandidate(0, 1)
	request := simulationRequest()
	request.Request.TargetChannelID = selected.ChannelID
	module := newRoutingModule(t, losslessResolver(), ModuleConfig{})
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{other, selected},
		credentials: map[string][]CredentialCandidate{
			selected.ChannelID: {credentialCandidate(0, 1)},
			other.ChannelID:    {credentialCandidate(0, 1)},
		},
	}
	result, err := module.Simulate(t.Context(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Route == nil || result.Route.ChannelID != selected.ChannelID {
		t.Fatalf("wrong route: %+v", result)
	}
	repository.channels = []ChannelCandidate{other}
	repository.credentialReads = nil
	result, err = module.Simulate(t.Context(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != SimulationUnavailable || result.Route != nil || len(repository.credentialReads) != 0 {
		t.Fatalf("target fell back: %+v", result)
	}
}
