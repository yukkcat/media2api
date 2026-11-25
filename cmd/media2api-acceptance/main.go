// Command media2api-acceptance runs a small, destructive-by-design acceptance
// probe against an already running Media2API deployment. It is intentionally
// separate from the service binary: starting containers, choosing a Provider,
// and cleaning a test database remain operator decisions.
//
// The probe submits independent Unified Async requests concurrently, verifies
// that every caller receives a distinct durable Job, waits for every Job to
// complete, reads bounded Base64 Artifact projections, and checks the
// independent fake Provider's Submit/Poll counters. It therefore gives a
// useful multi-process signal when API, Scheduler, and Worker replicas are
// running separately.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultAPIURL               = "http://127.0.0.1:8080/v1/jobs"
	defaultProviderStatsURL     = "http://127.0.0.1:8090/stats"
	defaultAcceptanceBody       = "docs/examples/image-acceptance-job.json"
	defaultRequests             = 100
	defaultConcurrency          = 20
	defaultRequestTimeout       = 30 * time.Second
	defaultPollTimeout          = 2 * time.Minute
	defaultPollInterval         = 250 * time.Millisecond
	minAcceptancePollInterval   = time.Millisecond
	maxAcceptanceRequestTimeout = 5 * time.Minute
	maxAcceptancePollTimeout    = time.Hour
	maxAcceptancePollInterval   = time.Minute
	defaultMaxResponseBytes     = int64(4 << 20)
	maxAcceptanceRequests       = 10_000
	maxAcceptanceConcurrency    = 1_000
	maxAcceptanceBodyBytes      = int64(1 << 20)
	maxAcceptanceResponse       = int64(64 << 20)
)

var jobIDPattern = regexp.MustCompile(`^job_[0-9A-HJKMNP-TV-Z]{26}$`)

type acceptanceConfig struct {
	APIURL           string
	ProviderStatsURL string
	Token            string
	BodyFile         string
	Requests         int
	Concurrency      int
	RequestTimeout   time.Duration
	PollTimeout      time.Duration
	PollInterval     time.Duration
	MaxResponseBytes int64
	Report           string
}

type providerStats struct {
	Submits int64 `json:"submits"`
	Polls   int64 `json:"polls"`
	Cancels int64 `json:"cancels"`
}

type createResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type jobResponse struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Error  *publicJobError `json:"error,omitempty"`
}

// publicJobError mirrors only the stable, client-safe error projection. The
// acceptance probe must never print provider response bodies or credentials.
type publicJobError struct {
	Code              string  `json:"code"`
	Message           string  `json:"message"`
	Param             *string `json:"param,omitempty"`
	RetryAfterSeconds *int    `json:"retry_after_seconds,omitempty"`
	Retryable         bool    `json:"retryable"`
	Type              string  `json:"type"`
}

type acceptanceDiagnostic struct {
	Stage      string       `json:"stage"`
	Message    string       `json:"message"`
	HTTPStatus int          `json:"http_status,omitempty"`
	Job        *jobResponse `json:"job,omitempty"`
}

type acceptanceError struct {
	diagnostic acceptanceDiagnostic
}

func (err *acceptanceError) Error() string {
	if err == nil {
		return ""
	}
	if err.diagnostic.Stage == "" {
		return err.diagnostic.Message
	}
	return fmt.Sprintf("%s: %s", err.diagnostic.Stage, err.diagnostic.Message)
}

func diagnosticFromError(stage string, source error) *acceptanceDiagnostic {
	if source == nil {
		return nil
	}
	var acceptanceFailure *acceptanceError
	if errors.As(source, &acceptanceFailure) && acceptanceFailure != nil {
		diagnostic := acceptanceFailure.diagnostic
		if diagnostic.Stage == "" {
			diagnostic.Stage = stage
		}
		return &diagnostic
	}
	return &acceptanceDiagnostic{Stage: stage, Message: source.Error()}
}

