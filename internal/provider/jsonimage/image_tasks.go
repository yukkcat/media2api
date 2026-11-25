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
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

const HunyuanVersion = "2023-09-01"
const HunyuanSubmitAction = "SubmitHunyuanImageJob"
const HunyuanPollAction = "QueryHunyuanImageJob"

// A FLUX task's cluster-specific URL is part of the durable remote reference.
// Reconstructing it from the global submission endpoint can lose the task.
type fluxTaskReference struct {
	ID  string `json:"id"`
	URL string `json:"polling_url"`
}

func (e *Executor) validateFluxReference(ref fluxTaskReference) error {
	base, err := url.Parse(e.config.BaseURL)
	if err != nil {
		return err
	}
	u, err := url.Parse(ref.URL)
	if err != nil || len(ref.URL) > 2048 || !dashScopeTaskID.MatchString(ref.ID) || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.Query().Get("id") != ref.ID || len(u.Query()) != 1 || len(u.Query()["id"]) != 1 {
		return fmt.Errorf("invalid FLUX polling reference")
	}
	same := u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host) && u.Path == strings.TrimRight(base.Path, "/")+"/get_result"
	bfl := func(host string) bool { return host == "api.bfl.ai" || strings.HasSuffix(host, ".bfl.ai") }
	cluster := base.Scheme == "https" && bfl(base.Hostname()) && u.Scheme == "https" && bfl(u.Hostname()) && u.Port() == "" && u.Path == "/v1/get_result"
	if !same && !cluster {
		return fmt.Errorf("FLUX polling destination is outside the configured service")
	}
	return nil
}

