package routing

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

const (
	DefaultChannelCandidateLimit = MaxCandidates
)

type ModuleConfig struct {
	ChannelCandidateLimit int
	MediaDefaults         func(context.Context) (channelpolicy.Media, error)
}

func DefaultModuleConfig() ModuleConfig {
	return ModuleConfig{
		ChannelCandidateLimit: DefaultChannelCandidateLimit,
	}
}

type ChannelCandidate struct {
	ProcessingPolicy  channelpolicy.Policy
	ImageRules        *media.ImageRuleSnapshot
	ResponseRules     provider.ResponseRules
	ModelCapabilities *intake.Capabilities
	Protocol          string
	ChannelID         string
	UpstreamModelID   string
	AdapterRevision   string
	TemplateRevision  string
	Priority          int
	Weight            int

	MaxChannelRemoteOperations int
}

func (candidate ChannelCandidate) Validate(request media.Request) error {
	if err := candidate.validateMetadata(); err != nil {
		return err
	}
	if err := candidate.CapabilitySnapshot(request).Validate(); err != nil {
		return err
	}
	return nil
}

func (candidate ChannelCandidate) validateMetadata() error {
	if err := candidate.ProcessingPolicy.Validate(); err != nil {
		return err
	}
	if !validProtocol(candidate.Protocol) {
		return fmt.Errorf("provider protocol %q is invalid", candidate.Protocol)
	}
	if !canonicalULID(candidate.ChannelID) {
		return fmt.Errorf("Channel ID must be a canonical ULID")
	}
	if strings.TrimSpace(candidate.UpstreamModelID) == "" || strings.TrimSpace(candidate.AdapterRevision) == "" {
		return fmt.Errorf("provider route model and adapter revision are required")
	}
	if candidate.Priority < 0 {
		return fmt.Errorf("Channel %q priority cannot be negative", candidate.ChannelID)
	}
	if candidate.Weight < 1 {
		return fmt.Errorf("Channel %q weight must be positive", candidate.ChannelID)
	}
	for name, value := range map[string]int{
		"Channel remote operation limit": candidate.MaxChannelRemoteOperations,
	} {
		if value < 0 {
			return fmt.Errorf("%s is invalid", name)
		}
	}
	return nil
}

func (candidate ChannelCandidate) CapabilitySnapshot(request media.Request) provider.CapabilitySnapshot {
	return provider.CapabilitySnapshot{
		Protocol:         candidate.Protocol,
		ChannelID:        candidate.ChannelID,
		UpstreamModelID:  candidate.UpstreamModelID,
		AdapterRevision:  candidate.AdapterRevision,
		TemplateRevision: candidate.TemplateRevision,
		Request:          request,
	}
}

type CredentialCandidate struct {
	ID string
}

func (candidate CredentialCandidate) Validate(channelID string) error {
	if !canonicalULID(channelID) {
		return fmt.Errorf("Channel ID must be a canonical ULID")
	}
	if !canonicalULID(candidate.ID) {
		return fmt.Errorf("Credential ID must be a canonical ULID")
	}
	return nil
}

// Snapshot is the immutable Channel and Credential choice frozen by one
// Attempt. It contains identities and limits, never secret material.
type Snapshot struct {
	ProcessingPolicy channelpolicy.Policy
	ImageRules       *media.ImageRuleSnapshot
	ResponseRules    provider.ResponseRules
	Protocol         string
	ChannelID        string
	CredentialID     string
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string

	MaxChannelRemoteOperations int
}

