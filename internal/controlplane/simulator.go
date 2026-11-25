package controlplane

import (
	"context"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/routing"
)

type SimulationRequest struct {
	TenantID        string
	ModelRevisionID string
	SelectionSeed   string
	Request         media.Request
}

type Simulation struct {
	TenantID                   string                    `json:"tenant_id"`
	ModelRevisionID            string                    `json:"model_revision_id"`
	PolicyRevision             string                    `json:"policy_revision"`
	SelectionSeed              string                    `json:"selection_seed"`
	Outcome                    routing.SimulationOutcome `json:"outcome"`
	Route                      *RouteSnapshot            `json:"route,omitempty"`
	RejectionIssue             *CapabilityIssue          `json:"rejection_issue,omitempty"`
	Evaluations                []RouteEvaluation         `json:"evaluations"`
	Exclusions                 []RouteExclusion          `json:"exclusions"`
	ChannelCandidatesTruncated bool                      `json:"channel_candidates_truncated"`
	UnavailableReason          string                    `json:"unavailable_reason,omitempty"`
	HealthApplied              bool                      `json:"health_applied"`
	HealthGeneration           string                    `json:"health_generation,omitempty"`
	HealthCapturedAt           *time.Time                `json:"health_captured_at,omitempty"`
	RetryAt                    *time.Time                `json:"retry_at,omitempty"`
}

type RouteSnapshot struct {
	Protocol         string `json:"protocol"`
	ChannelID        string `json:"channel_id"`
	CredentialID     string `json:"credential_id"`
	UpstreamModelID  string `json:"upstream_model_id"`
	AdapterRevision  string `json:"adapter_revision"`
	TemplateRevision string `json:"template_revision,omitempty"`

	MaxChannelRemoteOperations int `json:"max_channel_remote_operations"`
}

type RouteChannelCandidate struct {
	Protocol         string `json:"protocol"`
	ChannelID        string `json:"channel_id"`
	UpstreamModelID  string `json:"upstream_model_id"`
	AdapterRevision  string `json:"adapter_revision"`
	TemplateRevision string `json:"template_revision,omitempty"`
	Priority         int    `json:"priority"`
	Weight           int    `json:"weight"`

	MaxChannelRemoteOperations int `json:"max_channel_remote_operations"`
}

type RouteCredentialCandidate struct {
	CredentialID string `json:"credential_id"`
}

type CapabilityDecision struct {
	Disposition provider.CapabilityDisposition `json:"disposition"`
	Issue       *CapabilityIssue               `json:"issue,omitempty"`
}

type CapabilityIssue struct {
	Code    string `json:"code"`
	Param   string `json:"param"`
	Message string `json:"message"`
}

type RouteEvaluation struct {
	Candidate            RouteChannelCandidate      `json:"candidate"`
	Capability           *CapabilityDecision        `json:"capability,omitempty"`
	Outcome              routing.EvaluationOutcome  `json:"outcome"`
	CredentialCandidates []RouteCredentialCandidate `json:"credential_candidates"`
	ChannelCooldown      *RouteCooldownEvidence     `json:"channel_cooldown,omitempty"`
	CredentialCooldowns  []RouteCredentialCooldown  `json:"credential_cooldowns"`
}

type RouteCooldownEvidence struct {
	Signal       providerhealth.Signal `json:"signal"`
	Until        time.Time             `json:"until"`
	LastSequence int64                 `json:"last_sequence"`
}

type RouteCredentialCooldown struct {
	Candidate RouteCredentialCandidate `json:"candidate"`
	Cooldown  RouteCooldownEvidence    `json:"cooldown"`
}

type RouteExclusion struct {
	Candidate RouteChannelCandidate `json:"candidate"`
	Issue     CapabilityIssue       `json:"issue"`
}

type RouteSimulator interface {
	Simulate(context.Context, SimulationRequest) (Simulation, error)
}

type Simulator struct {
	module     *routing.Module
	candidates routing.CandidateRepository
	health     providerhealth.Reader
}

func NewSimulator(module *routing.Module, candidates routing.CandidateRepository) (*Simulator, error) {
	return newSimulator(module, candidates, nil)
}

