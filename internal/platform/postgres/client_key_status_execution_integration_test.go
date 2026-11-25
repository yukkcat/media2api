package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	operatorapi "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	objectlocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/routing"
)

const clientKeyStatusOperatorToken = "key-status-integration-operator-token"

// Disabling admission must take effect at authentication and at the Intake
// transaction, without revoking work which the service already accepted.
func TestPostgresClientKeyStatusControlsAdmissionWithoutCancelingAcceptedJob(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	ctx := context.Background()
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := authenticator.Authenticate(ctx, fixture.clientToken)
	if err != nil {
		t.Fatalf("authenticate ACTIVE key: %v", err)
	}
	operator, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewClientKeyConfigManager(operator, idgen.NewULIDGenerator(harness.clock), fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	operatorHandler := newClientKeyStatusOperatorHandler(t, operator, manager)
	handler := newClientKeyStatusAsyncHandler(t, fixture.integrationFixture, authenticator, harness)

	beforeDisable := readExecutionPreparationState(t, fixture)
	disabled := requireClientKeyStatusResponse(t,
		performClientKeyStatusPatch(operatorHandler, principal, "DISABLED", 1))
	if disabled.Status != "DISABLED" || disabled.ConfigVersion != 2 {
		t.Fatalf("disabled key = %+v, want DISABLED/v2", disabled)
	}
	if disabled.Id != principal.ClientKeyID || disabled.TenantId != principal.TenantID {
		t.Fatalf("status PATCH returned incorrect public IDs: %+v", disabled)
	}
	stale := performClientKeyStatusPatch(operatorHandler, principal, "DISABLED", 1)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale same-status PATCH = %d, body = %s; want 409", stale.Code, stale.Body.String())
	}
	if afterDisable := readExecutionPreparationState(t, fixture); !reflect.DeepEqual(afterDisable, beforeDisable) {
		t.Fatalf("disabling key mutated accepted execution state:\nbefore: %+v\nafter: %+v", beforeDisable, afterDisable)
	}
	if _, err := authenticator.Authenticate(ctx, fixture.clientToken); !errors.Is(err, clientkey.ErrInvalid) {
		t.Fatalf("authenticate DISABLED key = %v, want invalid key", err)
	}

	// This principal was authenticated before the operator disabled the key.
	// The authoritative Intake lock must still prevent a new Job or residue.
	command := integrationCommand("idem-key-status-auth-window", "no new work while disabled")
	_, err = fixture.integrationFixture.module.CreateJob(ctx, principal, command)
	if fault, ok := intake.FaultFrom(err); !ok || fault.Kind != intake.FaultUnauthorized || fault.Code != "invalid_client_key" {
		t.Fatalf("pre-authenticated Intake while disabled = %v, want invalid_client_key", err)
	}
	denied := performClientKeyStatusCreate(handler, fixture.clientToken)
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("new HTTP request while disabled = %d, body = %s", denied.Code, denied.Body.String())
	}
	assertClientKeyStatusIntakeRows(t, fixture, 1)
	if afterRequests := readExecutionPreparationState(t, fixture); !reflect.DeepEqual(afterRequests, beforeDisable) {
		t.Fatalf("rejected requests mutated accepted execution state:\nbefore: %+v\nafter: %+v", beforeDisable, afterRequests)
	}

	// No worker work started before the disable. Preparation, upstream submit,
	// image storage and terminal finalization must all still succeed afterward.
	plan, err := harness.module.Prepare(ctx, fixture.work)
	if err != nil {
		t.Fatalf("prepare accepted Job with DISABLED key: %v", err)
	}
	completion := integrationCompletion(t)
	defer closeIntegrationCompletion(completion)
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted, Completion: completion,
	}}
	result, err := harness.module.Submit(ctx, plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatalf("execute accepted Job with DISABLED key: %v", err)
	}
	if result.Completion == nil || result.Completion.Plan.Action != execution.PlanFinalize || len(result.Completion.Result.Artifacts) != 2 {
		t.Fatalf("accepted Job completion = %+v, want two stored images and Finalize", result.Completion)
	}
	finalized, err := harness.module.Finalize(ctx, result.Completion.Plan)
	if err != nil {
		t.Fatalf("finalize accepted Job with DISABLED key: %v", err)
	}
	if finalized.JobStatus != job.StatusSucceeded || executor.SubmissionCount() != 1 {
		t.Fatalf("accepted Job = %s, provider calls = %d; want SUCCEEDED/1", finalized.JobStatus, executor.SubmissionCount())
	}
	var durableStatus, keyStatus string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT j.status, ck.status
		FROM jobs AS j
		JOIN client_keys AS ck ON ck.tenant_id = j.tenant_id AND ck.id = j.client_key_id
		WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&durableStatus, &keyStatus); err != nil {
		t.Fatal(err)
	}
	if durableStatus != string(job.StatusSucceeded) || keyStatus != "DISABLED" {
		t.Fatalf("durable Job/key status = %s/%s, want SUCCEEDED/DISABLED", durableStatus, keyStatus)
	}

	// Task execution and completion must not invalidate the
	// independent operator configuration version used to re-enable the key.
	enabled := requireClientKeyStatusResponse(t,
		performClientKeyStatusPatch(operatorHandler, principal, "ACTIVE", disabled.ConfigVersion))
	if enabled.Status != "ACTIVE" || enabled.ConfigVersion != 3 {
		t.Fatalf("enabled key = %+v, want ACTIVE/v3", enabled)
	}
	listRequest := httptest.NewRequest(http.MethodGet, "/operator/v1/tenants/"+principal.TenantID+"/client-keys", nil)
	listRequest.Header.Set("Authorization", "Bearer "+clientKeyStatusOperatorToken)
	listed := httptest.NewRecorder()
	operatorHandler.ServeHTTP(listed, listRequest)
	if listed.Code != http.StatusOK {
		t.Fatalf("list Client Keys = %d, body = %s", listed.Code, listed.Body.String())
	}
	var page operatorapi.ClientKeyPage
	if err := json.Unmarshal(listed.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Id != principal.ClientKeyID || page.Data[0].Status != "ACTIVE" ||
		page.Data[0].ConfigVersion != enabled.ConfigVersion {
		t.Fatalf("Client Key catalog does not reflect status PATCH: %s", listed.Body.String())
	}
	if _, err := authenticator.Authenticate(ctx, fixture.clientToken); err != nil {
		t.Fatalf("authenticate re-enabled key: %v", err)
	}
	accepted := performClientKeyStatusCreate(handler, fixture.clientToken)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("new HTTP request after enable = %d, body = %s", accepted.Code, accepted.Body.String())
	}
	assertClientKeyStatusIntakeRows(t, fixture, 2)
	// A later request from the re-enabled key creates another independent Job.
	retried, err := fixture.integrationFixture.module.CreateJob(ctx, principal, command)
	if err != nil {
		t.Fatalf("retry rejected Intake after enable = %+v, error = %v", retried, err)
	}
	assertClientKeyStatusIntakeRows(t, fixture, 3)
}

