package httpcapture

import (
	"strings"
	"testing"
)

func TestJSONBodyRedactsCredentialsAndMediaButKeepsUsageFields(t *testing.T) {
	input := `{"auth_token":"private","api_key":"private-key","max_output_tokens":4096,"usage":{"total_tokens":512},"image":{"mime_type":"image/png","data":"abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789"}}`
	body, state := JSONBody([]byte(input), false, "application/json")
	if state != "complete" {
		t.Fatalf("state = %q", state)
	}
	for _, want := range []string{`"[redacted]"`, `"max_output_tokens": 4096`, `"total_tokens": 512`, "[image data omitted]"} {
		if !strings.Contains(body, want) {
			t.Errorf("redacted JSON missing %q: %s", want, body)
		}
	}
	for _, secret := range []string{"private", "private-key", "abcdefghijklmnopqrstuvwxyz"} {
		if strings.Contains(body, secret) {
			t.Errorf("redacted JSON contains %q: %s", secret, body)
		}
	}
}

func TestJSONBodySanitizesURLSecretsWhileKeepingEndpointAndPath(t *testing.T) {
	input := `{"image_url":"https://cdn.example.test/private/result.png?exp=1700000000&signature=private#fragment","note":"fetch https://user:pass@other.example.test/path.png?token=secret"}`
	body, state := JSONBody([]byte(input), false, "application/json")
	if state != "complete" {
		t.Fatalf("redacted body = (%q, %q)", body, state)
	}
	for _, want := range []string{
		"https://cdn.example.test/private/result.png?exp=1700000000&signature=[redacted]",
		"https://other.example.test/path.png?token=[redacted]",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sanitized body missing %q: %s", want, body)
		}
	}
	for _, private := range []string{"signature=private", "token=secret", "fragment", "user:pass"} {
		if strings.Contains(body, private) {
			t.Errorf("sanitized body retained secret component %q: %s", private, body)
		}
	}
}

func TestJSONBodyWithLimitAllowsLargeRedactedImageRequests(t *testing.T) {
	input := []byte(`{"prompt":"keep this","image":{"b64_json":"` + strings.Repeat("A", MaxBodyBytes+1) + `"}}`)
	body, state := JSONBodyWithLimit(input, false, "application/json", MaxRequestBytes)
	if state != "complete" || !strings.Contains(body, `"prompt": "keep this"`) || !strings.Contains(body, "[image data omitted]") {
		t.Fatalf("large redacted request = (%q, %q)", body, state)
	}
}

func TestResponseJSONBodyRetainsLargeImageEnvelopeWithinBudget(t *testing.T) {
	input := []byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + strings.Repeat("A", MaxBodyBytes+1) + `"}}]},"finishReason":"STOP"}],"api_key":"private","usageMetadata":{"candidatesTokenCount":32}}`)
	before := capturedBytes.Load()
	body, state := ResponseJSONBody(input, false, "application/json")
	if state != "complete" || !strings.Contains(body, `"finishReason": "STOP"`) || !strings.Contains(body, `"mimeType": "image/png"`) || !strings.Contains(body, `"candidatesTokenCount": 32`) || strings.Contains(body, "private") || len(body) > MaxJSONBytes {
		t.Fatalf("response = (%q, %q)", body, state)
	}
	if capturedBytes.Load() != before {
		t.Fatal("response capture leaked its memory reservation")
	}
	if body, state := ResponseJSONBody(input, true, "application/json"); body != "" || state != "too_large" {
		t.Fatal("incomplete response was exposed as a complete capture")
	}
	if !Reserve(MaxTotalBodyBytes) {
		t.Fatal("could not reserve capture budget")
	}
	defer Release(MaxTotalBodyBytes)
	if body, state := ResponseJSONBody(input, false, "application/json"); body != "" || state != "too_large" {
		t.Fatal("capture exceeded its shared memory budget")
	}
}
