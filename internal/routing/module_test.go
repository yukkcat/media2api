package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	geminiadapter "github.com/yukkcat/media2api/internal/provider/gemini"
	openaiadapter "github.com/yukkcat/media2api/internal/provider/openai"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

func TestModuleSimulateSelectsChannelAndCredentialWithOnePolicy(t *testing.T) {
	t.Parallel()

	first := routeCandidate(0, 1)
	second := routeCandidate(0, 9)
	firstCredential := credentialCandidate(0, 1)
	secondCredential := credentialCandidate(0, 9)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{first, second},
		credentials: map[string][]CredentialCandidate{
			first.ChannelID:  {firstCredential},
			second.ChannelID: {secondCredential},
		},
	}
	module := newRoutingModule(t, losslessResolver(), ModuleConfig{})
	request := simulationRequest()

	result, err := module.Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	wantOrder, err := Order(request.SelectionSeed, "channel", []Candidate[ChannelCandidate]{
		{Identity: first.ChannelID, Priority: first.Priority, Weight: first.Weight, Value: first},
		{Identity: second.ChannelID, Priority: second.Priority, Weight: second.Weight, Value: second},
	})
	if err != nil {
		t.Fatalf("Order() error = %v", err)
	}
	wantChannel := wantOrder[0].Value
	wantCredential := repository.credentials[wantChannel.ChannelID][0]
	if result.Outcome != SimulationSelected || result.Route == nil ||
		result.Route.ChannelID != wantChannel.ChannelID || result.Route.CredentialID != wantCredential.ID {
		t.Fatalf("simulation = %+v, want selected Channel %s Credential %s", result, wantChannel.ChannelID, wantCredential.ID)
	}
	if result.PolicyRevision != PolicyRevision || len(result.Evaluations) != 1 ||
		result.Evaluations[0].Outcome != EvaluationSelected {
		t.Fatalf("simulation evidence = %+v", result)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{wantChannel.ChannelID}) {
		t.Fatalf("Credential reads = %v, want only selected compatible Channel", repository.credentialReads)
	}
}

func TestModuleSimulatePrefersAnotherChannelForRetry(t *testing.T) {
	t.Parallel()

	failed := routeCandidate(0, 1)
	alternative := routeCandidate(100, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{failed, alternative},
		credentials: map[string][]CredentialCandidate{
			failed.ChannelID:      {credentialCandidate(0, 1)},
			alternative.ChannelID: {credentialCandidate(0, 1)},
		},
	}
	request := simulationRequest()
	request.AvoidChannelID = failed.ChannelID

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != alternative.ChannelID {
		t.Fatalf("retry selected route = %+v, want alternative Channel %s", result.Route, alternative.ChannelID)
	}
}

func TestModuleSimulatePrefersOriginalChannelWhenRequested(t *testing.T) {
	t.Parallel()

	original := routeCandidate(100, 1)
	preferredByDefault := routeCandidate(0, 9)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{original, preferredByDefault},
		credentials: map[string][]CredentialCandidate{
			original.ChannelID:           {credentialCandidate(0, 1)},
			preferredByDefault.ChannelID: {credentialCandidate(0, 1)},
		},
	}
	request := simulationRequest()
	request.PreferredChannelID = original.ChannelID

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != original.ChannelID {
		t.Fatalf("preferred retry route = %+v, want original Channel %s", result.Route, original.ChannelID)
	}
}

func TestModuleSimulateFallsBackToAvoidedChannelWhenItIsTheOnlyRoute(t *testing.T) {
	t.Parallel()

	failed := routeCandidate(0, 1)
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{failed},
		credentials: map[string][]CredentialCandidate{failed.ChannelID: {credential}},
	}
	request := simulationRequest()
	request.AvoidChannelID = failed.ChannelID

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != failed.ChannelID {
		t.Fatalf("retry fallback route = %+v, want Channel %s", result.Route, failed.ChannelID)
	}
}

