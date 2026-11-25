package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseConfigDefaults(t *testing.T) {
	t.Parallel()

	config, err := parseConfig([]string{"-token", "client-key"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	if config.Requests != defaultRequests || config.Concurrency != defaultConcurrency {
		t.Fatalf("defaults = requests:%d concurrency:%d", config.Requests, config.Concurrency)
	}
}

func TestParseConfigRejectsUnsafeOrUnboundedValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "missing token", args: []string{"-requests", "1"}},
		{name: "concurrency exceeds requests", args: []string{"-token", "client-key", "-requests", "2", "-concurrency", "3"}},
		{name: "userinfo URL", args: []string{"-token", "client-key", "-url", "http://user@example.test/v1/jobs"}},
		{name: "query URL", args: []string{"-token", "client-key", "-url", "http://example.test/v1/jobs?tenant=test"}},
		{name: "fragment URL", args: []string{"-token", "client-key", "-url", "http://example.test/v1/jobs#jobs"}},
		{name: "force query URL", args: []string{"-token", "client-key", "-url", "http://example.test/v1/jobs?"}},
		{name: "empty hostname URL", args: []string{"-token", "client-key", "-url", "http://:8080/v1/jobs"}},
		{name: "poll interval too small", args: []string{"-token", "client-key", "-poll-interval", "1ns"}},
		{name: "request timeout too large", args: []string{"-token", "client-key", "-request-timeout", "6m"}},
		{name: "poll timeout too large", args: []string{"-token", "client-key", "-poll-timeout", "2h"}},
		{name: "poll interval exceeds timeout", args: []string{"-token", "client-key", "-poll-timeout", "1s", "-poll-interval", "2s"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseConfig(test.args, func(string) (string, bool) { return "", false }); err == nil {
				t.Fatal("parseConfig() error = nil")
			}
		})
	}
}

func TestRunAcceptanceCreatesDistinctJobForEveryPost(t *testing.T) {
	var posts atomic.Int64
	var polls atomic.Int64
	var providerSubmits atomic.Int64
	var providerPolls atomic.Int64

	api := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer client-key" {
			writeTestJSON(response, http.StatusUnauthorized, `{"error":"unauthorized"}`)
			return
		}
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/v1/jobs":
			if request.Header.Get("Idempotency-Key") != "" {
				writeTestJSON(response, http.StatusBadRequest, `{"error":"client idempotency key must not be sent"}`)
				return
			}
			index := posts.Add(1)
			providerSubmits.Add(1)
			jobID := fmt.Sprintf("job_%026d", index)
			writeTestJSON(response, http.StatusAccepted, fmt.Sprintf(`{"id":%q,"status":"QUEUED"}`, jobID))
		case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/artifacts"):
			jobID := strings.TrimSuffix(strings.TrimPrefix(request.URL.Path, "/v1/jobs/"), "/artifacts")
			artifactID := strings.Replace(jobID, "job_", "art_", 1)
			writeTestJSON(response, http.StatusOK, fmt.Sprintf(`{"data":[{"id":%q,"b64_json":"iVBORw0KGgo="}]}`, artifactID))
		case request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, "/v1/jobs/"):
			jobID := strings.TrimPrefix(request.URL.Path, "/v1/jobs/")
			polls.Add(1)
			providerPolls.Add(1)
			writeTestJSON(response, http.StatusOK, fmt.Sprintf(`{"id":%q,"status":"SUCCEEDED"}`, jobID))
		default:
			writeTestJSON(response, http.StatusNotFound, `{"error":"not found"}`)
		}
	}))
	defer api.Close()

	stats := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeTestJSON(response, http.StatusOK, fmt.Sprintf(`{"submits":%d,"polls":%d,"cancels":0}`, providerSubmits.Load(), providerPolls.Load()))
	}))
	defer stats.Close()

	bodyFile := filepath.Join(t.TempDir(), "job.json")
	if err := os.WriteFile(bodyFile, []byte(`{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"test"},"output":{"count":1,"delivery":"artifact"}}`), 0o600); err != nil {
		t.Fatalf("write request body: %v", err)
	}
	config := acceptanceConfig{
		APIURL:           api.URL + "/v1/jobs",
		ProviderStatsURL: stats.URL + "/stats",
		Token:            "client-key",
		BodyFile:         bodyFile,
		Requests:         12,
		Concurrency:      4,
		RequestTimeout:   2 * time.Second,
		PollTimeout:      2 * time.Second,
		PollInterval:     time.Millisecond,
		MaxResponseBytes: defaultMaxResponseBytes,
		Report:           "json",
	}

	report, err := runAcceptance(context.Background(), config, []byte(`{"test":true}`))
	if err != nil {
		t.Fatalf("runAcceptance() error = %v", err)
	}
	if !jobIDPattern.MatchString(report.JobID) || report.AcceptedJobs != config.Requests {
		t.Fatalf("report identity = %+v", report)
	}
	if report.ProviderSubmitDelta != int64(config.Requests) || report.ProviderPollDelta < int64(config.Requests) || report.Artifacts != config.Requests {
		t.Fatalf("report provider/artifacts = %+v", report)
	}
	if posts.Load() != int64(config.Requests) || polls.Load() < int64(config.Requests) {
		t.Fatalf("HTTP counts = posts:%d polls:%d", posts.Load(), polls.Load())
	}
}

