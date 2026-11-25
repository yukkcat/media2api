package custom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

const customTestJobID = "job_01JCUSTOMTEST00000000000000"

func TestAsyncCustomCreateRendersAcceptedResponse(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},"request_id":{"$ref":"request_id"}
	}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{job: customJob(job.StatusQueued)}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 2, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	response := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-async-1", `{"model":"image-pro","prompt":"a lighthouse"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["id"] != customTestJobID || body["status"] != string(job.StatusQueued) || body["request_id"] == "" {
		t.Fatalf("response = %#v", body)
	}
	if response.Header().Get("Location") != "/v1/custom/test-client-v1/jobs/"+customTestJobID ||
		response.Header().Get("X-Media2API-Job-ID") != customTestJobID ||
		response.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("response headers = %v", response.Header())
	}
	creator.mu.Lock()
	if creator.calls != 1 || creator.command.SubmissionID == "" || creator.command.SubmissionID == "idem-async-1" {
		t.Fatalf("creator = %+v", creator)
	}
	creator.mu.Unlock()
	controller.mu.Lock()
	if controller.getCalls != 0 || controller.listCalls != 0 {
		t.Fatalf("async request performed reads: get=%d list=%d", controller.getCalls, controller.listCalls)
	}
	controller.mu.Unlock()
}

func TestAsyncCustomRepeatedKeyCreatesFreshJobs(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionURL, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},
		"images":{"$for_each":{"path":"job.result.artifacts","item":{"url":{"$ref":"artifact.url"}}}}
	}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{job: customJob(job.StatusQueued)}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	first := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-replay-terminal", `{"model":"image-pro","prompt":"already done"}`)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, want 202; body=%s", first.Code, first.Body.String())
	}
	creator.mu.Lock()
	creator.result.Job.ID = "job_01JCUSTOMTEST00000000000001"
	creator.mu.Unlock()
	second := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-replay-terminal", `{"model":"image-pro","prompt":"already done"}`)
	if second.Code != http.StatusAccepted {
		t.Fatalf("second status = %d, want 202; body=%s", second.Code, second.Body.String())
	}
	var firstBody, secondBody map[string]any
	if err := json.Unmarshal(first.Body.Bytes(), &firstBody); err != nil {
		t.Fatalf("decode first response: %v", err)
	}
	if err := json.Unmarshal(second.Body.Bytes(), &secondBody); err != nil {
		t.Fatalf("decode second response: %v", err)
	}
	if firstBody["id"] == secondBody["id"] || second.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("same client key did not create an independent Job: first=%#v second=%#v headers=%v", firstBody, secondBody, second.Header())
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	creator.mu.Lock()
	defer creator.mu.Unlock()
	if creator.calls != 2 || creator.command.SubmissionID == "idem-replay-terminal" || controller.getCalls != 0 || controller.listCalls != 0 {
		t.Fatalf("same client key was reused: creator calls=%d command=%+v controller reads=%d/%d", creator.calls, creator.command, controller.getCalls, controller.listCalls)
	}
}

func TestCustomRenderReleasesProjectionWhenControllerReturnsError(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionBase64, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}
	}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusSucceeded}}}
	controller := &recordingCustomController{
		job:       customJob(job.StatusSucceeded),
		artifacts: []jobcontrol.Artifact{{ID: "art_failed_projection", SizeBytes: 1}},
		listErr:   errors.New("projection failed after reservation"),
		release:   func() {},
	}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	response := performCustomRequest(t, handler, http.MethodGet, "/v1/custom/test-client-v1/jobs/"+customTestJobID, "", "")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", response.Code, response.Body.String())
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", controller.releaseCalls)
	}
}