func TestModuleSimulateSkipsUnsupportedChannelAndRetainsExclusion(t *testing.T) {
	t.Parallel()

	unsupported := routeCandidate(0, 1)
	lossless := routeCandidate(1, 1)
	credential := credentialCandidate(0, 1)
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		if snapshot.ChannelID == unsupported.ChannelID {
			return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
				return provider.UnsupportedCapability("mask", "mask is unsupported")
			}), true
		}
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}), true
	})
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{unsupported, lossless},
		credentials: map[string][]CredentialCandidate{lossless.ChannelID: {credential}},
	}

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != lossless.ChannelID {
		t.Fatalf("simulation = %+v, want lossless fallback", result)
	}
	if len(result.Exclusions) != 1 || result.Exclusions[0].Candidate.ChannelID != unsupported.ChannelID ||
		result.Exclusions[0].Issue.Param != "mask" || len(result.Evaluations) != 2 {
		t.Fatalf("exclusion evidence = %+v", result)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{lossless.ChannelID}) {
		t.Fatalf("Credential reads = %v, unsupported Channel must not load Credentials", repository.credentialReads)
	}
}

func TestModuleSimulateDelegatesEmptyPublicModelOptionAllowlistToProviderRoutes(t *testing.T) {
	t.Parallel()

	// The Public Model has an empty provider-option allowlist, so the routing
	// layer must let each candidate adapter decide whether it can encode the
	// requested option. Gemini does not encode OpenAI's output_format option;
	// the OpenAI route does.
	unsupported := routeCandidate(0, 1)
	unsupported.Protocol = "GEMINI"
	unsupported.AdapterRevision = geminiadapter.AdapterRevision
	supported := routeCandidate(1, 1)
	supported.Protocol = "OPENAI"
	supported.AdapterRevision = openaiadapter.AdapterRevision
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{unsupported, supported},
		credentials: map[string][]CredentialCandidate{supported.ChannelID: {credential}},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		switch snapshot.Protocol {
		case "OPENAI":
			return provider.CapabilityPlannerFunc(openaiadapter.PlanSubmission), true
		case "GEMINI":
			return provider.CapabilityPlannerFunc(geminiadapter.PlanSubmission), true
		default:
			return nil, false
		}
	})
	request := simulationRequest()
	request.Request.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"webp"`)}

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != supported.ChannelID {
		t.Fatalf("simulation = %+v, want OpenAI route %s", result, supported.ChannelID)
	}
	if len(result.Exclusions) != 1 || result.Exclusions[0].Candidate.ChannelID != unsupported.ChannelID ||
		result.Exclusions[0].Issue.Param != "provider_options.output_format" {
		t.Fatalf("exclusions = %+v, want Gemini output_format exclusion", result.Exclusions)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{supported.ChannelID}) {
		t.Fatalf("Credential reads = %v, want only the compatible route", repository.credentialReads)
	}
}

func TestModuleSimulateRejectsLocallyWhenEveryChannelIsUnsupported(t *testing.T) {
	t.Parallel()

	first := routeCandidate(0, 1)
	second := routeCandidate(1, 1)
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{first, second},
		credentials: map[string][]CredentialCandidate{
			first.ChannelID: {credential},
		},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.UnsupportedCapability("output.width", "exact width is unsupported")
		}), true
	})

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationRejected || result.Route == nil || result.Route.ChannelID != first.ChannelID ||
		result.Route.CredentialID != credential.ID || result.RejectionIssue == nil || result.RejectionIssue.Param != "output.width" {
		t.Fatalf("simulation = %+v, want durable local rejection identity", result)
	}
	if len(result.Exclusions) != 2 || len(result.Evaluations) != 2 {
		t.Fatalf("rejection evidence = %+v", result)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{first.ChannelID}) {
		t.Fatalf("Credential reads = %v, want first unsupported Channel only", repository.credentialReads)
	}
}

func TestModuleSimulateWithHealthRejectsUnsupportedWithoutHealthCoverage(t *testing.T) {
	t.Parallel()

	channel := routeCandidate(0, 1)
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{channel},
		credentials: map[string][]CredentialCandidate{channel.ChannelID: {credential}},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.UnsupportedCapability("output.aspect_ratio", "the selected route cannot preserve the requested aspect ratio")
		}), true
	})
	health := healthSnapshot(t, time.Now().UTC(), nil, nil)

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).SimulateWithHealth(
		context.Background(), repository, simulationRequest(), health,
	)
	if err != nil {
		t.Fatalf("SimulateWithHealth() error = %v, want local rejection", err)
	}
	if result.Outcome != SimulationRejected || result.Route == nil ||
		result.Route.ChannelID != channel.ChannelID || result.Route.CredentialID != credential.ID ||
		result.RejectionIssue == nil || result.RejectionIssue.Param != "output.aspect_ratio" {
		t.Fatalf("simulation = %+v, want durable local rejection identity", result)
	}
	if !reflect.DeepEqual(repository.credentialReads, []string{channel.ChannelID}) {
		t.Fatalf("Credential reads = %v, want unsupported Channel credentials loaded only for rejection identity", repository.credentialReads)
	}
}

func TestModuleSimulateSkipsCompatibleChannelWithoutCredential(t *testing.T) {
	t.Parallel()

	first := routeCandidate(0, 1)
	second := routeCandidate(1, 1)
	credential := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{first, second},
		credentials: map[string][]CredentialCandidate{second.ChannelID: {credential}},
	}

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != second.ChannelID {
		t.Fatalf("simulation = %+v, want second Channel", result)
	}
	if len(result.Evaluations) != 2 || result.Evaluations[0].Outcome != EvaluationCredentialUnavailable ||
		result.Evaluations[1].Outcome != EvaluationSelected {
		t.Fatalf("evaluations = %+v", result.Evaluations)
	}
}

func TestModuleSimulateDoesNotRejectThroughUnsupportedRouteWhenCompatibleRouteIsUnavailable(t *testing.T) {
	t.Parallel()
	unsupported, compatible := routeCandidate(0, 1), routeCandidate(1, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{unsupported, compatible},
		credentials: map[string][]CredentialCandidate{
			unsupported.ChannelID: {credentialCandidate(0, 1)},
		},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			if snapshot.ChannelID == unsupported.ChannelID {
				return provider.UnsupportedCapability("mask", "mask is unsupported")
			}
			return provider.LosslessCapability()
		}), true
	})

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationUnavailable || result.Route != nil || result.RejectionIssue != nil {
		t.Fatalf("simulation = %+v, want temporary unavailability", result)
	}
}

func TestModuleSimulateDefersUnloadedCustomTemplateWithoutReadingCredentials(t *testing.T) {
	t.Parallel()

	custom := routeCandidate(0, 1)
	custom.Protocol = "CUSTOM"
	custom.AdapterRevision = providertemplate.AdapterRevision
	custom.TemplateRevision = "images-v1"
	unsupported := routeCandidate(1, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{custom, unsupported},
		credentials: map[string][]CredentialCandidate{
			custom.ChannelID:      {credentialCandidate(0, 1)},
			unsupported.ChannelID: {credentialCandidate(0, 1)},
		},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		if snapshot.ChannelID == custom.ChannelID {
			return nil, false
		}
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.UnsupportedCapability("mask", "mask is unsupported")
		}), true
	})

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationUnavailable || result.Route != nil || result.RejectionIssue != nil {
		t.Fatalf("simulation = %+v, want transient Provider Template unavailability", result)
	}
	if len(result.Evaluations) != 2 ||
		result.Evaluations[0].Outcome != EvaluationProviderTemplateUnavailable ||
		result.Evaluations[0].Capability != nil ||
		result.Evaluations[1].Outcome != EvaluationCapabilityUnsupported ||
		len(result.Exclusions) != 1 {
		t.Fatalf("simulation evidence = %+v", result)
	}
	if len(repository.credentialReads) != 0 {
		t.Fatalf("Credential reads = %v, unloaded Provider Template must not read Credentials", repository.credentialReads)
	}
}

func TestModuleSimulateReportsUnavailableWithoutAUsableCredential(t *testing.T) {
	t.Parallel()

	repository := &candidateRepositoryStub{channels: []ChannelCandidate{routeCandidate(0, 1)}}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationUnavailable || result.Route != nil || result.UnavailableReason == "" {
		t.Fatalf("simulation = %+v, want unavailable evidence", result)
	}

	empty, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(
		context.Background(), &candidateRepositoryStub{}, simulationRequest(),
	)
	if err != nil {
		t.Fatalf("Simulate(empty) error = %v", err)
	}
	if empty.Outcome != SimulationUnavailable || empty.UnavailableReason != "no active Channel Route Candidate" {
		t.Fatalf("empty simulation = %+v", empty)
	}
}

func TestModuleSimulateWithHealthSkipsCoolingChannel(t *testing.T) {
	t.Parallel()
	request := simulationRequest()
	first, second := routeCandidate(0, 1), routeCandidate(1, 1)
	firstCredential, secondCredential := credentialCandidate(0, 1), credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{first, second},
		credentials: map[string][]CredentialCandidate{
			first.ChannelID:  {firstCredential},
			second.ChannelID: {secondCredential},
		},
	}
	capturedAt := time.Now().UTC()
	targets := []providerhealth.Target{
		providerhealth.ChannelTarget(request.TenantID, first.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, first.ChannelID, firstCredential.ID),
		providerhealth.ChannelTarget(request.TenantID, second.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, second.ChannelID, secondCredential.ID),
	}
	health := healthSnapshot(t, capturedAt, targets, []providerhealth.State{{
		Target: targets[0], LastSequence: 7, ConsecutiveFailures: 2,
		CooldownUntil: capturedAt.Add(time.Minute), Signal: providerhealth.SignalTransport, UpdatedAt: capturedAt.Add(-time.Second),
	}})

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).SimulateWithHealth(context.Background(), repository, request, health)
	if err != nil {
		t.Fatalf("SimulateWithHealth() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil || result.Route.ChannelID != second.ChannelID ||
		!result.HealthApplied || len(result.Evaluations) != 2 || result.Evaluations[0].Outcome != EvaluationChannelCooldown {
		t.Fatalf("health-aware simulation = %+v", result)
	}
}

func TestModuleSimulateWithHealthBlocksWhenCurrentCredentialIsCooling(t *testing.T) {
	t.Parallel()
	request := simulationRequest()
	channel := routeCandidate(0, 1)
	first := credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{channel},
		credentials: map[string][]CredentialCandidate{channel.ChannelID: {first}},
	}
	capturedAt := time.Now().UTC()
	targets := []providerhealth.Target{
		providerhealth.ChannelTarget(request.TenantID, channel.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, channel.ChannelID, first.ID),
	}
	health := healthSnapshot(t, capturedAt, targets, []providerhealth.State{{
		Target: targets[1], LastSequence: 8, ConsecutiveFailures: 1,
		CooldownUntil: capturedAt.Add(time.Minute), Signal: providerhealth.SignalRateLimited, UpdatedAt: capturedAt.Add(-time.Second),
	}})

	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).SimulateWithHealth(context.Background(), repository, request, health)
	if err != nil {
		t.Fatalf("SimulateWithHealth() error = %v", err)
	}
	if result.Outcome != SimulationUnavailable || result.Route != nil ||
		len(result.Evaluations) != 1 || len(result.Evaluations[0].CredentialCooldowns) != 1 ||
		result.Evaluations[0].CredentialCooldowns[0].Candidate.ID != first.ID {
		t.Fatalf("health-aware Credential simulation = %+v", result)
	}
}

func TestModuleSimulateWithHealthDelaysWhenEveryCompatibleRouteIsCooling(t *testing.T) {
	t.Parallel()
	request := simulationRequest()
	first, second, unsupported := routeCandidate(0, 1), routeCandidate(1, 1), routeCandidate(2, 1)
	firstCredential, secondCredential, unsupportedCredential := credentialCandidate(0, 1), credentialCandidate(0, 1), credentialCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{first, second, unsupported},
		credentials: map[string][]CredentialCandidate{
			first.ChannelID: {firstCredential}, second.ChannelID: {secondCredential}, unsupported.ChannelID: {unsupportedCredential},
		},
	}
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			if snapshot.ChannelID == unsupported.ChannelID {
				return provider.UnsupportedCapability("mask", "mask is unsupported")
			}
			return provider.LosslessCapability()
		}), true
	})
	capturedAt := time.Now().UTC()
	targets := []providerhealth.Target{
		providerhealth.ChannelTarget(request.TenantID, first.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, first.ChannelID, firstCredential.ID),
		providerhealth.ChannelTarget(request.TenantID, second.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, second.ChannelID, secondCredential.ID),
		providerhealth.ChannelTarget(request.TenantID, unsupported.ChannelID),
		providerhealth.CredentialTarget(request.TenantID, unsupported.ChannelID, unsupportedCredential.ID),
	}
	wantRetry := capturedAt.Add(20 * time.Second)
	health := healthSnapshot(t, capturedAt, targets, []providerhealth.State{
		{Target: targets[0], LastSequence: 1, ConsecutiveFailures: 1, CooldownUntil: capturedAt.Add(time.Minute), Signal: providerhealth.SignalProvider, UpdatedAt: capturedAt.Add(-time.Second)},
		{Target: targets[3], LastSequence: 2, ConsecutiveFailures: 1, CooldownUntil: wantRetry, Signal: providerhealth.SignalAuthentication, UpdatedAt: capturedAt.Add(-time.Second)},
	})

	result, err := newRoutingModule(t, resolver, ModuleConfig{}).SimulateWithHealth(context.Background(), repository, request, health)
	if err != nil {
		t.Fatalf("SimulateWithHealth() error = %v", err)
	}
	if result.Outcome != SimulationUnavailable || !result.RetryAt.Equal(wantRetry) || result.Route != nil ||
		result.RejectionIssue != nil || result.UnavailableReason != "all compatible provider Routes are cooling" {
		t.Fatalf("cooling simulation = %+v", result)
	}
}

func TestModuleSimulateWithHealthRejectsSnapshotThatMissesNewCandidate(t *testing.T) {
	t.Parallel()
	request := simulationRequest()
	channel := routeCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{channel},
		credentials: map[string][]CredentialCandidate{channel.ChannelID: {credentialCandidate(0, 1)}},
	}
	health := healthSnapshot(t, time.Now().UTC(), nil, nil)
	_, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).SimulateWithHealth(context.Background(), repository, request, health)
	if !errors.Is(err, providerhealth.ErrSnapshotStale) {
		t.Fatalf("SimulateWithHealth() error = %v, want ErrSnapshotStale", err)
	}
}

func TestModuleSimulateFailsClosedForUnknownOrMalformedPlanner(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		resolver provider.CapabilityPlannerResolver
		message  string
	}{
		{
			name: "unknown",
			resolver: provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
				return nil, false
			}),
			message: "The selected Provider Route has no registered capability planner",
		},
		{
			name: "malformed",
			resolver: provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
				return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
					return provider.CapabilityDecision{Disposition: provider.CapabilityUnsupported}
				}), true
			}),
			message: "The selected Provider Route returned an invalid capability decision",
		},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			channel := routeCandidate(0, 1)
			repository := &candidateRepositoryStub{
				channels:    []ChannelCandidate{channel},
				credentials: map[string][]CredentialCandidate{channel.ChannelID: {credentialCandidate(0, 1)}},
			}
			result, err := newRoutingModule(t, test.resolver, ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
			if err != nil {
				t.Fatalf("Simulate() error = %v", err)
			}
			if result.Outcome != SimulationRejected || result.RejectionIssue == nil ||
				result.RejectionIssue.Param != "provider.adapter" || result.RejectionIssue.Message != test.message {
				t.Fatalf("simulation = %+v", result)
			}
		})
	}
}

func TestModuleSimulateMakesCandidateBoundsVisible(t *testing.T) {
	t.Parallel()

	first := routeCandidate(0, 1)
	second := routeCandidate(1, 1)
	firstCredential := credentialCandidate(0, 1)
	secondCredential := credentialCandidate(1, 1)
	repository := &candidateRepositoryStub{
		channels: []ChannelCandidate{first, second},
		credentials: map[string][]CredentialCandidate{
			first.ChannelID: {firstCredential, secondCredential},
		},
	}
	module := newRoutingModule(t, losslessResolver(), ModuleConfig{
		ChannelCandidateLimit: 1,
	})

	result, err := module.Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if !result.ChannelCandidatesTruncated || len(result.Evaluations) != 1 ||
		len(result.Evaluations[0].CredentialCandidates) != 1 {
		t.Fatalf("bounded simulation = %+v", result)
	}
	if repository.channelReadLimit != 2 || !reflect.DeepEqual(repository.credentialReadLimits, []int{1}) {
		t.Fatalf("read limits = Channel %d Credentials %v, want Channel overflow and one current Key", repository.channelReadLimit, repository.credentialReadLimits)
	}
}

func TestNewModuleValidatesCandidateLimitsAndDependencies(t *testing.T) {
	t.Parallel()

	if _, err := NewModule(nil, ModuleConfig{}); err == nil {
		t.Fatal("NewModule() accepted a nil Capability Planner resolver")
	}
	for _, config := range []ModuleConfig{
		{ChannelCandidateLimit: -1},
		{ChannelCandidateLimit: MaxCandidates + 1},
	} {
		if _, err := NewModule(losslessResolver(), config); err == nil {
			t.Fatalf("NewModule(%+v) accepted invalid limits", config)
		}
	}
}

func TestModuleSimulatePropagatesContextAndRepositoryErrors(t *testing.T) {
	t.Parallel()

	module := newRoutingModule(t, losslessResolver(), ModuleConfig{})
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := module.Simulate(canceled, &candidateRepositoryStub{}, simulationRequest()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Simulate(canceled) error = %v", err)
	}
	want := errors.New("database unavailable")
	if _, err := module.Simulate(context.Background(), &candidateRepositoryStub{channelErr: want}, simulationRequest()); !errors.Is(err, want) {
		t.Fatalf("Simulate(repository error) = %v", err)
	}
}

func TestModuleSimulateAcceptsPayloadBeforeDurableRequestID(t *testing.T) {
	t.Parallel()

	request := simulationRequest()
	request.Request.RequestID = ""
	channel := routeCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{channel},
		credentials: map[string][]CredentialCandidate{channel.ChannelID: {credentialCandidate(0, 1)}},
	}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if result.Outcome != SimulationSelected || result.Route == nil {
		t.Fatalf("simulation = %+v, want selected Route", result)
	}
}

func TestSimulationValidateRejectsContradictoryEvidence(t *testing.T) {
	t.Parallel()

	newSelected := func(t *testing.T) Simulation {
		t.Helper()
		channel := routeCandidate(0, 1)
		repository := &candidateRepositoryStub{
			channels: []ChannelCandidate{channel},
			credentials: map[string][]CredentialCandidate{
				channel.ChannelID: {credentialCandidate(0, 1), credentialCandidate(0, 3)},
			},
		}
		result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(
			context.Background(), repository, simulationRequest(),
		)
		if err != nil {
			t.Fatalf("Simulate() error = %v", err)
		}
		return result
	}

	tests := []struct {
		name   string
		mutate func(*Simulation)
	}{
		{
			name: "untrimmed seed",
			mutate: func(simulation *Simulation) {
				simulation.SelectionSeed = " " + simulation.SelectionSeed
			},
		},
		{
			name: "selected outcome with unsupported capability",
			mutate: func(simulation *Simulation) {
				decision := provider.UnsupportedCapability("output.width", "unsupported")
				simulation.Evaluations[0].Capability = &decision
			},
		},
		{
			name: "route differs from selected evidence",
			mutate: func(simulation *Simulation) {
				simulation.Route.CredentialID = ulid.Make().String()
			},
		},
		{
			name: "Credential pool evidence is rejected",
			mutate: func(simulation *Simulation) {
				credentials := simulation.Evaluations[0].CredentialCandidates
				simulation.Evaluations[0].CredentialCandidates = append(credentials, credentialCandidate(1, 1))
			},
		},
		{
			name: "exclusion without unsupported evaluation",
			mutate: func(simulation *Simulation) {
				simulation.Exclusions = []Exclusion{{
					Candidate: simulation.Evaluations[0].Candidate,
					Issue:     *provider.UnsupportedCapability("output.width", "unsupported").Issue,
				}}
			},
		},
		{
			name: "duplicate Channel evaluation",
			mutate: func(simulation *Simulation) {
				simulation.Evaluations = append(simulation.Evaluations, simulation.Evaluations[0])
			},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			simulation := newSelected(t)
			test.mutate(&simulation)
			if err := simulation.Validate(); err == nil {
				t.Fatalf("Validate() accepted contradictory simulation: %+v", simulation)
			}
		})
	}
}

type candidateRepositoryStub struct {
	channels             []ChannelCandidate
	credentials          map[string][]CredentialCandidate
	channelErr           error
	credentialErr        error
	channelReadLimit     int
	credentialReadLimits []int
	credentialReads      []string
}

func (repository *candidateRepositoryStub) ListChannelCandidates(_ context.Context, query ChannelCandidateQuery) ([]ChannelCandidate, error) {
	repository.channelReadLimit = query.Limit
	if repository.channelErr != nil {
		return nil, repository.channelErr
	}
	return boundedCopy(repository.channels, query.Limit), nil
}

func (repository *candidateRepositoryStub) ListCredentialCandidates(_ context.Context, query CredentialCandidateQuery) ([]CredentialCandidate, error) {
	repository.credentialReads = append(repository.credentialReads, query.ChannelID)
	repository.credentialReadLimits = append(repository.credentialReadLimits, query.Limit)
	if repository.credentialErr != nil {
		return nil, repository.credentialErr
	}
	return boundedCopy(repository.credentials[query.ChannelID], query.Limit), nil
}

func boundedCopy[T any](values []T, limit int) []T {
	if len(values) > limit {
		values = values[:limit]
	}
	return append([]T(nil), values...)
}

func newRoutingModule(t *testing.T, resolver provider.CapabilityPlannerResolver, config ModuleConfig) *Module {
	t.Helper()
	module, err := NewModule(resolver, config)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func losslessResolver() provider.CapabilityPlannerResolver {
	return provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}), true
	})
}

func simulationRequest() SimulationRequest {
	return SimulationRequest{
		TenantID:           ulid.Make().String(),
		ModelRevisionID:    ulid.Make().String(),
		SelectionSeed:      "att_" + ulid.Make().String(),
		DownstreamProtocol: "MEDIA2API",
		Request: media.Request{
			RequestID:     "req_" + ulid.Make().String(),
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
			Prompt:        "draw a precise test image",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}

func routeCandidate(priority, weight int) ChannelCandidate {
	return ChannelCandidate{
		Protocol:        "FAKE",
		ChannelID:       ulid.Make().String(),
		UpstreamModelID: fmt.Sprintf("fake-image-%d", priority),
		AdapterRevision: "fake/v1",
		Priority:        priority,
		Weight:          weight,

		MaxChannelRemoteOperations: 10,
	}
}

func credentialCandidate(priority, weight int) CredentialCandidate {
	return CredentialCandidate{
		ID: ulid.Make().String(),
	}
}

func healthSnapshot(t *testing.T, capturedAt time.Time, targets []providerhealth.Target, states []providerhealth.State) providerhealth.Snapshot {
	t.Helper()
	snapshot, err := providerhealth.NewSnapshot(capturedAt, "health_test", targets, states)
	if err != nil {
		t.Fatalf("NewSnapshot() error = %v", err)
	}
	return snapshot
}

var _ CandidateRepository = (*candidateRepositoryStub)(nil)
