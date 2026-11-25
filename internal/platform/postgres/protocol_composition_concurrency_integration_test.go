package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestUnifiedAsyncHTTPSameKeyCreatesDistinctJobs proves that concurrent POSTs
// sharing one client key are still independent requests. Execution is driven
// in-process so this test remains deterministic; the multi-process Worker/
// Valkey load gate is tracked separately in the roadmap.
func TestUnifiedAsyncHTTPSameKeyCreatesDistinctJobs(t *testing.T) {
	fixture := newIntegrationFixture(t)

	imageBytes := compositionPNG(t)
	var providerSubmits atomic.Int32
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/images/generations" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		providerSubmits.Add(1)
		_, _ = io.Copy(io.Discard, request.Body)
		_ = request.Body.Close()
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []map[string]string{{
				"b64_json":  base64.StdEncoding.EncodeToString(imageBytes),
				"mime_type": "image/png",
			}},
			"usage": map[string]any{"output_units": 1},
		})
	}))
	defer providerServer.Close()

	keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
	const submissions = 100
	// The production adapter is intentionally non-queueing. Admit the
	// complete coordinated wave here so this test exercises the request path
	// without the separate 503 overload gate.
	handler, engine, resolver := newCompositionRuntimeWithAdmission(t, fixture, keyring, submissions)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	const idempotencyKey = "http-concurrent-replay-0001"
	requestBody := []byte(`{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"a single durable image"},"output":{"count":1,"delivery":"base64"}}`)
	start := make(chan struct{})
	type response struct {
		status int
		jobID  string
		err    error
	}
	responses := make(chan response, submissions)
	var workers sync.WaitGroup
	workers.Add(submissions)
	for range submissions {
		go func() {
			defer workers.Done()
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, apiServer.URL+"/v1/jobs", bytes.NewReader(requestBody))
			if err != nil {
				responses <- response{err: err}
				return
			}
			request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", idempotencyKey)
			result, err := apiServer.Client().Do(request)
			if err != nil {
				responses <- response{err: err}
				return
			}
			body, readErr := io.ReadAll(result.Body)
			_ = result.Body.Close()
			if readErr != nil {
				responses <- response{status: result.StatusCode, err: readErr}
				return
			}
			var created struct {
				ID string `json:"id"`
			}
			if decodeErr := json.Unmarshal(body, &created); decodeErr != nil {
				responses <- response{status: result.StatusCode, err: decodeErr}
				return
			}
			if result.Header.Get("Idempotency-Replayed") != "" {
				responses <- response{status: result.StatusCode, err: fmt.Errorf("unexpected Idempotency-Replayed header %q", result.Header.Get("Idempotency-Replayed"))}
				return
			}
			responses <- response{status: result.StatusCode, jobID: created.ID}
		}()
	}
	close(start)
	workers.Wait()
	close(responses)

	jobIDs := make(map[string]struct{}, submissions)
	for result := range responses {
		if result.err != nil {
			t.Errorf("concurrent HTTP create: %v", result.err)
			continue
		}
		if result.status != http.StatusAccepted {
			t.Errorf("HTTP status = %d, want %d", result.status, http.StatusAccepted)
		}
		if result.jobID == "" {
			t.Error("HTTP response omitted Job ID")
		} else if _, exists := jobIDs[result.jobID]; exists {
			t.Errorf("duplicate HTTP Job ID %q", result.jobID)
		} else {
			jobIDs[result.jobID] = struct{}{}
		}
	}
	if len(jobIDs) != submissions {
		t.Fatalf("distinct HTTP Job IDs = %d, want %d", len(jobIDs), submissions)
	}

	// Intake creates one Job and EXECUTE Outbox row for every accepted POST.
	var acceptedJobs, acceptedOutbox int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE tenant_id = $1`, fixture.tenantID).Scan(&acceptedJobs); err != nil {
		t.Fatalf("count accepted Jobs: %v", err)
	}

	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_events WHERE tenant_id = $1`, fixture.tenantID).Scan(&acceptedOutbox); err != nil {
		t.Fatalf("count accepted Outbox events: %v", err)
	}
	if acceptedJobs != submissions || acceptedOutbox != submissions {
		t.Fatalf("unexpected task state: jobs=%v outbox=%v", acceptedJobs, acceptedOutbox)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	executionResult := executeCompositionJob(ctx, fixture, engine, resolver)
	if executionResult.Err != nil {
		t.Fatalf("execute accepted Job: %v", executionResult.Err)
	}
	if string(executionResult.Final.JobStatus) != "SUCCEEDED" {
		t.Fatalf("execution result = %+v, want succeeded", executionResult.Final)
	}
	if providerSubmits.Load() != 1 {
		t.Fatalf("provider Submit calls = %d, want 1", providerSubmits.Load())
	}
}
