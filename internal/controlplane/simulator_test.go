package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/routing"
)

const (
	testModelRevisionULID = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	testChannelULID       = "01ARZ3NDEKTSV4RRFFQ69G5FB1"
	testCredentialULID    = "01ARZ3NDEKTSV4RRFFQ69G5FB2"
)

type candidateRepositoryStub struct {
	testing *testing.T
}

func (stub candidateRepositoryStub) ListChannelCandidates(_ context.Context, query routing.ChannelCandidateQuery) ([]routing.ChannelCandidate, error) {
	if query.TenantID != testTenantULID || query.ModelRevisionID != testModelRevisionULID || query.Limit != 2 {
		stub.testing.Fatalf("Channel query = %+v", query)
	}
	return []routing.ChannelCandidate{{
		Protocol: "OPENAI", ChannelID: testChannelULID, UpstreamModelID: "gpt-image-1",
		AdapterRevision: "test-v1", Priority: 0, Weight: 1,

		MaxChannelRemoteOperations: 3,
	}}, nil
}

func (stub candidateRepositoryStub) ListCredentialCandidates(_ context.Context, query routing.CredentialCandidateQuery) ([]routing.CredentialCandidate, error) {
	if query.TenantID != testTenantULID || query.ChannelID != testChannelULID || query.Limit != 1 {
		stub.testing.Fatalf("Credential query = %+v", query)
	}
	return []routing.CredentialCandidate{{ID: testCredentialULID}}, nil
}

func TestSimulatorOwnsPublicIDPresentation(t *testing.T) {
	t.Parallel()

	planners := provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}), true
	})
	module, err := routing.NewModule(planners, routing.ModuleConfig{ChannelCandidateLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	simulator, err := NewSimulator(module, candidateRepositoryStub{testing: t})
	if err != nil {
		t.Fatal(err)
	}
	result, err := simulator.Simulate(context.Background(), SimulationRequest{
		TenantID: "ten_" + testTenantULID, ModelRevisionID: "mr_" + testModelRevisionULID,
		SelectionSeed: "stable-seed",
		Request:       media.Request{RequestID: "simulation", Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro", Prompt: "lighthouse", Output: media.OutputOptions{Count: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != routing.SimulationSelected || result.Route == nil {
		t.Fatalf("simulation = %+v", result)
	}
	if result.Route.ChannelID != "chn_"+testChannelULID || result.Route.CredentialID != "cred_"+testCredentialULID {
		t.Fatalf("public Route = %+v", result.Route)
	}
	if len(result.Evaluations) != 1 || result.Evaluations[0].Candidate.ChannelID != "chn_"+testChannelULID {
		t.Fatalf("evaluations = %+v", result.Evaluations)
	}
	if result.HealthApplied || result.HealthGeneration != "" || result.HealthCapturedAt != nil || result.RetryAt != nil {
		t.Fatalf("static simulation carried Provider Health evidence: %+v", result)
	}
}

type healthReaderStub func(context.Context, []providerhealth.Target) (providerhealth.Snapshot, error)

func (stub healthReaderStub) Read(ctx context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
	return stub(ctx, targets)
}

func TestHealthAwareSimulatorPresentsCooldownEvidence(t *testing.T) {
	t.Parallel()

	capturedAt := time.Date(2026, time.September, 3, 2, 3, 4, 0, time.UTC)
	retryAt := capturedAt.Add(45 * time.Second)
	planners := provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}), true
	})
	module, err := routing.NewModule(planners, routing.ModuleConfig{ChannelCandidateLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	health := healthReaderStub(func(_ context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
		if len(targets) != 2 || targets[0] != providerhealth.ChannelTarget(testTenantULID, testChannelULID) ||
			targets[1] != providerhealth.CredentialTarget(testTenantULID, testChannelULID, testCredentialULID) {
			t.Fatalf("Provider Health targets = %+v", targets)
		}
		return providerhealth.NewSnapshot(capturedAt, "health-generation-1", targets, []providerhealth.State{{
			Target: providerhealth.ChannelTarget(testTenantULID, testChannelULID), LastSequence: 41,
			ConsecutiveFailures: 3, Signal: providerhealth.SignalTransport,
			UpdatedAt: capturedAt.Add(-time.Second), CooldownUntil: retryAt,
		}})
	})
	simulator, err := NewHealthAwareSimulator(module, candidateRepositoryStub{testing: t}, health)
	if err != nil {
		t.Fatal(err)
	}
	result, err := simulator.Simulate(context.Background(), SimulationRequest{
		TenantID: "ten_" + testTenantULID, ModelRevisionID: "mr_" + testModelRevisionULID,
		SelectionSeed: "stable-seed",
		Request:       media.Request{RequestID: "simulation", Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro", Prompt: "lighthouse", Output: media.OutputOptions{Count: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.HealthApplied || result.HealthGeneration != "health-generation-1" || result.HealthCapturedAt == nil ||
		!result.HealthCapturedAt.Equal(capturedAt) || result.RetryAt == nil || !result.RetryAt.Equal(retryAt) {
		t.Fatalf("Provider Health metadata = %+v", result)
	}
	if result.Outcome != routing.SimulationUnavailable || len(result.Evaluations) != 1 ||
		result.Evaluations[0].Outcome != routing.EvaluationChannelCooldown || result.Evaluations[0].ChannelCooldown == nil ||
		result.Evaluations[0].ChannelCooldown.Signal != providerhealth.SignalTransport || result.Evaluations[0].ChannelCooldown.LastSequence != 41 {
		t.Fatalf("Cooldown simulation = %+v", result)
	}
}

func TestSimulatorRejectsInvalidInputBeforeCandidateReads(t *testing.T) {
	t.Parallel()

	module, err := routing.NewModule(provider.CapabilityPlannerResolverFunc(func(provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
			return provider.LosslessCapability()
		}), true
	}), routing.ModuleConfig{ChannelCandidateLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	simulator, err := NewSimulator(module, candidateRepositoryStub{testing: t})
	if err != nil {
		t.Fatal(err)
	}
	_, err = simulator.Simulate(context.Background(), SimulationRequest{
		TenantID: "ten_" + testTenantULID, ModelRevisionID: "mr_" + testModelRevisionULID,
		SelectionSeed: " ",
		Request:       media.Request{RequestID: "simulation", Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro", Prompt: "lighthouse", Output: media.OutputOptions{Count: 1}},
	})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Simulate() error = %v, want ErrInvalidArgument", err)
	}
}

var _ routing.CandidateRepository = candidateRepositoryStub{}
