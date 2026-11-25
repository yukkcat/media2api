package jsonimage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

// Channel transport is independent from the caller's synchronous/asynchronous
// endpoint. Persisted remote operations can still be polled after header edits.
func (e *Executor) dashScopeAsync() bool {
	return e.config.Vendor.DashScope() && strings.EqualFold(e.config.Headers.Get("X-DashScope-Async"), "enable")
}

var dashScopeTaskID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type dashScopeEnvelope struct {
	RequestID string `json:"request_id"`
	Code      string `json:"code"`
	Output    struct {
		TaskID     string `json:"task_id"`
		TaskStatus string `json:"task_status"`
		Code       string `json:"code"`
	} `json:"output"`
}

func (e *Executor) dashScopeExchange(ctx context.Context, method, path string, body []byte) (httpx.Exchange, error) {
	endpoint, err := httpx.JoinURL(e.config.BaseURL, path)
	if err != nil {
		return httpx.Exchange{}, err
	}
	headers := e.config.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if headers.Get("Authorization") == "" && e.config.APIKey != "" {
		headers.Set("Authorization", "Bearer "+e.config.APIKey)
	}
	headers.Set("Accept", "application/json")
	headers.Del("X-DashScope-SSE")
	headers.Del("X-DashScope-Async")
	if method == http.MethodPost {
		channelpolicy.FromContext(ctx).Request.ApplyHeaders(headers)
		headers.Set("X-DashScope-Async", "enable")
		headers.Set("Content-Type", "application/json")
	}
	return e.config.HTTP.Do(ctx, httpx.Request{Method: method, URL: endpoint, Header: headers, Body: bytes.NewReader(body), ContentLength: int64(len(body))})
}

func (e *Executor) submitDashScope(ctx context.Context, s provider.ExecutionSnapshot) provider.Submission {
	if s.Validate() != nil {
		return notSent("invalid_snapshot")
	}
	p, err := e.config.Vendor.project(s.Capability())
	if err != nil {
		return notSent("image_conversion_failed")
	}
	images, err := e.readInputs(ctx, s, p.inputs)
	if err != nil {
		return notSent("image_input_unavailable")
	}
	e.config.Vendor.bindImages(&p, images)
	p.body, err = provider.ApplyRequestBody(s, e.config.Vendor.Protocol(), p.body)
	if err != nil {
		return notSent("request_rules_failed")
	}
	body, err := json.Marshal(p.body)
	if err != nil {
		return notSent("image_encoding_failed")
	}
	x, err := e.dashScopeExchange(ctx, http.MethodPost, DashScopeAsyncPath, body)
	if err != nil {
		return notSent("invalid_http_request")
	}
	if x.Err != nil && x.Stage == provider.ExchangeBeforeRequestWrite {
		result := notSent("transport_before_write")
		result.Failure.Class = provider.FailureTransport
		return result
	}
	if !x.ResponseComplete() {
		return ambiguous("dashscope_submit_uncertain", x)
	}
	var envelope dashScopeEnvelope
	valid := json.Unmarshal(x.Body, &envelope) == nil
	if envelope.RequestID != "" {
		x.RequestID = envelope.RequestID
	}
	if x.SuccessfulStatus() && valid && envelope.Code == "" && envelope.Output.Code == "" && dashScopeTaskID.MatchString(envelope.Output.TaskID) {
		switch envelope.Output.TaskStatus {
		case "PENDING", "RUNNING", "SUCCEEDED":
			return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: envelope.Output.TaskID, ProviderRequestID: x.RequestID}}
		}
	}
	if (x.StatusCode >= 400 && x.StatusCode < 500 && x.StatusCode != 408) || (x.SuccessfulStatus() && valid && envelope.Code != "" && envelope.Output.TaskID == "") {
		failure := x.DecorateFailure(&provider.Failure{Class: provider.FailureInvalidRequest, Code: "dashscope_submit_rejected", Message: "DashScope rejected the image request", Retry: provider.RetryNone, Liability: provider.LiabilityNone, Stage: x.Stage, ExchangeID: x.RequestID})
		if x.StatusCode == 401 || x.StatusCode == 403 {
			failure.Class = provider.FailureAuthentication
		}
		if x.StatusCode == 429 {
			failure.Class, failure.Retry, failure.RetryAfter = provider.FailureRateLimited, provider.RetryNewAttemptAny, x.RetryAfter
		}
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	return ambiguous("dashscope_submit_uncertain", x)
}

func (e *Executor) pollDashScope(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	uncertain := func(code string, x httpx.Exchange) provider.PollResult {
		return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguous(code, x).Failure}
	}
	if operation.Validate() != nil || !dashScopeTaskID.MatchString(operation.Remote.ID) {
		return uncertain("invalid_operation", httpx.Exchange{})
	}
	p, err := e.config.Vendor.project(operation.Execution.Capability())
	if err != nil {
		return uncertain("image_conversion_failed", httpx.Exchange{})
	}
	x, err := e.dashScopeExchange(ctx, http.MethodGet, "/tasks/"+operation.Remote.ID, nil)
	if err != nil || !x.ResponseComplete() {
		return uncertain("dashscope_poll_uncertain", x)
	}
	var envelope dashScopeEnvelope
	if json.Unmarshal(x.Body, &envelope) != nil {
		return uncertain("invalid_dashscope_poll", x)
	}
	if envelope.RequestID != "" {
		x.RequestID = envelope.RequestID
	}
	if !x.SuccessfulStatus() || envelope.Code != "" || envelope.Output.TaskID != operation.Remote.ID {
		return uncertain("dashscope_poll_uncertain", x)
	}
	switch envelope.Output.TaskStatus {
	case "PENDING", "RUNNING":
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
	case "SUCCEEDED":
		if envelope.Output.Code != "" {
			return uncertain("invalid_dashscope_result", x)
		}
		if x.StatusCode == http.StatusAccepted {
			return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
		}
		completion, err := e.decode(x, p, operation.Execution)
		if err != nil {
			return uncertain("invalid_dashscope_result", x)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	case "FAILED", "CANCELED":
		return provider.PollResult{Disposition: provider.PollFailed, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: "dashscope_generation_failed", Message: fmt.Sprintf("DashScope image task %s", envelope.Output.TaskStatus), Retry: provider.RetryNone, Liability: provider.LiabilityPossible, Stage: x.Stage, ExchangeID: x.RequestID})}
	default:
		// UNKNOWN/expired is not proof that submission did not happen.
		return uncertain("dashscope_task_unavailable", x)
	}
}
