// Package unifiedasync implements the Media2API Unified Async Jobs Provider
// adapter. It submits canonical requests and owns only the remote task
// lifecycle; scheduling, retries, and artifact persistence stay in the host.
package unifiedasync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

const (
	defaultMaxResponseBytes = 4 << 20
	defaultMaxRequestBytes  = 20 << 20
)

type Config struct {
	BaseURL        string
	APIKey         string
	Headers        http.Header
	HTTP           *httpx.Client
	InputResolver  provider.InputResolver
	MaxInputBytes  int64
	MaxOutputBytes int64
}

type Executor struct {
	baseURL       string
	apiKey        string
	headers       http.Header
	http          *httpx.Client
	inputResolver provider.InputResolver
}

func New(config Config) (*Executor, error) {
	if strings.TrimSpace(config.BaseURL) == "" {
		return nil, errors.New("Unified Async base URL is required")
	}
	if _, err := httpx.JoinURL(config.BaseURL, "/jobs"); err != nil {
		return nil, fmt.Errorf("Unified Async base URL: %w", err)
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = defaultMaxRequestBytes
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = defaultMaxResponseBytes
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, errors.New("Unified Async byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{
			MaxRequestBytes:  config.MaxInputBytes,
			MaxResponseBytes: config.MaxOutputBytes,
			UserAgent:        "media2api/unified-async",
		})
		if err != nil {
			return nil, err
		}
		config.HTTP = client
	}
	return &Executor{
		baseURL:       strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"),
		apiKey:        strings.TrimSpace(config.APIKey),
		headers:       cloneHeader(config.Headers),
		http:          config.HTTP,
		inputResolver: config.InputResolver,
	}, nil
}

func (executor *Executor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	return PlanSubmission(snapshot)
}

func (executor *Executor) Submit(ctx context.Context, snapshot provider.ExecutionSnapshot) provider.Submission {
	if err := snapshot.Validate(); err != nil {
		return notSent(provider.FailureInvalidRequest, "invalid_snapshot", err)
	}
	decision := executor.PlanSubmission(snapshot.Capability())
	if err := decision.Validate(); err != nil {
		return notSent(provider.FailureInternal, "invalid_capability_decision", err)
	}
	if !decision.IsLossless() {
		issue := *decision.Issue
		return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{
			Class: provider.FailureInvalidRequest, Code: issue.Code, Param: issue.Param, Message: issue.Message,
			Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
		}}
	}
	if !executor.matches(snapshot.Capability()) {
		return notSent(provider.FailureInvalidRequest, "protocol_mismatch", errors.New("frozen route does not match the Unified Async adapter"))
	}
	body, err := executor.createRequestBody(ctx, snapshot)
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "request_build_failed", err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "request_encode_failed", err)
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, "/jobs")
	if err != nil {
		return notSent(provider.FailureInternal, "invalid_provider_url", err)
	}
	header := executor.authHeaders()
	header.Set("Content-Type", "application/json")
	header.Set("Idempotency-Key", snapshot.ProviderIdempotencyKey)
	exchange, err := executor.http.Do(ctx, httpx.Request{
		Method: http.MethodPost, URL: endpoint, Header: header,
		Body: bytes.NewReader(encoded), ContentLength: int64(len(encoded)),
	})
	if err != nil {
		return notSent(provider.FailureInternal, "http_request_invalid", err)
	}
	if exchange.Err != nil {
		if exchange.Stage == provider.ExchangeBeforeRequestWrite && !exchange.BodyLimited {
			return notSent(provider.FailureTransport, transportCode(exchange), exchange.Err)
		}
		return ambiguousSubmission(transportCode(exchange), exchange.Err, exchange)
	}
	if !exchange.SuccessfulStatus() {
		if exchange.StatusCode >= 500 {
			return ambiguousSubmission("submit_outcome_unknown", errors.New("upstream could not confirm whether the task was created"), exchange)
		}
		failure := httpFailure(exchange, "submit")
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	var result remoteJob
	if err := json.Unmarshal(exchange.Body, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		return ambiguousSubmission("invalid_submit_response", errors.New("upstream response omitted the task ID"), exchange)
	}
	return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{
		ID: result.ID, ProviderRequestID: exchange.RequestID,
	}}
}

