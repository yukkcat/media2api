package unifiedasyncin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/intake/memory"
	"github.com/yukkcat/media2api/internal/media"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	"github.com/yukkcat/media2api/internal/testkit"
)

var publicJobIDPattern = regexp.MustCompile(`^job_[0-9A-HJKMNP-TV-Z]{26}$`)

func TestCreateJobHTTPCommitsEachSubmission(t *testing.T) {
	t.Parallel()

	handler, repository, _ := newHTTPFixture(t, 1_000)
	body := `{
		"model":"image-pro",
		"media_kind":"image",
		"operation":"generate",
		"input":{"prompt":"a durable lighthouse"},
		"output":{"count":2,"aspect_ratio":"1:1","quality":"standard","delivery":"url"},
		"provider_options":{"seed":9007199254740993},
		"metadata":{"source":"http-test"}
	}`

	first := performCreate(t, handler, "m2a_live_test", "idem-http-0001", body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, want %d; body=%s", first.Code, http.StatusAccepted, first.Body.String())
	}
	if first.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("unexpected Idempotency-Replayed header = %q", first.Header().Get("Idempotency-Replayed"))
	}
	var created generated.Job
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created Job: %v", err)
	}
	if !publicJobIDPattern.MatchString(created.Id) {
		t.Fatalf("Job ID = %q, want public Job ID", created.Id)
	}
	if first.Header().Get("Location") != "/v1/jobs/"+created.Id {
		t.Fatalf("Location = %q", first.Header().Get("Location"))
	}
	if created.Status != generated.JobStatusQUEUED {
		t.Fatalf("created Job = %+v", created)
	}

	second := performCreate(t, handler, "m2a_live_test", "idem-http-0001", body)
	if second.Code != http.StatusAccepted {
		t.Fatalf("second status = %d, want %d; body=%s", second.Code, http.StatusAccepted, second.Body.String())
	}
	if second.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("unexpected second Idempotency-Replayed = %q", second.Header().Get("Idempotency-Replayed"))
	}
	var replayed generated.Job
	if err := json.Unmarshal(second.Body.Bytes(), &replayed); err != nil {
		t.Fatalf("decode second Job: %v", err)
	}
	if replayed.Id == created.Id {
		t.Fatalf("second Job reused first ID %q", created.Id)
	}

	stats := repository.Stats()
	if stats.Jobs != 2 || stats.Events != 2 || stats.Outbox != 2 {
		t.Fatalf("Repository stats = %+v", stats)
	}
}

func TestCreateJobHTTPAcceptsURLForDurablePreparationWhenEnabled(t *testing.T) {
	t.Parallel()

	handler, repository, _ := newHTTPFixtureWithURLPreparation(t, 1_000)
	body := `{"model":"image-pro","media_kind":"image","operation":"edit","input":{"prompt":"edit remote input","artifacts":[{"url":"https://cdn.example.test/input.png"}]}}`
	response := performCreate(t, handler, "m2a_live_test", "idem-url-preparation-0001", body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusAccepted, response.Body.String())
	}
	var created generated.Job
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created Job: %v", err)
	}
	if created.Status != generated.JobStatusPREPARINGINPUTS {
		t.Fatalf("created Job status = %q, want %q", created.Status, generated.JobStatusPREPARINGINPUTS)
	}
	stats := repository.Stats()
	if stats.Jobs != 1 || stats.Events != 1 || stats.Outbox != 1 {
		t.Fatalf("Repository stats = %+v", stats)
	}
}

