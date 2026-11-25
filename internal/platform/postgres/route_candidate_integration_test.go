package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestPostgresRoutingSimulationMatchesPreparedAttempt(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE jobs SET canonical_request=jsonb_set(canonical_request, '{image_semantics}', '{"count":true,"formats":7,"delivery":true}'::jsonb) WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `INSERT INTO object_store_profiles (id, name, provider, endpoint, bucket)
		VALUES ('routing-cloud', 'Routing cloud', 'S3', 'https://storage.example', 'routing')`); err != nil {
		t.Fatal(err)
	}
	no := false
	mediaDefaults := func(context.Context) (channelpolicy.Media, error) {
		return channelpolicy.Media{
			ReferenceConversion: &no, ReferenceFormat: "URL", Delivery: "FORCE_BASE64",
			OutputFormatMode: "LOCAL", ResponseFormatMode: "LOCAL",
			OutputFormat: "JPEG", Storage: "S3", StorageProfileID: "routing-cloud", UploadTimeoutSeconds: 73,
		}, nil
	}
	var err error
	fixture.repository, err = NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{MediaDefaults: mediaDefaults})
	if err != nil {
		t.Fatalf("NewExecutionRepository() error = %v", err)
	}
	firstChannel := executionFixtureRouteChannel(t, fixture, 0)
	secondChannel, _ := seedExecutionCandidateRoute(t, fixture, 0, 0)
	batch := &pgx.Batch{}
	batch.Queue(`
		UPDATE channels
		SET weight = CASE id WHEN $2 THEN 2 ELSE 7 END
		WHERE tenant_id = $1
		  AND id IN ($2, $3)`, fixture.tenantID, firstChannel, secondChannel)
	batch.Queue(`
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name, priority, weight, status) VALUES ($4, $1, $2, 'Historical Credential A', 0, 5, 'DISABLED'),
($5, $1, $3, 'Historical Credential B', 0, 5, 'DISABLED')`,
		fixture.tenantID,
		firstChannel,
		secondChannel,
		ulid.Make().String(),
		ulid.Make().String(),
	)
	if err := fixture.pool.SendBatch(context.Background(), batch).Close(); err != nil {
		t.Fatalf("configure simulation candidates: %v", err)
	}

	var requestPayload []byte
	var requestID, modelRevisionID string
	var jobVersionBefore int64
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT canonical_request, request_id, model_revision_id, version
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&requestPayload, &requestID, &modelRevisionID, &jobVersionBefore); err != nil {
		t.Fatalf("load stored Canonical Request: %v", err)
	}
	canonicalRequest, err := decodeCanonicalRequest(requestPayload, requestID)
	if err != nil {
		t.Fatalf("decode stored Canonical Request: %v", err)
	}

	routingRepository, err := NewRoutingRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewRoutingRepository() error = %v", err)
	}
	routingConfig := routing.DefaultModuleConfig()
	routingConfig.MediaDefaults = mediaDefaults
	routingModule, err := routing.NewModule(providerbuiltin.DefaultCatalog(), routingConfig)
	if err != nil {
		t.Fatalf("New Routing Module error = %v", err)
	}
	attemptID := ulid.Make().String()
	simulation, err := routingModule.Simulate(context.Background(), routingRepository, routing.SimulationRequest{
		TenantID:        fixture.tenantID,
		ModelRevisionID: modelRevisionID,
		SelectionSeed:   attemptID,
		Request:         canonicalRequest,
	})
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if simulation.Outcome != routing.SimulationSelected || simulation.Route == nil {
		t.Fatalf("simulation = %+v, want selected Route", simulation)
	}

	var attemptsAfterSimulation int
	var jobVersionAfterSimulation int64
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM attempts WHERE tenant_id = $1 AND job_id = $2),
			(SELECT version FROM jobs WHERE tenant_id = $1 AND id = $2)`,
		fixture.tenantID, fixture.jobID,
	).Scan(&attemptsAfterSimulation, &jobVersionAfterSimulation); err != nil {
		t.Fatalf("inspect state after simulation: %v", err)
	}
	if attemptsAfterSimulation != 0 || jobVersionAfterSimulation != jobVersionBefore {
		t.Fatalf("simulation mutated execution state: attempts=%d job version=%d, want 0/%d",
			attemptsAfterSimulation, jobVersionAfterSimulation, jobVersionBefore)
	}

	plan, err := fixture.repository.Prepare(context.Background(), execution.PrepareRequest{
		Work:                              fixture.work,
		AttemptID:                         attemptID,
		JobEventID:                        ulid.Make().String(),
		AttemptEventID:                    ulid.Make().String(),
		CapabilityRejectionJobEventID:     ulid.Make().String(),
		CapabilityRejectionAttemptEventID: ulid.Make().String(),
		OutboxID:                          ulid.Make().String(),
		Now:                               fixture.now,
	})
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Attempt", plan)
	}
	if !reflect.DeepEqual(plan.Attempt.Route, *simulation.Route) {
		t.Fatalf("prepared Route = %+v, simulated Route = %+v", plan.Attempt.Route, *simulation.Route)
	}
	policy := plan.Attempt.Route.ProcessingPolicy.Media
	if policy.Delivery != "FORCE_BASE64" || policy.OutputFormat != "JPEG" || policy.Storage != "S3" ||
		policy.StorageProfileID != "routing-cloud" || policy.UploadTimeoutSeconds != 73 {
		t.Fatalf("nondefault media policy was not frozen: %+v", policy)
	}
	if policy.ReferenceTransport != "AUTO" || policy.ReferenceConversion != nil || policy.ReferenceFormat != "" {
		t.Fatalf("simulation or preparation retained obsolete reference overrides: %+v", policy)
	}
}

func TestPostgresRoutingCandidatesRequirePublishedExactCustomTemplate(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()

	var modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load Model Revision identity: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `DELETE FROM model_revision_routes WHERE tenant_id = $1 AND model_revision_id = $2`,
		fixture.tenantID, modelRevisionID); err != nil {
		t.Fatalf("remove unrelated Fake route: %v", err)
	}

	compiled := testRepositoryTemplate(t, "custom-routing/v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode custom Protocol Template: %v", err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatalf("checksum custom Protocol Template: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO protocol_templates (
			revision, protocol, adapter_revision, definition, checksum_sha256
		) VALUES ($1, 'CUSTOM', $2, $3, $4)`,
		compiled.Revision(), providertemplate.AdapterRevision, definition, checksum[:]); err != nil {
		t.Fatalf("publish custom Protocol Template: %v", err)
	}

	type candidate struct {
		channelID string
		protocol  string
		adapter   string
		template  string
		priority  int
	}
	insertCandidate := func(candidate candidate) error {
		t.Helper()
		credentialID := ulid.Make().String()
		batch := &pgx.Batch{}
		batch.Queue(`
			INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations, priority)
			VALUES ($1, $2, $3, $4, 13, $5)`, candidate.channelID, fixture.tenantID,
			"Template Candidate "+candidate.channelID, candidate.protocol, candidate.priority)
		batch.Queue(`
			INSERT INTO provider_credentials (id, tenant_id, channel_id, name) VALUES ($1, $2, $3, $4)`, credentialID, fixture.tenantID,
			candidate.channelID, "Template Credential "+credentialID)
		batch.Queue(`
			INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, $3, $4, 'custom-routing-model', $5, $6)`,
			fixture.tenantID, modelRevisionID, candidate.priority, candidate.channelID,
			candidate.adapter, candidate.template)
		return fixture.pool.SendBatch(ctx, batch).Close()
	}

	valid := candidate{
		channelID: ulid.Make().String(),
		protocol:  "CUSTOM",
		adapter:   providertemplate.AdapterRevision,
		template:  compiled.Revision(),
		priority:  1,
	}
	missing := candidate{
		channelID: ulid.Make().String(),
		protocol:  "CUSTOM",
		adapter:   providertemplate.AdapterRevision,
		template:  "custom-routing/missing",
		priority:  3,
	}
	mismatched := candidate{
		channelID: ulid.Make().String(),
		protocol:  "CUSTOM",
		adapter:   "custom-json/v2",
		template:  compiled.Revision(),
		priority:  4,
	}
	builtinWithTemplate := candidate{
		channelID: ulid.Make().String(),
		protocol:  "FAKE",
		adapter:   "fake/v1",
		template:  compiled.Revision(),
		priority:  5,
	}
	if err := insertCandidate(valid); err != nil {
		t.Fatalf("insert published exact custom route: %v", err)
	}

	assertRejected := func(route candidate, expected string) {
		t.Helper()
		err := insertCandidate(route)
		if err == nil {
			t.Fatalf("insert invalid route %s succeeded", route.channelID)
		}
		if expected != "" && !strings.Contains(err.Error(), expected) {
			t.Fatalf("insert invalid route %s error = %v, want message containing %q", route.channelID, err, expected)
		}
	}
	assertRejected(missing, "missing Protocol Template")
	assertRejected(mismatched, "adapter revision does not match")
	assertRejected(builtinWithTemplate, "built-in protocol routes must not")

	repository, err := NewRoutingRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewRoutingRepository() error = %v", err)
	}
	rows, err := repository.ListChannelCandidates(ctx, routing.ChannelCandidateQuery{
		TenantID: fixture.tenantID, ModelRevisionID: modelRevisionID, Limit: routing.MaxCandidates + 1,
	})
	if err != nil {
		t.Fatalf("ListChannelCandidates() before retirement error = %v", err)
	}
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		seen[row.ChannelID] = struct{}{}
	}
	if _, ok := seen[valid.channelID]; !ok {
		t.Fatalf("published exact custom route was filtered: rows = %+v", rows)
	}
	if len(seen) != 1 {
		t.Fatalf("unexpected routes before retirement: rows = %+v", rows)
	}

	if _, err := fixture.pool.Exec(ctx, `
		UPDATE protocol_templates
		SET status = 'RETIRED', retired_at = published_at + interval '1 microsecond'
		WHERE revision = $1`, compiled.Revision()); err != nil {
		t.Fatalf("retire custom Protocol Template: %v", err)
	}
	// A disabled route may retain a retired revision for historical/operator
	// inspection, but it must never be selected for a new Attempt.
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE model_revision_routes
		SET status = 'DISABLED'
		WHERE tenant_id = $1
		  AND model_revision_id = $2
		  AND channel_id = $3`, fixture.tenantID, modelRevisionID, valid.channelID); err != nil {
		t.Fatalf("disable route after template retirement: %v", err)
	}
	rows, err = repository.ListChannelCandidates(ctx, routing.ChannelCandidateQuery{
		TenantID: fixture.tenantID, ModelRevisionID: modelRevisionID, Limit: routing.MaxCandidates + 1,
	})
	if err != nil {
		t.Fatalf("ListChannelCandidates() after retirement error = %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("retired/disabled custom route remained selectable: rows = %+v", rows)
	}
}

func TestPostgresNewAttemptTemplateGuardRejectsRouteSelectedBeforeRetirement(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	compiled := testRepositoryTemplate(t, "template-retirement-race-v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO protocol_templates (
			revision, protocol, adapter_revision, definition, checksum_sha256
		) VALUES ($1, 'CUSTOM', $2, $3, $4)`,
		compiled.Revision(), providertemplate.AdapterRevision, definition, checksum[:]); err != nil {
		t.Fatalf("publish custom Protocol Template: %v", err)
	}

	channelID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations)
		VALUES ($2, $1, 'Retirement Race Channel', 'CUSTOM', 13)`, fixture.tenantID, channelID); err != nil {
		t.Fatalf("configure custom Channel: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name) VALUES ($1, $2, $3, 'Retirement Race Credential')`, ulid.Make().String(), fixture.tenantID, channelID); err != nil {
		t.Fatalf("configure custom Credential: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE model_revision_routes
		SET channel_id = $5,
			upstream_model_id = 'custom-image-v1',
			adapter_revision = $3,
			template_revision = $4
		WHERE tenant_id = $1
		  AND model_revision_id = (SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2)`,
		fixture.tenantID, fixture.jobID, providertemplate.AdapterRevision, compiled.Revision(), channelID); err != nil {
		t.Fatalf("configure custom Route Candidate: %v", err)
	}

	var requestPayload []byte
	var requestID, modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT canonical_request, request_id, model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&requestPayload, &requestID, &modelRevisionID); err != nil {
		t.Fatalf("load Canonical Request: %v", err)
	}
	request, err := decodeCanonicalRequest(requestPayload, requestID)
	if err != nil {
		t.Fatalf("decode Canonical Request: %v", err)
	}
	// This fixture template deliberately maps prompt only; the race must use a
	// supported request so it reaches the pre-insert template retirement guard.
	request.Output.AspectRatio = ""
	request.Output.Quality = ""
	request.Output.Count = 1
	request.ProviderOptions = nil
	catalog, err := providerbuiltin.NewCatalogWithCustomTemplates(compiled)
	if err != nil {
		t.Fatal(err)
	}
	routingModule, err := routing.NewModule(catalog, routing.DefaultModuleConfig())
	if err != nil {
		t.Fatal(err)
	}

	// Use one transaction to select a currently published Route Snapshot. The
	// retirement commits in another transaction before this transaction reaches
	// createAttempt's Template lock, reproducing the only unsafe interleaving.
	tx, err := fixture.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin route-selection transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	queries := postgresdb.New(fixture.pool).WithTx(tx)
	simulation, err := routingModule.Simulate(ctx, newRoutingRepository(queries), routing.SimulationRequest{
		TenantID:        fixture.tenantID,
		ModelRevisionID: modelRevisionID,
		SelectionSeed:   ulid.Make().String(),
		Request:         request,
	})
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if simulation.Outcome != routing.SimulationSelected || simulation.Route == nil ||
		simulation.Route.Protocol != "CUSTOM" || simulation.Route.TemplateRevision != compiled.Revision() {
		t.Fatalf("selected Route = %+v, want published custom Template", simulation)
	}

	control, err := NewProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := control.RetireProtocolTemplate(ctx, compiled.Revision(), "integration-test", "retire after route selection"); err != nil {
		t.Fatalf("RetireProtocolTemplate() error = %v", err)
	}
	if err := lockNewAttemptProviderTemplateRoute(ctx, queries, *simulation.Route); !errors.Is(err, execution.ErrRouteUnavailable) {
		t.Fatalf("new Attempt Template guard error = %v, want ErrRouteUnavailable", err)
	}
}

func TestPostgresRoutingSimulationReportsChannelWithoutCredential(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE provider_credentials
		SET status = 'DISABLED'
		WHERE tenant_id = $1 AND channel_id = $2`, fixture.tenantID, channelID); err != nil {
		t.Fatalf("disable Channel Credentials: %v", err)
	}

	var requestPayload []byte
	var requestID, modelRevisionID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT canonical_request, request_id, model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&requestPayload, &requestID, &modelRevisionID); err != nil {
		t.Fatalf("load stored Canonical Request: %v", err)
	}
	canonicalRequest, err := decodeCanonicalRequest(requestPayload, requestID)
	if err != nil {
		t.Fatalf("decode stored Canonical Request: %v", err)
	}
	repository, err := NewRoutingRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewRoutingRepository() error = %v", err)
	}
	module, err := routing.NewModule(providerbuiltin.DefaultCatalog(), routing.DefaultModuleConfig())
	if err != nil {
		t.Fatalf("New Routing Module error = %v", err)
	}
	simulation, err := module.Simulate(context.Background(), repository, routing.SimulationRequest{
		TenantID:        fixture.tenantID,
		ModelRevisionID: modelRevisionID,
		SelectionSeed:   ulid.Make().String(),
		Request:         canonicalRequest,
	})
	if err != nil {
		t.Fatalf("Simulate() error = %v", err)
	}
	if simulation.Outcome != routing.SimulationUnavailable || simulation.Route != nil ||
		len(simulation.Evaluations) != 1 || simulation.Evaluations[0].Candidate.ChannelID != channelID ||
		simulation.Evaluations[0].Outcome != routing.EvaluationCredentialUnavailable ||
		simulation.UnavailableReason != "no active Credential is available for a compatible Channel" {
		t.Fatalf("simulation = %+v, want visible Credential-unavailable Channel", simulation)
	}
}