func TestCreateJobsRejectsReusedJobID(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		id := "job_00000000000000000000000000"
		writeTestJSON(response, http.StatusAccepted, fmt.Sprintf(`{"id":%q}`, id))
	}))
	defer server.Close()

	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		Requests:         4,
		Concurrency:      2,
		RequestTimeout:   time.Second,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	if _, err := createJobs(context.Background(), server.Client(), config, []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "reused Job ID") {
		t.Fatalf("createJobs() error = %v", err)
	}
}

func TestReadBodyFileRejectsEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write empty body: %v", err)
	}
	if _, err := readBodyFile(path); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("readBodyFile() error = %v", err)
	}
	invalidPath := filepath.Join(t.TempDir(), "invalid.json")
	if err := os.WriteFile(invalidPath, []byte(`{"model":`), 0o600); err != nil {
		t.Fatalf("write invalid body: %v", err)
	}
	if _, err := readBodyFile(invalidPath); err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Fatalf("readBodyFile() invalid input error = %v", err)
	}
}

func TestCreateJobsHonorsCanceledContext(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writeTestJSON(response, http.StatusAccepted, `{"id":"job_01J00000000000000000000000"}`)
	}))
	defer server.Close()

	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		Requests:         8,
		Concurrency:      3,
		RequestTimeout:   time.Second,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	_, err := createJobs(ctx, server.Client(), config, []byte(`{}`))
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("createJobs() error=%v elapsed=%s", err, time.Since(started))
	}
	if calls.Load() != 0 {
		t.Fatalf("canceled context still issued %d HTTP requests", calls.Load())
	}
}

func TestCreateOneRejectsUnexpectedStatusAndMalformedBody(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantError string
		maxBytes  int64
	}{
		{name: "status", status: http.StatusBadRequest, body: `{"error":"bad"}`, wantError: "HTTP 400", maxBytes: defaultMaxResponseBytes},
		{name: "malformed JSON", status: http.StatusAccepted, body: "not-json", wantError: "decode create response", maxBytes: defaultMaxResponseBytes},
		{name: "response bound", status: http.StatusAccepted, body: `{"id":"job_01J00000000000000000000000"}`, wantError: "exceeds", maxBytes: 4},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				writeTestJSON(response, test.status, test.body)
			}))
			defer server.Close()
			config := acceptanceConfig{
				APIURL:           server.URL,
				Token:            "client-key",
				RequestTimeout:   time.Second,
				MaxResponseBytes: test.maxBytes,
			}
			result := createOne(context.Background(), server.Client(), config, []byte(`{}`))
			if result.err == nil || !strings.Contains(result.err.Error(), test.wantError) {
				t.Fatalf("createOne() error=%v, want substring %q", result.err, test.wantError)
			}
		})
	}
}

