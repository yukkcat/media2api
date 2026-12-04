package httpx

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestUpstreamDiagnosticsShareFormatAndPreserveRetryEvidence(t *testing.T) {
	for _, test := range []struct {
		name, body, want string
		status           int
	}{
		{"openai", `{"error":{"code":"invalid_api_key","message":"Invalid token"}}`, "Invalid token", 401},
		{"openai bad_request", `{"error":{"code":"bad_request","message":"非常抱歉，该提示可能违反了防护限制。"}}`, "非常抱歉，该提示可能违反了防护限制。", 400},
		{"openai code only", `{"error":{"code":"bad_request"}}`, "bad_request", 400},
		{"gemini", `{"error":{"code":400,"message":"Unsupported image size","status":"INVALID_ARGUMENT"}}`, "Unsupported image size", 400},
		{"dashscope", `{"code":"InvalidParameter","message":"resolution is unsupported"}`, "resolution is unsupported", 400},
		{"minimax", `{"base_resp":{"status_code":1004,"status_msg":"Authentication failed"}}`, "Authentication failed", 200},
		{"hunyuan", `{"Response":{"Error":{"Code":"InvalidParameter","Message":"Invalid aspect ratio"}}}`, "Invalid aspect ratio", 200},
		{"string error", `{"error":"Provider is busy"}`, "Provider is busy", 503},
		{"failed image", `{"data":[{"url":"https://images.example/one.png"},{"error":{"code":"content_filter","message":"Image was blocked"}}]}`, "Image 2: Image was blocked", 200},
		{"failed task", `{"status":"failed","message":"Image was blocked"}`, "Image was blocked", 200},
		{"html error", `<html>private gateway page</html>`, "Upstream returned HTTP 502 (Bad Gateway)", 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			x := Exchange{StatusCode: test.status, Stage: provider.ExchangeResponseCompleted, Body: []byte(test.body)}
			f := &provider.Failure{Class: provider.FailureProvider, Code: "image_provider_rejected", Message: "safe internal summary", Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: x.Stage}
			got := x.DecorateFailure(f)
			wantStatus := test.status
			if wantStatus < 400 {
				wantStatus = 502
			}
			if got.PublicMessage != test.want || got.PublicStatus != wantStatus || got.UpstreamStatus != test.status {
				t.Fatalf("diagnostic = %#v", got)
			}
			if got.Retry != f.Retry || got.Liability != f.Liability || got.Code != f.Code {
				t.Fatal("diagnostic changed internal outcome")
			}
			if err := got.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUpstreamDiagnosticsRedactActualCredentialsAndURLs(t *testing.T) {
	secret := "opaque-channel-credential-1234"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"Invalid token %s at https://provider.example/private?key=secret. Authorization: Bearer hidden-value"}}`, secret)
	}))
	defer server.Close()
	client, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	x, err := client.Do(context.Background(), Request{Method: http.MethodGet, URL: server.URL, Header: http.Header{"Authorization": {"Bearer " + secret}}})
	if err != nil || x.Err != nil {
		t.Fatalf("exchange: %v / %v", err, x.Err)
	}
	failure := x.HTTPFailure("submit")
	for _, forbidden := range []string{secret, "provider.example", "private", "hidden-value"} {
		if strings.Contains(failure.PublicMessage, forbidden) {
			t.Fatalf("secret leaked: %q", failure.PublicMessage)
		}
	}
	if !strings.Contains(failure.PublicMessage, "Invalid token") {
		t.Fatal("useful diagnostic was lost")
	}
}

func TestMalformedAndOversizedErrorsUseBoundedFallback(t *testing.T) {
	for _, body := range []string{`{"error":{"message":"unterminated`, `{"error":{"message":"a"}} {}`, `{"error":{"message":"` + strings.Repeat("x", 70<<10) + `"}}`} {
		got := (Exchange{StatusCode: 503, Stage: provider.ExchangeResponseCompleted, Body: []byte(body)}).HTTPFailure("submit")
		if got.PublicMessage != "Upstream returned HTTP 503 (Service Unavailable)" {
			t.Fatalf("unexpected fallback: %q", got.PublicMessage)
		}
	}
	x := Exchange{StatusCode: 200, Stage: provider.ExchangeResponseCompleted, Body: []byte(`{"error":null}`)}
	f := x.DecorateFailure(&provider.Failure{Code: "invalid_image_response"})
	if f.PublicStatus != 502 || f.PublicMessage != "The upstream response could not be decoded as a valid image result" {
		t.Fatalf("missing parse diagnostic: %#v", f)
	}
}

func TestUpstreamDiagnosticsRedactCredentialComponents(t *testing.T) {
	for _, test := range []struct {
		name    string
		request Request
		secrets []string
	}{
		{"cookies", Request{Header: http.Header{"Cookie": {"session=opaque-session-secret; identity=private-user-id"}}}, []string{"opaque-session-secret", "private-user-id"}},
		{"basic", Request{Header: http.Header{"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("private-user:opaque-password-secret"))}}}, []string{"private-user", "opaque-password-secret"}},
		{"signed", Request{Header: http.Header{"Authorization": {"TC3-HMAC-SHA256 Credential=private-access-id/20261114/service/tc3_request, SignedHeaders=content-type;host, Signature=private-signature"}}}, []string{"private-access-id", "private-signature"}},
		{"query", Request{URL: "https://provider.example?api_key=private-query-key&signature=private-query-signature"}, []string{"private-query-key", "private-query-signature"}},
		{"overlapping", Request{Header: http.Header{"X-Api-Key": {"private-key", "private-key-with-suffix"}}}, []string{"private-key-with-suffix"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			x := Exchange{redactions: requestRedactions(test.request)}
			got := x.SafeErrorMessage("Invalid credentials " + strings.Join(test.secrets, ", "))
			want := "Invalid credentials " + strings.TrimSuffix(strings.Repeat("[redacted], ", len(test.secrets)), ", ")
			if got != want {
				t.Fatalf("diagnostic = %q, want %q", got, want)
			}
		})
	}
}

func TestSuccessDescriptionsDoNotOverrideDecodeFailures(t *testing.T) {
	for _, body := range []string{
		`{"base_resp":{"status_code":0,"status_msg":"success"},"data":[]}`,
		`{"code":10000,"message":"Success","data":{}}`,
		`{"code":200,"message":"Success","data":{}}`,
		`{"message":"Request accepted","data":[]}`,
	} {
		x := Exchange{StatusCode: 200, Stage: provider.ExchangeResponseCompleted, Body: []byte(body)}
		failure := x.DecorateFailure(&provider.Failure{Code: "invalid_image_response", Message: "image decode failed"})
		if failure.Message != "image decode failed" || failure.PublicStatus != 502 ||
			failure.PublicMessage != "The upstream response could not be decoded as a valid image result" {
			t.Fatalf("success metadata replaced decoding failure: %+v", failure)
		}
		mapped := x.DecorateFailure(&provider.Failure{Code: "mapped_failure", Message: "explicit template error", PublicStatus: 502, PublicMessage: "explicit template error"})
		if mapped.PublicMessage != "explicit template error" {
			t.Fatalf("success metadata replaced mapped failure: %+v", mapped)
		}
	}
}

func TestPublicErrorOverridePreservesFailureEvidence(t *testing.T) {
	original := &provider.Failure{Class: provider.FailureRateLimited, Code: "rate_limit", Message: "sanitized provider failure", Retry: provider.RetryNewAttemptAny, RetryAfter: time.Second, Liability: provider.LiabilityPossible, Stage: provider.ExchangeResponseCompleted, ExchangeID: "exchange"}
	before := *original
	exchange := Exchange{StatusCode: 429, Body: []byte(`{"error":{"message":"QUOTA exhausted; private upstream details"}}`), ProcessingPolicy: channelpolicy.Policy{Errors: channelpolicy.Errors{Rules: []channelpolicy.ErrorRule{
		{Enabled: false, UpstreamStatus: "429", PublicStatus: 500, PublicMessage: "disabled"},
		{Enabled: true, UpstreamStatus: "502-504", PublicStatus: 503, PublicMessage: "wrong status"},
		{Enabled: true, UpstreamStatus: "429", MessageContains: "quota", PublicStatus: 503, PublicMessage: "渠道繁忙，请稍后重试"},
		{Enabled: true, UpstreamStatus: "429", PublicStatus: 400, PublicMessage: "later rule"},
	}}}}
	got := exchange.DecorateFailure(original)
	if got == original || !reflect.DeepEqual(*original, before) {
		t.Fatal("public override mutated original failure")
	}
	want := before
	want.Message = "QUOTA exhausted; private upstream details"
	want.UpstreamStatus, want.PublicStatus, want.PublicMessage = 429, 503, "渠道繁忙，请稍后重试"
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("override changed classification or retry evidence: %+v", got)
	}
	if exchange.DecorateFailure(nil) != nil {
		t.Fatal("nil failure became an error")
	}
}