func TestPostgresPrepareSkipsUnsupportedRouteCandidate(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	firstChannel := executionFixtureRouteChannel(t, fixture, 0)
	secondChannel, secondCredential := seedExecutionCandidateRoute(t, fixture, 1, 0)

	unsupported := provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
		return provider.UnsupportedCapability("mask", "first route cannot preserve the requested mask")
	})
	lossless := provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision {
		return provider.LosslessCapability()
	})
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		switch snapshot.ChannelID {
		case firstChannel:
			return unsupported, true
		case secondChannel:
			return lossless, true
		default:
			return nil, false
		}
	})
	repository := newCandidateExecutionRepository(t, fixture, resolver, 2)
	module := newCandidateExecutionModule(t, repository, fixture.now)

	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Action != execution.PlanSubmit || plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Submit with Attempt", plan)
	}
	if plan.Attempt.Route.ChannelID != secondChannel || plan.Attempt.Route.CredentialID != secondCredential {
		t.Fatalf("selected route = %+v, want channel %s credential %s", plan.Attempt.Route, secondChannel, secondCredential)
	}

	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT payload
		FROM attempt_events
		WHERE tenant_id = $1 AND job_id = $2 AND attempt_id = $3 AND type = 'ATTEMPT_CREATED'`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).Scan(&payload); err != nil {
		t.Fatalf("load Attempt creation event: %v", err)
	}
	var event struct {
		RoutingPolicyRevision string `json:"routing_policy_revision"`
		CapabilityExclusions  []struct {
			RoutePriority int32  `json:"route_priority"`
			RouteWeight   int32  `json:"route_weight"`
			ChannelID     string `json:"channel_id"`
			Protocol      string `json:"protocol"`
			Adapter       string `json:"adapter_revision"`
			Issue         struct {
				Code  string `json:"code"`
				Param string `json:"param"`
			} `json:"issue"`
		} `json:"capability_exclusions"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Fatalf("decode Attempt creation event: %v", err)
	}
	if len(event.CapabilityExclusions) != 1 {
		t.Fatalf("capability exclusions = %+v, want one", event.CapabilityExclusions)
	}
	if event.RoutingPolicyRevision != routing.PolicyRevision {
		t.Fatalf("routing policy revision = %q, want %q", event.RoutingPolicyRevision, routing.PolicyRevision)
	}
	exclusion := event.CapabilityExclusions[0]
	if exclusion.RoutePriority != 0 || exclusion.RouteWeight != 1 || exclusion.ChannelID != firstChannel ||
		exclusion.Protocol != "FAKE" || exclusion.Adapter != "fake/v1" ||
		exclusion.Issue.Code != provider.UnsupportedProviderCapabilityCode || exclusion.Issue.Param != "mask" {
		t.Fatalf("capability exclusion = %+v, want first route mask rejection", exclusion)
	}
}

