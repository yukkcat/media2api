package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/routing"
)

// Configuration disable is enforced at route selection and fresh Submit
// resolution. It cannot revoke an Executor already resolved by a Worker.
func TestPostgresProviderStatusControlsRoutingAndFrozenAttemptExecution(t *testing.T) {
	for _, kind := range []string{"channel", "credential"} {
		t.Run(kind, func(t *testing.T) {
			base := newIntegrationFixture(t)
			var submits, polls atomic.Int32
			imageBytes := compositionPNG(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Header.Get("Authorization") != "Bearer "+compositionOpenAIAPIKey {
					http.Error(writer, "invalid authentication", http.StatusUnauthorized)
					return
				}
				switch request.Method + " " + request.URL.Path {
				case "POST /images/generations":
					submits.Add(1)
					_, _ = io.WriteString(writer, `{"task_id":"status-task","status":"queued"}`)
				case "GET /images/tasks/status-task":
					polls.Add(1)
					encoded := base64.StdEncoding.EncodeToString(imageBytes)
					_ = json.NewEncoder(writer).Encode(map[string]any{"status": "completed", "data": []any{
						map[string]string{"b64_json": encoded}, map[string]string{"b64_json": encoded},
					}})
				default:
					http.NotFound(writer, request)
				}
			}))
			defer upstream.Close()
			keyring := seedOpenAICompositionRoute(t, base, upstream.URL)
			command := integrationCommand("provider-status-execution", "status lifecycle")
			command.CanonicalRequest.ProviderOptions = nil
			command.CanonicalRequest.Output.Width = 1024
			command.CanonicalRequest.Output.Height = 1024
			created, err := base.module.CreateJob(context.Background(), base.client, command)
			if err != nil {
				t.Fatal(err)
			}
			repository, err := NewExecutionRepository(base.pool, ExecutionRepositoryConfig{})
			if err != nil {
				t.Fatal(err)
			}
			fixture := executionIntegrationFixture{integrationFixture: base, repository: repository,
				jobID: strings.TrimPrefix(created.Job.ID, "job_"), now: created.Job.UpdatedAt.Add(time.Minute)}
			fixture.work = latestExecutionWork(t, fixture)
			harness := newArtifactIntegrationHarness(t, fixture, nil)
			resolver, err := NewProviderResolver(base.pool, ProviderResolverConfig{Keyring: keyring})
			if err != nil {
				t.Fatal(err)
			}
			operator, err := NewOperatorRepository(base.pool)
			if err != nil {
				t.Fatal(err)
			}
			// Status management needs neither plaintext nor the master key.
			manager, err := controlplane.NewProviderConfigManager(operator, idgen.NewULIDGenerator(harness.clock), nil, "v1")
			if err != nil {
				t.Fatal(err)
			}
			operatorHandler := newProviderStatusOperatorHandler(t, operator, manager)
			ctx := context.Background()
			plan, err := harness.module.Prepare(ctx, fixture.work)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := plan.ProviderExecution()
			if err != nil {
				t.Fatal(err)
			}
			patch := func(status string, version int64) {
				t.Helper()
				before := readExecutionPreparationState(t, fixture)
				path := "/operator/v1/tenants/ten_" + base.tenantID + "/channels/chn_" + snapshot.ChannelID
				if kind == "credential" {
					// Key pool endpoints are removed. Exercise the internal lifecycle
					// retained for credential replacement and frozen task recovery.
					record, err := operator.UpdateCredentialStatus(ctx, controlplane.CredentialStatusUpdate{
						TenantID: base.tenantID, ChannelID: snapshot.ChannelID, CredentialID: snapshot.CredentialID,
						Status: status, ExpectedVersion: version, Actor: "integration",
					})
					if err != nil || record.Status != status || record.ConfigVersion != version+1 {
						t.Fatalf("internal credential transition = %+v, %v", record, err)
					}
					if after := readExecutionPreparationState(t, fixture); !reflect.DeepEqual(before, after) {
						t.Fatalf("credential transition mutated execution: before %+v, after %+v", before, after)
					}
					return
				}
				request := httptest.NewRequest(http.MethodPatch, path+"/status", strings.NewReader(`{"status":"`+status+`","expected_version":`+strconv.FormatInt(version, 10)+`}`))
				request.Header.Set("Authorization", "Bearer "+clientKeyStatusOperatorToken)
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				operatorHandler.ServeHTTP(response, request)
				var result struct {
					Status  string `json:"status"`
					Version int64  `json:"config_version"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK || result.Status != status || result.Version != version+1 {
					t.Fatalf("status PATCH = %d, %s, decode %v", response.Code, response.Body.String(), err)
				}
				if after := readExecutionPreparationState(t, fixture); !reflect.DeepEqual(before, after) {
					t.Fatalf("status PATCH mutated execution: before %+v, after %+v", before, after)
				}
			}
			assertRoute := func(enabled bool) {
				t.Helper()
				candidates, err := NewRoutingRepository(base.pool)
				if err != nil {
					t.Fatal(err)
				}
				channels, err := candidates.ListChannelCandidates(ctx, routing.ChannelCandidateQuery{TenantID: base.tenantID, ModelRevisionID: plan.Job.ModelRevisionID, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				credentials, err := candidates.ListCredentialCandidates(ctx, routing.CredentialCandidateQuery{TenantID: base.tenantID, ChannelID: snapshot.ChannelID, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				wantChannels, wantCredentials := 1, 1
				if !enabled && kind == "channel" {
					wantChannels = 0
				}
				if !enabled && kind == "credential" {
					wantCredentials = 0
				}
				if len(channels) != wantChannels || len(credentials) != wantCredentials {
					t.Fatalf("route candidates = %d/%d, want %d/%d", len(channels), len(credentials), wantChannels, wantCredentials)
				}
			}
			assertRoute(true)
			patch("DISABLED", 1)
			assertRoute(false)
			if _, err := resolver.Resolve(ctx, snapshot); !errors.Is(err, provider.ErrExecutorUnavailable) {
				t.Fatalf("Submit after disable = %v, want unavailable", err)
			}
			resumed, err := harness.module.Prepare(ctx, latestExecutionWork(t, fixture))
			if err != nil || resumed.Action != execution.PlanSubmit || !reflect.DeepEqual(resumed.Attempt.Route, plan.Attempt.Route) || resumed.Attempt.ID != plan.Attempt.ID {
				t.Fatalf("frozen Attempt unexpectedly rerouted: %+v, %v", resumed, err)
			}
			if submits.Load() != 0 {
				t.Fatal("disabled Submit reached upstream")
			}
			patch("ACTIVE", 2)
			assertRoute(true)
			cachedExecutor, err := resolver.Resolve(ctx, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			patch("DISABLED", 3)
			// Explicitly pin the concurrency boundary: disable cannot revoke
			// the worker-owned Executor obtained before the change committed.
			permits := newIntegrationPermitStore()
			submitted, err := harness.module.Submit(ctx, plan, cachedExecutor, permits)
			if err != nil || submitted.Submission.Disposition != provider.SubmissionAccepted {
				t.Fatalf("already-resolved Submit = %+v, %v", submitted, err)
			}
			for _, purpose := range []provider.ResolutionPurpose{provider.ResolutionPoll, provider.ResolutionCancel, provider.ResolutionReconcile} {
				if _, err := resolver.ResolveFor(ctx, provider.ResolutionRequest{Purpose: purpose, Execution: snapshot}); err != nil {
					t.Fatalf("%s for disabled existing operation: %v", purpose, err)
				}
			}
			harness.clock.Advance(time.Minute)
			pollPlan, err := harness.module.Prepare(ctx, latestExecutionWork(t, fixture))
			if err != nil || pollPlan.Action != execution.PlanPoll {
				t.Fatalf("prepare poll = %+v, %v", pollPlan, err)
			}
			pollExecutor, err := resolver.ResolveFor(ctx, provider.ResolutionRequest{Purpose: provider.ResolutionPoll, Execution: snapshot})
			if err != nil {
				t.Fatal(err)
			}
			polled, err := harness.module.Poll(ctx, pollPlan, pollExecutor, permits)
			if err != nil || polled.Completion == nil {
				t.Fatalf("poll disabled operation = %+v, %v", polled, err)
			}
			finalized, err := harness.module.Finalize(ctx, polled.Completion.Plan)
			if err != nil || finalized.JobStatus != job.StatusSucceeded || submits.Load() != 1 || polls.Load() != 1 {
				t.Fatalf("finalize = %+v, %v, upstream submit/poll = %d/%d", finalized, err, submits.Load(), polls.Load())
			}
			patch("ACTIVE", 4)
			assertRoute(true)
		})
	}
}

func newProviderStatusOperatorHandler(t *testing.T, repository *OperatorRepository, manager *controlplane.ProviderConfigManager) http.Handler {
	t.Helper()
	catalog, err := controlplane.NewCatalog(repository)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := NewRoutingRepository(repository.pool)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := routing.NewModule(providerbuiltin.DefaultCatalog(), routing.DefaultModuleConfig())
	if err != nil {
		t.Fatal(err)
	}
	simulator, err := controlplane.NewSimulator(routes, candidates)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := operatorhttp.NewHandler(catalog, simulator, clientKeyStatusOperatorToken,
		slog.New(slog.NewTextHandler(io.Discard, nil)), operatorhttp.Options{ProviderConfigManager: manager})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