func (snapshot Snapshot) Validate() error {
	if err := snapshot.ProcessingPolicy.ValidateResolved(); err != nil {
		return err
	}
	if snapshot.ImageRules != nil {
		if snapshot.ImageRules.Version < 1 {
			return fmt.Errorf("invalid image rule revision")
		}
		if err := media.ValidateImageRules(snapshot.ImageRules.Rules); err != nil {
			return err
		}
		if snapshot.ImageRules.ImageRequest != nil {
			if err := media.ValidateImageRequest(*snapshot.ImageRules.ImageRequest); err != nil {
				return err
			}
		}
	}
	if !validProtocol(snapshot.Protocol) {
		return fmt.Errorf("provider protocol %q is invalid", snapshot.Protocol)
	}
	for name, value := range map[string]string{
		"Channel ID":    snapshot.ChannelID,
		"Credential ID": snapshot.CredentialID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if strings.TrimSpace(snapshot.UpstreamModelID) == "" || strings.TrimSpace(snapshot.AdapterRevision) == "" {
		return fmt.Errorf("provider route model and adapter revision are required")
	}
	for name, value := range map[string]int{
		"Channel remote operation limit": snapshot.MaxChannelRemoteOperations,
	} {
		if value < 0 {
			return fmt.Errorf("%s is invalid", name)
		}
	}
	return nil
}

type ChannelCandidateQuery struct {
	TargetChannelID string
	TenantID        string
	ModelRevisionID string
	Limit           int
}

type CredentialCandidateQuery struct {
	TenantID  string
	ChannelID string
	Limit     int
}

// CandidateRepository is a metadata-only seam. Implementations must not load
// or decrypt Credential secrets. Credential reads return the Channel's
// current single Key; the read limit remains in the interface for compatibility
// with older repositories.
type CandidateRepository interface {
	ListChannelCandidates(context.Context, ChannelCandidateQuery) ([]ChannelCandidate, error)
	ListCredentialCandidates(context.Context, CredentialCandidateQuery) ([]CredentialCandidate, error)
}

type SimulationRequest struct {
	Capacity *CapacitySnapshot
	// AvoidChannelID is a retry preference, not an exclusion; it remains a fallback.
	AvoidChannelID     string
	PreferredChannelID string
	// DownstreamProtocol identifies the caller-facing contract for policies
	// that alter response representation. Empty is used by the operator's
	// protocol-neutral route preview.
	DownstreamProtocol string
	FallbackDelivery   intake.Delivery
	TenantID           string
	ModelRevisionID    string
	SelectionSeed      string
	Request            media.Request
}

func (request SimulationRequest) Validate() error {
	if request.AvoidChannelID != "" && !canonicalULID(request.AvoidChannelID) {
		return fmt.Errorf("avoided Channel ID must be a canonical ULID")
	}
	if request.PreferredChannelID != "" && !canonicalULID(request.PreferredChannelID) {
		return fmt.Errorf("preferred Channel ID must be a canonical ULID")
	}
	if request.FallbackDelivery != "" && !request.FallbackDelivery.Valid() {
		return fmt.Errorf("fallback delivery is invalid")
	}
	if !canonicalULID(request.TenantID) {
		return fmt.Errorf("Tenant ID must be a canonical ULID")
	}
	if !canonicalULID(request.ModelRevisionID) {
		return fmt.Errorf("Model Revision ID must be a canonical ULID")
	}
	if strings.TrimSpace(request.SelectionSeed) == "" || request.SelectionSeed != strings.TrimSpace(request.SelectionSeed) {
		return fmt.Errorf("routing selection seed must be non-empty and trimmed")
	}
	// Routing and capability planning happen before Intake persists a Job and
	// assigns its durable Request ID.  The ID is execution evidence, not an
	// input to the pure selection policy, so validate only the payload here.
	if err := request.Request.ValidatePayload(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	return nil
}

type SimulationOutcome string

const (
	SimulationSelected    SimulationOutcome = "SELECTED"
	SimulationRejected    SimulationOutcome = "REJECTED"
	SimulationUnavailable SimulationOutcome = "UNAVAILABLE"
)

type EvaluationOutcome string

const (
	EvaluationSelected              EvaluationOutcome = "SELECTED"
	EvaluationCapabilityUnsupported EvaluationOutcome = "CAPABILITY_UNSUPPORTED"
	// EvaluationProviderTemplateUnavailable means PostgreSQL selected a
	// published CUSTOM Template Route that this process has not loaded yet. It
	// is a temporary deployment state, not a Capability Decision about the
	// caller's request.
	EvaluationProviderTemplateUnavailable EvaluationOutcome = "PROVIDER_TEMPLATE_UNAVAILABLE"
	EvaluationCredentialUnavailable       EvaluationOutcome = "CREDENTIAL_UNAVAILABLE"
	EvaluationCapacityExhausted           EvaluationOutcome = "CAPACITY_EXHAUSTED"
	EvaluationChannelCooldown             EvaluationOutcome = "CHANNEL_COOLDOWN"
	EvaluationCredentialCooldown          EvaluationOutcome = "CREDENTIAL_COOLDOWN"
)

type CooldownEvidence struct {
	Signal       providerhealth.Signal
	Until        time.Time
	LastSequence int64
}

func (evidence CooldownEvidence) Validate(capturedAt time.Time) error {
	if !evidence.Signal.Valid() || evidence.Signal == providerhealth.SignalRecovered ||
		evidence.LastSequence < 1 || evidence.Until.IsZero() || !evidence.Until.After(capturedAt) {
		return fmt.Errorf("routing Cooldown evidence is invalid")
	}
	return nil
}

type CredentialCooldown struct {
	Candidate CredentialCandidate
	Cooldown  CooldownEvidence
}

type ChannelEvaluation struct {
	Candidate            ChannelCandidate
	Capability           *provider.CapabilityDecision
	Outcome              EvaluationOutcome
	CredentialCandidates []CredentialCandidate
	ChannelCooldown      *CooldownEvidence
	CredentialCooldowns  []CredentialCooldown
}

type Exclusion struct {
	Candidate ChannelCandidate
	Issue     provider.CapabilityIssue
}

type Simulation struct {
	PolicyRevision             string
	SelectionSeed              string
	Outcome                    SimulationOutcome
	Route                      *Snapshot
	RejectionIssue             *provider.CapabilityIssue
	Evaluations                []ChannelEvaluation
	Exclusions                 []Exclusion
	ChannelCandidatesTruncated bool
	UnavailableReason          string
	HealthApplied              bool
	HealthGeneration           string
	HealthCapturedAt           time.Time
	RetryAt                    time.Time
}

func (simulation Simulation) Validate() error {
	if simulation.PolicyRevision != PolicyRevision {
		return fmt.Errorf("routing policy revision %q is invalid", simulation.PolicyRevision)
	}
	if strings.TrimSpace(simulation.SelectionSeed) == "" || simulation.SelectionSeed != strings.TrimSpace(simulation.SelectionSeed) {
		return fmt.Errorf("routing selection seed must be non-empty and trimmed")
	}
	if simulation.HealthApplied {
		if strings.TrimSpace(simulation.HealthGeneration) == "" ||
			simulation.HealthGeneration != strings.TrimSpace(simulation.HealthGeneration) ||
			simulation.HealthCapturedAt.IsZero() {
			return fmt.Errorf("health-aware routing simulation requires Snapshot identity")
		}
	} else if simulation.HealthGeneration != "" || !simulation.HealthCapturedAt.IsZero() || !simulation.RetryAt.IsZero() {
		return fmt.Errorf("static routing simulation cannot carry Provider Health evidence")
	}

	seenChannels := make(map[string]struct{}, len(simulation.Evaluations))
	expectedExclusions := make([]Exclusion, 0, len(simulation.Exclusions))
	selectedEvaluations := 0
	providerTemplateUnavailable := false
	routeEvidence := make([]Snapshot, 0, 1)
	routeIssues := make([]provider.CapabilityIssue, 0, 1)
	var earliestCooldown time.Time
	for index, evaluation := range simulation.Evaluations {
		if err := evaluation.Candidate.validateMetadata(); err != nil {
			return fmt.Errorf("Channel evaluation %d: %w", index, err)
		}
		if err := evaluation.Candidate.ProcessingPolicy.ValidateResolved(); err != nil {
			return fmt.Errorf("Channel evaluation %d has an unresolved media policy: %w", index, err)
		}
		channelID := evaluation.Candidate.ChannelID
		if _, duplicate := seenChannels[channelID]; duplicate {
			return fmt.Errorf("Channel evaluation %d duplicates Channel %q", index, channelID)
		}
		seenChannels[channelID] = struct{}{}
		if evaluation.Capability != nil {
			if err := evaluation.Capability.Validate(); err != nil {
				return fmt.Errorf("Channel evaluation %d capability: %w", index, err)
			}
		}

		totalCredentials := len(evaluation.CredentialCandidates) + len(evaluation.CredentialCooldowns)
		if totalCredentials > 1 {
			return fmt.Errorf("Channel evaluation %d contains more than one Credential; a Channel has one current Key", index)
		}
		if evaluation.ChannelCooldown != nil {
			if !simulation.HealthApplied {
				return fmt.Errorf("Channel evaluation %d has Cooldown evidence without Provider Health", index)
			}
			if err := evaluation.ChannelCooldown.Validate(simulation.HealthCapturedAt); err != nil {
				return fmt.Errorf("Channel evaluation %d Cooldown: %w", index, err)
			}
			earliestCooldown = earlierTime(earliestCooldown, evaluation.ChannelCooldown.Until)
		}
		seenCredentials := make(map[string]struct{}, totalCredentials)
		for credentialIndex, credential := range evaluation.CredentialCandidates {
			if err := credential.Validate(channelID); err != nil {
				return fmt.Errorf("Channel evaluation %d Credential %d: %w", index, credentialIndex, err)
			}
			if _, duplicate := seenCredentials[credential.ID]; duplicate {
				return fmt.Errorf("Channel evaluation %d duplicates Credential %q", index, credential.ID)
			}
			seenCredentials[credential.ID] = struct{}{}
		}
		for credentialIndex, cooling := range evaluation.CredentialCooldowns {
			if !simulation.HealthApplied {
				return fmt.Errorf("Channel evaluation %d has Credential Cooldown evidence without Provider Health", index)
			}
			if err := cooling.Candidate.Validate(channelID); err != nil {
				return fmt.Errorf("Channel evaluation %d cooling Credential %d: %w", index, credentialIndex, err)
			}
			if err := cooling.Cooldown.Validate(simulation.HealthCapturedAt); err != nil {
				return fmt.Errorf("Channel evaluation %d cooling Credential %d: %w", index, credentialIndex, err)
			}
			if _, duplicate := seenCredentials[cooling.Candidate.ID]; duplicate {
				return fmt.Errorf("Channel evaluation %d duplicates Credential %q", index, cooling.Candidate.ID)
			}
			seenCredentials[cooling.Candidate.ID] = struct{}{}
			earliestCooldown = earlierTime(earliestCooldown, cooling.Cooldown.Until)
		}

		switch evaluation.Outcome {
		case EvaluationSelected:
			if evaluation.Capability == nil || !evaluation.Capability.IsLossless() || len(evaluation.CredentialCandidates) == 0 || evaluation.ChannelCooldown != nil {
				return fmt.Errorf("selected Channel evaluation %d has inconsistent capability or Credential evidence", index)
			}
			if index != len(simulation.Evaluations)-1 {
				return fmt.Errorf("selected Channel evaluation %d must be the final evaluation", index)
			}
			selectedEvaluations++
		case EvaluationCapabilityUnsupported:
			if evaluation.Capability == nil || evaluation.Capability.Disposition != provider.CapabilityUnsupported || evaluation.Capability.Issue == nil ||
				evaluation.ChannelCooldown != nil || len(evaluation.CredentialCooldowns) != 0 {
				return fmt.Errorf("unsupported Channel evaluation %d has inconsistent capability evidence", index)
			}
			expectedExclusions = append(expectedExclusions, Exclusion{
				Candidate: evaluation.Candidate,
				Issue:     *evaluation.Capability.Issue,
			})
		case EvaluationProviderTemplateUnavailable:
			if evaluation.Capability != nil || totalCredentials != 0 ||
				evaluation.ChannelCooldown != nil || len(evaluation.CredentialCooldowns) != 0 {
				return fmt.Errorf("Provider Template unavailable Channel evaluation %d has inconsistent evidence", index)
			}
			providerTemplateUnavailable = true
		case EvaluationCapacityExhausted:
			if evaluation.Capability == nil || !evaluation.Capability.IsLossless() || totalCredentials != 0 || evaluation.ChannelCooldown != nil {
				return fmt.Errorf("capacity-exhausted Channel evaluation %d has inconsistent evidence", index)
			}
		case EvaluationCredentialUnavailable:
			if evaluation.Capability == nil || !evaluation.Capability.IsLossless() || totalCredentials != 0 || evaluation.ChannelCooldown != nil {
				return fmt.Errorf("Credential-unavailable Channel evaluation %d has inconsistent evidence", index)
			}
		case EvaluationChannelCooldown:
			if evaluation.Capability == nil || !evaluation.Capability.IsLossless() || totalCredentials != 0 || evaluation.ChannelCooldown == nil {
				return fmt.Errorf("cooling Channel evaluation %d has inconsistent evidence", index)
			}
		case EvaluationCredentialCooldown:
			if evaluation.Capability == nil || !evaluation.Capability.IsLossless() || len(evaluation.CredentialCandidates) != 0 ||
				len(evaluation.CredentialCooldowns) == 0 || evaluation.ChannelCooldown != nil {
				return fmt.Errorf("Credential-cooling Channel evaluation %d has inconsistent evidence", index)
			}
		default:
			return fmt.Errorf("Channel evaluation %d outcome %q is invalid", index, evaluation.Outcome)
		}

		if len(evaluation.CredentialCandidates) > 0 {
			routeEvidence = append(routeEvidence, evaluation.Candidate.freeze(evaluation.CredentialCandidates[0]))
			if evaluation.Capability != nil && evaluation.Capability.Issue != nil {
				routeIssues = append(routeIssues, *evaluation.Capability.Issue)
			} else {
				routeIssues = append(routeIssues, provider.CapabilityIssue{})
			}
		}
	}

	if len(simulation.Exclusions) != len(expectedExclusions) {
		return fmt.Errorf("routing exclusions do not match unsupported Channel evaluations")
	}
	for index, exclusion := range simulation.Exclusions {
		if err := exclusion.Issue.Validate(); err != nil {
			return fmt.Errorf("routing exclusion %d: %w", index, err)
		}
		if !reflect.DeepEqual(exclusion, expectedExclusions[index]) {
			return fmt.Errorf("routing exclusion %d does not match its Channel evaluation", index)
		}
	}
	switch simulation.Outcome {
	case SimulationSelected:
		if simulation.Route == nil || simulation.RejectionIssue != nil || simulation.UnavailableReason != "" ||
			!simulation.RetryAt.IsZero() || selectedEvaluations != 1 || len(routeEvidence) != 1 || !reflect.DeepEqual(*simulation.Route, routeEvidence[0]) {
			return fmt.Errorf("selected routing simulation has inconsistent evidence")
		}
	case SimulationRejected:
		if simulation.Route == nil || simulation.RejectionIssue == nil || simulation.UnavailableReason != "" ||
			!simulation.RetryAt.IsZero() ||
			selectedEvaluations != 0 || providerTemplateUnavailable || len(routeEvidence) != 1 || !reflect.DeepEqual(*simulation.Route, routeEvidence[0]) ||
			len(routeIssues) != 1 || *simulation.RejectionIssue != routeIssues[0] {
			return fmt.Errorf("rejected routing simulation has inconsistent evidence")
		}
		if err := simulation.RejectionIssue.Validate(); err != nil {
			return fmt.Errorf("routing rejection: %w", err)
		}
	case SimulationUnavailable:
		if simulation.Route != nil || simulation.RejectionIssue != nil ||
			strings.TrimSpace(simulation.UnavailableReason) == "" ||
			simulation.UnavailableReason != strings.TrimSpace(simulation.UnavailableReason) ||
			selectedEvaluations != 0 || len(routeEvidence) != 0 {
			return fmt.Errorf("unavailable routing simulation has inconsistent evidence")
		}
		if !simulation.RetryAt.IsZero() && (!simulation.HealthApplied || earliestCooldown.IsZero() ||
			!simulation.RetryAt.Equal(earliestCooldown) || !simulation.RetryAt.After(simulation.HealthCapturedAt)) {
			return fmt.Errorf("unavailable routing simulation has invalid Cooldown retry evidence")
		}
	default:
		return fmt.Errorf("routing simulation outcome %q is invalid", simulation.Outcome)
	}
	if simulation.Route != nil {
		if err := simulation.Route.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (candidate ChannelCandidate) freeze(credential CredentialCandidate) Snapshot {
	return Snapshot{
		ProcessingPolicy: candidate.ProcessingPolicy.Clone(),
		ImageRules:       candidate.ImageRules,
		ResponseRules:    candidate.ResponseRules,
		Protocol:         candidate.Protocol,
		ChannelID:        candidate.ChannelID,
		CredentialID:     credential.ID,
		UpstreamModelID:  candidate.UpstreamModelID,
		AdapterRevision:  candidate.AdapterRevision,
		TemplateRevision: candidate.TemplateRevision,

		MaxChannelRemoteOperations: candidate.MaxChannelRemoteOperations,
	}
}

func canonicalULID(value string) bool {
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}

func validProtocol(protocol string) bool {
	switch protocol {
	case "FAKE", "OPENAI", "MEDIA2API", "GEMINI", "CUSTOM":
		return true
	default:
		return false
	}
}