func TestPostgresPrepareSelectsWeightedChannelWithinPriorityTier(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	firstChannel := executionFixtureRouteChannel(t, fixture, 0)
	secondChannel, _ := seedExecutionCandidateRoute(t, fixture, 0, 0)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE model_revision_routes
		SET route_weight = CASE channel_id WHEN $2 THEN 1 ELSE 9 END
		WHERE tenant_id = $1
		  AND channel_id IN ($2, $3)`, fixture.tenantID, firstChannel, secondChannel); err != nil {
		t.Fatalf("configure model route weights: %v", err)
	}

	repository := newCandidateExecutionRepository(t, fixture, nil, 2)
	module := newCandidateExecutionModule(t, repository, fixture.now)
	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Attempt", plan)
	}
	ordered, err := routing.Order(plan.Attempt.ID, "channel", []routing.Candidate[string]{
		{Identity: firstChannel, Priority: 0, Weight: 1, Value: firstChannel},
		{Identity: secondChannel, Priority: 0, Weight: 9, Value: secondChannel},
	})
	if err != nil {
		t.Fatalf("order expected Channels: %v", err)
	}
	if plan.Attempt.Route.ChannelID != ordered[0].Value {
		t.Fatalf("selected Channel = %s, want weighted policy result %s", plan.Attempt.Route.ChannelID, ordered[0].Value)
	}
	var routesAtPriority int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*)
		FROM model_revision_routes
		WHERE tenant_id = $1
		  AND model_revision_id = (SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2)
		  AND route_priority = 0`, fixture.tenantID, fixture.jobID).Scan(&routesAtPriority); err != nil {
		t.Fatalf("count same-priority Channel routes: %v", err)
	}
	if routesAtPriority != 2 {
		t.Fatalf("same-priority Channel routes = %d, want 2", routesAtPriority)
	}
}

