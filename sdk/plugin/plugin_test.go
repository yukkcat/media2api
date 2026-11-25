package plugin

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/sdk/media"
)

func validManifest(id string, kind PluginKind) Manifest {
	return Manifest{
		Key:           PluginKey{Kind: kind, ID: id, Version: "1.0.0"},
		APIVersion:    APIVersionV1,
		SchemaVersion: SchemaVersionV1,
		Name:          id,
		Lifecycle:     LifecyclePublished,
	}
}

func TestManifestAndCatalogSnapshot(t *testing.T) {
	client := validManifest("openai-images", PluginKindClient)
	provider := validManifest("gemini-images", PluginKindProvider)
	if err := client.Validate(); err != nil {
		t.Fatalf("valid client manifest rejected: %v", err)
	}
	if err := provider.Validate(); err != nil {
		t.Fatalf("valid provider manifest rejected: %v", err)
	}
	for _, invalid := range []Manifest{
		{Key: PluginKey{Kind: PluginKindClient, ID: "id", Version: "latest"}, APIVersion: APIVersionV1, SchemaVersion: SchemaVersionV1, Name: "x", Lifecycle: LifecyclePublished},
		{Key: PluginKey{Kind: PluginKind("unknown"), ID: "id", Version: "1.0.0"}, APIVersion: APIVersionV1, SchemaVersion: SchemaVersionV1, Name: "x", Lifecycle: LifecyclePublished},
		{Key: PluginKey{Kind: PluginKindClient, ID: "id", Version: "1.0.0"}, APIVersion: "v2", SchemaVersion: SchemaVersionV1, Name: "x", Lifecycle: LifecyclePublished},
		{Key: PluginKey{Kind: PluginKindClient, ID: "id", Version: "1.0.0"}, APIVersion: APIVersionV1, SchemaVersion: SchemaVersionV1, Name: "x", Lifecycle: Lifecycle("latest")},
	} {
		if err := invalid.Validate(); err == nil {
			t.Fatal("invalid manifest was accepted")
		}
	}

	snapshot, err := NewCatalogSnapshot([]Manifest{client, provider})
	if err != nil {
		t.Fatalf("catalog rejected: %v", err)
	}
	manifests := snapshot.Manifests()
	manifests[0].Name = "mutated"
	manifests[0].Capabilities = append(manifests[0].Capabilities, "caller.mutated")
	got, ok := snapshot.Lookup(client.Key)
	if !ok || got.Name != client.Name {
		t.Fatalf("catalog snapshot was mutable: %+v", got)
	}
	if got.HasCapability("caller.mutated") {
		t.Fatal("catalog snapshot shared capability storage")
	}
	if snapshot.APIVersion() != APIVersionV1 || snapshot.SchemaVersion() != SchemaVersionV1 {
		t.Fatalf("snapshot versions = %q/%q", snapshot.APIVersion(), snapshot.SchemaVersion())
	}
	if _, err := NewCatalogSnapshot([]Manifest{client, client}); err == nil {
		t.Fatal("duplicate plugin identity was accepted")
	}
}

func TestPluginVersionMustBeExact(t *testing.T) {
	for _, version := range []string{"latest", "^1.0.0", "~1.0", ">=1.0", "1.0.*"} {
		key := PluginKey{Kind: PluginKindClient, ID: "images", Version: version}
		if err := key.Validate(); err == nil {
			t.Fatalf("version %q was accepted", version)
		}
	}
}

func TestPluginKeyStringIsUnambiguous(t *testing.T) {
	first := PluginKey{Kind: PluginKindClient, ID: "a", Version: "b@c"}
	second := PluginKey{Kind: PluginKindClient, ID: "a@b", Version: "c"}
	if first.String() == second.String() {
		t.Fatalf("plugin key strings collide: %q", first.String())
	}
}