func TestParseCustomRouteValidatesEveryDynamicSegment(t *testing.T) {
	t.Parallel()

	valid, ok := parseCustomRoute("/v1/custom/test-client-v1/jobs/job_01JTEST/cancel", http.MethodPost)
	if !ok || valid.action != routeCancel || valid.jobID != "job_01JTEST" {
		t.Fatalf("valid cancel route = %#v, %v", valid, ok)
	}
	for _, path := range []string{
		"/v1/custom/test-client-v1/jobs/job%2Fother/cancel",
		"/v1/custom/test-client-v1/jobs/../cancel",
		"/v1/custom/test-client-v1/jobs/job\\other/cancel",
	} {
		if _, ok := parseCustomRoute(path, http.MethodPost); ok {
			t.Fatalf("parseCustomRoute accepted unsafe path %q", path)
		}
	}
	for _, path := range []string{
		"/v1/custom/test-client-v1",
		"/v1/custom/test-client-v1/jobs/",
		"/v1/custom/test-client-v1/jobs/job_01JTEST/extra",
		"/v1/custom/test-client-v1/jobs/job_01JTEST/cancel/extra",
	} {
		if _, ok := parseCustomRouteShape(path); ok {
			t.Fatalf("parseCustomRouteShape accepted malformed path %q", path)
		}
	}
	shape, ok := parseCustomRouteShape("/v1/custom/test-client-v1/jobs/job_01JTEST")
	if !ok || shape.action != routeGet || allowedMethods(shape) != http.MethodGet {
		t.Fatalf("job route shape = %#v/%v, allow=%q", shape, ok, allowedMethods(shape))
	}
}

func TestCustomHandlerDistinguishesMalformedRoutesFromUnsupportedMethods(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{"status":{"$ref":"job.status"}}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	handler := newCustomTestHandler(t, template, creator, &recordingCustomController{job: customJob(job.StatusQueued)}, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	wrongMethod := performCustomRequest(t, handler, http.MethodGet, "/v1/custom/test-client-v1/jobs", "", "")
	if wrongMethod.Code != http.StatusMethodNotAllowed || wrongMethod.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("wrong method response = status:%d allow:%q body:%s", wrongMethod.Code, wrongMethod.Header().Get("Allow"), wrongMethod.Body.String())
	}
	malformed := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs/job_01JTEST/extra", "", "")
	if malformed.Code != http.StatusNotFound {
		t.Fatalf("malformed route status = %d, want 404; body=%s", malformed.Code, malformed.Body.String())
	}
}

func TestSyncCustomCreateRendersURLProjection(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeSync, ProjectionURL, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},
		"images":{"$for_each":{"path":"job.result.artifacts","item":{"id":{"$ref":"artifact.id"},"url":{"$ref":"artifact.url"}}}}
	}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{
		job:       customJob(job.StatusSucceeded),
		artifacts: []jobcontrol.Artifact{{ID: "art_output", URL: "https://cdn.example.test/output.png", MediaType: "image/png"}},
		release:   func() {},
	}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 2, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	response := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-sync-1", `{"model":"image-pro","prompt":"a lighthouse"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	images, ok := body["images"].([]any)
	if !ok || len(images) != 1 {
		t.Fatalf("images = %#v", body["images"])
	}
	image := images[0].(map[string]any)
	if image["id"] != "art_output" || image["url"] != "https://cdn.example.test/output.png" {
		t.Fatalf("image = %#v", image)
	}
	controller.mu.Lock()
	if controller.getCalls < 1 || controller.listCalls != 1 || controller.projection != jobcontrol.ProjectionURL ||
		controller.getProtocol != template.clientProtocolIdentity() || controller.listProtocol != template.clientProtocolIdentity() {
		t.Fatalf("controller = %+v", controller)
	}
	if controller.releaseCalls != 1 {
		t.Fatalf("artifact projection release calls = %d, want 1", controller.releaseCalls)
	}
	controller.mu.Unlock()
}