func TestPostgresPrepareExhaustsHigherPriorityChannelTierBeforeFallback(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	primaryChannel := executionFixtureRouteChannel(t, fixture, 0)
	fallbackChannel, _ := seedExecutionCandidateRoute(t, fixture, 1, 0)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE channels
		SET weight = CASE id WHEN $2 THEN 1 ELSE 1000000 END
		WHERE tenant_id = $1
		  AND id IN ($2, $3)`, fixture.tenantID, primaryChannel, fallbackChannel); err != nil {
		t.Fatalf("configure priority-tier Channel weights: %v", err)
	}

	module := newCandidateExecutionModule(t, newCandidateExecutionRepository(t, fixture, nil, 2), fixture.now)
	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Attempt == nil || plan.Attempt.Route.ChannelID != primaryChannel {
		t.Fatalf("selected route = %+v, want higher-priority Channel %s", plan.Attempt, primaryChannel)
	}
}

func TestPostgresPrepareUsesSingleCurrentKeyAndChannelLimit(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	var firstCredential string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id FROM provider_credentials WHERE tenant_id = $1 AND channel_id = $2`,
		fixture.tenantID, channelID).Scan(&firstCredential); err != nil {
		t.Fatalf("load first Credential: %v", err)
	}
	secondCredential := ulid.Make().String()
	fallbackCredential := ulid.Make().String()
	batch := &pgx.Batch{}
	batch.Queue(`UPDATE provider_credentials SET priority = 999, weight = 777 WHERE tenant_id = $1 AND id = $2`,
		fixture.tenantID, firstCredential)
	batch.Queue(`
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name, priority, weight, status) VALUES ($2, $1, $3, 'Historical Credential', 0, 9, 'DISABLED'),
($4, $1, $3, 'Older Credential', 1, 1000000, 'DISABLED')`,
		fixture.tenantID, secondCredential, channelID, fallbackCredential)
	if err := fixture.pool.SendBatch(context.Background(), batch).Close(); err != nil {
		t.Fatalf("seed Credential candidates: %v", err)
	}

	module := newCandidateExecutionModule(t, newCandidateExecutionRepository(t, fixture, nil, 1), fixture.now)
	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Attempt", plan)
	}
	if plan.Attempt.Route.CredentialID != firstCredential ||
		plan.Attempt.Route.MaxChannelRemoteOperations != 13 {
		t.Fatalf("selected Credential route = %+v, want current Key %s with channel limit 13", plan.Attempt.Route, firstCredential)
	}
}

