package jsonimage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func validateJimengSigning(c *provider.SigningCredentials) error {
	if c == nil || strings.TrimSpace(c.AccessKeyID) == "" || strings.TrimSpace(c.SecretAccessKey) == "" {
		return fmt.Errorf("Jimeng requires access_key_id and secret_access_key JSON credentials")
	}
	for _, value := range []string{c.AccessKeyID, c.SecretAccessKey, c.SessionToken} {
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid signing credentials")
		}
	}
	if strings.ContainsAny(c.AccessKeyID, " /,;") {
		return fmt.Errorf("invalid access key identifier")
	}
	return nil
}

// Sign the exact serialized body and query. Credentials never become body
// fields, durable request data, or extra headers. Scheme/host come from the
// operator's channel URL; caller input cannot choose the signing destination.
func signJimeng(endpoint string, body []byte, headers http.Header, c *provider.SigningCredentials, now time.Time) error {
	if err := validateJimengSigning(c); err != nil {
		return err
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid signed endpoint")
	}
	stamp := now.UTC().Format("20060102T150405Z")
	digest := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(digest[:])
	headers.Set("Content-Type", "application/json")
	headers.Set("X-Date", stamp)
	headers.Set("X-Content-Sha256", payloadHash)
	headers.Del("Authorization")
	headers.Del("Host")
	headers.Del("X-Security-Token")
	names := "content-type;host;x-content-sha256;x-date"
	canonicalHeaders := "content-type:application/json\nhost:" + u.Host + "\nx-content-sha256:" + payloadHash + "\nx-date:" + stamp + "\n"
	if c.SessionToken != "" {
		headers.Set("X-Security-Token", c.SessionToken)
		names += ";x-security-token"
		canonicalHeaders += "x-security-token:" + c.SessionToken + "\n"
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	query := strings.ReplaceAll(u.Query().Encode(), "+", "%20")
	canonical := strings.Join([]string{"POST", path, query, canonicalHeaders, names, payloadHash}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	scope := stamp[:8] + "/cn-north-1/cv/request"
	toSign := "HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])
	mac := func(key []byte, value string) []byte {
		h := hmac.New(sha256.New, key)
		_, _ = h.Write([]byte(value))
		return h.Sum(nil)
	}
	key := []byte(c.SecretAccessKey)
	for _, value := range []string{stamp[:8], "cn-north-1", "cv", "request"} {
		key = mac(key, value)
	}
	signature := hex.EncodeToString(mac(key, toSign))
	headers.Set("Authorization", "HMAC-SHA256 Credential="+c.AccessKeyID+"/"+scope+", SignedHeaders="+names+", Signature="+signature)
	return nil
}

func (e *Executor) jimengExchange(ctx context.Context, action string, body map[string]any) (httpx.Exchange, error) {
	endpoint, err := httpx.JoinURL(e.config.BaseURL, "/")
	if err != nil {
		return httpx.Exchange{}, err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return httpx.Exchange{}, err
	}
	q := u.Query()
	q.Set("Action", action)
	q.Set("Version", JimengVersion)
	u.RawQuery = q.Encode()
	raw, err := json.Marshal(body)
	if err != nil {
		return httpx.Exchange{}, err
	}
	headers := e.config.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if action == JimengSubmitAction {
		channelpolicy.FromContext(ctx).Request.ApplyHeaders(headers)
	}
	if err = signJimeng(u.String(), raw, headers, e.config.Signing, e.config.Now()); err != nil {
		return httpx.Exchange{}, err
	}
	headers.Set("Accept", "application/json")
	return e.config.HTTP.Do(ctx, httpx.Request{Method: http.MethodPost, URL: u.String(), Header: headers, Body: bytes.NewReader(raw), ContentLength: int64(len(raw))})
}

type jimengEnvelope struct {
	Code      int    `json:"code"`
	RequestID string `json:"request_id"`
	Data      struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	} `json:"data"`
}

func (e *Executor) submitJimeng(ctx context.Context, s provider.ExecutionSnapshot) provider.Submission {
	if s.Validate() != nil {
		return notSent("invalid_snapshot")
	}
	p, err := Jimeng.project(s.Capability())
	if err != nil {
		return notSent("image_conversion_failed")
	}
	images, err := e.readInputs(ctx, s, p.inputs)
	if err != nil {
		return notSent("signed_image_input_unavailable")
	}
	Jimeng.bindImages(&p, images)
	p.body, err = provider.ApplyRequestBody(s, Jimeng.Protocol(), p.body)
	if err != nil {
		return notSent("request_rules_failed")
	}
	x, err := e.jimengExchange(ctx, JimengSubmitAction, p.body)
	if err != nil {
		return notSent("invalid_signed_request")
	}
	if x.Err != nil && x.Stage == provider.ExchangeBeforeRequestWrite {
		result := notSent("transport_before_write")
		result.Failure.Class = provider.FailureTransport
		return result
	}
	if !x.ResponseComplete() {
		return ambiguous("jimeng_submit_uncertain", x)
	}
	var envelope jimengEnvelope
	valid := json.Unmarshal(x.Body, &envelope) == nil
	if envelope.RequestID != "" {
		x.RequestID = envelope.RequestID
	}
	if x.SuccessfulStatus() && valid && envelope.Code == 10000 && envelope.Data.TaskID != "" {
		return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: envelope.Data.TaskID, ProviderRequestID: x.RequestID}}
	}
	// Only a complete, explicit rejection permits route retry. A lost submit
	// response cannot be looked up without task_id and is never auto-submitted.
	if (x.StatusCode >= 400 && x.StatusCode < 500 && x.StatusCode != 408) || (valid && jimengTerminalCode(envelope.Code)) {
		failure := x.DecorateFailure(&provider.Failure{Class: provider.FailureInvalidRequest, Code: "jimeng_submit_rejected", Message: "Jimeng rejected the image request", Retry: provider.RetryNone, Liability: provider.LiabilityNone, Stage: x.Stage, ExchangeID: x.RequestID})
		if x.StatusCode == 401 || x.StatusCode == 403 {
			failure.Class = provider.FailureAuthentication
		}
		if x.StatusCode == 429 {
			failure.Class = provider.FailureRateLimited
			failure.Retry = provider.RetryNewAttemptAny
			failure.RetryAfter = x.RetryAfter
		}
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	return ambiguous("jimeng_submit_uncertain", x)
}