func TestSyncCustomCapacityRejectsNewConcurrentJobBeforeCreation(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeSync, ProjectionMetadata, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}
	}`))
	var created atomic.Int32
	creator := &recordingCustomCreator{create: func(_ intake.CreateCommand) (intake.CreateResult, error) {
		created.Add(1)
		return intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}, nil
	}}
	getStarted := make(chan struct{})
	getRelease := make(chan struct{})
	controller := &recordingCustomController{
		job:        customJob(job.StatusQueued),
		getStarted: getStarted,
		getRelease: getRelease,
	}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		first <- performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-first", `{"model":"image-pro","prompt":"first"}`)
	}()
	select {
	case <-getStarted:
	case <-time.After(time.Second):
		t.Fatal("first request did not enter the synchronous wait")
	}

	second := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-second", `{"model":"image-pro","prompt":"second"}`)
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503; body=%s", second.Code, second.Body.String())
	}
	var body errorEnvelope
	if err := json.Unmarshal(second.Body.Bytes(), &body); err != nil || body.Error.Code != "sync_wait_capacity_exhausted" {
		t.Fatalf("second response = %#v, err=%v", body, err)
	}
	if got := created.Load(); got != 1 {
		t.Fatalf("new Jobs created while wait pool was full = %d, want 1", got)
	}

	controller.mu.Lock()
	controller.job = customJob(job.StatusSucceeded)
	controller.mu.Unlock()
	close(getRelease)
	select {
	case response := <-first:
		if response.Code != http.StatusOK {
			t.Fatalf("first status = %d, want 200; body=%s", response.Code, response.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not finish after wait capacity was released")
	}
}

func TestSyncCustomTimeoutReturnsPendingWithoutCancelingJob(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeSync, ProjectionMetadata, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},"retry":{"$ref":"request_id"}
	}`))
	definition := template.Definition()
	definition.Response.PendingStatus = http.StatusAccepted
	template, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile() pending response: %v", err)
	}
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{job: customJob(job.StatusProviderPending)}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: 5 * time.Millisecond, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	response := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "idem-timeout-1", `{"model":"image-pro","prompt":"slow provider"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want pending 202; body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Retry-After") != "1" || response.Header().Get("Location") == "" {
		t.Fatalf("pending headers = %v", response.Header())
	}
	controller.mu.Lock()
	if controller.cancelCalls != 0 || controller.getCalls == 0 || controller.getProtocol != template.clientProtocolIdentity() {
		t.Fatalf("timeout changed durable Job: get=%d cancel=%d", controller.getCalls, controller.cancelCalls)
	}
	controller.mu.Unlock()
}

func TestSyncCustomCallerCancellationDoesNotCancelJob(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeSync, ProjectionMetadata, json.RawMessage(`{
		"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}
	}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{job: customJob(job.StatusProviderPending)}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	requestContext, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequestWithContext(requestContext, http.MethodPost, "/v1/custom/test-client-v1/jobs", bytes.NewBufferString(`{"model":"image-pro","prompt":"disconnect"}`))
	request.Header.Set("Authorization", "Bearer custom-key")
	request.Header.Set("Idempotency-Key", "idem-canceled-1")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, request)
		close(done)
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		controller.mu.Lock()
		calls := controller.getCalls
		controller.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("canceled custom request did not return")
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.cancelCalls != 0 {
		t.Fatalf("caller cancellation invoked durable cancel: %d", controller.cancelCalls)
	}
}

func TestRetryAfterSecondsRoundsUpAndClamps(t *testing.T) {
	t.Parallel()

	maxInt := int64(^uint(0) >> 1)
	maxDurationSeconds := int64((time.Duration(1<<63 - 1)) / time.Second)
	maximum := maxDurationSeconds + 1
	if maximum > maxInt {
		maximum = maxInt
	}
	tests := []struct {
		name     string
		duration time.Duration
		want     int
	}{
		{name: "zero", duration: 0, want: 0},
		{name: "negative", duration: -time.Second, want: 0},
		{name: "subsecond", duration: 1, want: 1},
		{name: "exact", duration: 3 * time.Second, want: 3},
		{name: "round up", duration: 3*time.Second + time.Nanosecond, want: 4},
		{name: "maximum", duration: time.Duration(1<<63 - 1), want: int(maximum)},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			if got := retryAfterSeconds(test.duration); got != test.want {
				t.Fatalf("retryAfterSeconds(%s) = %d, want %d", test.duration, got, test.want)
			}
		})
	}
}