func (executor *Executor) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if err := operation.Validate(); err != nil {
		return pollAmbiguous("invalid_operation", err, provider.ExchangeRequestWriteStarted)
	}
	if !executor.matches(operation.Execution.Capability()) {
		return pollAmbiguous("protocol_mismatch", errors.New("frozen route does not match the Unified Async adapter"), provider.ExchangeRequestWriteStarted)
	}
	job, exchange, err := executor.getJob(ctx, operation.Remote.ID)
	if err != nil {
		if !exchange.SuccessfulStatus() && exchange.StatusCode != 0 {
			return pollHTTPFailure(exchange, "poll")
		}
		return pollAmbiguousWithExchange("job_lookup_failed", err, exchange)
	}
	if job.ID != "" && job.ID != operation.Remote.ID {
		return pollAmbiguousWithExchange("job_identity_mismatch", errors.New("upstream returned a different task ID"), exchange)
	}
	status := strings.ToUpper(strings.TrimSpace(job.Status))
	switch status {
	case "CREATED", "PREPARING_INPUTS", "QUEUED", "RUNNING", "PROVIDER_PENDING", "STORING_ARTIFACTS", "FINALIZING", "RETRY_WAIT", "RECONCILING", "CANCEL_REQUESTED":
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	case "REVIEW_REQUIRED":
		return pollAmbiguousWithExchange("upstream_review_required", errors.New("upstream task requires operator review"), exchange)
	case "CANCELED", "CANCELLED":
		return provider.PollResult{Disposition: provider.PollFailed, Failure: &provider.Failure{
			Class: provider.FailureCanceled, Code: "provider_task_canceled", Message: "upstream task was canceled",
			Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: exchange.Stage, ExchangeID: exchange.RequestID,
		}}
	case "FAILED":
		return provider.PollResult{Disposition: provider.PollFailed, Failure: &provider.Failure{
			Class: provider.FailureProvider, Code: safeFailureCode(job.Error.Code), Message: "upstream task failed",
			Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: exchange.Stage, ExchangeID: exchange.RequestID,
		}}
	case "SUCCEEDED":
		completion, artifactExchange, err := executor.getCompletion(ctx, operation.Execution, operation.Remote.ID, exchange.RequestID)
		if err != nil {
			if !artifactExchange.SuccessfulStatus() && artifactExchange.StatusCode != 0 {
				return pollHTTPFailure(artifactExchange, "artifacts")
			}
			return pollAmbiguousWithExchange("result_lookup_failed", err, artifactExchange)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion, RetryAfter: artifactExchange.RetryAfter}
	default:
		return pollAmbiguousWithExchange("unknown_task_status", errors.New("upstream returned an unknown task status"), exchange)
	}
}

func (executor *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := request.Validate(); err != nil {
		return provider.NewReviewRequired("invalid_reconciliation_request", err.Error())
	}
	if request.Remote == nil {
		return provider.NewReviewRequired("remote_task_id_unavailable", "Unified Async reconciliation requires the upstream task ID")
	}
	remote := *request.Remote
	if remote.ProviderRequestID == "" {
		remote.ProviderRequestID = request.ProviderRequestID
	}
	return provider.ReconciliationFromPoll(remote, executor.Poll(ctx, provider.OperationContext{Execution: request.Execution, Remote: remote}))
}

func (executor *Executor) Cancel(ctx context.Context, operation provider.OperationContext) provider.Cancellation {
	if err := operation.Validate(); err != nil {
		return cancellationNotSent("invalid_operation", err)
	}
	if !executor.matches(operation.Execution.Capability()) {
		return cancellationNotSent("protocol_mismatch", errors.New("frozen route does not match the Unified Async adapter"))
	}
	endpoint, err := executor.jobEndpoint(operation.Remote.ID, "/cancel")
	if err != nil {
		return cancellationAmbiguous("invalid_cancel_url", err)
	}
	exchange, err := executor.http.Do(ctx, httpx.Request{Method: http.MethodPost, URL: endpoint, Header: executor.authHeaders()})
	if err != nil {
		return cancellationAmbiguous("http_request_invalid", err)
	}
	if exchange.Err != nil {
		if exchange.Stage == provider.ExchangeBeforeRequestWrite {
			return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{
				Class: provider.FailureTransport, Code: transportCode(exchange), Message: "upstream cancellation was not sent",
				Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: exchange.Stage,
			}}
		}
		return cancellationAmbiguous("cancel_transport_failed", exchange.Err)
	}
	if exchange.StatusCode == http.StatusNotFound {
		return provider.Cancellation{Disposition: provider.CancellationTooLate}
	}
	if exchange.StatusCode == http.StatusMethodNotAllowed || exchange.StatusCode == http.StatusNotImplemented {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	if !exchange.SuccessfulStatus() {
		return cancellationAmbiguous("cancel_rejected", errors.New("upstream did not confirm cancellation"))
	}
	var job remoteJob
	if err := json.Unmarshal(exchange.Body, &job); err != nil {
		return cancellationAmbiguous("invalid_cancel_response", err)
	}
	switch strings.ToUpper(strings.TrimSpace(job.Status)) {
	case "CANCELED", "CANCELLED":
		return provider.Cancellation{Disposition: provider.CancellationConfirmed}
	case "CREATED", "PREPARING_INPUTS", "QUEUED", "RUNNING", "PROVIDER_PENDING", "STORING_ARTIFACTS", "FINALIZING", "RETRY_WAIT", "RECONCILING", "CANCEL_REQUESTED":
		return provider.Cancellation{Disposition: provider.CancellationRequested}
	case "SUCCEEDED", "FAILED":
		return provider.Cancellation{Disposition: provider.CancellationTooLate}
	default:
		return cancellationAmbiguous("unknown_cancel_status", errors.New("upstream returned an unknown task status"))
	}
}