func TestPostgresCredentialRotationDoesNotRequireAnotherModelRoute(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	var oldCredential string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id FROM provider_credentials WHERE tenant_id = $1 AND channel_id = $2`,
		fixture.tenantID, channelID).Scan(&oldCredential); err != nil {
		t.Fatalf("load old Credential: %v", err)
	}
	newCredential := ulid.Make().String()
	batch := &pgx.Batch{}
	batch.Queue(`UPDATE provider_credentials SET status = 'DISABLED' WHERE tenant_id = $1 AND id = $2`,
		fixture.tenantID, oldCredential)
	batch.Queue(`
		INSERT INTO provider_credentials (id, tenant_id, channel_id, name, priority, weight) VALUES ($2, $1, $3, 'Rotated Credential', 0, 1)`,
		fixture.tenantID, newCredential, channelID)
	if err := fixture.pool.SendBatch(context.Background(), batch).Close(); err != nil {
		t.Fatalf("rotate Credential: %v", err)
	}

	module := newCandidateExecutionModule(t, newCandidateExecutionRepository(t, fixture, nil, 1), fixture.now)
	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Attempt == nil || plan.Attempt.Route.CredentialID != newCredential {
		t.Fatalf("rotated Credential route = %+v, want %s", plan.Attempt, newCredential)
	}
	var routeCount int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT count(*)
		FROM model_revision_routes
		WHERE tenant_id = $1
		  AND model_revision_id = (SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2)
		  AND channel_id = $3`, fixture.tenantID, fixture.jobID, channelID).Scan(&routeCount); err != nil {
		t.Fatalf("count model routes after Credential rotation: %v", err)
	}
	if routeCount != 1 {
		t.Fatalf("model routes after Credential rotation = %d, want 1", routeCount)
	}
}

