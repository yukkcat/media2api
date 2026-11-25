package jsonimage

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

const ZhipuAsyncPath = "/async/images/generations"

// This platform channel setting is consumed locally, never sent to a supplier.
const ZhipuAsyncHeader = "X-Media2API-Zhipu-Async"

func (e *Executor) acceptCurrentTask(x httpx.Exchange) provider.Submission {
	var result struct {
		ID        string          `json:"id"`
		RequestID string          `json:"request_id"`
		Status    string          `json:"task_status"`
		Error     json.RawMessage `json:"error"`
	}
	if json.Unmarshal(x.Body, &result) != nil || !dashScopeTaskID.MatchString(result.ID) || hasError(result.Error) || e.config.Vendor == Zhipu && result.Status != "PROCESSING" && result.Status != "SUCCESS" {
		return ambiguous("image_task_submit_uncertain", x)
	}
	if result.RequestID != "" {
		x.RequestID = result.RequestID
	}
	return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: result.ID, ProviderRequestID: x.RequestID}}
}

func (e *Executor) pollCurrentTask(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if e.config.Vendor == Firefly {
		return e.pollFirefly(ctx, operation)
	}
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
	path := "/async-result/" + operation.Remote.ID
	if e.config.Vendor == Stability {
		switch strings.TrimPrefix(p.path, "/stable-image/") {
		case "upscale/creative":
			path = "/stable-image/upscale/creative/result/" + operation.Remote.ID
		case "edit/replace-background-and-relight":
			path = "/results/" + operation.Remote.ID
		default:
			return uncertain("synchronous_images_have_no_poll", httpx.Exchange{})
		}
	}
	endpoint, err := httpx.JoinURL(e.config.BaseURL, path)
	if err != nil {
		return uncertain("invalid_endpoint", httpx.Exchange{})
	}
	headers := e.config.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if headers.Get("Authorization") == "" && e.config.APIKey != "" {
		headers.Set("Authorization", "Bearer "+e.config.APIKey)
	}
	headers.Set("Accept", "application/json")
	headers.Del(ZhipuAsyncHeader)
	headers.Del("Content-Type")
	x, err := e.config.HTTP.Do(ctx, httpx.Request{Method: http.MethodGet, URL: endpoint, Header: headers})
	if err != nil || !x.ResponseComplete() {
		return uncertain("image_task_poll_uncertain", x)
	}
	if e.config.Vendor == Stability && x.StatusCode == http.StatusAccepted && x.AcceptsStatus(true) {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 10 * time.Second}
	}
	if !x.AcceptsStatus(x.StatusCode == http.StatusOK) {
		if e.config.Vendor == Stability {
			if failure := stabilityContentModerationFailure(x); failure != nil {
				return provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
			}
		}
		return uncertain("image_task_poll_uncertain", x)
	}
	if e.config.Vendor == Zhipu {
		var result struct {
			Status    string          `json:"task_status"`
			ID        string          `json:"id"`
			RequestID string          `json:"request_id"`
			Error     json.RawMessage `json:"error"`
		}
		if json.Unmarshal(x.Body, &result) != nil || result.ID != "" && result.ID != operation.Remote.ID {
			return uncertain("invalid_image_task_result", x)
		}
		if result.RequestID != "" {
			x.RequestID = result.RequestID
		}
		switch result.Status {
		case "PROCESSING":
			if hasError(result.Error) {
				return uncertain("invalid_image_task_result", x)
			}
			return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
		case "FAIL":
			return provider.PollResult{Disposition: provider.PollFailed, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: "zhipu_generation_failed", Message: "Zhipu image task failed", Retry: provider.RetryNone, Liability: provider.LiabilityPossible, Stage: x.Stage, ExchangeID: x.RequestID})}
		case "SUCCESS":
			if hasError(result.Error) {
				return uncertain("invalid_image_task_result", x)
			}
		default:
			return uncertain("invalid_image_task_status", x)
		}
	}
	if x.StatusCode == http.StatusAccepted {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
	}
	completion, err := e.decode(x, p, operation.Execution)
	if err != nil {
		return uncertain("invalid_image_task_result", x)
	}
	return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
}