func signHunyuan(endpoint, action string, body []byte, headers http.Header, credentials *provider.SigningCredentials, now time.Time) error {
	if err := validateJimengSigning(credentials); err != nil {
		return fmt.Errorf("Hunyuan requires access_key_id (SecretId) and secret_access_key (SecretKey)")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid Hunyuan endpoint")
	}
	hash := func(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }
	mac := func(key []byte, value string) []byte {
		h := hmac.New(sha256.New, key)
		_, _ = h.Write([]byte(value))
		return h.Sum(nil)
	}
	stamp, date := strconv.FormatInt(now.Unix(), 10), now.UTC().Format("2006-01-02")
	headers.Set("Content-Type", "application/json; charset=utf-8")
	headers.Set("X-TC-Action", action)
	headers.Set("X-TC-Version", HunyuanVersion)
	headers.Set("X-TC-Timestamp", stamp)
	if headers.Get("X-TC-Region") == "" {
		headers.Set("X-TC-Region", "ap-guangzhou")
	}
	headers.Del("Authorization")
	headers.Del("Host")
	headers.Del("X-TC-Token")
	if credentials.SessionToken != "" {
		headers.Set("X-TC-Token", credentials.SessionToken)
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	names := "content-type;host;x-tc-action"
	canonical := "POST\n" + path + "\n" + u.RawQuery + "\ncontent-type:" + headers.Get("Content-Type") + "\nhost:" + u.Host + "\nx-tc-action:" + strings.ToLower(action) + "\n\n" + names + "\n" + hash(body)
	scope := date + "/hunyuan/tc3_request"
	toSign := "TC3-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hash([]byte(canonical))
	key := mac([]byte("TC3"+credentials.SecretAccessKey), date)
	key = mac(key, "hunyuan")
	key = mac(key, "tc3_request")
	headers.Set("Authorization", "TC3-HMAC-SHA256 Credential="+credentials.AccessKeyID+"/"+scope+", SignedHeaders="+names+", Signature="+hex.EncodeToString(mac(key, toSign)))
	return nil
}

func (e *Executor) imageTaskExchange(ctx context.Context, method, endpoint, action string, body []byte) (httpx.Exchange, error) {
	headers := e.config.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/json")
	if method == http.MethodPost && action == HunyuanSubmitAction {
		channelpolicy.FromContext(ctx).Request.ApplyHeaders(headers)
	}
	if e.config.Vendor == Hunyuan {
		if err := signHunyuan(endpoint, action, body, headers, e.config.Signing, e.config.Now()); err != nil {
			return httpx.Exchange{}, err
		}
	} else {
		// Only the intended FLUX key is sent to an approved polling cluster.
		headers.Del("Authorization")
		headers.Del("Cookie")
		if headers.Get("X-Key") == "" {
			headers.Set("X-Key", e.config.APIKey)
		}
	}
	return e.config.HTTP.Do(ctx, httpx.Request{Method: method, URL: endpoint, Header: headers, Body: bytes.NewReader(body), ContentLength: int64(len(body))})
}

func (e *Executor) submitImageTask(ctx context.Context, s provider.ExecutionSnapshot) provider.Submission {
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
	endpoint, err := httpx.JoinURL(e.config.BaseURL, p.path)
	if err != nil {
		return notSent("invalid_endpoint")
	}
	x, err := e.imageTaskExchange(ctx, http.MethodPost, endpoint, HunyuanSubmitAction, body)
	if err != nil {
		return notSent("invalid_http_request")
	}
	if x.Err != nil && x.Stage == provider.ExchangeBeforeRequestWrite {
		return notSent("transport_before_write")
	}
	if !x.ResponseComplete() {
		return ambiguous("image_task_submit_uncertain", x)
	}
	var root map[string]json.RawMessage
	valid := json.Unmarshal(x.Body, &root) == nil
	var businessError string
	if x.SuccessfulStatus() && valid {
		remote := provider.RemoteOperation{ProviderRequestID: x.RequestID}
		if e.config.Vendor == Flux {
			ref := fluxTaskReference{ID: optionString(root["id"]), URL: optionString(root["polling_url"])}
			if e.validateFluxReference(ref) == nil {
				remote.ID = string(rawValue(ref))
			}
		} else {
			response, _ := object(root["Response"], "Response")
			failure, _ := object(response["Error"], "Error")
			businessError = optionString(failure["Code"])
			remote.ID = optionString(response["JobId"])
			remote.ProviderRequestID = optionString(response["RequestId"])
			if businessError != "" || !dashScopeTaskID.MatchString(remote.ID) {
				remote.ID = ""
			}
		}
		if remote.ID != "" {
			return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &remote}
		}
	}
	if (x.StatusCode >= 400 && x.StatusCode < 500 && x.StatusCode != 408) || businessError != "" && !strings.HasPrefix(businessError, "InternalError") {
		failure := x.DecorateFailure(&provider.Failure{Class: provider.FailureInvalidRequest, Code: "image_task_rejected", Message: "Image provider rejected the task", Retry: provider.RetryNone, Liability: provider.LiabilityNone, Stage: x.Stage, ExchangeID: x.RequestID})
		if x.StatusCode == 401 || x.StatusCode == 403 || strings.HasPrefix(businessError, "AuthFailure") {
			failure.Class = provider.FailureAuthentication
		}
		if x.StatusCode == 429 || strings.HasPrefix(businessError, "RequestLimitExceeded") {
			failure.Class = provider.FailureRateLimited
			failure.Retry = provider.RetryNewAttemptAny
			failure.RetryAfter = x.RetryAfter
		}
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	return ambiguous("image_task_submit_uncertain", x)
}

func (e *Executor) pollImageTask(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	uncertain := func(code string, x httpx.Exchange) provider.PollResult {
		return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguous(code, x).Failure}
	}
	if operation.Validate() != nil {
		return uncertain("invalid_operation", httpx.Exchange{})
	}
	p, err := e.config.Vendor.project(operation.Execution.Capability())
	if err != nil {
		return uncertain("image_conversion_failed", httpx.Exchange{})
	}
	method := http.MethodPost
	endpoint, err := httpx.JoinURL(e.config.BaseURL, "/")
	if err != nil {
		return uncertain("invalid_endpoint", httpx.Exchange{})
	}
	var body []byte
	var ref fluxTaskReference
	if e.config.Vendor == Flux {
		if json.Unmarshal([]byte(operation.Remote.ID), &ref) != nil || e.validateFluxReference(ref) != nil {
			return uncertain("invalid_polling_reference", httpx.Exchange{})
		}
		method, endpoint = http.MethodGet, ref.URL
	} else {
		if !dashScopeTaskID.MatchString(operation.Remote.ID) {
			return uncertain("invalid_operation", httpx.Exchange{})
		}
		body = rawValue(map[string]string{"JobId": operation.Remote.ID})
	}
	x, err := e.imageTaskExchange(ctx, method, endpoint, HunyuanPollAction, body)
	if err != nil || !x.ResponseComplete() || !x.SuccessfulStatus() {
		return uncertain("image_task_poll_uncertain", x)
	}
	root, err := object(x.Body, "task result")
	if err != nil {
		return uncertain("invalid_task_result", x)
	}
	status := optionString(root["status"])
	if e.config.Vendor == Flux {
		if optionString(root["id"]) != ref.ID {
			return uncertain("image_task_identity_mismatch", x)
		}
	} else {
		response, err := object(root["Response"], "Response")
		if err != nil || hasError(response["Error"]) {
			return uncertain("image_task_poll_uncertain", x)
		}
		status = optionString(response["JobStatusCode"])
		x.RequestID = optionString(response["RequestId"])
	}
	switch status {
	case "Pending", "Reasoning", "Generating", "1", "2":
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
	case "Ready", "5":
		if x.StatusCode == http.StatusAccepted {
			return provider.PollResult{Disposition: provider.PollPending, RetryAfter: 2 * time.Second}
		}
		completion, err := e.decode(x, p, operation.Execution)
		if err != nil {
			return uncertain("invalid_task_images", x)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	case "Error", "Request Moderated", "Content Moderated", "4":
		return provider.PollResult{Disposition: provider.PollFailed, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: "image_task_failed", Message: "Image provider task failed", Retry: provider.RetryNone, Liability: provider.LiabilityPossible, Stage: x.Stage, ExchangeID: x.RequestID})}
	default:
		return uncertain("image_task_unavailable", x)
	}
}