func TestPostgresPrepareSkipsUnknownAdapterRevision(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	if _, err := fixture.pool.Exec(context.Background(), `
		UPDATE model_revision_routes
		SET adapter_revision = 'fake/v2'
		WHERE tenant_id = $1
		  AND model_revision_id = (SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2)
		  AND route_priority = 0`, fixture.tenantID, fixture.jobID); err != nil {
		t.Fatalf("replace first Adapter revision: %v", err)
	}
	secondChannel, secondCredential := seedExecutionCandidateRoute(t, fixture, 1, 0)
	repository := newCandidateExecutionRepository(t, fixture, nil, 2)
	module := newCandidateExecutionModule(t, repository, fixture.now)

	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Action != execution.PlanSubmit || plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Submit with Attempt", plan)
	}
	if plan.Attempt.Route.ChannelID != secondChannel || plan.Attempt.Route.CredentialID != secondCredential {
		t.Fatalf("selected route = %+v, want second exact revision", plan.Attempt.Route)
	}

	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT payload
		FROM attempt_events
		WHERE tenant_id = $1 AND job_id = $2 AND attempt_id = $3 AND type = 'ATTEMPT_CREATED'`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).Scan(&payload); err != nil {
		t.Fatalf("load Attempt creation event: %v", err)
	}
	var event struct {
		CapabilityExclusions []struct {
			AdapterRevision string `json:"adapter_revision"`
			Issue           struct {
				Param string `json:"param"`
			} `json:"issue"`
		} `json:"capability_exclusions"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Fatalf("decode Attempt creation event: %v", err)
	}
	if len(event.CapabilityExclusions) != 1 || event.CapabilityExclusions[0].AdapterRevision != "fake/v2" ||
		event.CapabilityExclusions[0].Issue.Param != "provider.adapter" {
		t.Fatalf("capability exclusions = %+v, want unknown first Adapter revision", event.CapabilityExclusions)
	}
}