func (executor *Executor) createRequestBody(ctx context.Context, snapshot provider.ExecutionSnapshot) (map[string]any, error) {
	request, err := normalizeRequest(snapshot.Request)
	if err != nil {
		return nil, fmt.Errorf("normalize canonical request: %w", err)
	}
	input := map[string]any{}
	if request.Prompt != "" {
		input["prompt"] = request.Prompt
	}
	if request.NegativePrompt != "" {
		input["negative_prompt"] = request.NegativePrompt
	}
	if len(request.Inputs) > 0 {
		artifacts := make([]map[string]string, 0, len(request.Inputs))
		for index, reference := range request.Inputs {
			inputURL, err := provider.ResolveInputURL(ctx, executor.inputResolver, snapshot, reference)
			if err != nil {
				return nil, fmt.Errorf("resolve input artifact %d: %w", index, err)
			}
			artifacts = append(artifacts, map[string]string{"url": inputURL})
		}
		input["artifacts"] = artifacts
	}
	if request.Mask != nil {
		inputURL, err := provider.ResolveInputURL(ctx, executor.inputResolver, snapshot, *request.Mask)
		if err != nil {
			return nil, fmt.Errorf("resolve image mask: %w", err)
		}
		input["mask"] = map[string]string{"url": inputURL}
	}
	body := map[string]any{
		"model": snapshot.UpstreamModelID, "media_kind": request.Kind,
		"operation": request.Operation, "input": input,
	}
	output := map[string]any{}
	if delivery := upstreamImageDelivery(snapshot); delivery != "" {
		output["delivery"] = delivery
	}
	if request.ImageContract == nil || request.ImageContract.Output.Count.Mode != "auto" {
		output["count"] = request.Output.Count
	}
	if request.Output.Width > 0 {
		output["width"], output["height"] = request.Output.Width, request.Output.Height
	}
	if request.Output.AspectRatio != "" {
		output["aspect_ratio"] = request.Output.AspectRatio
	}
	if request.Output.Quality != "" {
		output["quality"] = request.Output.Quality
	}
	if request.Output.DurationSeconds > 0 {
		output["duration_seconds"] = request.Output.DurationSeconds
	}
	body["output"] = output
	if len(request.ProviderOptions) > 0 {
		body["provider_options"] = request.ProviderOptions
	}
	return body, nil
}

func (executor *Executor) getJob(ctx context.Context, id string) (remoteJob, httpx.Exchange, error) {
	endpoint, err := executor.jobEndpoint(id, "")
	if err != nil {
		return remoteJob{}, httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite}, err
	}
	exchange, err := executor.http.Do(ctx, httpx.Request{Method: http.MethodGet, URL: endpoint, Header: executor.authHeaders()})
	if err != nil {
		return remoteJob{}, httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite}, err
	}
	if exchange.Err != nil {
		return remoteJob{}, exchange, exchange.Err
	}
	if !exchange.SuccessfulStatus() {
		return remoteJob{}, exchange, errors.New("upstream rejected task lookup")
	}
	var job remoteJob
	if err := json.Unmarshal(exchange.Body, &job); err != nil || strings.TrimSpace(job.Status) == "" {
		return remoteJob{}, exchange, errors.New("upstream returned an invalid task response")
	}
	return job, exchange, nil
}

