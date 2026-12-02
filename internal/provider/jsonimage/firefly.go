package jsonimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func (e *Executor) fireflyHeaders() http.Header {
	h := e.config.Headers.Clone()
	if h == nil {
		h = make(http.Header)
	}
	if h.Get("Authorization") == "" {
		h.Set("Authorization", "Bearer "+e.config.APIKey)
	}
	h.Set("Accept", "application/json")
	return h
}

// Upload only the already-authorized Artifact bytes. Supplier upload IDs are
// ephemeral transport state, never persisted inside the image contract.
func (e *Executor) uploadFireflyImages(ctx context.Context, images []string) ([]string, error) {
	ids := make([]string, 0, len(images))
	endpoint, err := httpx.JoinURL(e.config.BaseURL, "/v2/storage/image")
	if err != nil {
		return nil, err
	}
	for _, image := range images {
		header, encoded, ok := strings.Cut(image, ",")
		if !ok {
			return nil, fmt.Errorf("invalid upload bytes")
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, err
		}
		h := e.fireflyHeaders()
		h.Set("Content-Type", strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
		x, err := e.config.HTTP.Do(ctx, httpx.Request{Method: http.MethodPost, URL: endpoint, Header: h, Body: bytes.NewReader(data), ContentLength: int64(len(data))})
		if err != nil || !x.ResponseComplete() || !x.SuccessfulStatus() {
			return nil, fmt.Errorf("Firefly upload failed")
		}
		var result struct {
			Images []struct {
				ID string `json:"id"`
			} `json:"images"`
		}
		if json.Unmarshal(x.Body, &result) != nil || len(result.Images) != 1 || result.Images[0].ID == "" {
			return nil, fmt.Errorf("invalid Firefly upload response")
		}
		ids = append(ids, result.Images[0].ID)
	}
	return ids, nil
}

func (e *Executor) acceptFirefly(x httpx.Exchange) provider.Submission {
	var result struct {
		Links map[string]struct {
			Href string `json:"href"`
		} `json:"links"`
	}
	if json.Unmarshal(x.Body, &result) != nil {
		return ambiguous("invalid_firefly_task", x)
	}
	u, err := url.Parse(result.Links["result"].Href)
	base, baseErr := url.Parse(e.config.BaseURL)
	if err != nil || baseErr != nil || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Host != base.Host || u.Scheme != base.Scheme {
		return ambiguous("invalid_firefly_task_link", x)
	}
	prefix := strings.TrimRight(base.Path, "/") + "/v3/status/"
	if !strings.HasPrefix(u.Path, prefix) {
		return ambiguous("invalid_firefly_task_link", x)
	}
	id := strings.TrimPrefix(u.Path, prefix)
	if !fireflyTaskID(id) {
		return ambiguous("invalid_firefly_task_id", x)
	}
	return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: id, ProviderRequestID: x.RequestID}}
}

func (e *Executor) pollFirefly(ctx context.Context, op provider.OperationContext) provider.PollResult {
	uncertain := func(code string, x httpx.Exchange) provider.PollResult {
		return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguous(code, x).Failure}
	}
	if op.Validate() != nil || !fireflyTaskID(op.Remote.ID) {
		return uncertain("invalid_operation", httpx.Exchange{})
	}
	p, err := Firefly.project(op.Execution.Capability())
	if err != nil {
		return uncertain("image_conversion_failed", httpx.Exchange{})
	}
	endpoint, err := httpx.JoinURL(e.config.BaseURL, "/v3/status/"+url.PathEscape(op.Remote.ID))
	if err != nil {
		return uncertain("invalid_endpoint", httpx.Exchange{})
	}
	h := e.fireflyHeaders()
	h.Del("Content-Type")
	x, err := e.config.HTTP.Do(ctx, httpx.Request{Method: http.MethodGet, URL: endpoint, Header: h})
	if err != nil || !x.ResponseComplete() || !x.AcceptsStatus(x.StatusCode == http.StatusOK) {
		return uncertain("firefly_poll_uncertain", x)
	}
	var result struct {
		Status string          `json:"status"`
		ID     string          `json:"jobId"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(x.Body, &result) != nil || result.ID != op.Remote.ID {
		return uncertain("invalid_firefly_result", x)
	}
	switch result.Status {
	case "pending", "running", "cancel_pending":
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
	case "failed", "cancelled", "canceled", "timeout":
		return provider.PollResult{Disposition: provider.PollFailed, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: "firefly_generation_failed", Message: "Firefly image task failed", Retry: provider.RetryNone, Liability: provider.LiabilityPossible, Stage: x.Stage, ExchangeID: x.RequestID})}
	case "succeeded":
		if x.StatusCode == http.StatusAccepted {
			return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
		}
	default:
		return uncertain("invalid_firefly_status", x)
	}
	x.Body = result.Result
	completion, err := e.decode(x, p, op.Execution)
	if err != nil {
		return uncertain("invalid_firefly_output", x)
	}
	return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
}

func normalizeFireflyResponse(raw []byte) ([]byte, error) {
	root, err := object(raw, "result")
	if err != nil {
		return nil, err
	}
	var outputs []map[string]json.RawMessage
	if json.Unmarshal(root["outputs"], &outputs) != nil {
		return nil, fmt.Errorf("invalid Firefly outputs")
	}
	for _, out := range outputs {
		img, err := object(out["image"], "output.image")
		if err != nil {
			return nil, err
		}
		out["url"] = img["url"]
		delete(out, "image")
	}
	delete(root, "outputs")
	root["data"] = rawValue(outputs)
	return json.Marshal(root)
}

func nativeFireflyResponse(fields map[string]json.RawMessage, data []map[string]json.RawMessage) map[string]json.RawMessage {
	for _, item := range data {
		item["image"] = rawValue(map[string]json.RawMessage{"url": item["url"]})
		delete(item, "url")
		delete(item, "b64_json")
		delete(item, "mime_type")
		delete(item, "revised_prompt")
	}
	delete(fields, "created")
	delete(fields, "data")
	delete(fields, "model")
	fields["outputs"] = rawValue(data)
	return fields
}

func fireflyTaskID(id string) bool {
	return len(id) <= 512 && imageModelSegment(strings.ReplaceAll(id, ":", "-"))
}
