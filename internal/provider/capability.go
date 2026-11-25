package provider

import (
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
)

const UnsupportedProviderCapabilityCode = "unsupported_provider_capability"

type CapabilityDisposition string

const (
	CapabilityLossless    CapabilityDisposition = "LOSSLESS"
	CapabilityUnsupported CapabilityDisposition = "UNSUPPORTED"
)

// CapabilityIssue is a client-safe explanation of one Canonical Request field
// that the frozen Provider Route cannot encode without loss. It is a local
// planning decision, not evidence from a provider exchange.
type CapabilityIssue struct {
	Code    string
	Param   string
	Message string
}

func (issue CapabilityIssue) Validate() error {
	if issue.Code != UnsupportedProviderCapabilityCode {
		return fmt.Errorf("capability issue code must be %q", UnsupportedProviderCapabilityCode)
	}
	if strings.TrimSpace(issue.Param) == "" {
		return fmt.Errorf("capability issue parameter is required")
	}
	if strings.TrimSpace(issue.Message) == "" {
		return fmt.Errorf("capability issue message is required")
	}
	return nil
}

// CapabilityDecision is the bounded, side-effect-free result of planning one
// Canonical Request for one frozen Provider Adapter. V1 is strict: an Adapter
// either proves a lossless mapping or identifies the first unsupported field.
// Explicit configured fallbacks can be added later without weakening this
// default.
type CapabilityDecision struct {
	Disposition CapabilityDisposition
	Issue       *CapabilityIssue
}

func LosslessCapability() CapabilityDecision {
	return CapabilityDecision{Disposition: CapabilityLossless}
}

func UnsupportedCapability(param, message string) CapabilityDecision {
	return CapabilityDecision{
		Disposition: CapabilityUnsupported,
		Issue: &CapabilityIssue{
			Code:    UnsupportedProviderCapabilityCode,
			Param:   param,
			Message: message,
		},
	}
}

