package clienthttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
)

func TestNormalizeErrorStatusUsesSharedFallback(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		fallback int
		want     int
	}{
		{name: "preserve upstream forbidden", status: http.StatusForbidden, fallback: http.StatusBadGateway, want: http.StatusForbidden},
		{name: "preserve upstream timeout", status: http.StatusGatewayTimeout, fallback: http.StatusBadGateway, want: http.StatusGatewayTimeout},
		{name: "reject successful error status", status: http.StatusOK, fallback: http.StatusBadGateway, want: http.StatusBadGateway},
		{name: "reject out of range status", status: 600, fallback: http.StatusBadGateway, want: http.StatusBadGateway},
		{name: "invalid fallback becomes internal error", status: http.StatusOK, fallback: http.StatusOK, want: http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := NormalizeErrorStatus(test.status, test.fallback); got != test.want {
				t.Fatalf("NormalizeErrorStatus(%d, %d) = %d, want %d", test.status, test.fallback, got, test.want)
			}
		})
	}
}

func TestIntakeFaultStatusIsSharedAcrossProtocols(t *testing.T) {
	tests := []struct {
		kind intake.FaultKind
		want int
	}{
		{kind: intake.FaultBadRequest, want: http.StatusBadRequest},
		{kind: intake.FaultUnauthorized, want: http.StatusUnauthorized},
		{kind: intake.FaultConflict, want: http.StatusConflict},
		{kind: intake.FaultUnprocessable, want: http.StatusUnprocessableEntity},
		{kind: intake.FaultRateLimited, want: http.StatusTooManyRequests},
		{kind: intake.FaultUnavailable, want: http.StatusServiceUnavailable},
		{kind: intake.FaultKind("unknown"), want: http.StatusInternalServerError},
	}
	for _, test := range tests {
		if got := IntakeFaultStatus(test.kind); got != test.want {
			t.Errorf("IntakeFaultStatus(%q) = %d, want %d", test.kind, got, test.want)
		}
	}
}

func TestWriteJSONErrorPreservesProtocolEnvelopeAndCommonHeaders(t *testing.T) {
	recorder := httptest.NewRecorder()
	body := struct {
		Error map[string]string `json:"error"`
	}{Error: map[string]string{"code": "upstream_failed", "message": "Provider rejected request"}}
	if err := WriteJSONError(recorder, http.StatusForbidden, body, "req_test", 3, "job_test"); err != nil {
		t.Fatalf("WriteJSONError() error = %v", err)
	}
	if recorder.Code != http.StatusForbidden || recorder.Header().Get("Content-Type") != "application/json" ||
		recorder.Header().Get("x-request-id") != "req_test" || recorder.Header().Get("Retry-After") != "3" ||
		recorder.Header().Get("X-Media2API-Job-ID") != "job_test" {
		t.Fatalf("status/headers = %d %v", recorder.Code, recorder.Header())
	}
	var decoded struct {
		Error map[string]string `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, recorder.Body.String())
	}
	if decoded.Error["code"] != "upstream_failed" || decoded.Error["message"] != "Provider rejected request" {
		t.Fatalf("protocol error envelope changed: %+v", decoded)
	}
}

func TestWriteJSONErrorNormalizesInvalidStatus(t *testing.T) {
	recorder := httptest.NewRecorder()
	if err := WriteJSONError(recorder, http.StatusOK, map[string]string{"error": "failure"}, "", 0, ""); err != nil {
		t.Fatalf("WriteJSONError() error = %v", err)
	}
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
	}
}
