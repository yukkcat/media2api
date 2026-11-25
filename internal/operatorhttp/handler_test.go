package operatorhttp

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/routing"
)

const (
	testOperatorToken    = "0123456789abcdef0123456789abcdef"
	testOperatorTenant   = "ten_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testOperatorRevision = "mr_01ARZ3NDEKTSV4RRFFQ69G5FB0"
)

type catalogStub struct {
	listTenants     func(context.Context, controlplane.PageRequest) (controlplane.Page[controlplane.Tenant], error)
	listClientKeys  func(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ClientKey], error)
	listCredentials func(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.Credential], error)
}

func (stub catalogStub) ListTenants(ctx context.Context, request controlplane.PageRequest) (controlplane.Page[controlplane.Tenant], error) {
	if stub.listTenants == nil {
		return controlplane.Page[controlplane.Tenant]{Data: []controlplane.Tenant{}}, nil
	}
	return stub.listTenants(ctx, request)
}

func (stub catalogStub) ListClientKeys(ctx context.Context, request controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ClientKey], error) {
	if stub.listClientKeys != nil {
		return stub.listClientKeys(ctx, request)
	}
	return controlplane.Page[controlplane.ClientKey]{Data: []controlplane.ClientKey{}}, nil
}

func (catalogStub) ListPublicModels(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.PublicModel], error) {
	return controlplane.Page[controlplane.PublicModel]{Data: []controlplane.PublicModel{}}, nil
}

func (catalogStub) ListModelRevisions(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.ModelRevision], error) {
	return controlplane.Page[controlplane.ModelRevision]{Data: []controlplane.ModelRevision{}}, nil
}

func (catalogStub) ListChannels(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.Channel], error) {
	return controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{}}, nil
}

func (stub catalogStub) ListCredentials(ctx context.Context, request controlplane.ChildPageRequest) (controlplane.Page[controlplane.Credential], error) {
	if stub.listCredentials == nil {
		return controlplane.Page[controlplane.Credential]{Data: []controlplane.Credential{}}, nil
	}
	return stub.listCredentials(ctx, request)
}

func (catalogStub) ListRoutes(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.Route], error) {
	return controlplane.Page[controlplane.Route]{Data: []controlplane.Route{}}, nil
}

type simulatorStub struct {
	simulate func(context.Context, controlplane.SimulationRequest) (controlplane.Simulation, error)
}

func (stub simulatorStub) Simulate(ctx context.Context, request controlplane.SimulationRequest) (controlplane.Simulation, error) {
	if stub.simulate == nil {
		return controlplane.Simulation{TenantID: request.TenantID, ModelRevisionID: request.ModelRevisionID, PolicyRevision: routing.PolicyRevision, SelectionSeed: request.SelectionSeed, Outcome: routing.SimulationUnavailable, Evaluations: []controlplane.RouteEvaluation{}, Exclusions: []controlplane.RouteExclusion{}, UnavailableReason: "none"}, nil
	}
	return stub.simulate(ctx, request)
}

func TestHandlerRequiresExactlyOneValidBearerToken(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	handler := newTestHandler(t, catalogStub{listTenants: func(context.Context, controlplane.PageRequest) (controlplane.Page[controlplane.Tenant], error) {
		calls.Add(1)
		return controlplane.Page[controlplane.Tenant]{Data: []controlplane.Tenant{}}, nil
	}}, simulatorStub{}, Options{})

	tests := []struct {
		name    string
		headers []string
		status  int
	}{
		{name: "missing", status: http.StatusUnauthorized},
		{name: "wrong scheme", headers: []string{"Basic " + testOperatorToken}, status: http.StatusUnauthorized},
		{name: "wrong token", headers: []string{"Bearer 0123456789abcdef0123456789abcdeg"}, status: http.StatusUnauthorized},
		{name: "duplicate", headers: []string{"Bearer " + testOperatorToken, "Bearer " + testOperatorToken}, status: http.StatusUnauthorized},
		{name: "valid", headers: []string{"bearer " + testOperatorToken}, status: http.StatusOK},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/operator/v1/tenants", nil)
			for _, value := range test.headers {
				request.Header.Add("Authorization", value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			if response.Header().Get("x-request-id") == "" || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("response headers = %v", response.Header())
			}
		})
	}
	if calls.Load() != 1 {
		t.Fatalf("Catalog calls = %d, want 1", calls.Load())
	}
}