func TestCreateJobHTTPErrorMapping(t *testing.T) {
	t.Parallel()

	validBody := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"valid"}}`

	t.Run("unauthorized", func(t *testing.T) {
		t.Parallel()
		handler, _, _ := newHTTPFixture(t, 1_000)
		response := performCreate(t, handler, "wrong", "idem-auth-0001", validBody)
		assertAPIError(t, response, http.StatusUnauthorized, "invalid_client_key")
	})

	t.Run("OpenAPI validation", func(t *testing.T) {
		t.Parallel()
		handler, repository, _ := newHTTPFixture(t, 1_000)
		body := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"valid"},"unknown":true}`
		response := performCreate(t, handler, "m2a_live_test", "idem-schema-0001", body)
		assertAPIError(t, response, http.StatusBadRequest, "invalid_request")
		if repository.Stats().Jobs != 0 {
			t.Fatal("unexpected acceptance facts")
		}
	})

	t.Run("model capability", func(t *testing.T) {
		t.Parallel()
		handler, _, _ := newHTTPFixture(t, 1_000)
		body := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"valid"},"output":{"count":5}}`
		response := performCreate(t, handler, "m2a_live_test", "idem-capability-0002", body)
		assertAPIError(t, response, http.StatusUnprocessableEntity, "unsupported_model_capability")
	})

	t.Run("pending requests do not impose a Key limit", func(t *testing.T) {
		handler, repository, _ := newHTTPFixture(t, 1_000)
		for _, id := range []string{"no-key-cap-first", "no-key-cap-second"} {
			response := performCreate(t, handler, "m2a_live_test", id, validBody)
			if response.Code != http.StatusAccepted {
				t.Fatalf("create status=%d", response.Code)
			}
		}
		if repository.Stats().Jobs != 2 {
			t.Fatal("missing accepted jobs")
		}
	})

	t.Run("Artifact Ingress unavailable", func(t *testing.T) {
		t.Parallel()
		handler, repository, _ := newHTTPFixture(t, 1_000)
		body := `{"model":"image-pro","media_kind":"image","operation":"edit","input":{"artifacts":[{"url":"https://example.com/input.png"}]}}`
		response := performCreate(t, handler, "m2a_live_test", "idem-ingress-0001", body)
		assertAPIError(t, response, http.StatusServiceUnavailable, "artifact_ingress_unavailable")
		if repository.Stats().Jobs != 0 {
			t.Fatal("unexpected acceptance facts")
		}
	})
}

func TestCreateJobHTTPPreservesProviderOptionIntegerPrecision(t *testing.T) {
	t.Parallel()

	handler, repository, _ := newHTTPFixture(t, 1_000)
	first := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"precision"},"provider_options":{"seed":9007199254740993}}`
	second := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"precision"},"provider_options":{"seed":9007199254740992}}`

	if response := performCreate(t, handler, "m2a_live_test", "idem-number-0001", first); response.Code != http.StatusAccepted {
		t.Fatalf("first status = %d; body=%s", response.Code, response.Body.String())
	}
	response := performCreate(t, handler, "m2a_live_test", "idem-number-0001", second)
	if response.Code != http.StatusAccepted {
		t.Fatalf("second status = %d; body=%s", response.Code, response.Body.String())
	}
	if repository.Stats().Jobs != 2 {
		t.Fatal("unexpected acceptance facts")
	}
}

func TestCreateJobHTTPRejectsExcessInFlightWorkWithoutQueueing(t *testing.T) {
	t.Parallel()

	creator := &blockingCreator{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	authenticator := unifiedasyncin.AuthenticatorFunc(func(_ context.Context, _ string) (intake.AuthenticatedClient, error) {
		return intake.AuthenticatedClient{
			TenantID:    "tenant_capacity",
			ClientKeyID: "ck_capacity",
		}, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	apiHandler, err := unifiedasyncin.NewHandler(creator, &recordingJobController{}, authenticator, logger, unifiedasyncin.HandlerOptions{MaxConcurrentRequests: 1})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	handler := httpserver.NewHandler("test-version", apiHandler)
	body := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"capacity"}}`
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- performCreate(t, handler, "m2a_live_capacity", "idem-capacity-0001", body)
	}()
	select {
	case <-creator.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not enter Intake")
	}

	second := performCreate(t, handler, "m2a_live_capacity", "idem-capacity-0002", body)
	assertAPIError(t, second, http.StatusServiceUnavailable, "intake_capacity_exhausted")
	if second.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", second.Header().Get("Retry-After"))
	}
	close(creator.release)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish after capacity was released")
	}
}