func jimengTerminalCode(code int) bool {
	switch code {
	case 50411, 50412, 50413, 50414, 50215:
		return true
	}
	return false
}

func (e *Executor) pollJimeng(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	uncertain := func(code string, x httpx.Exchange) provider.PollResult {
		return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguous(code, x).Failure}
	}
	if operation.Validate() != nil {
		return uncertain("invalid_operation", httpx.Exchange{})
	}
	p, err := Jimeng.project(operation.Execution.Capability())
	if err != nil {
		return uncertain("image_conversion_failed", httpx.Exchange{})
	}
	body := map[string]any{"req_key": operation.Execution.UpstreamModelID, "task_id": operation.Remote.ID, "req_json": `{"return_url":false}`}
	x, err := e.jimengExchange(ctx, JimengPollAction, body)
	if err != nil || !x.ResponseComplete() {
		return uncertain("jimeng_poll_uncertain", x)
	}
	var envelope jimengEnvelope
	if json.Unmarshal(x.Body, &envelope) != nil {
		return uncertain("invalid_jimeng_poll", x)
	}
	if envelope.RequestID != "" {
		x.RequestID = envelope.RequestID
	}
	if x.StatusCode >= 200 && x.StatusCode < 500 && jimengTerminalCode(envelope.Code) {
		return provider.PollResult{Disposition: provider.PollFailed, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: "jimeng_generation_failed", Message: "Jimeng reported image generation failure", Retry: provider.RetryNone, Liability: provider.LiabilityPossible, Stage: x.Stage, ExchangeID: x.RequestID})}
	}
	if !x.SuccessfulStatus() || envelope.Code != 10000 {
		return uncertain("jimeng_poll_uncertain", x)
	}
	switch envelope.Data.Status {
	case "in_queue", "generating":
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
	case "done":
		if x.StatusCode == http.StatusAccepted {
			return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
		}
		completion, err := e.decode(x, p, operation.Execution)
		if err != nil {
			return uncertain("invalid_jimeng_result", x)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	case "not_found", "expired":
		return uncertain("jimeng_task_unavailable", x)
	default:
		return uncertain("unknown_jimeng_task_status", x)
	}
}
