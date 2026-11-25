package provider

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestCapabilityPlannerRegistryResolvesOnlyExactRevision(t *testing.T) {
	adapterPlanner := CapabilityPlannerFunc(func(CapabilitySnapshot) CapabilityDecision {
		return UnsupportedCapability("adapter", "adapter")
	})
	exactPlanner := CapabilityPlannerFunc(func(CapabilitySnapshot) CapabilityDecision {
		return LosslessCapability()
	})
	registry, err := NewCapabilityPlannerRegistry(
		CapabilityPlannerRegistration{Protocol: "OPENAI", AdapterRevision: "images/v1", Planner: adapterPlanner},
		CapabilityPlannerRegistration{Protocol: "OPENAI", AdapterRevision: "images/v1", TemplateRevision: "template/v2", Planner: exactPlanner},
	)
	if err != nil {
		t.Fatalf("NewCapabilityPlannerRegistry() error = %v", err)
	}

	tests := []struct {
		name     string
		snapshot CapabilitySnapshot
		want     CapabilityDecision
	}{
		{
			name:     "exact",
			snapshot: plannerSnapshot("OPENAI", "images/v1", "template/v2"),
			want:     LosslessCapability(),
		},
		{
			name:     "built-in empty template revision",
			snapshot: plannerSnapshot("OPENAI", "images/v1", ""),
			want:     UnsupportedCapability("adapter", "adapter"),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			planner, ok := registry.ResolveCapabilityPlanner(test.snapshot)
			if !ok || planner == nil {
				t.Fatal("ResolveCapabilityPlanner() did not find a planner")
			}
			got := planner.PlanSubmission(test.snapshot)
			if got.Disposition != test.want.Disposition || (got.Issue == nil) != (test.want.Issue == nil) {
				t.Fatalf("decision = %+v, want %+v", got, test.want)
			}
			if got.Issue != nil && (got.Issue.Param != test.want.Issue.Param || got.Issue.Message != test.want.Issue.Message) {
				t.Fatalf("issue = %+v, want %+v", got.Issue, test.want.Issue)
			}
		})
	}
	for _, snapshot := range []CapabilitySnapshot{
		plannerSnapshot("OPENAI", "images/v1", "other-template"),
		plannerSnapshot("OPENAI", "other-adapter", "template/v2"),
		plannerSnapshot("GEMINI", "images/v1", ""),
	} {
		if planner, ok := registry.ResolveCapabilityPlanner(snapshot); ok || planner != nil {
			t.Fatalf("unknown revision resolved planner = %v, %t for %+v", planner, ok, snapshot)
		}
	}
}

func TestCapabilityPlannerRegistryRejectsAmbiguousRegistrations(t *testing.T) {
	planner := CapabilityPlannerFunc(func(CapabilitySnapshot) CapabilityDecision { return LosslessCapability() })
	tests := []struct {
		name string
		rows []CapabilityPlannerRegistration
	}{
		{
			name: "duplicate",
			rows: []CapabilityPlannerRegistration{
				{Protocol: "GEMINI", AdapterRevision: "content/v1", Planner: planner},
				{Protocol: "gemini", AdapterRevision: "content/v1", Planner: planner},
			},
		},
		{
			name: "missing adapter revision",
			rows: []CapabilityPlannerRegistration{{Protocol: "CUSTOM", TemplateRevision: "v1", Planner: planner}},
		},
		{
			name: "nil planner",
			rows: []CapabilityPlannerRegistration{{Protocol: "FAKE", AdapterRevision: "fake/v1"}},
		},
		{
			name: "invalid protocol",
			rows: []CapabilityPlannerRegistration{{Protocol: "HTTP", AdapterRevision: "http/v1", Planner: planner}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewCapabilityPlannerRegistry(test.rows...); err == nil {
				t.Fatal("NewCapabilityPlannerRegistry() accepted invalid registrations")
			}
		})
	}
}

func TestCapabilityPlannerRegistryDoesNotResolveIncompleteSnapshot(t *testing.T) {
	registry, err := NewCapabilityPlannerRegistry(CapabilityPlannerRegistration{
		Protocol:        "OPENAI",
		AdapterRevision: "images/v1",
		Planner:         CapabilityPlannerFunc(func(CapabilitySnapshot) CapabilityDecision { return LosslessCapability() }),
	})
	if err != nil {
		t.Fatalf("NewCapabilityPlannerRegistry() error = %v", err)
	}
	if planner, ok := registry.ResolveCapabilityPlanner(CapabilitySnapshot{Protocol: "OPENAI"}); ok || planner != nil {
		t.Fatalf("incomplete snapshot resolved planner = %v, %t", planner, ok)
	}
}

func TestCapabilityDecisionValidationFailsClosed(t *testing.T) {
	issue := CapabilityIssue{Code: UnsupportedProviderCapabilityCode, Param: "mask", Message: "mask is not supported"}
	tests := []struct {
		name     string
		decision CapabilityDecision
	}{
		{
			name:     "lossless with issue",
			decision: CapabilityDecision{Disposition: CapabilityLossless, Issue: &issue},
		},
		{
			name:     "unsupported without issue",
			decision: CapabilityDecision{Disposition: CapabilityUnsupported},
		},
		{
			name:     "unsupported with malformed issue",
			decision: CapabilityDecision{Disposition: CapabilityUnsupported, Issue: &CapabilityIssue{Param: "mask", Message: "missing code"}},
		},
		{
			name:     "unknown disposition",
			decision: CapabilityDecision{Disposition: CapabilityDisposition("MAYBE")},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.decision.Validate(); err == nil {
				t.Fatalf("CapabilityDecision.Validate() accepted %+v", test.decision)
			}
		})
	}
}

func TestCapabilityPlannerFuncNilFailsClosed(t *testing.T) {
	var planner CapabilityPlannerFunc
	decision := planner.PlanSubmission(plannerSnapshot("OPENAI", "images/v1", ""))
	if err := decision.Validate(); err != nil {
		t.Fatalf("nil planner decision is invalid: %v", err)
	}
	if decision.IsLossless() || decision.Issue == nil || decision.Issue.Param != "provider.adapter" {
		t.Fatalf("nil planner decision = %+v, want a provider.adapter rejection", decision)
	}
}

func TestCapabilitySnapshotValidationAcceptsPayloadBeforeDurableRequestID(t *testing.T) {
	t.Parallel()

	snapshot := plannerSnapshot("OPENAI", "images/v1", "")
	snapshot.Request.RequestID = ""
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("CapabilitySnapshot.Validate() error = %v", err)
	}
}

func plannerSnapshot(protocol, adapter, template string) CapabilitySnapshot {
	return CapabilitySnapshot{
		Protocol:         protocol,
		ChannelID:        "01J6FH8K9M7N2Q4R6S8T0V1W30",
		UpstreamModelID:  "image-model",
		AdapterRevision:  adapter,
		TemplateRevision: template,
		Request: media.Request{
			RequestID:     "01J6FH8K9M7N2Q4R6S8T0V1W34",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "public-image",
			Prompt:        "test",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}