func TestCustomGetAndCancelUseTemplatePhases(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{"status":{"$ref":"job.status"}}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	controller := &recordingCustomController{job: customJob(job.StatusQueued), cancelJob: customJob(job.StatusCanceled)}
	handler := newCustomTestHandler(t, template, creator, controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	get := performCustomRequest(t, handler, http.MethodGet, "/v1/custom/test-client-v1/jobs/"+customTestJobID, "", "")
	if get.Code != http.StatusOK || get.Body.String() == "" {
		t.Fatalf("GET status/body = %d/%s", get.Code, get.Body.String())
	}
	var pending map[string]any
	if err := json.Unmarshal(get.Body.Bytes(), &pending); err != nil || pending["status"] != string(job.StatusQueued) {
		t.Fatalf("GET response = %#v, err=%v", pending, err)
	}
	cancel := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs/"+customTestJobID+"/cancel", "", "")
	if cancel.Code != http.StatusConflict {
		t.Fatalf("cancel status = %d, want 409; body=%s", cancel.Code, cancel.Body.String())
	}
	var canceled map[string]any
	if err := json.Unmarshal(cancel.Body.Bytes(), &canceled); err != nil || canceled["status"] != string(job.StatusCanceled) {
		t.Fatalf("cancel response = %#v, err=%v", canceled, err)
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	wantProtocol := template.clientProtocolIdentity()
	if controller.getProtocol != wantProtocol || controller.cancelProtocol != wantProtocol {
		t.Fatalf("custom Job Control identities = get:%+v cancel:%+v, want %+v", controller.getProtocol, controller.cancelProtocol, wantProtocol)
	}
}

func TestRetiredCustomTemplateCanReadButCannotCreate(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{"status":{"$ref":"job.status"}}`))
	catalog, err := NewMemoryCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if err := catalog.RegisterRetired(template); err != nil {
		t.Fatal(err)
	}
	creator := &recordingCustomCreator{}
	controller := &recordingCustomController{job: customJob(job.StatusQueued)}
	waiter, err := nativebridge.New(controller, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "custom-key" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return customClient(), nil
	})
	handler, err := NewHandler(creator, controller, waiter, catalog, authenticator, slog.Default(), HandlerOptions{
		MaxConcurrentRequests: 2, MaxRequestBodyBytes: 1 << 20, MaxRequestBodyInFlightBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}

	get := performCustomRequest(t, handler, http.MethodGet, "/v1/custom/"+template.Revision()+"/jobs/"+customTestJobID, "", "")
	if get.Code != http.StatusOK {
		t.Fatalf("retired GET status = %d, want 200; body=%s", get.Code, get.Body.String())
	}
	controller.mu.Lock()
	if controller.getProtocol != template.clientProtocolIdentity() {
		t.Fatalf("retired GET Client Protocol identity = %+v, want %+v", controller.getProtocol, template.clientProtocolIdentity())
	}
	controller.mu.Unlock()
	for _, key := range []string{"retired-existing-key", "retired-new-key"} {
		response := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/"+template.Revision()+"/jobs", key, `{"model":"image-pro","prompt":"must reject"}`)
		if response.Code != http.StatusNotFound {
			t.Fatalf("retired POST with client key %q = %d, want 404; body=%s", key, response.Code, response.Body.String())
		}
	}
	creator.mu.Lock()
	defer creator.mu.Unlock()
	if creator.calls != 0 {
		t.Fatalf("retired template submitted %d new Jobs", creator.calls)
	}
}

func TestCustomHandlerIgnoresClientSubmissionID(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{"status":{"$ref":"job.status"}}`))
	creator := &recordingCustomCreator{result: intake.CreateResult{Job: intake.JobSnapshot{ID: customTestJobID, Status: job.StatusQueued}}}
	handler := newCustomTestHandler(t, template, creator, &recordingCustomController{job: customJob(job.StatusQueued)}, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})

	missingAuth := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/custom/test-client-v1/jobs", bytes.NewBufferString(`{"model":"image-pro","prompt":"test"}`))
	handler.ServeHTTP(missingAuth, request)
	if missingAuth.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", missingAuth.Code)
	}

	withoutKey := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "", `{"model":"image-pro","prompt":"test"}`)
	if withoutKey.Code != http.StatusAccepted {
		t.Fatalf("request without idempotency key status = %d, want 202", withoutKey.Code)
	}
	creator.mu.Lock()
	firstKey := creator.command.SubmissionID
	creator.mu.Unlock()
	malformedKey := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/test-client-v1/jobs", "bad key !", `{"model":"image-pro","prompt":"test"}`)
	if malformedKey.Code != http.StatusAccepted {
		t.Fatalf("request with malformed client idempotency key status = %d, want 202; body=%s", malformedKey.Code, malformedKey.Body.String())
	}
	creator.mu.Lock()
	secondKey := creator.command.SubmissionID
	if creator.calls != 2 || firstKey == "" || secondKey == "" || firstKey == secondKey {
		t.Fatalf("client keys were reused: calls=%d internal keys=%q/%q", creator.calls, firstKey, secondKey)
	}
	creator.mu.Unlock()

	unknown := performCustomRequest(t, handler, http.MethodPost, "/v1/custom/does-not-exist/jobs", "idem-unknown", `{"model":"image-pro","prompt":"test"}`)
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown template status = %d, want 404", unknown.Code)
	}
}