func (executor *Executor) getCompletion(ctx context.Context, snapshot provider.ExecutionSnapshot, id, requestID string) (*provider.Completion, httpx.Exchange, error) {
	endpoint, err := executor.jobEndpoint(id, "/artifacts")
	if err != nil {
		return nil, httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite}, err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite}, err
	}
	projection := upstreamImageDelivery(snapshot)
	if snapshot.Request.Kind == media.KindVideo {
		projection = "url"
	}
	if projection != "" {
		query := parsed.Query()
		query.Set("projection", projection)
		parsed.RawQuery = query.Encode()
	}
	exchange, err := executor.http.Do(ctx, httpx.Request{Method: http.MethodGet, URL: parsed.String(), Header: executor.authHeaders()})
	if err != nil {
		return nil, httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite}, err
	}
	if exchange.Err != nil {
		return nil, exchange, exchange.Err
	}
	if !exchange.SuccessfulStatus() {
		return nil, exchange, errors.New("upstream rejected artifact lookup")
	}
	var result artifactList
	if err := json.Unmarshal(exchange.Body, &result); err != nil || result.Object != "list" {
		return nil, exchange, errors.New("upstream returned an invalid Artifact response")
	}
	outputs := make([]provider.OutputSource, 0, len(result.Data))
	mediaType := "image/png"
	if snapshot.Request.Kind == media.KindVideo {
		mediaType = "video/mp4"
	}
	for _, artifact := range result.Data {
		if !strings.EqualFold(artifact.Kind, "output") ||
			(!strings.EqualFold(artifact.ContentStatus, "AVAILABLE") && !strings.EqualFold(artifact.ContentStatus, "EXTERNAL")) {
			continue
		}
		outputType := strings.TrimSpace(artifact.MediaType)
		if outputType == "" {
			outputType = mediaType
		}
		if artifact.URL != "" && (artifact.B64JSON == "" || snapshot.CanReturnImageURL(outputType)) {
			if media.ValidDirectImageURL(artifact.URL) {
				outputs = append(outputs, provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: outputType, URL: artifact.URL})
				continue
			}
			if artifact.B64JSON == "" {
				return nil, exchange, errors.New("upstream returned an invalid result URL")
			}
		}
		if artifact.B64JSON != "" {
			body, err := base64.StdEncoding.DecodeString(artifact.B64JSON)
			if err != nil || len(body) == 0 {
				return nil, exchange, errors.New("upstream returned invalid Base64 output")
			}
			outputs = append(outputs, provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: outputType, Inline: io.NopCloser(bytes.NewReader(body))})
		}
	}
	if len(outputs) == 0 {
		return nil, exchange, errors.New("upstream task completed without available output Artifacts")
	}
	if snapshot.Request.Output.Count > 0 && len(outputs) > snapshot.Request.Output.Count {
		return nil, exchange, errors.New("upstream returned more outputs than requested")
	}
	return &provider.Completion{
		Outputs: outputs, ProviderRequestID: firstNonEmpty(requestID, exchange.RequestID),
		UsageMeasurements: []media.UsageMeasurement{{Unit: string(snapshot.Request.Kind), Quantity: int64(len(outputs))}},
	}, exchange, nil
}

// Only caller-supplied native image delivery belongs on the supplier wire.
// An omitted projection lets the upstream use the delivery of its own job.
func upstreamImageDelivery(snapshot provider.ExecutionSnapshot) string {
	if snapshot.Request.Kind != media.KindImage || snapshot.ProcessingPolicy.Media.ResponseFormatMode == "LOCAL" {
		return ""
	}
	return strings.ToLower(snapshot.Request.RequestedDelivery)
}

func (executor *Executor) jobEndpoint(id, suffix string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("upstream task ID is required")
	}
	return httpx.JoinURL(executor.baseURL, "/jobs/"+url.PathEscape(id)+suffix)
}

func (executor *Executor) authHeaders() http.Header {
	header := cloneHeader(executor.headers)
	if executor.apiKey != "" && header.Get("Authorization") == "" {
		header.Set("Authorization", "Bearer "+executor.apiKey)
	}
	header.Set("Accept", "application/json")
	return header
}

func (executor *Executor) matches(snapshot provider.CapabilitySnapshot) bool {
	return snapshot.Protocol == "MEDIA2API" && snapshot.AdapterRevision == AdapterRevision && snapshot.TemplateRevision == ""
}