type artifactResponse struct {
	Data []struct {
		ID      string `json:"id"`
		B64JSON string `json:"b64_json"`
	} `json:"data"`
}

type acceptanceReport struct {
	JobID               string                `json:"job_id"`
	PlannedRequests     int                   `json:"planned_requests"`
	Concurrency         int                   `json:"concurrency"`
	AcceptedJobs        int                   `json:"accepted_jobs"`
	ProviderSubmitDelta int64                 `json:"provider_submit_delta"`
	ProviderPollDelta   int64                 `json:"provider_poll_delta"`
	Artifacts           int                   `json:"artifacts"`
	ElapsedMilliseconds int64                 `json:"elapsed_ms"`
	ProviderBefore      providerStats         `json:"provider_before"`
	ProviderAfter       providerStats         `json:"provider_after"`
	Diagnostic          *acceptanceDiagnostic `json:"diagnostic,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

func run(args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	config, err := parseConfig(args, lookup)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if usageErr := writeUsage(stderr); usageErr != nil {
				return 1
			}
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "acceptance configuration error: %v\n", err)
		return 2
	}
	body, err := readBodyFile(config.BodyFile)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "acceptance body error: %v\n", err)
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	report, err := runAcceptance(ctx, config, body)
	if err != nil {
		// Keep a machine-readable failure report in CI artifacts. The command
		// still exits non-zero, while stderr carries the concise human message.
		if report.Diagnostic != nil {
			if reportErr := writeReport(stdout, config.Report, report); reportErr != nil {
				_, _ = fmt.Fprintf(stderr, "acceptance report error: %v\n", reportErr)
			}
		}
		_, _ = fmt.Fprintf(stderr, "acceptance failed: %v\n", err)
		return 1
	}
	if err := writeReport(stdout, config.Report, report); err != nil {
		_, _ = fmt.Fprintf(stderr, "acceptance report error: %v\n", err)
		return 1
	}
	return 0
}

func writeUsage(writer io.Writer) error {
	_, err := fmt.Fprintln(writer, `Usage: media2api-acceptance [flags]

Verify one multi-process Unified Async image path against already running services.
The command never starts or stops services and must only target a disposable test setup.

Flags:
  -url URL                         Unified Async create endpoint (default http://127.0.0.1:8080/v1/jobs)
  -provider-stats-url URL          fake Provider /stats endpoint (default http://127.0.0.1:8090/stats)
  -token VALUE                     raw Client Key; Authorization uses Bearer
  -body-file PATH                  JSON request body (default docs/examples/image-acceptance-job.json)
  -requests N                      concurrent logical submissions (default 100)
  -concurrency N                   maximum in-flight HTTP submissions (default 20)
  -request-timeout DURATION        timeout for each create request (default 30s)
	  -poll-timeout DURATION           maximum wait for each Job (default 2m)
  -poll-interval DURATION          delay between Job reads (default 250ms)
  -max-response-bytes N            per-response bound (default 4194304)
  -report FORMAT                   text or json (default text)`)
	return err
}

func parseConfig(args []string, lookup func(string) (string, bool)) (acceptanceConfig, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	config := acceptanceConfig{
		APIURL:           envOrDefault(lookup, "MEDIA2API_ACCEPTANCE_URL", defaultAPIURL),
		ProviderStatsURL: envOrDefault(lookup, "MEDIA2API_ACCEPTANCE_PROVIDER_STATS_URL", defaultProviderStatsURL),
		Token:            envOrDefault(lookup, "MEDIA2API_ACCEPTANCE_TOKEN", ""),
		BodyFile:         envOrDefault(lookup, "MEDIA2API_ACCEPTANCE_BODY_FILE", defaultAcceptanceBody),
		Requests:         defaultRequests,
		Concurrency:      defaultConcurrency,
		RequestTimeout:   defaultRequestTimeout,
		PollTimeout:      defaultPollTimeout,
		PollInterval:     defaultPollInterval,
		MaxResponseBytes: defaultMaxResponseBytes,
		Report:           envOrDefault(lookup, "MEDIA2API_ACCEPTANCE_REPORT", "text"),
	}
	set := flag.NewFlagSet("media2api-acceptance", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&config.APIURL, "url", config.APIURL, "Unified Async create endpoint")
	set.StringVar(&config.ProviderStatsURL, "provider-stats-url", config.ProviderStatsURL, "fake Provider stats endpoint")
	set.StringVar(&config.Token, "token", config.Token, "raw Client Key")
	set.StringVar(&config.BodyFile, "body-file", config.BodyFile, "JSON request body file")
	set.IntVar(&config.Requests, "requests", config.Requests, "logical submissions")
	set.IntVar(&config.Concurrency, "concurrency", config.Concurrency, "maximum in-flight submissions")
	set.DurationVar(&config.RequestTimeout, "request-timeout", config.RequestTimeout, "per-request timeout")
	set.DurationVar(&config.PollTimeout, "poll-timeout", config.PollTimeout, "maximum shared Job wait")
	set.DurationVar(&config.PollInterval, "poll-interval", config.PollInterval, "delay between Job reads")
	set.Int64Var(&config.MaxResponseBytes, "max-response-bytes", config.MaxResponseBytes, "maximum response bytes")
	set.StringVar(&config.Report, "report", config.Report, "text or json")
	if err := set.Parse(args); err != nil {
		return acceptanceConfig{}, err
	}
	if set.NArg() != 0 {
		return acceptanceConfig{}, fmt.Errorf("unexpected arguments: %v", set.Args())
	}
	config.APIURL = strings.TrimSpace(config.APIURL)
	config.ProviderStatsURL = strings.TrimSpace(config.ProviderStatsURL)
	config.Token = strings.TrimSpace(config.Token)
	config.BodyFile = strings.TrimSpace(config.BodyFile)
	config.Report = strings.ToLower(strings.TrimSpace(config.Report))
	if err := validateHTTPURL(config.APIURL, "--url"); err != nil {
		return acceptanceConfig{}, err
	}
	if err := validateHTTPURL(config.ProviderStatsURL, "--provider-stats-url"); err != nil {
		return acceptanceConfig{}, err
	}
	if config.Token == "" || strings.ContainsAny(config.Token, "\r\n") {
		return acceptanceConfig{}, fmt.Errorf("--token is required and must not contain CR/LF")
	}
	if config.BodyFile == "" {
		return acceptanceConfig{}, fmt.Errorf("--body-file must not be empty")
	}
	if config.Requests < 1 || config.Requests > maxAcceptanceRequests {
		return acceptanceConfig{}, fmt.Errorf("--requests must be between 1 and %d", maxAcceptanceRequests)
	}
	if config.Concurrency < 1 || config.Concurrency > maxAcceptanceConcurrency || config.Concurrency > config.Requests {
		return acceptanceConfig{}, fmt.Errorf("--concurrency must be between 1 and both --requests and %d", maxAcceptanceConcurrency)
	}
	if config.RequestTimeout <= 0 || config.RequestTimeout > maxAcceptanceRequestTimeout {
		return acceptanceConfig{}, fmt.Errorf("--request-timeout must be between 1ns and %s", maxAcceptanceRequestTimeout)
	}
	if config.PollTimeout <= 0 || config.PollTimeout > maxAcceptancePollTimeout {
		return acceptanceConfig{}, fmt.Errorf("--poll-timeout must be between 1ns and %s", maxAcceptancePollTimeout)
	}
	if config.PollInterval < minAcceptancePollInterval || config.PollInterval > maxAcceptancePollInterval {
		return acceptanceConfig{}, fmt.Errorf("--poll-interval must be between %s and %s", minAcceptancePollInterval, maxAcceptancePollInterval)
	}
	if config.PollInterval > config.PollTimeout {
		return acceptanceConfig{}, fmt.Errorf("--poll-interval must not exceed --poll-timeout")
	}
	if config.MaxResponseBytes < 1 || config.MaxResponseBytes > maxAcceptanceResponse {
		return acceptanceConfig{}, fmt.Errorf("--max-response-bytes must be between 1 and %d", maxAcceptanceResponse)
	}
	if config.Report != "text" && config.Report != "json" {
		return acceptanceConfig{}, fmt.Errorf("--report must be text or json")
	}
	return config, nil
}

func validateHTTPURL(value, name string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%s must be an http or https URL without userinfo, query, or fragment", name)
	}
	return nil
}

func envOrDefault(lookup func(string) (string, bool), name, fallback string) string {
	if value, ok := lookup(name); ok && strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func readBodyFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxAcceptanceBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}
	if int64(len(body)) > maxAcceptanceBodyBytes {
		return nil, fmt.Errorf("%q exceeds %d bytes", path, maxAcceptanceBodyBytes)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("%q is empty", path)
	}
	if !json.Valid(body) {
		return nil, fmt.Errorf("%q is not valid JSON", path)
	}
	return body, nil
}

func runAcceptance(ctx context.Context, config acceptanceConfig, body []byte) (report acceptanceReport, err error) {
	startedAt := time.Now()
	defer func() {
		report.ElapsedMilliseconds = time.Since(startedAt).Milliseconds()
	}()
	transport := &http.Transport{
		MaxIdleConns:          config.Concurrency * 2,
		MaxIdleConnsPerHost:   config.Concurrency,
		MaxConnsPerHost:       config.Concurrency,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: config.RequestTimeout,
		TLSHandshakeTimeout:   10 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		// Endpoints are operator-supplied and requests carry a Client Key. Do
		// not follow redirects to an unexpected host or silently hide a bad
		// Compose binding behind a second URL.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer transport.CloseIdleConnections()
	before, err := fetchProviderStats(ctx, client, config.ProviderStatsURL, config.RequestTimeout)
	if err != nil {
		wrapped := fmt.Errorf("read Provider stats before workload: %w", err)
		return acceptanceReport{Diagnostic: diagnosticFromError("provider_stats_before", wrapped)}, wrapped
	}
	jobIDs, err := createJobs(ctx, client, config, body)
	if err != nil {
		return acceptanceReport{ProviderBefore: before, Diagnostic: diagnosticFromError("job_create", err)}, err
	}
	artifacts, err := waitForJobs(ctx, client, config, jobIDs)
	if err != nil {
		return acceptanceReport{
			JobID:           jobIDs[0],
			PlannedRequests: config.Requests,
			Concurrency:     config.Concurrency,
			AcceptedJobs:    len(jobIDs),
			Artifacts:       artifacts,
			ProviderBefore:  before,
			Diagnostic:      diagnosticFromError("job_completion", err),
		}, err
	}
	after, err := fetchProviderStats(ctx, client, config.ProviderStatsURL, config.RequestTimeout)
	if err != nil {
		wrapped := fmt.Errorf("read Provider stats after workload: %w", err)
		return acceptanceReport{
			JobID:           jobIDs[0],
			PlannedRequests: config.Requests,
			Concurrency:     config.Concurrency,
			AcceptedJobs:    len(jobIDs),
			Artifacts:       artifacts,
			ProviderBefore:  before,
			Diagnostic:      diagnosticFromError("provider_stats_after", wrapped),
		}, wrapped
	}
	submitDelta := after.Submits - before.Submits
	pollDelta := after.Polls - before.Polls
	if submitDelta != int64(config.Requests) {
		err := fmt.Errorf("Provider Submit delta = %d, want exactly %d", submitDelta, config.Requests)
		return acceptanceReport{JobID: jobIDs[0], PlannedRequests: config.Requests, Concurrency: config.Concurrency, AcceptedJobs: len(jobIDs), Artifacts: artifacts, ProviderBefore: before, ProviderAfter: after, Diagnostic: diagnosticFromError("provider_submit_check", err)}, err
	}
	if pollDelta < 1 {
		err := fmt.Errorf("Provider Poll delta = %d, want at least 1", pollDelta)
		return acceptanceReport{JobID: jobIDs[0], PlannedRequests: config.Requests, Concurrency: config.Concurrency, AcceptedJobs: len(jobIDs), Artifacts: artifacts, ProviderBefore: before, ProviderAfter: after, Diagnostic: diagnosticFromError("provider_poll_check", err)}, err
	}
	return acceptanceReport{
		JobID:               jobIDs[0],
		PlannedRequests:     config.Requests,
		Concurrency:         config.Concurrency,
		AcceptedJobs:        len(jobIDs),
		ProviderSubmitDelta: submitDelta,
		ProviderPollDelta:   pollDelta,
		Artifacts:           artifacts,
		ElapsedMilliseconds: time.Since(startedAt).Milliseconds(),
		ProviderBefore:      before,
		ProviderAfter:       after,
	}, nil
}

func createJobs(ctx context.Context, client *http.Client, config acceptanceConfig, body []byte) ([]string, error) {
	jobs := make(chan struct{}, config.Requests)
	results := make(chan createResult, config.Requests)
	var workers sync.WaitGroup
	workers.Add(config.Concurrency)
	for range config.Concurrency {
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case _, ok := <-jobs:
					if !ok {
						return
					}
					results <- createOne(ctx, client, config, body)
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for index := 0; index < config.Requests; index++ {
			select {
			case jobs <- struct{}{}:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		workers.Wait()
		close(results)
	}()

	jobIDs := make([]string, 0, config.Requests)
	seen := make(map[string]struct{}, config.Requests)
	completed := 0
	var firstErr error
	for result := range results {
		completed++
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
		if result.err != nil {
			continue
		}
		if result.response.ID == "" {
			if firstErr == nil {
				firstErr = fmt.Errorf("create response did not contain a Job ID")
			}
			continue
		}
		if _, duplicate := seen[result.response.ID]; duplicate {
			if firstErr == nil {
				firstErr = fmt.Errorf("concurrent responses reused Job ID %q", result.response.ID)
			}
			continue
		}
		seen[result.response.ID] = struct{}{}
		jobIDs = append(jobIDs, result.response.ID)
	}
	if completed != config.Requests {
		if firstErr == nil {
			firstErr = fmt.Errorf("completed %d of %d create requests", completed, config.Requests)
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if len(jobIDs) != config.Requests {
		return nil, fmt.Errorf("accepted %d of %d create requests with distinct Job IDs", len(jobIDs), config.Requests)
	}
	for _, jobID := range jobIDs {
		if !jobIDPattern.MatchString(jobID) {
			return nil, fmt.Errorf("create response Job ID %q does not match the public Job ID contract", jobID)
		}
	}
	return jobIDs, nil
}

type createResult struct {
	response createResponse
	err      error
}

func createOne(parent context.Context, client *http.Client, config acceptanceConfig, body []byte) createResult {
	ctx, cancel := context.WithTimeout(parent, config.RequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.APIURL, bytes.NewReader(body))
	if err != nil {
		return createResult{err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+config.Token)
	response, err := client.Do(request)
	if err != nil {
		return createResult{err: err}
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(response.Body, config.MaxResponseBytes+1))
	if err != nil {
		return createResult{err: fmt.Errorf("read create response: %w", err)}
	}
	if int64(len(payload)) > config.MaxResponseBytes {
		return createResult{err: fmt.Errorf("create response exceeds %d bytes", config.MaxResponseBytes)}
	}
	if response.StatusCode != http.StatusAccepted {
		return createResult{err: fmt.Errorf("create request returned HTTP %d: %s", response.StatusCode, truncate(string(payload)))}
	}
	var decoded createResponse
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return createResult{err: fmt.Errorf("decode create response: %w", err)}
	}
	return createResult{response: decoded}
}

func waitForJobs(ctx context.Context, client *http.Client, config acceptanceConfig, jobIDs []string) (int, error) {
	workersCount := min(config.Concurrency, len(jobIDs))
	jobs := make(chan string, len(jobIDs))
	results := make(chan jobWorkResult, len(jobIDs))
	var workers sync.WaitGroup
	workers.Add(workersCount)
	for range workersCount {
		go func() {
			defer workers.Done()
			for jobID := range jobs {
				if err := waitForJob(ctx, client, config, jobID); err != nil {
					results <- jobWorkResult{err: fmt.Errorf("wait for Job %s: %w", jobID, err)}
					continue
				}
				count, err := fetchArtifacts(ctx, client, config, jobID)
				if err != nil {
					results <- jobWorkResult{err: fmt.Errorf("fetch Artifacts for Job %s: %w", jobID, err)}
					continue
				}
				results <- jobWorkResult{artifacts: count}
			}
		}()
	}
	for _, jobID := range jobIDs {
		jobs <- jobID
	}
	close(jobs)
	go func() {
		workers.Wait()
		close(results)
	}()
	artifacts := 0
	completed := 0
	var firstErr error
	for result := range results {
		completed++
		artifacts += result.artifacts
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
	}
	if firstErr != nil {
		return artifacts, firstErr
	}
	if completed != len(jobIDs) {
		return artifacts, fmt.Errorf("completed %d of %d accepted Jobs", completed, len(jobIDs))
	}
	return artifacts, nil
}

type jobWorkResult struct {
	artifacts int
	err       error
}

func waitForJob(parent context.Context, client *http.Client, config acceptanceConfig, jobID string) error {
	ctx, cancel := context.WithTimeout(parent, config.PollTimeout)
	defer cancel()
	endpoint := strings.TrimRight(config.APIURL, "/") + "/" + jobID
	var lastJob *jobResponse
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("build Job query: %w", err)
		}
		request.Header.Set("Authorization", "Bearer "+config.Token)
		response, err := client.Do(request)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("Job %s did not complete within %s", jobID, config.PollTimeout)
			}
			return fmt.Errorf("query Job %s: %w", jobID, err)
		}
		payload, readErr := io.ReadAll(io.LimitReader(response.Body, config.MaxResponseBytes+1))
		_ = response.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read Job %s response: %w", jobID, readErr)
		}
		if int64(len(payload)) > config.MaxResponseBytes {
			return fmt.Errorf("Job %s response exceeds %d bytes", jobID, config.MaxResponseBytes)
		}
		if response.StatusCode != http.StatusOK {
			return &acceptanceError{diagnostic: acceptanceDiagnostic{
				Stage: "job_poll", Message: fmt.Sprintf("query Job %s returned HTTP %d: %s", jobID, response.StatusCode, truncate(string(payload))),
				HTTPStatus: response.StatusCode, Job: lastJob,
			}}
		}
		var job jobResponse
		if err := json.Unmarshal(payload, &job); err != nil {
			return fmt.Errorf("decode Job %s response: %w", jobID, err)
		}
		if job.ID != jobID {
			return fmt.Errorf("query Job %s returned mismatched Job ID %q", jobID, job.ID)
		}
		lastJob = &job
		switch strings.ToLower(job.Status) {
		case "succeeded":
			return nil
		case "failed", "canceled":
			return &acceptanceError{diagnostic: acceptanceDiagnostic{
				Stage: "job_poll", Message: fmt.Sprintf("Job %s reached terminal status %q", jobID, job.Status), Job: &job,
			}}
		}
		select {
		case <-ctx.Done():
			return &acceptanceError{diagnostic: acceptanceDiagnostic{
				Stage: "job_poll", Message: fmt.Sprintf("Job %s did not complete within %s", jobID, config.PollTimeout), Job: lastJob,
			}}
		case <-time.After(config.PollInterval):
		}
	}
}

func fetchArtifacts(parent context.Context, client *http.Client, config acceptanceConfig, jobID string) (int, error) {
	ctx, cancel := context.WithTimeout(parent, config.RequestTimeout)
	defer cancel()
	endpoint := strings.TrimRight(config.APIURL, "/") + "/" + jobID + "/artifacts?projection=base64"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, fmt.Errorf("build Artifact query: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+config.Token)
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("query Artifacts for %s: %w", jobID, err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(response.Body, config.MaxResponseBytes+1))
	if err != nil {
		return 0, fmt.Errorf("read Artifacts for %s: %w", jobID, err)
	}
	if int64(len(payload)) > config.MaxResponseBytes {
		return 0, fmt.Errorf("Artifact response exceeds %d bytes", config.MaxResponseBytes)
	}
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Artifact query for %s returned HTTP %d: %s", jobID, response.StatusCode, truncate(string(payload)))
	}
	var decoded artifactResponse
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return 0, fmt.Errorf("decode Artifacts for %s: %w", jobID, err)
	}
	if len(decoded.Data) == 0 {
		return 0, fmt.Errorf("Job %s completed without output Artifacts", jobID)
	}
	for _, artifact := range decoded.Data {
		if artifact.ID == "" || artifact.B64JSON == "" {
			return 0, fmt.Errorf("Job %s returned an Artifact without id or b64_json", jobID)
		}
		if _, err := base64.StdEncoding.DecodeString(artifact.B64JSON); err != nil {
			return 0, fmt.Errorf("Artifact %s is not valid standard Base64: %w", artifact.ID, err)
		}
	}
	return len(decoded.Data), nil
}

func fetchProviderStats(parent context.Context, client *http.Client, endpoint string, timeout time.Duration) (providerStats, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return providerStats{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return providerStats{}, err
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxAcceptanceResponse+1))
	if err != nil {
		return providerStats{}, err
	}
	if int64(len(payload)) > maxAcceptanceResponse {
		return providerStats{}, fmt.Errorf("Provider stats response exceeds %d bytes", maxAcceptanceResponse)
	}
	if response.StatusCode != http.StatusOK {
		return providerStats{}, fmt.Errorf("Provider stats returned HTTP %d: %s", response.StatusCode, truncate(string(payload)))
	}
	var stats providerStats
	if err := json.Unmarshal(payload, &stats); err != nil {
		return providerStats{}, fmt.Errorf("decode Provider stats: %w", err)
	}
	return stats, nil
}

func truncate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 512 {
		return value[:512] + "..."
	}
	return value
}

func writeReport(writer io.Writer, format string, report acceptanceReport) error {
	if format == "json" {
		return json.NewEncoder(writer).Encode(report)
	}
	if _, err := fmt.Fprintf(writer,
		"first_job=%s requests=%d accepted_jobs=%d concurrency=%d artifacts=%d elapsed=%dms\n"+
			"provider_submit_delta=%d provider_poll_delta=%d before={submits:%d polls:%d} after={submits:%d polls:%d}\n",
		report.JobID, report.PlannedRequests, report.AcceptedJobs, report.Concurrency, report.Artifacts,
		report.ElapsedMilliseconds, report.ProviderSubmitDelta, report.ProviderPollDelta,
		report.ProviderBefore.Submits, report.ProviderBefore.Polls, report.ProviderAfter.Submits, report.ProviderAfter.Polls,
	); err != nil {
		return err
	}
	if report.Diagnostic == nil {
		return nil
	}
	_, err := fmt.Fprintf(writer, "diagnostic stage=%s http_status=%d message=%s\n",
		report.Diagnostic.Stage, report.Diagnostic.HTTPStatus, report.Diagnostic.Message)
	if err != nil {
		return err
	}
	if report.Diagnostic.Job != nil && report.Diagnostic.Job.Error != nil {
		jobError := report.Diagnostic.Job.Error
		_, err = fmt.Fprintf(writer, "job_error code=%s type=%s retryable=%t message=%s\n",
			jobError.Code, jobError.Type, jobError.Retryable, jobError.Message)
	}
	return err
}