func TestCreateJobHTTPRejectsExcessRequestBodyBytesBeforeIntake(t *testing.T) {
	t.Parallel()

	creator := &blockingCreator{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	authenticator := unifiedasyncin.AuthenticatorFunc(func(_ context.Context, _ string) (intake.AuthenticatedClient, error) {
		return intake.AuthenticatedClient{
			TenantID: "tenant_body_capacity", ClientKeyID: "ck_body_capacity",
		}, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	body := `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"body capacity"}}`
	apiHandler, err := unifiedasyncin.NewHandler(creator, &recordingJobController{}, authenticator, logger, unifiedasyncin.HandlerOptions{
		MaxConcurrentRequests:       2,
		MaxRequestBodyInFlightBytes: int64(len(body)),
	})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	handler := httpserver.NewHandler("test-version", apiHandler)
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- performCreate(t, handler, "m2a_body_capacity", "idem-body-capacity-0001", body)
	}()
	select {
	case <-creator.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not enter Intake")
	}
	second := performCreate(t, handler, "m2a_body_capacity", "idem-body-capacity-0002", body)
	assertAPIError(t, second, http.StatusServiceUnavailable, "request_body_capacity_exhausted")
	close(creator.release)
	select {
	case first := <-firstDone:
		if first.Code != http.StatusAccepted {
			t.Fatalf("first status = %d; body=%s", first.Code, first.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish after Intake release")
	}
}

type blockingCreator struct {
	entered chan struct{}
	release chan struct{}
}

func (c *blockingCreator) CreateJob(ctx context.Context, _ intake.AuthenticatedClient, _ intake.CreateCommand) (intake.CreateResult, error) {
	c.entered <- struct{}{}
	select {
	case <-c.release:
		return intake.CreateResult{Job: intake.JobSnapshot{ID: "job_capacity"}}, nil
	case <-ctx.Done():
		return intake.CreateResult{}, ctx.Err()
	}
}

func newHTTPFixture(t *testing.T, balance int64) (http.Handler, *memory.Adapter, intake.AuthenticatedClient) {
	return newHTTPFixtureWithOptions(t, balance, false)
}

func newHTTPFixtureWithURLPreparation(t *testing.T, balance int64) (http.Handler, *memory.Adapter, intake.AuthenticatedClient) {
	return newHTTPFixtureWithOptions(t, balance, true)
}

func newHTTPFixtureWithOptions(t *testing.T, balance int64, enableURLPreparation bool) (http.Handler, *memory.Adapter, intake.AuthenticatedClient) {
	t.Helper()
	client := intake.AuthenticatedClient{
		TenantID:    "tenant_http",
		ClientKeyID: "ck_http",
	}
	revision := intake.ModelRevision{
		ID:                 "mr_image_http_v1",
		TenantID:           client.TenantID,
		PublicModelID:      "image-pro",
		SchedulingDomainID: "m2a:{img:000}",
		Capabilities: intake.Capabilities{
			MediaKind:              media.KindImage,
			Operations:             []media.Operation{media.OperationGenerate, media.OperationEdit},
			MaxOutputs:             4,
			MaxInputs:              4,
			MaxWidth:               2048,
			MaxHeight:              2048,
			SupportsMask:           true,
			AllowedAspectRatios:    []string{"1:1", "16:9"},
			AllowedQualities:       []string{"standard", "hd"},
			AllowedProviderOptions: []string{"seed"},
		}, PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{

		ModelRevisions: []intake.ModelRevision{revision},
		Grants:         []memory.Grant{{TenantID: client.TenantID, ClientKeyID: client.ClientKeyID, PublicModelID: revision.PublicModelID}},
	})
	if err != nil {
		t.Fatalf("new memory Repository: %v", err)
	}
	manualClock := testkit.NewManualClock(time.Date(2026, 8, 30, 15, 0, 0, 0, time.UTC))
	module, err := intake.NewModule(repository, idgen.NewULIDGenerator(manualClock), manualClock)
	if err != nil {
		t.Fatalf("new Intake Module: %v", err)
	}
	authenticator := unifiedasyncin.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_test" {
			return intake.AuthenticatedClient{}, unifiedasyncin.ErrInvalidClientKey
		}
		return client, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var options []unifiedasyncin.HandlerOptions
	if enableURLPreparation {
		options = append(options, unifiedasyncin.HandlerOptions{
			MaxConcurrentRequests: 128,
			EnableURLPreparation:  true,
		})
	}
	apiHandler, err := unifiedasyncin.NewHandler(module, &recordingJobController{}, authenticator, logger, options...)
	if err != nil {
		t.Fatalf("new Unified Async handler: %v", err)
	}
	return httpserver.NewHandler("test-version", apiHandler), repository, client
}

func performCreate(t *testing.T, handler http.Handler, token, idempotencyKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertAPIError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, status, response.Body.String())
	}
	var payload generated.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error response: %v; body=%s", err, response.Body.String())
	}
	if payload.Error.Code != code {
		t.Fatalf("error code = %q, want %q; body=%s", payload.Error.Code, code, response.Body.String())
	}
	if payload.RequestId == "" || payload.RequestId == "unknown" {
		t.Fatalf("request_id = %q", payload.RequestId)
	}
}