func TestPostgresPrepareAllUnsupportedRoutesPersistsLocalRejection(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	firstChannel := executionFixtureRouteChannel(t, fixture, 0)
	secondChannel, _ := seedExecutionCandidateRoute(t, fixture, 1, 0)
	planner := provider.CapabilityPlannerFunc(func(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
		return provider.UnsupportedCapability("output.width", "route cannot preserve exact dimensions")
	})
	resolver := provider.CapabilityPlannerResolverFunc(func(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		if snapshot.ChannelID == firstChannel || snapshot.ChannelID == secondChannel {
			return planner, true
		}
		return nil, false
	})
	repository := newCandidateExecutionRepository(t, fixture, resolver, 2)
	module := newCandidateExecutionModule(t, repository, fixture.now)

	plan, err := module.Prepare(context.Background(), fixture.work)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Action != execution.PlanFinalize || plan.Attempt == nil ||
		plan.Job.Status != job.StatusFinalizing || plan.Attempt.Status != attempt.StatusRejected {
		t.Fatalf("rejection plan = %+v, want Finalize/Finalizing/Rejected", plan)
	}

	var attemptStatus, jobStatus string
	var attemptEvents, jobEvents, submitEvents, outbox int
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			a.status,
			j.status,
			(SELECT count(*) FROM attempt_events WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM job_events WHERE tenant_id = $1 AND job_id = $2),
			(SELECT count(*) FROM attempt_events WHERE tenant_id = $1 AND job_id = $2 AND type = 'ATTEMPT_SUBMITTING'),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND aggregate_id = $2 AND action = 'EXECUTE')
		FROM attempts AS a
		JOIN jobs AS j ON j.tenant_id = a.tenant_id AND j.id = a.job_id
		WHERE a.tenant_id = $1 AND a.job_id = $2 AND a.id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).
		Scan(&attemptStatus, &jobStatus, &attemptEvents, &jobEvents, &submitEvents, &outbox); err != nil {
		t.Fatalf("read local rejection state: %v", err)
	}
	if attemptStatus != string(attempt.StatusRejected) || jobStatus != string(job.StatusFinalizing) ||
		attemptEvents != 2 || jobEvents != 3 || submitEvents != 0 || outbox != 2 {
		t.Fatalf("local rejection state = attempt:%s job:%s events:%d/%d submit:%d outbox:%d", attemptStatus, jobStatus, attemptEvents, jobEvents, submitEvents, outbox)
	}

	var failure []byte
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT failure FROM attempts WHERE tenant_id = $1 AND job_id = $2 AND id = $3`,
		fixture.tenantID, fixture.jobID, plan.Attempt.ID).Scan(&failure); err != nil {
		t.Fatalf("load capability failure: %v", err)
	}
	var failureDocument struct {
		Code  string `json:"code"`
		Param string `json:"param"`
	}
	if err := json.Unmarshal(failure, &failureDocument); err != nil {
		t.Fatalf("decode capability failure: %v", err)
	}
	if failureDocument.Code != provider.UnsupportedProviderCapabilityCode || failureDocument.Param != "output.width" {
		t.Fatalf("failure = %+v, want stable capability issue", failureDocument)
	}
}

func newCandidateExecutionRepository(
	t *testing.T,
	fixture executionIntegrationFixture,
	resolver provider.CapabilityPlannerResolver,
	limit int,
) *ExecutionRepository {
	t.Helper()
	repository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:         15 * time.Second,
		StatementTimeout:    20 * time.Second,
		RouteCandidateLimit: limit,
		CapabilityPlanner:   resolver,
	})
	if err != nil {
		t.Fatalf("NewExecutionRepository() error = %v", err)
	}
	return repository
}

func newCandidateExecutionModule(t *testing.T, repository *ExecutionRepository, now time.Time) *execution.Module {
	t.Helper()
	manualClock := testkit.NewManualClock(now)
	module, err := execution.NewModule(repository, idgen.NewULIDGenerator(manualClock), manualClock, execution.DefaultModuleConfig())
	if err != nil {
		t.Fatalf("New Execution Module error = %v", err)
	}
	return module
}

func executionFixtureRouteChannel(t *testing.T, fixture executionIntegrationFixture, priority int) string {
	t.Helper()
	var channelID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT channel_id
		FROM model_revision_routes
		WHERE tenant_id = $1
		  AND model_revision_id = (SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2)
		  AND route_priority = $3`, fixture.tenantID, fixture.jobID, priority).Scan(&channelID); err != nil {
		t.Fatalf("load route channel: %v", err)
	}
	return channelID
}

func seedExecutionCandidateRoute(t *testing.T, fixture executionIntegrationFixture, priority, credentialPriority int) (string, string) {
	t.Helper()
	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	var modelRevisionID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load model revision for candidate route: %v", err)
	}
	statements := []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations, priority)
			 VALUES ($1, $2, $3, 'FAKE', 13, $4)`,
			[]any{channelID, fixture.tenantID, "Candidate Channel " + channelID, priority},
		},
		{
			`INSERT INTO provider_credentials (id, tenant_id, channel_id, name, priority) VALUES ($1, $2, $3, $4, $5)`,
			[]any{credentialID, fixture.tenantID, channelID, "Candidate Credential " + credentialID, credentialPriority},
		},
		{
			`INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, $3, $4, 'fake-image-candidate', 'fake/v1', '')`,
			[]any{fixture.tenantID, modelRevisionID, priority, channelID},
		},
	}
	for _, statement := range statements {
		if _, err := fixture.pool.Exec(context.Background(), statement.sql, statement.args...); err != nil {
			t.Fatalf("seed candidate route: %v", err)
		}
	}
	return channelID, credentialID
}
