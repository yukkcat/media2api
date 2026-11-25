package postgres

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/testkit"
	publicmedia "github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

// TestPostgresTrustedProviderRouteResolvesThroughRoutingAndProviderResolver
// exercises the complete database-backed identity path for a code Provider.
// A trusted Provider is represented durably as CUSTOM + plugin/<id>/<version>
// + an empty template revision. PostgreSQL selects only the route metadata;
// the process-local catalog then resolves the exact executable revision and
// the resolver decrypts the matching Credential with tenant/channel/key AAD.
func TestPostgresTrustedProviderRouteResolvesThroughRoutingAndProviderResolver(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()

	var modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load Model Revision identity: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		DELETE FROM model_revision_routes
		WHERE tenant_id = $1 AND model_revision_id = $2`, fixture.tenantID, modelRevisionID); err != nil {
		t.Fatalf("remove default Fake route: %v", err)
	}

	publicProvider := trustedIntegrationProvider{}
	var configuredCalls atomic.Int32
	var configured providerbuiltin.ExecutorConfig
	trustedRevision, err := pluginbridge.NewTrustedRevision(pluginbridge.TrustedProviderRegistration{
		Provider: publicProvider,
		NewProvider: func(config providerbuiltin.ExecutorConfig) (plugin.Provider, error) {
			configured = config
			configuredCalls.Add(1)
			return trustedIntegrationProvider{}, nil
		},
		Authenticate: func(apiKey string, headers http.Header) bool {
			return apiKey != "" || headers.Get("Authorization") != ""
		},
	})
	if err != nil {
		t.Fatalf("register trusted Provider revision: %v", err)
	}
	catalog, err := providerbuiltin.NewCatalogWithTrustedRevisions(trustedRevision)
	if err != nil {
		t.Fatalf("build Provider catalog: %v", err)
	}

	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	keyring, err := secrets.NewSingleKeyring("v1", bytes.Repeat([]byte{0x42}, secrets.AES256KeySize))
	if err != nil {
		t.Fatalf("build Provider keyring: %v", err)
	}
	const apiKey = "trusted-provider-integration-secret"
	envelope, err := keyring.Seal(
		"v1",
		[]byte(apiKey),
		credentialAssociatedData(fixture.tenantID, channelID, credentialID),
	)
	if err != nil {
		t.Fatalf("seal Provider Credential: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO channels (id, tenant_id, name, protocol, base_url, max_remote_operations)
		VALUES ($1, $2, 'Trusted Echo Provider Channel', 'CUSTOM', 'https://trusted.example.test/api', 13)`, channelID, fixture.tenantID); err != nil {
		t.Fatalf("insert trusted Provider Channel: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name, secret_envelope, key_version) VALUES ($1, $2, $3, 'Trusted Echo Provider Credential', $4, 'v1')`,
		credentialID, fixture.tenantID, channelID, envelope); err != nil {
		t.Fatalf("insert trusted Provider Credential: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, 0, $3, 'echo-image-v1', $4, '')`,
		fixture.tenantID, modelRevisionID, channelID, trustedRevision.AdapterRevision); err != nil {
		t.Fatalf("insert trusted Provider Route: %v", err)
	}

	routingRepository, err := NewRoutingRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewRoutingRepository() error = %v", err)
	}
	routingModule, err := routing.NewModule(catalog, routing.DefaultModuleConfig())
	if err != nil {
		t.Fatalf("New Routing Module error = %v", err)
	}
	request := integrationCommand("trusted-provider-routing-0001", "trusted provider image").CanonicalRequest
	// Routing capability planning runs before Intake assigns the durable
	// Request ID. Keep this resolver-focused simulation at that boundary; the
	// later execution snapshot is where the persisted ID is required.
	request.RequestID = ""
	attemptID := ulid.Make().String()
	simulation, err := routingModule.Simulate(ctx, routingRepository, routing.SimulationRequest{
		TenantID:        fixture.tenantID,
		ModelRevisionID: modelRevisionID,
		SelectionSeed:   attemptID,
		Request:         request,
	})
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if simulation.Outcome != routing.SimulationSelected || simulation.Route == nil {
		t.Fatalf("simulation = %+v, want selected trusted Route", simulation)
	}
	route := simulation.Route
	if route.Protocol != "CUSTOM" || route.ChannelID != channelID || route.CredentialID != credentialID ||
		route.AdapterRevision != trustedRevision.AdapterRevision || route.TemplateRevision != "" {
		t.Fatalf("selected trusted Route = %+v", *route)
	}
	// The routing-only request intentionally omitted RequestID because the
	// Capability Planner runs before Intake assigns it. Provider resolution is
	// the later Attempt seam and therefore requires the durable RequestID.
	request.RequestID = attemptID

	resolver, err := NewProviderResolver(fixture.pool, ProviderResolverConfig{
		Keyring: keyring,
		Catalog: catalog,
	})
	if err != nil {
		t.Fatalf("NewProviderResolver() error = %v", err)
	}
	executor, err := resolver.Resolve(ctx, provider.ExecutionSnapshot{
		TenantID:               fixture.tenantID,
		JobID:                  fixture.jobID,
		AttemptID:              attemptID,
		Protocol:               route.Protocol,
		ChannelID:              route.ChannelID,
		CredentialID:           route.CredentialID,
		UpstreamModelID:        route.UpstreamModelID,
		AdapterRevision:        route.AdapterRevision,
		TemplateRevision:       route.TemplateRevision,
		ProviderIdempotencyKey: "trusted-provider-idempotency-0001",
		Request:                request,
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	bridge, ok := executor.(*pluginbridge.Provider)
	if !ok {
		t.Fatalf("resolved executor type = %T, want *pluginbridge.Provider", executor)
	}
	if configuredCalls.Load() != 1 {
		t.Fatalf("trusted configured constructor calls = %d, want 1", configuredCalls.Load())
	}
	if configured.BaseURL != "https://trusted.example.test/api" || configured.APIKey != apiKey || configured.HTTP == nil ||
		configured.MaxInputBytes <= 0 || configured.MaxOutputBytes <= 0 {
		t.Fatalf("trusted configured route context = %+v", configured)
	}
	manifest := bridge.Manifest()
	if !manifest.Key.Equal(publicProvider.Manifest().Key) {
		t.Fatalf("resolved Provider manifest identity = %s, want %s", manifest.Key, publicProvider.Manifest().Key)
	}
}

// TestPostgresTrustedProviderExecutesArtifactCompletion proves the vertical
// trusted Provider path after route resolution: PostgreSQL freezes a CUSTOM
// route, the process-local catalog resolves the exact Provider revision, the
// bridge invokes Submit/Poll with a scoped ArtifactHost, and the normal
// Artifact Processor publishes the output before PostgreSQL finalizes spend.
func TestPostgresTrustedProviderExecutesArtifactCompletion(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()

	var modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load Model Revision identity: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		DELETE FROM model_revision_routes
		WHERE tenant_id = $1 AND model_revision_id = $2`, fixture.tenantID, modelRevisionID); err != nil {
		t.Fatalf("remove default Fake route: %v", err)
	}

	payload := compositionPNG(t)
	trusted := &trustedArtifactIntegrationProvider{payload: payload}
	trustedRevision, err := pluginbridge.NewTrustedRevision(pluginbridge.TrustedProviderRegistration{
		Provider: trusted,
		Config: pluginbridge.ProviderConfig{
			ArtifactHostFactory: func(_ context.Context, _ provider.ExecutionSnapshot) (plugin.ArtifactHost, error) {
				trusted.hostFactoryCalls.Add(1)
				return &trustedArtifactHost{writes: &trusted.hostWrites}, nil
			},
			MaxOutputBytes: 1 << 20,
		},
		Authenticate: func(apiKey string, headers http.Header) bool {
			return apiKey != "" || headers.Get("Authorization") != ""
		},
	})
	if err != nil {
		t.Fatalf("register trusted Artifact Provider revision: %v", err)
	}
	catalog, err := providerbuiltin.NewCatalogWithTrustedRevisions(trustedRevision)
	if err != nil {
		t.Fatalf("build trusted Artifact Provider catalog: %v", err)
	}

	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	keyring, err := secrets.NewSingleKeyring("v1", bytes.Repeat([]byte{0x42}, secrets.AES256KeySize))
	if err != nil {
		t.Fatalf("build trusted Artifact Provider keyring: %v", err)
	}
	const apiKey = "trusted-artifact-provider-integration-secret"
	envelope, err := keyring.Seal(
		"v1",
		[]byte(apiKey),
		credentialAssociatedData(fixture.tenantID, channelID, credentialID),
	)
	if err != nil {
		t.Fatalf("seal trusted Artifact Provider Credential: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations)
		VALUES ($1, $2, 'Trusted Artifact Provider Channel', 'CUSTOM', 13)`, channelID, fixture.tenantID); err != nil {
		t.Fatalf("insert trusted Artifact Provider Channel: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name, secret_envelope, key_version) VALUES ($1, $2, $3, 'Trusted Artifact Provider Credential', $4, 'v1')`,
		credentialID, fixture.tenantID, channelID, envelope); err != nil {
		t.Fatalf("insert trusted Artifact Provider Credential: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, 0, $3, 'trusted-echo-image-v1', $4, '')`,
		fixture.tenantID, modelRevisionID, channelID, trustedRevision.AdapterRevision); err != nil {
		t.Fatalf("insert trusted Artifact Provider Route: %v", err)
	}

	// The execution Repository must use the same immutable catalog as the
	// resolver. Otherwise Prepare would reject the trusted route before Submit.
	executionRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
		Catalog:          catalog,
	})
	if err != nil {
		t.Fatalf("NewExecutionRepository() error = %v", err)
	}
	source := testkit.NewManualClock(fixture.now.Add(time.Second))
	objects, err := objectstorelocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("build trusted Artifact Object Store: %v", err)
	}
	artifactRepository, err := NewArtifactRepository(fixture.pool, ArtifactRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("build trusted Artifact Repository: %v", err)
	}
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{
		MaxPixels:    1_000_000,
		MaxDimension: 4096,
	})
	if err != nil {
		t.Fatalf("build trusted Artifact validator: %v", err)
	}
	processor, err := artifactapp.NewProcessor(
		artifactRepository,
		objects,
		nil,
		validator,
		idgen.NewULIDGenerator(source),
		source,
		artifactapp.ProcessorConfig{
			StoreName:          "local",
			MaxObjectBytes:     1 << 20,
			PersistenceTimeout: 2 * time.Second,
		},
	)
	if err != nil {
		t.Fatalf("build trusted Artifact Processor: %v", err)
	}
	engine, err := execution.NewModule(
		executionRepository,
		idgen.NewULIDGenerator(source),
		source,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("build trusted Artifact Execution Module: %v", err)
	}
	resolver, err := NewProviderResolver(fixture.pool, ProviderResolverConfig{
		Keyring:        keyring,
		Catalog:        catalog,
		MaxInputBytes:  1 << 20,
		MaxOutputBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("build trusted Artifact Provider Resolver: %v", err)
	}

	plan, err := engine.Prepare(ctx, fixture.work)
	if err != nil {
		t.Fatalf("Prepare() trusted Artifact route: %v", err)
	}
	if plan.Action != execution.PlanSubmit || plan.Attempt == nil || plan.Attempt.Route.Protocol != "CUSTOM" {
		t.Fatalf("prepared trusted Artifact plan = %+v", plan)
	}
	snapshot, err := plan.ProviderExecution()
	if err != nil {
		t.Fatalf("ProviderExecution() error = %v", err)
	}
	executor, err := provider.ResolveExecutor(ctx, resolver, provider.ResolutionRequest{
		Purpose:   provider.ResolutionSubmit,
		Execution: snapshot,
	})
	if err != nil {
		t.Fatalf("ResolveExecutor(SUBMIT) error = %v", err)
	}
	permits := newIntegrationPermitStore()
	submitted, err := engine.Submit(ctx, plan, executor, permits)
	if err != nil {
		t.Fatalf("Submit() trusted Artifact Provider: %v", err)
	}
	if submitted.Submission.Disposition != provider.SubmissionAccepted || submitted.Persistent.Plan.Action != execution.PlanPoll {
		t.Fatalf("trusted Artifact submission = %+v", submitted)
	}

	pollOperation, err := submitted.Persistent.Plan.ProviderOperation()
	if err != nil {
		t.Fatalf("ProviderOperation() error = %v", err)
	}
	pollExecutor, err := provider.ResolveExecutor(ctx, resolver, provider.ResolutionRequest{
		Purpose:   provider.ResolutionPoll,
		Execution: pollOperation.Execution,
	})
	if err != nil {
		t.Fatalf("ResolveExecutor(POLL) error = %v", err)
	}
	poll, err := engine.Poll(ctx, submitted.Persistent.Plan, pollExecutor, permits)
	if err != nil {
		t.Fatalf("Poll() trusted Artifact Provider: %v", err)
	}
	if poll.Poll.Disposition != provider.PollCompleted || poll.Completion == nil {
		t.Fatalf("trusted Artifact poll = %+v", poll)
	}
	finalized, err := engine.Finalize(ctx, poll.Completion.Plan)
	if err != nil {
		t.Fatalf("Finalize() trusted Artifact Provider: %v", err)
	}
	if string(finalized.JobStatus) != "SUCCEEDED" {
		t.Fatalf("trusted Artifact finalization = %+v", finalized)
	}
	if trusted.submitCalls.Load() != 1 || trusted.pollCalls.Load() != 1 || trusted.hostFactoryCalls.Load() != 2 || trusted.hostWrites.Load() != 2 {
		t.Fatalf("trusted Artifact lifecycle calls = submit:%d poll:%d host:%d writes:%d",
			trusted.submitCalls.Load(), trusted.pollCalls.Load(), trusted.hostFactoryCalls.Load(), trusted.hostWrites.Load())
	}

	var jobStatus, protocol, attemptStatus string
	var artifactCount, availableCount int
	if err := fixture.pool.QueryRow(ctx, `SELECT j.status,
    a.protocol,
    a.status,
    (SELECT count(*) FROM attempt_output_artifacts aoa
			 WHERE aoa.tenant_id = j.tenant_id AND aoa.job_id = j.id),
    (SELECT count(*) FROM attempt_output_artifacts aoa
			  JOIN artifacts ar ON ar.tenant_id = aoa.tenant_id AND ar.id = aoa.artifact_id
			 WHERE aoa.tenant_id = j.tenant_id AND aoa.job_id = j.id AND ar.content_status = 'AVAILABLE')
FROM jobs j
		JOIN attempts a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
		WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&jobStatus, &protocol, &attemptStatus, &artifactCount, &availableCount); err != nil {
		t.Fatalf("load trusted Artifact durable facts: %v", err)
	}
	if jobStatus != "SUCCEEDED" || protocol != "CUSTOM" || attemptStatus != "SUCCEEDED" ||
		artifactCount != 2 || availableCount != 2 {
		t.Fatalf("unexpected task state: %v %v %v %v %v ", jobStatus, protocol, attemptStatus, artifactCount, availableCount)
	}
}

type trustedArtifactHost struct {
	writes *atomic.Int32
}

func (host *trustedArtifactHost) OpenInput(context.Context, publicmedia.ArtifactRef) (plugin.ArtifactInput, error) {
	return plugin.ArtifactInput{}, errors.New("trusted integration Provider does not accept input Artifacts")
}

func (host *trustedArtifactHost) WriteOutput(ctx context.Context, spec plugin.ArtifactOutputSpec, source io.Reader) (plugin.ArtifactOutput, error) {
	if err := ctx.Err(); err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if err := spec.Validate(); err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if source == nil {
		return plugin.ArtifactOutput{}, io.ErrUnexpectedEOF
	}
	data, err := io.ReadAll(io.LimitReader(source, 1<<20+1))
	if err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if len(data) == 0 || len(data) > 1<<20 {
		return plugin.ArtifactOutput{}, io.ErrShortBuffer
	}
	host.writes.Add(1)
	return plugin.ArtifactOutput{
		MediaType: spec.MediaType,
		Reader:    io.NopCloser(bytes.NewReader(data)),
		SizeBytes: int64(len(data)),
	}, nil
}

type trustedArtifactIntegrationProvider struct {
	payload          []byte
	submitCalls      atomic.Int32
	pollCalls        atomic.Int32
	hostFactoryCalls atomic.Int32
	hostWrites       atomic.Int32
}

func (provider *trustedArtifactIntegrationProvider) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "integration-trusted-artifact", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Integration Trusted Artifact Provider",
		Capabilities:  []string{"image.generate", plugin.CapabilityArtifactOutput},
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func (*trustedArtifactIntegrationProvider) IsProviderPlugin() {}

func (*trustedArtifactIntegrationProvider) Plan(input plugin.PlanInput) plugin.CapabilityDecision {
	if err := input.Validate(); err != nil {
		return plugin.UnsupportedCapability("request", err.Error())
	}
	if input.Request.Kind != publicmedia.KindImage || input.Request.Operation != publicmedia.OperationGenerate {
		return plugin.UnsupportedCapability("operation", "trusted Artifact Provider supports image generation only")
	}
	return plugin.LosslessCapability()
}

func (provider *trustedArtifactIntegrationProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: trustedPluginFailure("legacy_submit_not_expected")}
}

func (provider *trustedArtifactIntegrationProvider) SubmitWithHost(_ context.Context, attempt plugin.Attempt, _ plugin.ArtifactHost) plugin.Submission {
	provider.submitCalls.Add(1)
	if err := attempt.Validate(); err != nil {
		return plugin.Submission{Disposition: plugin.SubmissionNotSent, Failure: trustedPluginFailure(err.Error())}
	}
	return plugin.Submission{Disposition: plugin.SubmissionAccepted, Remote: &plugin.RemoteOperation{
		ID:                "trusted-remote-" + attempt.AttemptID,
		ProviderRequestID: attempt.ProviderIdempotencyKey,
	}}
}

func (provider *trustedArtifactIntegrationProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: trustedPluginFailure("legacy_poll_not_expected")}
}

func (provider *trustedArtifactIntegrationProvider) PollWithHost(ctx context.Context, remote plugin.RemoteOperation, host plugin.ArtifactHost) plugin.PollResult {
	provider.pollCalls.Add(1)
	if err := remote.Validate(); err != nil {
		return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: trustedPluginFailure(err.Error())}
	}
	outputs := make([]plugin.ArtifactOutput, 2)
	for index := range outputs {
		output, err := host.WriteOutput(ctx, plugin.ArtifactOutputSpec{MediaType: "image/png"}, bytes.NewReader(provider.payload))
		if err != nil {
			return plugin.PollResult{Disposition: plugin.PollAmbiguous, Failure: trustedPluginFailure(err.Error())}
		}
		outputs[index] = output
	}
	return plugin.PollResult{Disposition: plugin.PollCompleted, Completion: &plugin.Completion{
		Outputs: outputs,
		Usage:   publicmedia.Usage{OutputUnits: 2},
		UsageMeasurements: []publicmedia.UsageMeasurement{{
			Unit: "image", Quantity: 2,
		}},
	}}
}

func (*trustedArtifactIntegrationProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	return plugin.Cancellation{Disposition: plugin.CancellationNotSupported}
}

func (*trustedArtifactIntegrationProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: trustedPluginFailure("reconcile_not_expected")}
}

func (provider *trustedArtifactIntegrationProvider) ReconcileWithHost(ctx context.Context, request plugin.ReconcileRequest, host plugin.ArtifactHost) plugin.Reconciliation {
	if request.Remote == nil {
		return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: trustedPluginFailure("reconcile_not_expected")}
	}
	poll := provider.PollWithHost(ctx, *request.Remote, host)
	if poll.Disposition == plugin.PollCompleted {
		return plugin.Reconciliation{
			Disposition: plugin.ReconciliationCompleted,
			Completion:  poll.Completion,
			Remote:      request.Remote,
		}
	}
	return plugin.Reconciliation{Disposition: plugin.ReconciliationReviewRequired, Failure: poll.Failure, Remote: request.Remote}
}

func trustedPluginFailure(message string) *plugin.Failure {
	return &plugin.Failure{
		Class:     plugin.FailureInternal,
		Code:      "trusted_integration_failure",
		Message:   message,
		Retry:     plugin.RetryReconcile,
		Liability: plugin.LiabilityPossible,
		Stage:     plugin.ExchangeRequestWriteStarted,
	}
}

// trustedIntegrationProvider is intentionally a tiny SDK-only implementation
// used to prove that the PostgreSQL route identity resolves to a startup
// registered public Provider. The test stops at resolver construction, so the
// lifecycle methods only need to satisfy the public contract.
type trustedIntegrationProvider struct{}

func (trustedIntegrationProvider) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindProvider, ID: "integration-trusted", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Integration Trusted Provider",
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func (trustedIntegrationProvider) IsProviderPlugin() {}

func (trustedIntegrationProvider) Plan(plugin.PlanInput) plugin.CapabilityDecision {
	return plugin.LosslessCapability()
}

func (trustedIntegrationProvider) Submit(context.Context, plugin.Attempt) plugin.Submission {
	return plugin.Submission{}
}

func (trustedIntegrationProvider) Poll(context.Context, plugin.RemoteOperation) plugin.PollResult {
	return plugin.PollResult{}
}

func (trustedIntegrationProvider) Cancel(context.Context, plugin.RemoteOperation) plugin.Cancellation {
	return plugin.Cancellation{}
}

func (trustedIntegrationProvider) Reconcile(context.Context, plugin.ReconcileRequest) plugin.Reconciliation {
	return plugin.Reconciliation{}
}

var _ plugin.Provider = trustedIntegrationProvider{}
