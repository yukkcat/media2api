package routing

import (
	"context"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

const candidateReadOverflow = 1

// Module owns Channel capability planning and model-route selection.
// A Channel contributes its current single upstream Credential as an execution
// identity; Credentials are not a routing tier and are never weighted or
// round-robin scheduled here.
type Module struct {
	planners              provider.CapabilityPlannerResolver
	channelCandidateLimit int
	mediaDefaults         func(context.Context) (channelpolicy.Media, error)
}

func NewModule(planners provider.CapabilityPlannerResolver, config ModuleConfig) (*Module, error) {
	if planners == nil {
		return nil, fmt.Errorf("Capability Planner resolver is required")
	}
	channelLimit, err := normalizeCandidateLimit("Channel Route", config.ChannelCandidateLimit, DefaultChannelCandidateLimit)
	if err != nil {
		return nil, err
	}
	return &Module{
		planners:              planners,
		channelCandidateLimit: channelLimit,
		mediaDefaults:         config.MediaDefaults,
	}, nil
}

func normalizeCandidateLimit(name string, limit, defaultLimit int) (int, error) {
	if limit == 0 {
		return defaultLimit, nil
	}
	if limit < 1 || limit > MaxCandidates {
		return 0, fmt.Errorf("%s candidate limit must be between 1 and %d", name, MaxCandidates)
	}
	return limit, nil
}

func (module *Module) Simulate(
	ctx context.Context,
	repository CandidateRepository,
	request SimulationRequest,
) (Simulation, error) {
	return module.simulate(ctx, repository, request, nil)
}

// CaptureHealth reads the bounded candidate identities before a PostgreSQL Job
// lock is taken, then captures all of their rebuildable health in one Snapshot.
func (module *Module) CaptureHealth(
	ctx context.Context,
	repository CandidateRepository,
	reader providerhealth.Reader,
	request SimulationRequest,
) (providerhealth.Snapshot, error) {
	if reader == nil {
		return providerhealth.Snapshot{}, fmt.Errorf("Provider Health Reader is required")
	}
	if err := module.validateSimulation(ctx, repository, request); err != nil {
		return providerhealth.Snapshot{}, err
	}
	defaults, err := module.resolveMediaDefaults(ctx)
	if err != nil {
		return providerhealth.Snapshot{}, err
	}
	channels, _, err := module.listChannels(ctx, repository, request)
	if err != nil {
		return providerhealth.Snapshot{}, err
	}
	targets := make([]providerhealth.Target, 0, len(channels)*2)
	for _, weighted := range channels {
		candidate := weighted.Value
		_, decision, templateUnavailable := module.planCandidate(candidate, request, defaults)
		if templateUnavailable || decision == nil || !decision.IsLossless() {
			continue
		}
		targets = append(targets, providerhealth.ChannelTarget(request.TenantID, candidate.ChannelID))
		credentials, err := module.listCurrentCredential(ctx, repository, request.TenantID, candidate.ChannelID)
		if err != nil {
			return providerhealth.Snapshot{}, err
		}
		for _, credential := range credentials {
			targets = append(targets, providerhealth.CredentialTarget(request.TenantID, candidate.ChannelID, credential.ID))
		}
		if len(targets) > providerhealth.MaximumSnapshotTargets {
			return providerhealth.Snapshot{}, fmt.Errorf("Provider Health capture exceeds %d targets", providerhealth.MaximumSnapshotTargets)
		}
	}
	snapshot, err := reader.Read(ctx, targets)
	if err != nil {
		return providerhealth.Snapshot{}, fmt.Errorf("capture Provider Health Snapshot: %w", err)
	}
	if err := snapshot.Validate(); err != nil {
		return providerhealth.Snapshot{}, fmt.Errorf("captured Provider Health Snapshot is invalid: %w", err)
	}
	return snapshot, nil
}

func (module *Module) SimulateWithHealth(
	ctx context.Context,
	repository CandidateRepository,
	request SimulationRequest,
	health providerhealth.Snapshot,
) (Simulation, error) {
	if err := health.Validate(); err != nil {
		return Simulation{}, fmt.Errorf("invalid Provider Health Snapshot: %w", err)
	}
	return module.simulate(ctx, repository, request, &health)
}

func (module *Module) simulate(
	ctx context.Context,
	repository CandidateRepository,
	request SimulationRequest,
	health *providerhealth.Snapshot,
) (Simulation, error) {
	if err := module.validateSimulation(ctx, repository, request); err != nil {
		return Simulation{}, err
	}
	defaults, err := module.resolveMediaDefaults(ctx)
	if err != nil {
		return Simulation{}, err
	}

	orderedChannels, channelsTruncated, err := module.listChannels(ctx, repository, request)
	if err != nil {
		return Simulation{}, err
	}
	simulation := Simulation{
		PolicyRevision:             PolicyRevision,
		SelectionSeed:              request.SelectionSeed,
		ChannelCandidatesTruncated: channelsTruncated,
	}
	if health != nil {
		simulation.HealthApplied = true
		simulation.HealthGeneration = health.Generation()
		simulation.HealthCapturedAt = health.CapturedAt()
	}
	if len(orderedChannels) == 0 {
		simulation.Outcome = SimulationUnavailable
		simulation.UnavailableReason = "no active Channel Route Candidate"
		return validatedSimulation(simulation)
	}

	losslessCount := 0
	providerTemplateUnavailable := false
	cooldownOnly := true
	capacityExhausted := false
	var earliestCooldown time.Time
	for _, weighted := range orderedChannels {
		if err := ctx.Err(); err != nil {
			return Simulation{}, err
		}
		candidate := weighted.Value
		candidate, decision, templateUnavailable := module.planCandidate(candidate, request, defaults)
		evaluation := ChannelEvaluation{Candidate: candidate, Capability: decision}
		if templateUnavailable {
			evaluation.Capability = nil
			evaluation.Outcome = EvaluationProviderTemplateUnavailable
			simulation.Evaluations = append(simulation.Evaluations, evaluation)
			providerTemplateUnavailable = true
			continue
		}
		if decision == nil {
			return Simulation{}, fmt.Errorf("Capability Planner returned no decision for Channel %q", candidate.ChannelID)
		}
		if !decision.IsLossless() {
			evaluation.Outcome = EvaluationCapabilityUnsupported
			simulation.Evaluations = append(simulation.Evaluations, evaluation)
			simulation.Exclusions = append(simulation.Exclusions, Exclusion{
				Candidate: candidate,
				Issue:     *decision.Issue,
			})
			continue
		}
		var channelState providerhealth.State
		if health != nil {
			channelState, err = health.Lookup(providerhealth.ChannelTarget(request.TenantID, candidate.ChannelID))
			if err != nil {
				return Simulation{}, fmt.Errorf("Channel %q Provider Health: %w", candidate.ChannelID, err)
			}
		}
		losslessCount++

		if health != nil && channelState.CoolingAt(health.CapturedAt()) {
			cooldown := cooldownEvidence(channelState)
			evaluation.Outcome = EvaluationChannelCooldown
			evaluation.ChannelCooldown = &cooldown
			simulation.Evaluations = append(simulation.Evaluations, evaluation)
			earliestCooldown = earlierTime(earliestCooldown, cooldown.Until)
			continue
		}

		full, err := request.Capacity.full(candidate)
		if err != nil {
			return Simulation{}, err
		}
		if full {
			evaluation.Outcome = EvaluationCapacityExhausted
			simulation.Evaluations = append(simulation.Evaluations, evaluation)
			cooldownOnly = false
			capacityExhausted = true
			continue
		}

		credentials, err := module.listCurrentCredential(ctx, repository, request.TenantID, candidate.ChannelID)
		if err != nil {
			return Simulation{}, err
		}
		for _, credential := range credentials {
			if health == nil {
				evaluation.CredentialCandidates = append(evaluation.CredentialCandidates, credential)
				continue
			}
			state, lookupErr := health.Lookup(providerhealth.CredentialTarget(request.TenantID, candidate.ChannelID, credential.ID))
			if lookupErr != nil {
				return Simulation{}, fmt.Errorf("Credential %q Provider Health: %w", credential.ID, lookupErr)
			}
			if state.CoolingAt(health.CapturedAt()) {
				cooldown := cooldownEvidence(state)
				evaluation.CredentialCooldowns = append(evaluation.CredentialCooldowns, CredentialCooldown{
					Candidate: credential,
					Cooldown:  cooldown,
				})
				earliestCooldown = earlierTime(earliestCooldown, cooldown.Until)
				continue
			}
			evaluation.CredentialCandidates = append(evaluation.CredentialCandidates, credential)
		}
		if len(evaluation.CredentialCandidates) == 0 {
			if len(evaluation.CredentialCooldowns) != 0 {
				evaluation.Outcome = EvaluationCredentialCooldown
			} else {
				evaluation.Outcome = EvaluationCredentialUnavailable
				cooldownOnly = false
			}
			simulation.Evaluations = append(simulation.Evaluations, evaluation)
			continue
		}
		evaluation.Outcome = EvaluationSelected
		simulation.Evaluations = append(simulation.Evaluations, evaluation)
		route := candidate.freeze(evaluation.CredentialCandidates[0])
		simulation.Outcome = SimulationSelected
		simulation.Route = &route
		return validatedSimulation(simulation)
	}

	// A published CUSTOM Template that has not reached this process's immutable
	// Catalog is an operational propagation gap. It is neither a caller error
	// nor evidence that another Route is permanently incompatible, so it must
	// delay/retry rather than finalize a local capability rejection.
	if providerTemplateUnavailable {
		simulation.Outcome = SimulationUnavailable
		simulation.UnavailableReason = "one or more published Provider Templates are not deployed in this process"
		return validatedSimulation(simulation)
	}

	// A permanent local rejection is valid only when every Channel is
	// incompatible. A compatible but unavailable or cooling Channel must never
	// be replaced by an unsupported Route merely to obtain an Attempt identity.
	if losslessCount == 0 {
		for index := range simulation.Evaluations {
			evaluation := &simulation.Evaluations[index]
			credentials, err := module.listCurrentCredential(ctx, repository, request.TenantID, evaluation.Candidate.ChannelID)
			if err != nil {
				return Simulation{}, err
			}
			// Health evidence is required only for compatible candidates. An
			// unsupported candidate is a permanent capability rejection and may
			// legitimately be absent from the bounded health Snapshot captured
			// before routing. Do not turn that valid rejection into ErrSnapshotStale.
			evaluation.CredentialCandidates = credentials
			if len(credentials) == 0 {
				continue
			}
			route := evaluation.Candidate.freeze(credentials[0])
			issue := *evaluation.Capability.Issue
			simulation.Outcome = SimulationRejected
			simulation.Route = &route
			simulation.RejectionIssue = &issue
			return validatedSimulation(simulation)
		}
	}

	simulation.Outcome = SimulationUnavailable
	if losslessCount > 0 && cooldownOnly && !earliestCooldown.IsZero() {
		simulation.UnavailableReason = "all compatible provider Routes are cooling"
		simulation.RetryAt = earliestCooldown
	} else if capacityExhausted {
		simulation.UnavailableReason = "compatible Channel or upstream model capacity is exhausted"
	} else {
		simulation.UnavailableReason = "no active Credential is available for a compatible Channel"
	}
	return validatedSimulation(simulation)
}

func (module *Module) validateSimulation(ctx context.Context, repository CandidateRepository, request SimulationRequest) error {
	if module == nil || module.planners == nil {
		return fmt.Errorf("Routing Module is not configured")
	}
	if repository == nil {
		return fmt.Errorf("Routing Candidate Repository is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid routing simulation: %w", err)
	}
	return nil
}

func (module *Module) listChannels(
	ctx context.Context,
	repository CandidateRepository,
	request SimulationRequest,
) ([]Candidate[ChannelCandidate], bool, error) {
	channels, err := repository.ListChannelCandidates(ctx, ChannelCandidateQuery{
		TargetChannelID: request.Request.TargetChannelID,
		TenantID:        request.TenantID,
		ModelRevisionID: request.ModelRevisionID,
		Limit:           module.channelCandidateLimit + candidateReadOverflow,
	})
	if err != nil {
		return nil, false, fmt.Errorf("list Channel Route Candidates: %w", err)
	}
	truncated := len(channels) > module.channelCandidateLimit
	if len(channels) > module.channelCandidateLimit {
		channels = channels[:module.channelCandidateLimit]
	}
	weightedChannels := make([]Candidate[ChannelCandidate], 0, len(channels))
	for index, candidate := range channels {
		if request.Request.TargetChannelID != "" && candidate.ChannelID != request.Request.TargetChannelID {
			continue
		}
		if err := candidate.Validate(request.Request); err != nil {
			return nil, false, fmt.Errorf("Channel Route Candidate %d: %w", index, err)
		}
		weightedChannels = append(weightedChannels, Candidate[ChannelCandidate]{
			Identity: candidate.ChannelID,
			Priority: candidate.Priority,
			Weight:   candidate.Weight,
			Value:    candidate,
		})
	}
	orderedChannels, err := Order(request.SelectionSeed, "channel", weightedChannels)
	if err != nil {
		return nil, false, fmt.Errorf("order Channel Route Candidates: %w", err)
	}
	if request.AvoidChannelID != "" && request.Request.TargetChannelID == "" {
		preferred := make([]Candidate[ChannelCandidate], 0, len(orderedChannels))
		avoided := make([]Candidate[ChannelCandidate], 0, 1)
		for _, candidate := range orderedChannels {
			if candidate.Identity == request.AvoidChannelID {
				avoided = append(avoided, candidate)
				continue
			}
			preferred = append(preferred, candidate)
		}
		orderedChannels = append(preferred, avoided...)
	}
	if request.PreferredChannelID != "" && request.Request.TargetChannelID == "" {
		preferred := make([]Candidate[ChannelCandidate], 0, len(orderedChannels))
		other := make([]Candidate[ChannelCandidate], 0, len(orderedChannels))
		for _, candidate := range orderedChannels {
			if candidate.Identity == request.PreferredChannelID {
				preferred = append(preferred, candidate)
			} else {
				other = append(other, candidate)
			}
		}
		orderedChannels = append(preferred, other...)
	}
	return orderedChannels, truncated, nil
}

func (module *Module) listCurrentCredential(
	ctx context.Context,
	repository CandidateRepository,
	tenantID string,
	channelID string,
) ([]CredentialCandidate, error) {
	credentials, err := repository.ListCredentialCandidates(ctx, CredentialCandidateQuery{
		TenantID:  tenantID,
		ChannelID: channelID,
		// The database invariant is one ACTIVE Key per Channel. Read exactly
		// that current identity; historical keys remain available only through
		// frozen Attempts.
		Limit: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("read current Channel Credential for %q: %w", channelID, err)
	}
	for index, candidate := range credentials {
		if err := candidate.Validate(channelID); err != nil {
			return nil, fmt.Errorf("current Channel Credential %d for %q: %w", index, channelID, err)
		}
	}
	return credentials, nil
}

// planCapability returns a nil Decision only for a published CUSTOM Template
// that has not reached the process-local Catalog yet. A missing or malformed
// built-in Adapter remains a permanent capability failure so configuration
// errors cannot masquerade as retryable deployment work.
func (module *Module) planCapability(snapshot provider.CapabilitySnapshot) (*provider.CapabilityDecision, bool) {
	if !snapshot.Request.NativeRequestCompatibleWith(snapshot.Protocol) {
		decision := provider.UnsupportedCapability("native_request", "Native protocol fields require a matching Provider protocol")
		return &decision, false
	}
	planner, found := module.planners.ResolveCapabilityPlanner(snapshot)
	if !found || planner == nil {
		if snapshot.Protocol == "CUSTOM" && snapshot.TemplateRevision != "" {
			return nil, true
		}
		decision := provider.UnsupportedCapability(
			"provider.adapter",
			"The selected Provider Route has no registered capability planner",
		)
		return &decision, false
	}
	decision := planner.PlanSubmission(snapshot)
	if err := decision.Validate(); err != nil {
		invalid := provider.UnsupportedCapability(
			"provider.adapter",
			"The selected Provider Route returned an invalid capability decision",
		)
		return &invalid, false
	}
	if decision.Issue != nil {
		issue := *decision.Issue
		decision.Issue = &issue
	}
	return &decision, false
}

func cooldownEvidence(state providerhealth.State) CooldownEvidence {
	return CooldownEvidence{Signal: state.Signal, Until: state.CooldownUntil, LastSequence: state.LastSequence}
}

func earlierTime(current, candidate time.Time) time.Time {
	if current.IsZero() || candidate.Before(current) {
		return candidate
	}
	return current
}

func validatedSimulation(simulation Simulation) (Simulation, error) {
	if err := simulation.Validate(); err != nil {
		return Simulation{}, fmt.Errorf("Routing Module produced an invalid simulation: %w", err)
	}
	return simulation, nil
}