type remoteJob struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  struct {
		Code string `json:"code"`
	} `json:"error"`
}

type artifactList struct {
	Object string `json:"object"`
	Data   []struct {
		Kind          string `json:"kind"`
		ContentStatus string `json:"content_status"`
		MediaType     string `json:"media_type"`
		URL           string `json:"url"`
		B64JSON       string `json:"b64_json"`
	} `json:"data"`
}

func cloneHeader(source http.Header) http.Header {
	if source == nil {
		return make(http.Header)
	}
	return source.Clone()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func safeFailureCode(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "provider_task_failed"
	}
	if len(value) > 96 {
		return "provider_task_failed"
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') && character != '_' && character != '-' && character != '.' {
			return "provider_task_failed"
		}
	}
	return value
}

func httpFailure(exchange httpx.Exchange, operation string) *provider.Failure {
	class, retry, liability := provider.FailureProvider, provider.RetryNone, provider.LiabilityNone
	code := fmt.Sprintf("%s_http_%d", operation, exchange.StatusCode)
	switch exchange.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		class = provider.FailureAuthentication
	case http.StatusTooManyRequests:
		class, retry = provider.FailureRateLimited, provider.RetryNewAttemptAny
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
		class = provider.FailureInvalidRequest
	default:
		if exchange.StatusCode >= 500 {
			liability, retry = provider.LiabilityPossible, provider.RetryReconcile
		}
	}
	return &provider.Failure{Class: class, Code: code, Message: "upstream returned an HTTP error", Retry: retry,
		RetryAfter: exchange.RetryAfter, Liability: liability, Stage: exchange.Stage, ExchangeID: exchange.RequestID}
}

func pollHTTPFailure(exchange httpx.Exchange, operation string) provider.PollResult {
	failure := httpFailure(exchange, operation)
	if exchange.StatusCode >= 500 || exchange.StatusCode == http.StatusNotFound || exchange.StatusCode == http.StatusTooManyRequests {
		failure.Retry = provider.RetryReconcile
		failure.Liability = provider.LiabilityPossible
		return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: failure, RetryAfter: exchange.RetryAfter}
	}
	failure.Retry = provider.RetryNone
	return provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
}

func notSent(class provider.FailureClass, code string, cause error) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{
		Class: class, Code: code, Message: safeMessage(cause), Retry: provider.RetrySameAttempt,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	}}
}

func ambiguousSubmission(code string, cause error, exchange httpx.Exchange) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: &provider.Failure{
		Class: provider.FailureProvider, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile,
		RetryAfter: exchange.RetryAfter, Liability: provider.LiabilityPossible,
		Stage: nonBeforeStage(exchange.Stage), ExchangeID: exchange.RequestID,
	}}
}

func pollAmbiguous(code string, cause error, stage provider.ExchangeStage) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: &provider.Failure{
		Class: provider.FailureInternal, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: nonBeforeStage(stage),
	}}
}

func pollAmbiguousWithExchange(code string, cause error, exchange httpx.Exchange) provider.PollResult {
	result := pollAmbiguous(code, cause, exchange.Stage)
	result.RetryAfter = exchange.RetryAfter
	result.Failure.ExchangeID = exchange.RequestID
	return result
}

func cancellationNotSent(code string, cause error) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{
		Class: provider.FailureInvalidRequest, Code: code, Message: safeMessage(cause), Retry: provider.RetrySameAttempt,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	}}
}

func cancellationAmbiguous(code string, cause error) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: &provider.Failure{
		Class: provider.FailureTransport, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted,
	}}
}

func transportCode(exchange httpx.Exchange) string {
	if errors.Is(exchange.Err, httpx.ErrRequestTooLarge) {
		return "request_too_large"
	}
	if errors.Is(exchange.Err, httpx.ErrResponseTooLarge) {
		return "response_too_large"
	}
	if errors.Is(exchange.Err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(exchange.Err, context.Canceled) {
		return "canceled"
	}
	if exchange.Redirected {
		return "redirect_rejected"
	}
	return "transport_failed"
}

func nonBeforeStage(stage provider.ExchangeStage) provider.ExchangeStage {
	if stage == provider.ExchangeBeforeRequestWrite {
		return provider.ExchangeRequestWriteStarted
	}
	return stage
}

func safeMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "provider exchange canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "provider exchange timed out"
	}
	return "provider request could not be prepared or completed"
}

var _ provider.Executor = (*Executor)(nil)
var _ provider.EvidenceReconciler = (*Executor)(nil)
