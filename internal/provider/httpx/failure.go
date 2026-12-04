package httpx

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/httpcapture"
	"github.com/yukkcat/media2api/internal/provider"
)

// DecorateFailure projects bounded, redacted diagnostics without changing the
// adapter's retry or liability evidence. Operator-authored rules take priority.
func (exchange Exchange) DecorateFailure(failure *provider.Failure) *provider.Failure {
	if failure == nil {
		return nil
	}
	clone := *failure
	clone.UpstreamStatus = exchange.StatusCode
	message := responseErrorMessage(exchange.Body, exchange.StatusCode >= 400)
	if safe := exchange.SafeErrorMessage(message); safe != "" {
		clone.Message = safe
		clone.PublicMessage = safe
		clone.PublicStatus = http.StatusBadGateway
		if exchange.StatusCode >= 400 && exchange.StatusCode <= 599 {
			clone.PublicStatus = exchange.StatusCode
		}
	} else if clone.PublicMessage == "" {
		if exchange.StatusCode >= 400 {
			clone.PublicMessage = fmt.Sprintf("Upstream returned HTTP %d (%s)", exchange.StatusCode, http.StatusText(exchange.StatusCode))
		} else if exchange.ResponseComplete() {
			clone.PublicMessage = responseFailureMessage(failure.Code)
		}
		if clone.PublicMessage != "" {
			clone.PublicStatus = http.StatusBadGateway
			if exchange.StatusCode >= 400 && exchange.StatusCode <= 599 {
				clone.PublicStatus = exchange.StatusCode
			}
		}
	}
	if message == "" {
		message = failure.Message
	}
	for _, rule := range exchange.ProcessingPolicy.Errors.Rules {
		if !rule.Enabled || !channelpolicy.MatchStatusCodes(rule.UpstreamStatus, exchange.StatusCode) {
			continue
		}
		if rule.MessageContains != "" && !strings.Contains(strings.ToLower(message), strings.ToLower(rule.MessageContains)) {
			continue
		}
		clone.PublicStatus, clone.PublicMessage = rule.PublicStatus, rule.PublicMessage
		break
	}
	return &clone
}