func NewHealthAwareSimulator(module *routing.Module, candidates routing.CandidateRepository, health providerhealth.Reader) (*Simulator, error) {
	if health == nil {
		return nil, fmt.Errorf("Provider Health Reader is required")
	}
	return newSimulator(module, candidates, health)
}

func newSimulator(module *routing.Module, candidates routing.CandidateRepository, health providerhealth.Reader) (*Simulator, error) {
	if module == nil {
		return nil, fmt.Errorf("Routing Module is required")
	}
	if candidates == nil {
		return nil, fmt.Errorf("Routing Candidate Repository is required")
	}
	return &Simulator{module: module, candidates: candidates, health: health}, nil
}

func (simulator *Simulator) Simulate(ctx context.Context, request SimulationRequest) (Simulation, error) {
	tenant, err := DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return Simulation{}, fmt.Errorf("%w: tenant_id: %w", ErrInvalidArgument, err)
	}
	revision, err := DecodeID(request.ModelRevisionID, IDModelRevision)
	if err != nil {
		return Simulation{}, fmt.Errorf("%w: model_revision_id: %w", ErrInvalidArgument, err)
	}
	routingRequest := routing.SimulationRequest{
		TenantID: tenant, ModelRevisionID: revision, SelectionSeed: request.SelectionSeed, Request: request.Request,
	}
	if err := routingRequest.Validate(); err != nil {
		return Simulation{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	var result routing.Simulation
	if simulator.health == nil {
		result, err = simulator.module.Simulate(ctx, simulator.candidates, routingRequest)
	} else {
		health, captureErr := simulator.module.CaptureHealth(ctx, simulator.candidates, simulator.health, routingRequest)
		if captureErr != nil {
			return Simulation{}, captureErr
		}
		result, err = simulator.module.SimulateWithHealth(ctx, simulator.candidates, routingRequest, health)
	}
	if err != nil {
		return Simulation{}, err
	}
	return presentSimulation(request.TenantID, request.ModelRevisionID, result)
}

func presentSimulation(tenantID, modelRevisionID string, result routing.Simulation) (Simulation, error) {
	if err := result.Validate(); err != nil {
		return Simulation{}, fmt.Errorf("invalid Routing simulation result: %w", err)
	}
	view := Simulation{
		TenantID: tenantID, ModelRevisionID: modelRevisionID, PolicyRevision: result.PolicyRevision,
		SelectionSeed: result.SelectionSeed, Outcome: result.Outcome,
		ChannelCandidatesTruncated: result.ChannelCandidatesTruncated,
		UnavailableReason:          result.UnavailableReason,
		HealthApplied:              result.HealthApplied,
		HealthGeneration:           result.HealthGeneration,
		Evaluations:                make([]RouteEvaluation, 0, len(result.Evaluations)),
		Exclusions:                 make([]RouteExclusion, 0, len(result.Exclusions)),
	}
	if !result.HealthCapturedAt.IsZero() {
		capturedAt := result.HealthCapturedAt
		view.HealthCapturedAt = &capturedAt
	}
	if !result.RetryAt.IsZero() {
		retryAt := result.RetryAt
		view.RetryAt = &retryAt
	}
	if result.Route != nil {
		route, err := presentRouteSnapshot(*result.Route)
		if err != nil {
			return Simulation{}, err
		}
		view.Route = &route
	}
	if result.RejectionIssue != nil {
		issue := presentCapabilityIssue(*result.RejectionIssue)
		view.RejectionIssue = &issue
	}
	for index, evaluation := range result.Evaluations {
		candidate, err := presentChannelCandidate(evaluation.Candidate)
		if err != nil {
			return Simulation{}, fmt.Errorf("encode Channel evaluation %d: %w", index, err)
		}
		encoded := RouteEvaluation{
			Candidate:            candidate,
			Outcome:              evaluation.Outcome,
			CredentialCandidates: make([]RouteCredentialCandidate, 0, len(evaluation.CredentialCandidates)),
			CredentialCooldowns:  make([]RouteCredentialCooldown, 0, len(evaluation.CredentialCooldowns)),
		}
		if evaluation.Capability != nil {
			capability := presentCapabilityDecision(*evaluation.Capability)
			encoded.Capability = &capability
		}
		if evaluation.ChannelCooldown != nil {
			cooldown := presentCooldownEvidence(*evaluation.ChannelCooldown)
			encoded.ChannelCooldown = &cooldown
		}
		for credentialIndex, credential := range evaluation.CredentialCandidates {
			encodedCredential, err := presentCredentialCandidate(credential)
			if err != nil {
				return Simulation{}, fmt.Errorf("encode Channel evaluation %d Credential %d: %w", index, credentialIndex, err)
			}
			encoded.CredentialCandidates = append(encoded.CredentialCandidates, encodedCredential)
		}
		for credentialIndex, cooling := range evaluation.CredentialCooldowns {
			encodedCredential, err := presentCredentialCandidate(cooling.Candidate)
			if err != nil {
				return Simulation{}, fmt.Errorf("encode Channel evaluation %d cooling Credential %d: %w", index, credentialIndex, err)
			}
			encoded.CredentialCooldowns = append(encoded.CredentialCooldowns, RouteCredentialCooldown{
				Candidate: encodedCredential,
				Cooldown:  presentCooldownEvidence(cooling.Cooldown),
			})
		}
		view.Evaluations = append(view.Evaluations, encoded)
	}
	for index, exclusion := range result.Exclusions {
		candidate, err := presentChannelCandidate(exclusion.Candidate)
		if err != nil {
			return Simulation{}, fmt.Errorf("encode exclusion %d: %w", index, err)
		}
		view.Exclusions = append(view.Exclusions, RouteExclusion{Candidate: candidate, Issue: presentCapabilityIssue(exclusion.Issue)})
	}
	return view, nil
}

func presentCooldownEvidence(evidence routing.CooldownEvidence) RouteCooldownEvidence {
	return RouteCooldownEvidence{
		Signal:       evidence.Signal,
		Until:        evidence.Until,
		LastSequence: evidence.LastSequence,
	}
}

func presentRouteSnapshot(snapshot routing.Snapshot) (RouteSnapshot, error) {
	channelID, err := EncodeID(snapshot.ChannelID, IDChannel)
	if err != nil {
		return RouteSnapshot{}, fmt.Errorf("encode selected Channel ID: %w", err)
	}
	credentialID, err := EncodeID(snapshot.CredentialID, IDCredential)
	if err != nil {
		return RouteSnapshot{}, fmt.Errorf("encode selected Credential ID: %w", err)
	}
	return RouteSnapshot{
		Protocol: snapshot.Protocol, ChannelID: channelID, CredentialID: credentialID,
		UpstreamModelID: snapshot.UpstreamModelID, AdapterRevision: snapshot.AdapterRevision,
		TemplateRevision: snapshot.TemplateRevision,

		MaxChannelRemoteOperations: snapshot.MaxChannelRemoteOperations,
	}, nil
}

func presentChannelCandidate(candidate routing.ChannelCandidate) (RouteChannelCandidate, error) {
	channelID, err := EncodeID(candidate.ChannelID, IDChannel)
	if err != nil {
		return RouteChannelCandidate{}, fmt.Errorf("encode Channel ID: %w", err)
	}
	return RouteChannelCandidate{
		Protocol: candidate.Protocol, ChannelID: channelID, UpstreamModelID: candidate.UpstreamModelID,
		AdapterRevision: candidate.AdapterRevision, TemplateRevision: candidate.TemplateRevision,
		Priority: candidate.Priority, Weight: candidate.Weight,

		MaxChannelRemoteOperations: candidate.MaxChannelRemoteOperations,
	}, nil
}

func presentCredentialCandidate(candidate routing.CredentialCandidate) (RouteCredentialCandidate, error) {
	credentialID, err := EncodeID(candidate.ID, IDCredential)
	if err != nil {
		return RouteCredentialCandidate{}, fmt.Errorf("encode Credential ID: %w", err)
	}
	return RouteCredentialCandidate{CredentialID: credentialID}, nil
}

func presentCapabilityDecision(decision provider.CapabilityDecision) CapabilityDecision {
	view := CapabilityDecision{Disposition: decision.Disposition}
	if decision.Issue != nil {
		issue := presentCapabilityIssue(*decision.Issue)
		view.Issue = &issue
	}
	return view
}

func presentCapabilityIssue(issue provider.CapabilityIssue) CapabilityIssue {
	return CapabilityIssue{Code: issue.Code, Param: issue.Param, Message: issue.Message}
}

var _ RouteSimulator = (*Simulator)(nil)