func TestHandlerPreservesProviderOptionIntegerPrecision(t *testing.T) {
	t.Parallel()

	captured := make(chan media.Request, 1)
	handler := newTestHandler(t, catalogStub{}, simulatorStub{simulate: func(_ context.Context, request controlplane.SimulationRequest) (controlplane.Simulation, error) {
		captured <- request.Request
		return controlplane.Simulation{TenantID: request.TenantID, ModelRevisionID: request.ModelRevisionID, PolicyRevision: routing.PolicyRevision, SelectionSeed: request.SelectionSeed, Outcome: routing.SimulationUnavailable, Evaluations: []controlplane.RouteEvaluation{}, Exclusions: []controlplane.RouteExclusion{}, UnavailableReason: "no route"}, nil
	}}, Options{})
	body := `{"selection_seed":"stable","request":{"kind":"image","operation":"generate","public_model_id":"image-pro","prompt":"precision","output":{"count":1},"provider_options":{"seed":9007199254740993}}}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/model-revisions/"+testOperatorRevision+"/route-simulations", strings.NewReader(body))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	request := <-captured
	if request.RequestID != "operator-route-simulation" {
		t.Fatalf("request ID = %q", request.RequestID)
	}
	if got := string(request.ProviderOptions["seed"]); got != "9007199254740993" {
		t.Fatalf("provider option = %s", got)
	}
}

func TestHandlerReportsUnavailableProviderHealthAsServiceUnavailable(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(t, catalogStub{}, simulatorStub{simulate: func(context.Context, controlplane.SimulationRequest) (controlplane.Simulation, error) {
		return controlplane.Simulation{}, providerhealth.ErrProjectionNotReady
	}}, Options{})
	body := `{"selection_seed":"stable","request":{"kind":"image","operation":"generate","public_model_id":"image-pro","prompt":"health","output":{"count":1}}}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/model-revisions/"+testOperatorRevision+"/route-simulations", strings.NewReader(body))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"provider_health_unavailable"`) {
		t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestRouteSimulationMappingPreservesProviderHealthEvidence(t *testing.T) {
	t.Parallel()

	capturedAt := time.Date(2026, time.September, 3, 3, 4, 5, 0, time.UTC)
	retryAt := capturedAt.Add(time.Minute)
	source := controlplane.Simulation{
		HealthApplied: true, HealthGeneration: "health-generation-7", HealthCapturedAt: &capturedAt, RetryAt: &retryAt,
		Evaluations: []controlplane.RouteEvaluation{{
			Outcome:              routing.EvaluationCredentialCooldown,
			CredentialCandidates: []controlplane.RouteCredentialCandidate{},
			CredentialCooldowns: []controlplane.RouteCredentialCooldown{{
				Candidate: controlplane.RouteCredentialCandidate{CredentialID: "cred_01ARZ3NDEKTSV4RRFFQ69G5FB2"},
				Cooldown:  controlplane.RouteCooldownEvidence{Signal: providerhealth.SignalRateLimited, Until: retryAt, LastSequence: 19},
			}},
		}},
	}
	mapped := toRouteSimulation(source)
	if !mapped.HealthApplied || mapped.HealthGeneration == nil || *mapped.HealthGeneration != "health-generation-7" ||
		mapped.HealthCapturedAt == nil || !mapped.HealthCapturedAt.Equal(capturedAt) || mapped.RetryAt == nil || !mapped.RetryAt.Equal(retryAt) {
		t.Fatalf("mapped Provider Health metadata = %+v", mapped)
	}
	if len(mapped.Evaluations) != 1 || len(mapped.Evaluations[0].CredentialCooldowns) != 1 ||
		mapped.Evaluations[0].CredentialCooldowns[0].Cooldown.Signal != "RATE_LIMITED" ||
		mapped.Evaluations[0].CredentialCooldowns[0].Cooldown.LastSequence != 19 {
		t.Fatalf("mapped Provider Health evidence = %+v", mapped.Evaluations)
	}
}

func TestHandlerAcceptsShortestValidKeysetCursor(t *testing.T) {
	t.Parallel()

	const cursor = "ck_01ARZ3NDEKTSV4RRFFQ69G5FAX"
	handler := newTestHandler(t, catalogStub{listClientKeys: func(_ context.Context, request controlplane.ScopedPageRequest) (controlplane.Page[controlplane.ClientKey], error) {
		if request.After != cursor {
			t.Fatalf("after = %q", request.After)
		}
		return controlplane.Page[controlplane.ClientKey]{Data: []controlplane.ClientKey{}}, nil
	}}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/client-keys?after="+cursor, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestHandlerRejectsOversizedBody(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	body := `{"selection_seed":"stable","request":{"kind":"image","operation":"generate","public_model_id":"image-pro","prompt":"` + strings.Repeat("x", int(maxRequestBodyBytes)) + `","output":{"count":1}}}`
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/model-revisions/"+testOperatorRevision+"/route-simulations", strings.NewReader(body))
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestHandlerRejectsCapacityWithoutQueueing(t *testing.T) {
	t.Parallel()

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	handler := newTestHandler(t, catalogStub{listTenants: func(context.Context, controlplane.PageRequest) (controlplane.Page[controlplane.Tenant], error) {
		started <- struct{}{}
		<-release
		return controlplane.Page[controlplane.Tenant]{Data: []controlplane.Tenant{}}, nil
	}}, simulatorStub{}, Options{MaxConcurrentRequests: 1})

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- performAuthorized(handler, http.MethodGet, "/operator/v1/tenants", nil)
	}()
	<-started
	second := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants", nil)
	if second.Code != http.StatusServiceUnavailable || second.Header().Get("Retry-After") != "1" {
		t.Fatalf("second response = %d, headers = %v, body = %s", second.Code, second.Header(), second.Body.String())
	}
	close(release)
	if first := <-firstDone; first.Code != http.StatusOK {
		t.Fatalf("first response = %d, body = %s", first.Code, first.Body.String())
	}
}

func TestNewHandlerRejectsWeakToken(t *testing.T) {
	t.Parallel()

	_, err := NewHandler(catalogStub{}, simulatorStub{}, "too-short", slog.Default())
	if err == nil {
		t.Fatal("NewHandler accepted a weak Operator token")
	}
	_, err = NewHandler(catalogStub{}, simulatorStub{}, testOperatorToken+" ", slog.Default())
	if err == nil {
		t.Fatal("NewHandler accepted whitespace in the Operator token")
	}
}

func newTestHandler(t *testing.T, catalog controlplane.CatalogReader, simulator controlplane.RouteSimulator, options Options) http.Handler {
	t.Helper()
	handler, err := NewHandler(catalog, simulator, testOperatorToken, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func performAuthorized(handler http.Handler, method, target string, body io.Reader) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, body)
	request.Header.Set("Authorization", "Bearer "+testOperatorToken)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

var _ controlplane.CatalogReader = catalogStub{}
var _ controlplane.RouteSimulator = simulatorStub{}
