package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/clienttemplatecatalog"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

// TestPostgresRetiredClientTemplateReplaysWithoutNewPaidFacts proves the
// production lifecycle rather than only the in-memory Catalog behavior. The
// retired revision remains reachable solely so Intake can find an exact prior
// idempotency claim and Job Control can render or cancel that frozen identity.
func TestPostgresRetiredClientTemplateReplaysWithoutNewPaidFacts(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	template := testClientRepositoryTemplate(t, "retired-runtime-v1")

	manager := newClientTemplateRuntimeManager(t, fixture)
	definition, err := template.DefinitionJSON()
	if err != nil {
		t.Fatalf("encode Client Template definition: %v", err)
	}
	if _, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{
		Definition: definition,
		Actor:      "integration-test",
		Reason:     "exercise retired replay behavior",
	}); err != nil {
		t.Fatalf("CreateDraft() error: %v", err)
	}
	if _, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{
		Revision: template.Revision(),
		Actor:    "integration-test",
		Reason:   "enable Client Template runtime",
	}); err != nil {
		t.Fatalf("Publish() error: %v", err)
	}

	catalog := newClientTemplateRuntimeCatalog(t, fixture)
	handler := newClientTemplateRuntimeHandler(t, fixture, catalog)
	const (
		idempotencyKey = "retired-template-original-key-0001"
		originalBody   = `{"model":"image-pro","prompt":"the original durable request"}`
	)
	created := performClientTemplateRuntimeRequest(t, handler, fixture.clientToken, http.MethodPost,
		"/v1/custom/"+template.Revision()+"/jobs", idempotencyKey, originalBody)
	if created.Code != http.StatusAccepted {
		t.Fatalf("initial custom Job = status:%d headers:%v body:%s", created.Code, created.Header(), created.Body.String())
	}
	jobID := clientTemplateRuntimeJobID(t, created)
	assertClientTemplateRuntimeFacts(t, fixture, 1, 1)

	if _, err := manager.Retire(ctx, controlplane.RetireClientProtocolTemplateRequest{
		Revision: template.Revision(),
		Actor:    "integration-test",
		Reason:   "stop new Client Protocol Jobs",
	}); err != nil {
		t.Fatalf("Retire() error: %v", err)
	}
	if err := catalog.Refresh(ctx); err != nil {
		t.Fatalf("refresh retired Client Template Catalog: %v", err)
	}
	if resolved, createAllowed, found := catalog.ResolveForIntake(template.Revision()); !found || createAllowed || resolved == nil {
		t.Fatalf("retired Client Template Catalog = template:%v create:%t found:%t", resolved, createAllowed, found)
	}

	// Historical reads still carry the frozen Client Protocol identity.
	read := performClientTemplateRuntimeRequest(t, handler, fixture.clientToken, http.MethodGet,
		"/v1/custom/"+template.Revision()+"/jobs/"+jobID, "", "")
	if read.Code != http.StatusOK || clientTemplateRuntimeJobID(t, read) != jobID {
		t.Fatalf("retired historical GET = status:%d headers:%v body:%s", read.Code, read.Header(), read.Body.String())
	}

	// Retirement blocks every new POST, regardless of a client-supplied key.
	replayed := performClientTemplateRuntimeRequest(t, handler, fixture.clientToken, http.MethodPost,
		"/v1/custom/"+template.Revision()+"/jobs", idempotencyKey, originalBody)
	assertClientTemplateRuntimeFailure(t, replayed, http.StatusNotFound, "template_not_found")
	assertClientTemplateRuntimeFacts(t, fixture, 1, 1)

	// A different idempotency key must not create a Job, provider reservation,
	// outbox event, or a new idempotency record through a retired revision.
	newKey := performClientTemplateRuntimeRequest(t, handler, fixture.clientToken, http.MethodPost,
		"/v1/custom/"+template.Revision()+"/jobs", "retired-template-new-key-0001", `{"model":"image-pro","prompt":"must not be admitted"}`)
	assertClientTemplateRuntimeFailure(t, newKey, http.StatusNotFound, "template_not_found")
	assertClientTemplateRuntimeFacts(t, fixture, 1, 1)

	// Retiring a Template never strands historical Job Control operations.
	canceled := performClientTemplateRuntimeRequest(t, handler, fixture.clientToken, http.MethodPost,
		"/v1/custom/"+template.Revision()+"/jobs/"+jobID+"/cancel", "", "")
	if canceled.Code != http.StatusConflict || clientTemplateRuntimeJobID(t, canceled) != jobID {
		t.Fatalf("retired historical cancel = status:%d headers:%v body:%s", canceled.Code, canceled.Header(), canceled.Body.String())
	}
	assertClientTemplateRuntimeFacts(t, fixture, 1, 1)
}