func newCustomTestHandler(
	t *testing.T,
	template *Template,
	creator *recordingCustomCreator,
	controller *recordingCustomController,
	waitConfig nativebridge.Config,
) http.Handler {
	t.Helper()
	catalog, err := NewMemoryCatalog(template)
	if err != nil {
		t.Fatalf("new catalog: %v", err)
	}
	waiter, err := nativebridge.New(controller, waitConfig)
	if err != nil {
		t.Fatalf("new native waiter: %v", err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "custom-key" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return customClient(), nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api, err := NewHandler(creator, controller, waiter, catalog, authenticator, logger, HandlerOptions{
		MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20, MaxRequestBodyInFlightBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("new custom Handler: %v", err)
	}
	return httpserver.NewHandler("test-version", api)
}

func performCustomRequest(t *testing.T, handler http.Handler, method, path, idempotencyKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Authorization", "Bearer custom-key")
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func customClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "tenant_custom", ClientKeyID: "ck_custom",
	}
}

func customJob(status job.Status) jobcontrol.Job {
	return jobcontrol.Job{Snapshot: intake.JobSnapshot{
		ID: customTestJobID, Status: status,
		CanonicalRequest: media.Request{Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro"},
		UpdatedAt:        time.Now().UTC(),
	}, Result: &media.Result{}}
}

type recordingCustomCreator struct {
	mu      sync.Mutex
	result  intake.CreateResult
	err     error
	create  func(intake.CreateCommand) (intake.CreateResult, error)
	calls   int
	command intake.CreateCommand
}

func (creator *recordingCustomCreator) CreateJob(_ context.Context, _ intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	creator.mu.Lock()
	defer creator.mu.Unlock()
	creator.calls++
	creator.command = command
	if creator.create != nil {
		return creator.create(command)
	}
	return creator.result, creator.err
}

type recordingCustomController struct {
	mu             sync.Mutex
	job            jobcontrol.Job
	cancelJob      jobcontrol.Job
	getErr         error
	listErr        error
	artifacts      []jobcontrol.Artifact
	getCalls       int
	listCalls      int
	cancelCalls    int
	projection     jobcontrol.Projection
	getProtocol    intake.ClientProtocolIdentity
	listProtocol   intake.ClientProtocolIdentity
	cancelProtocol intake.ClientProtocolIdentity
	release        func()
	releaseCalls   int
	getStarted     chan struct{}
	getRelease     <-chan struct{}
}

func (controller *recordingCustomController) GetJob(_ context.Context, _ intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, _ string) (jobcontrol.Job, error) {
	controller.mu.Lock()
	controller.getCalls++
	controller.getProtocol = clientProtocol
	jobSnapshot, getErr := controller.job, controller.getErr
	started, release := controller.getStarted, controller.getRelease
	controller.mu.Unlock()
	if started != nil {
		select {
		case <-started:
		default:
			close(started)
		}
	}
	if release != nil {
		<-release
		controller.mu.Lock()
		defer controller.mu.Unlock()
		jobSnapshot, getErr = controller.job, controller.getErr
	}
	return jobSnapshot, getErr
}

func (controller *recordingCustomController) ListArtifacts(_ context.Context, _ intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, _ string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.listCalls++
	controller.listProtocol = clientProtocol
	controller.projection = projection
	var release func()
	if controller.release != nil {
		release = func() {
			controller.mu.Lock()
			controller.releaseCalls++
			controller.mu.Unlock()
			controller.release()
		}
	}
	return jobcontrol.NewArtifactProjectionResult(controller.artifacts, release), controller.listErr
}

func (controller *recordingCustomController) CancelJob(_ context.Context, _ intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, _ string) (jobcontrol.Job, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.cancelCalls++
	controller.cancelProtocol = clientProtocol
	if controller.cancelJob.Snapshot.ID == "" {
		return jobcontrol.Job{}, errors.New("cancel job not configured")
	}
	return controller.cancelJob, nil
}

var _ jobcontrol.Controller = (*recordingCustomController)(nil)