func TestWaitForJobStopsOnFailureAndDeadline(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(request.URL.Path, "/failed") {
			writeTestJSON(response, http.StatusOK, `{"id":"failed","status":"FAILED"}`)
			return
		}
		writeTestJSON(response, http.StatusOK, `{"id":"timeout","status":"RUNNING"}`)
	}))
	defer server.Close()
	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		RequestTimeout:   time.Second,
		PollTimeout:      40 * time.Millisecond,
		PollInterval:     time.Millisecond,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	if err := waitForJob(context.Background(), server.Client(), config, "failed"); err == nil || !strings.Contains(err.Error(), "terminal status") {
		t.Fatalf("failed Job error=%v", err)
	}
	if err := waitForJob(context.Background(), server.Client(), config, "timeout"); err == nil || !strings.Contains(err.Error(), "did not complete") {
		t.Fatalf("timeout Job error=%v", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("Job query count=%d, want at least 2", calls.Load())
	}
}

func TestWaitForJobPreservesPublicFailureProjection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeTestJSON(response, http.StatusOK, `{"id":"job_failed","status":"FAILED","error":{"code":"provider_failed","message":"upstream rejected image","type":"provider_error","retryable":false}}`)
	}))
	defer server.Close()
	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		RequestTimeout:   time.Second,
		PollTimeout:      time.Second,
		PollInterval:     time.Millisecond,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	err := waitForJob(context.Background(), server.Client(), config, "job_failed")
	if err == nil {
		t.Fatal("waitForJob() error = nil")
	}
	var diagnosticError *acceptanceError
	if !errors.As(err, &diagnosticError) || diagnosticError.diagnostic.Job == nil || diagnosticError.diagnostic.Job.Error == nil {
		t.Fatalf("waitForJob() error = %#v, want public failure projection", err)
	}
	if got := diagnosticError.diagnostic.Job.Error.Code; got != "provider_failed" {
		t.Fatalf("public error code = %q, want provider_failed", got)
	}
	if got := diagnosticError.diagnostic.Job.Error.Message; got != "upstream rejected image" {
		t.Fatalf("public error message = %q, want upstream message", got)
	}
	var report strings.Builder
	if err := writeReport(&report, "text", acceptanceReport{Diagnostic: &diagnosticError.diagnostic}); err != nil {
		t.Fatalf("writeReport() error = %v", err)
	}
	if output := report.String(); !strings.Contains(output, "job_error code=provider_failed") || !strings.Contains(output, "upstream rejected image") {
		t.Fatalf("text diagnostic report = %q", output)
	}
}

func TestWaitForJobRejectsMismatchedID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeTestJSON(response, http.StatusOK, `{"id":"job_other","status":"SUCCEEDED"}`)
	}))
	defer server.Close()
	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		RequestTimeout:   time.Second,
		PollTimeout:      time.Second,
		PollInterval:     time.Millisecond,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	if err := waitForJob(context.Background(), server.Client(), config, "job_requested"); err == nil || !strings.Contains(err.Error(), "mismatched Job ID") {
		t.Fatalf("waitForJob() error=%v", err)
	}
}

func TestFetchArtifactsRejectsInvalidBase64(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeTestJSON(response, http.StatusOK, `{"data":[{"id":"art_test","b64_json":"!not-base64"}]}`)
	}))
	defer server.Close()
	config := acceptanceConfig{
		APIURL:           server.URL,
		Token:            "client-key",
		RequestTimeout:   time.Second,
		MaxResponseBytes: defaultMaxResponseBytes,
	}
	if _, err := fetchArtifacts(context.Background(), server.Client(), config, "job_01J00000000000000000000000"); err == nil || !strings.Contains(err.Error(), "valid standard Base64") {
		t.Fatalf("fetchArtifacts() error=%v", err)
	}
}

func writeTestJSON(response http.ResponseWriter, status int, body string) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_, _ = io.WriteString(response, body)
}