func newClientTemplateRuntimeManager(t *testing.T, fixture integrationFixture) *controlplane.ClientProtocolTemplateManager {
	t.Helper()
	store, err := NewClientProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatalf("build Client Template control repository: %v", err)
	}
	manager, err := controlplane.NewClientProtocolTemplateManager(store)
	if err != nil {
		t.Fatalf("build Client Template manager: %v", err)
	}
	return manager
}

func newClientTemplateRuntimeCatalog(t *testing.T, fixture integrationFixture) *clienttemplatecatalog.Module {
	t.Helper()
	loader, err := NewClientProtocolTemplateRepository(fixture.pool)
	if err != nil {
		t.Fatalf("build Client Template catalog loader: %v", err)
	}
	initial, err := loader.LoadCatalog(context.Background())
	if err != nil {
		t.Fatalf("load published Client Template catalog: %v", err)
	}
	catalog, err := clienttemplatecatalog.New(clienttemplatecatalog.Config{
		RefreshInterval: time.Second,
		RefreshTimeout:  time.Second,
	}, initial, loader, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("build Client Template Catalog Module: %v", err)
	}
	return catalog
}

func newClientTemplateRuntimeHandler(t *testing.T, fixture integrationFixture, catalog customin.Catalog) http.Handler {
	t.Helper()
	var logs bytes.Buffer
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	objects, err := objectstorelocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("build local Object Store: %v", err)
	}
	jobRepository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
	if err != nil {
		t.Fatalf("build Job Control Repository: %v", err)
	}
	source := fixture.clock
	controller, err := jobcontrol.NewModule(jobRepository, objects, idgen.NewULIDGenerator(source), source, jobcontrol.Config{ObjectStoreName: "local"})
	if err != nil {
		t.Fatalf("build Job Control Module: %v", err)
	}
	waiter, err := nativebridge.New(controller, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("build Native Bridge: %v", err)
	}
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatalf("build Client Key authenticator: %v", err)
	}
	admission, err := clienthttp.NewAdmission(4)
	if err != nil {
		t.Fatalf("build Client Protocol admission: %v", err)
	}
	handler, err := customin.NewHandler(
		fixture.module,
		controller,
		waiter,
		catalog,
		authenticator,
		slog.New(slog.NewTextHandler(&logs, nil)),
		customin.HandlerOptions{
			MaxConcurrentRequests:       4,
			MaxRequestBodyBytes:         1 << 20,
			MaxRequestBodyInFlightBytes: 1 << 20,
			Admission:                   admission,
		},
	)
	if err != nil {
		t.Fatalf("build Custom Client Protocol handler: %v", err)
	}
	return handler
}

func performClientTemplateRuntimeRequest(t *testing.T, handler http.Handler, token, method, path, idempotencyKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	var input io.Reader
	if body != "" {
		input = bytes.NewBufferString(body)
	}
	request := httptest.NewRequest(method, path, input)
	request.Header.Set("Authorization", "Bearer "+token)
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func clientTemplateRuntimeJobID(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode custom Client Template response: %v; body=%s", err, response.Body.String())
	}
	if body.ID == "" {
		t.Fatalf("custom Client Template response has no Job ID: headers=%v body=%s", response.Header(), response.Body.String())
	}
	if headerID := response.Header().Get("X-Media2API-Job-ID"); headerID != body.ID {
		t.Fatalf("custom Client Template Job ID header = %q, body = %q", headerID, body.ID)
	}
	return body.ID
}

func assertClientTemplateRuntimeFailure(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("custom Client Template failure status = %d, want %d; body=%s", response.Code, status, response.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode custom Client Template failure: %v; body=%s", err, response.Body.String())
	}
	if body.Error.Code != code {
		t.Fatalf("custom Client Template failure code = %q, want %q; body=%s", body.Error.Code, code, response.Body.String())
	}
}

func assertClientTemplateRuntimeFacts(t *testing.T, fixture integrationFixture, jobs, outbox int64) {
	t.Helper()
	var got struct {
		Jobs   int64
		Outbox int64
	}
	err := fixture.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM jobs WHERE tenant_id = $1),
    (SELECT count(*) FROM outbox_events WHERE tenant_id = $1)
`, fixture.tenantID).Scan(&got.Jobs, &got.Outbox)
	if err != nil {
		t.Fatalf("load retired Client Template durable facts: %v", err)
	}
	if got.Jobs != jobs || got.Outbox != outbox {
		t.Fatalf("retired Client Template durable facts = %+v, want jobs:%d outbox:%d", got, jobs, outbox)
	}
}