func responseErrorMessage(body []byte, httpFailure bool) string {
	if len(body) == 0 || len(body) > 64<<10 {
		return ""
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil {
		return ""
	}
	var read func(map[string]json.RawMessage, int, bool) string
	read = func(object map[string]json.RawMessage, depth int, explicitError bool) string {
		if depth > 8 {
			return ""
		}
		var outputs []map[string]json.RawMessage
		if json.Unmarshal(object["data"], &outputs) == nil {
			for index, output := range outputs {
				if raw := output["error"]; len(raw) != 0 && string(raw) != "null" {
					if message := read(output, depth+1, false); message != "" {
						return fmt.Sprintf("Image %d: %s", index+1, message)
					}
				}
			}
		}
		for _, key := range []string{"error", "Error", "base_resp", "Response", "output", "result"} {
			var nested map[string]json.RawMessage
			if json.Unmarshal(object[key], &nested) == nil {
				if message := read(nested, depth+1, key == "error" || key == "Error"); message != "" {
					return message
				}
			}
			if key == "error" || key == "Error" {
				var message string
				if json.Unmarshal(object[key], &message) == nil && strings.TrimSpace(message) != "" {
					return message
				}
			}
		}
		code := ""
		for _, key := range []string{"code", "Code", "status_code"} {
			if code = responseCode(object[key]); code != "" {
				break
			}
		}
		// Business success envelopes can still fail local image decoding. Their
		// success text must not replace the diagnostic for that local failure.
		if !explicitError {
			switch strings.ToLower(code) {
			case "0", "200", "10000", "ok", "success":
				return ""
			case "":
				if !httpFailure {
					status := strings.ToLower(responseCode(object["status"]))
					if status == "" {
						status = strings.ToLower(responseCode(object["task_status"]))
					}
					switch status {
					case "failed", "failure", "error", "canceled", "cancelled":
					default:
						return ""
					}
				}
			}
		}
		for _, key := range []string{"message", "Message", "error_description", "detail", "msg", "status_msg"} {
			var message string
			if json.Unmarshal(object[key], &message) == nil && strings.TrimSpace(message) != "" {
				return strings.TrimSpace(message)
			}
		}
		if explicitError && code != "" && code != "0" && len(code) <= 80 {
			return code
		}
		return ""
	}
	return read(root, 0, false)
}

func responseCode(raw json.RawMessage) string {
	var code string
	if json.Unmarshal(raw, &code) == nil {
		return code
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

var diagnosticURL = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
var diagnosticToken = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]+|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
var signedAuthorizationValue = regexp.MustCompile(`(?i)\b(?:credential|signature)\s*=\s*"?([^\s,"]+)`)

// SafeErrorMessage also supports diagnostics extracted by a template mapping.
func (exchange Exchange) SafeErrorMessage(message string) string {
	for _, secret := range exchange.redactions {
		message = strings.ReplaceAll(message, secret, "[redacted]")
	}
	message = diagnosticURL.ReplaceAllString(message, "[upstream URL]")
	message = diagnosticToken.ReplaceAllString(message, "[redacted]")
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, message)
	return strings.TrimSpace(httpcapture.SafeHeaderValue(message))
}

// Secrets are transient and used only to redact upstream diagnostics. They
// never enter the durable Failure or HTTP capture.
func requestRedactions(request Request) []string {
	var values []string
	appendValue := func(value string) {
		if value != "" {
			values = append(values, value)
		}
	}
	for key, items := range request.Header {
		name := strings.ToLower(key)
		if !strings.Contains(name, "authorization") && !strings.Contains(name, "key") && !strings.Contains(name, "token") && !strings.Contains(name, "secret") && name != "cookie" {
			continue
		}
		for _, value := range items {
			appendValue(value)
			if fields := strings.Fields(value); len(fields) == 2 && (strings.EqualFold(fields[0], "Bearer") || strings.EqualFold(fields[0], "Basic")) {
				appendValue(fields[1])
			}
			if strings.Contains(name, "authorization") {
				header := http.Header{"Authorization": {value}}
				if username, password, ok := (&http.Request{Header: header}).BasicAuth(); ok {
					appendValue(username)
					appendValue(password)
				}
				for _, match := range signedAuthorizationValue.FindAllStringSubmatch(value, -1) {
					appendValue(match[1])
					credential, _, _ := strings.Cut(match[1], "/")
					appendValue(credential)
				}
			}
			if name == "cookie" {
				for _, cookie := range (&http.Request{Header: http.Header{"Cookie": {value}}}).Cookies() {
					appendValue(cookie.Value)
				}
			}
		}
	}
	if parsed, err := url.Parse(request.URL); err == nil {
		for key, items := range parsed.Query() {
			name := strings.ToLower(key)
			if !strings.Contains(name, "key") && !strings.Contains(name, "token") && !strings.Contains(name, "secret") && !strings.Contains(name, "signature") && !strings.Contains(name, "credential") {
				continue
			}
			for _, value := range items {
				appendValue(value)
			}
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return values
}

func responseFailureMessage(code string) string {
	switch code {
	case "invalid_success_response", "invalid_image_response", "invalid_native_response", "invalid_poll_response":
		return "The upstream response could not be decoded as a valid image result"
	case "invalid_success_output":
		return "The upstream returned invalid image data or an invalid image URL"
	case "missing_image_output", "accepted_without_task":
		return "The upstream response contained neither a final image nor a queryable task"
	case "too_many_image_outputs":
		return "The upstream returned more images than the request allows"
	case "provider_success_error", "provider_task_failed":
		return "The upstream reported that image generation failed"
	default:
		return ""
	}
}

// HTTPFailure is shared by image adapters. It describes the exchange without
// deciding whether a remote operation can be polled or safely submitted again.
func (exchange Exchange) HTTPFailure(operation string) *provider.Failure {
	class, retry, liability := provider.FailureProvider, provider.RetryNone, provider.LiabilityNone
	switch exchange.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		class = provider.FailureAuthentication
	case http.StatusTooManyRequests:
		class, retry = provider.FailureRateLimited, provider.RetryNewAttemptAny
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
		class = provider.FailureInvalidRequest
	default:
		if exchange.StatusCode >= 500 || exchange.StatusCode >= 300 && exchange.StatusCode < 400 || exchange.StatusCode == http.StatusRequestTimeout {
			retry, liability = provider.RetryReconcile, provider.LiabilityPossible
		}
	}
	return exchange.DecorateFailure(&provider.Failure{
		Class: class, Code: fmt.Sprintf("%s_http_%d", operation, exchange.StatusCode),
		Message: "provider returned an HTTP error", Retry: retry, RetryAfter: exchange.RetryAfter,
		Liability: liability, Stage: exchange.Stage, ExchangeID: exchange.RequestID,
	})
}