func newClientKeyStatusOperatorHandler(t *testing.T, repository *OperatorRepository, manager *controlplane.ClientKeyConfigManagerImpl) http.Handler {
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
		slog.New(slog.NewTextHandler(io.Discard, nil)), operatorhttp.Options{ClientKeyConfigManager: manager})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func performClientKeyStatusPatch(handler http.Handler, principal intake.AuthenticatedClient, status string, version int64) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPatch,
		"/operator/v1/tenants/"+principal.TenantID+"/client-keys/"+principal.ClientKeyID+"/status",
		strings.NewReader(`{"status":"`+status+`","expected_version":`+strconv.FormatInt(version, 10)+`}`))
	request.Header.Set("Authorization", "Bearer "+clientKeyStatusOperatorToken)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func requireClientKeyStatusResponse(t *testing.T, response *httptest.ResponseRecorder) operatorapi.ClientKey {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("status PATCH = %d, body = %s; want 200", response.Code, response.Body.String())
	}
	var key operatorapi.ClientKey
	if err := json.Unmarshal(response.Body.Bytes(), &key); err != nil {
		t.Fatal(err)
	}
	return key
}

func newClientKeyStatusAsyncHandler(t *testing.T, fixture integrationFixture, authenticator *ClientKeyAuthenticator, harness artifactIntegrationHarness) http.Handler {
	t.Helper()
	repository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := objectlocal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	controller, err := jobcontrol.NewModule(repository, objects, idgen.NewULIDGenerator(harness.clock), harness.clock,
		jobcontrol.Config{ObjectStoreName: "local"})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := unifiedasyncin.NewHandler(fixture.module, controller, authenticator,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func performClientKeyStatusCreate(handler http.Handler, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{
		"model":"image-pro","media_kind":"image","operation":"generate",
		"input":{"prompt":"HTTP admission after key status change"},
		"output":{"count":2,"aspect_ratio":"1:1","quality":"standard","delivery":"url"}
	}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "idem-key-status-http-request")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertClientKeyStatusIntakeRows(t *testing.T, fixture executionIntegrationFixture, wantJobs int) {
	t.Helper()
	var jobs int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE tenant_id = $1`, fixture.tenantID).
		Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != wantJobs {
		t.Fatalf("Job rows = %d, want %d", jobs, wantJobs)
	}
}