func TestProviderOutcomeSafety(t *testing.T) {
	completed := &media.Result{Artifacts: []media.Artifact{{ArtifactID: "art_1", MediaType: "image/png"}}}
	remote := &RemoteOperation{ID: "remote_1", ProviderRequestID: "provider_1"}
	if err := (Submission{Disposition: SubmissionCompleted, Result: completed}).Validate(); err != nil {
		t.Fatalf("completed submission rejected: %v", err)
	}
	if err := (Submission{Disposition: SubmissionAccepted, Remote: remote}).Validate(); err != nil {
		t.Fatalf("accepted submission rejected: %v", err)
	}
	if err := (Submission{Disposition: SubmissionAmbiguous, Failure: &Failure{
		Class: FailureTransport, Code: "timeout", Retry: RetryReconcile,
		Liability: LiabilityPossible, Stage: ExchangeRequestWriteStarted,
	}}).Validate(); err != nil {
		t.Fatalf("ambiguous submission rejected: %v", err)
	}
	if err := (Submission{Disposition: SubmissionAmbiguous, Failure: &Failure{
		Class: FailureTransport, Code: "timeout", Retry: RetrySameAttempt,
		Liability: LiabilityPossible, Stage: ExchangeRequestWriteStarted,
	}}).Validate(); err == nil {
		t.Fatal("ambiguous submission authorized a direct retry")
	}
	if err := (PollResult{Disposition: PollPending, RetryAfter: time.Second}).Validate(); err != nil {
		t.Fatalf("pending poll rejected: %v", err)
	}
	if err := (PollResult{Disposition: PollFailed, Failure: &Failure{
		Class: FailureProvider, Code: "failed", Retry: RetryNone,
		Liability: LiabilityConfirmed, Stage: ExchangeResponseCompleted,
	}}).Validate(); err != nil {
		t.Fatalf("failed poll rejected: %v", err)
	}
	if err := (PollResult{Disposition: PollAmbiguous, Failure: &Failure{
		Class: FailureTransport, Code: "timeout", Retry: RetryReconcile,
		Liability: LiabilityPossible, Stage: ExchangeResponseStarted,
	}}).Validate(); err != nil {
		t.Fatalf("ambiguous poll rejected: %v", err)
	}
	if err := (Cancellation{Disposition: CancellationConfirmed}).Validate(); err != nil {
		t.Fatalf("confirmed cancellation rejected: %v", err)
	}
	if err := (Cancellation{Disposition: CancellationAmbiguous, Failure: &Failure{
		Class: FailureTransport, Code: "timeout", Retry: RetryReconcile,
		Liability: LiabilityPossible, Stage: ExchangeRequestWriteStarted,
	}}).Validate(); err != nil {
		t.Fatalf("ambiguous cancellation rejected: %v", err)
	}
	if err := (Reconciliation{Disposition: ReconciliationNotAccepted, Failure: &Failure{
		Class: FailureProvider, Code: "not_found", Retry: RetrySameAttempt,
		Liability: LiabilityNone, Stage: ExchangeResponseCompleted,
	}}).Validate(); err != nil {
		t.Fatalf("not-accepted reconciliation rejected: %v", err)
	}
	if err := (Reconciliation{Disposition: ReconciliationUnknown, Failure: &Failure{
		Class: FailureInternal, Code: "lookup_failed", Retry: RetryReconcile,
		Liability: LiabilityPossible, Stage: ExchangeRequestWriteStarted,
	}}).Validate(); err != nil {
		t.Fatalf("unknown reconciliation rejected: %v", err)
	}

	bad := Submission{Disposition: SubmissionAccepted, Remote: remote, Result: completed}
	if err := bad.Validate(); err == nil {
		t.Fatal("accepted submission with completion was accepted")
	}
}

type testClient struct{}

func (testClient) Manifest() Manifest { return validManifest("client", PluginKindClient) }
func (testClient) IsClientPlugin()    {}

type testProvider struct{}

func (testProvider) Manifest() Manifest                { return validManifest("provider", PluginKindProvider) }
func (testProvider) IsProviderPlugin()                 {}
func (testProvider) Plan(PlanInput) CapabilityDecision { return LosslessCapability() }
func (testProvider) Submit(context.Context, Attempt) Submission {
	return Submission{Disposition: SubmissionAccepted, Remote: &RemoteOperation{ID: "remote"}}
}
func (testProvider) Poll(context.Context, RemoteOperation) PollResult {
	return PollResult{Disposition: PollPending}
}
func (testProvider) Cancel(context.Context, RemoteOperation) Cancellation {
	return Cancellation{Disposition: CancellationNotSupported}
}
func (testProvider) Reconcile(context.Context, ReconcileRequest) Reconciliation {
	return Reconciliation{Disposition: ReconciliationUnknown, Failure: &Failure{Class: FailureInternal, Code: "not_implemented", Retry: RetryReconcile, Liability: LiabilityPossible, Stage: ExchangeRequestWriteStarted}}
}

func TestPluginInterfaces(t *testing.T) {
	var _ ClientPlugin = testClient{}
	var _ ProviderPlugin = testProvider{}
	var _ Provider = testProvider{}
}

func TestBoundedClientContractUsesStreams(t *testing.T) {
	request := InboundRequest{Method: "POST", Path: "/images", Body: strings.NewReader("{}")}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	response := OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}
	if err := response.Validate(); err != nil {
		t.Fatal(err)
	}
	if reflect.TypeOf(request.Body).Kind() == reflect.Slice || reflect.TypeOf(response.Body).Kind() == reflect.Slice {
		t.Fatal("client body contract regressed to an eager byte slice")
	}
}

func TestRenderInputRequiresExactlyOneOutcome(t *testing.T) {
	result := &media.Result{Artifacts: []media.Artifact{{ArtifactID: "art", MediaType: "image/png"}}}
	problem := &Problem{Code: "failed", Message: "failed"}
	for name, input := range map[string]RenderInput{
		"neither": {JobID: "job", Status: "completed"},
		"both":    {JobID: "job", Status: "completed", Result: result, Problem: problem},
	} {
		if err := input.Validate(); err == nil {
			t.Fatalf("%s render input was accepted", name)
		}
	}
	if err := (RenderInput{JobID: "job", Status: "completed", Result: result}).Validate(); err != nil {
		t.Fatalf("valid result render input rejected: %v", err)
	}
	if err := (RenderInput{JobID: "job", Status: "failed", Problem: problem}).Validate(); err != nil {
		t.Fatalf("valid problem render input rejected: %v", err)
	}
}