func (decision CapabilityDecision) Validate() error {
	switch decision.Disposition {
	case CapabilityLossless:
		if decision.Issue != nil {
			return fmt.Errorf("lossless capability decision cannot contain an issue")
		}
	case CapabilityUnsupported:
		if decision.Issue == nil {
			return fmt.Errorf("unsupported capability decision requires an issue")
		}
		if err := decision.Issue.Validate(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("invalid capability disposition %q", decision.Disposition)
	}
	return nil
}

func (decision CapabilityDecision) IsLossless() bool {
	return decision.Disposition == CapabilityLossless
}

// CapabilitySnapshot is the credential-free input to Provider capability
// planning. It deliberately excludes Attempt identity, idempotency material,
// and Credential identity so Routing can reject an incompatible Channel before
// resolving any Credential candidate.
type CapabilitySnapshot struct {
	Protocol         string
	ChannelID        string
	UpstreamModelID  string
	AdapterRevision  string
	TemplateRevision string
	Request          media.Request
}

func (snapshot CapabilitySnapshot) Validate() error {
	protocol := strings.ToUpper(strings.TrimSpace(snapshot.Protocol))
	if !validCapabilityProtocol(protocol) {
		return fmt.Errorf("provider protocol %q is invalid", snapshot.Protocol)
	}
	if strings.TrimSpace(snapshot.ChannelID) == "" || strings.TrimSpace(snapshot.UpstreamModelID) == "" ||
		strings.TrimSpace(snapshot.AdapterRevision) == "" {
		return fmt.Errorf("provider Channel, upstream model, and Adapter revision are required")
	}
	// Capability planning is intentionally credential-free and may run before
	// Intake assigns a durable Request ID.  Validate the client-controlled
	// payload only; execution snapshots use the stricter persisted-request
	// validation at their own boundary.
	if err := snapshot.Request.ValidatePayload(); err != nil {
		return fmt.Errorf("canonical request: %w", err)
	}
	return nil
}

// CapabilityPlanner is the pure planning seam used before a Route Snapshot is
// frozen. Implementations must only inspect the immutable Capability Snapshot;
// they must not resolve credentials, read Artifacts, acquire permits, perform
// durable writes, or contact a Provider.
type CapabilityPlanner interface {
	PlanSubmission(CapabilitySnapshot) CapabilityDecision
}

// CapabilityPlannerFunc adapts a pure function to CapabilityPlanner.
type CapabilityPlannerFunc func(CapabilitySnapshot) CapabilityDecision

func (planner CapabilityPlannerFunc) PlanSubmission(snapshot CapabilitySnapshot) CapabilityDecision {
	if planner == nil {
		return UnsupportedCapability("provider.adapter", "No capability planner is configured for the selected Provider Route")
	}
	return planner(snapshot)
}

// CapabilityPlannerResolver selects a pure planner without touching
// credential material. A false result means that the route has no known
// capability contract and must fail closed.
type CapabilityPlannerResolver interface {
	ResolveCapabilityPlanner(CapabilitySnapshot) (CapabilityPlanner, bool)
}

// CapabilityPlannerResolverFunc adapts a planner lookup function to the
// resolver seam.
type CapabilityPlannerResolverFunc func(CapabilitySnapshot) (CapabilityPlanner, bool)

func (resolver CapabilityPlannerResolverFunc) ResolveCapabilityPlanner(snapshot CapabilitySnapshot) (CapabilityPlanner, bool) {
	if resolver == nil {
		return nil, false
	}
	return resolver(snapshot)
}

// CapabilityPlannerRegistration binds one immutable planner to one exact
// Provider Protocol Adapter and Protocol Template revision. An empty template
// revision is an exact identity for a built-in code Adapter, not a wildcard.
type CapabilityPlannerRegistration struct {
	Protocol         string
	AdapterRevision  string
	TemplateRevision string
	Planner          CapabilityPlanner
}

type capabilityPlannerKey struct {
	protocol         string
	adapterRevision  string
	templateRevision string
}

// CapabilityPlannerRegistry is an immutable, deterministic exact-revision
// index. It is safe for concurrent reads after construction. It deliberately
// has no protocol or adapter fallback: a frozen revision that is not deployed
// must fail closed instead of borrowing another revision's behavior.
type CapabilityPlannerRegistry struct {
	entries map[capabilityPlannerKey]CapabilityPlanner
}

// NewCapabilityPlannerRegistry validates and copies registrations into an
// immutable lookup table. Duplicate keys are rejected so a deployment cannot
// depend on registration order.
func NewCapabilityPlannerRegistry(registrations ...CapabilityPlannerRegistration) (*CapabilityPlannerRegistry, error) {
	entries := make(map[capabilityPlannerKey]CapabilityPlanner, len(registrations))
	for index, registration := range registrations {
		protocol := strings.ToUpper(strings.TrimSpace(registration.Protocol))
		if !validCapabilityProtocol(protocol) {
			return nil, fmt.Errorf("capability planner registration %d has invalid protocol %q", index, registration.Protocol)
		}
		adapterRevision := strings.TrimSpace(registration.AdapterRevision)
		templateRevision := strings.TrimSpace(registration.TemplateRevision)
		if adapterRevision == "" {
			return nil, fmt.Errorf("capability planner registration %d has no adapter revision", index)
		}
		if registration.Planner == nil {
			return nil, fmt.Errorf("capability planner registration %d has no planner", index)
		}
		key := capabilityPlannerKey{
			protocol:         protocol,
			adapterRevision:  adapterRevision,
			templateRevision: templateRevision,
		}
		if _, exists := entries[key]; exists {
			return nil, fmt.Errorf("duplicate capability planner registration for %s/%s/%s", protocol, adapterRevision, templateRevision)
		}
		entries[key] = registration.Planner
	}
	return &CapabilityPlannerRegistry{entries: entries}, nil
}

// ResolveCapabilityPlanner performs a read-only exact-revision lookup. Invalid,
// incomplete, or unknown snapshots simply have no planner; callers must treat
// that as an unsupported route rather than guessing a mapping.
func (registry *CapabilityPlannerRegistry) ResolveCapabilityPlanner(snapshot CapabilitySnapshot) (CapabilityPlanner, bool) {
	if registry == nil || registry.entries == nil {
		return nil, false
	}
	protocol := strings.ToUpper(strings.TrimSpace(snapshot.Protocol))
	if !validCapabilityProtocol(protocol) || strings.TrimSpace(snapshot.AdapterRevision) == "" {
		return nil, false
	}
	key := capabilityPlannerKey{
		protocol:         protocol,
		adapterRevision:  strings.TrimSpace(snapshot.AdapterRevision),
		templateRevision: strings.TrimSpace(snapshot.TemplateRevision),
	}
	planner, ok := registry.entries[key]
	return planner, ok
}

func validCapabilityProtocol(protocol string) bool {
	switch protocol {
	case "FAKE", "OPENAI", "MEDIA2API", "GEMINI", "CUSTOM":
		return true
	default:
		return false
	}
}
