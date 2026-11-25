package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthEndpoints(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path string
		key  string
		want string
	}{
		{path: "/health/live", key: "status", want: "up"},
		{path: "/health/ready", key: "status", want: "ready"},
		{path: "/version", key: "version", want: "test-version"},
	}
	handler := NewHandler("test-version", nil)
	for _, test := range tests {
		test := test
		t.Run(test.path, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}
			if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", contentType)
			}
			var payload map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload[test.key] != test.want {
				t.Fatalf("%s = %q, want %q", test.key, payload[test.key], test.want)
			}
		})
	}
}

func TestReadinessReportsDependencyFailure(t *testing.T) {
	t.Parallel()

	handler := NewHandler("test-version", nil, func(_ context.Context) error {
		return errors.New("database unavailable")
	})
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	var payload map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload["status"] != "not_ready" {
		t.Fatalf("status payload = %q", payload["status"])
	}
}

func TestNewApplicationHandlerRoutesAPIOperatorAndWeb(t *testing.T) {
	api := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Media2API-Route", "api")
		writer.WriteHeader(http.StatusAccepted)
	})
	operator := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Media2API-Route", "operator")
		writer.WriteHeader(http.StatusNoContent)
	})
	web := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Media2API-Route", "web")
		writer.WriteHeader(http.StatusOK)
	})
	handler := NewApplicationHandler("test", Routes{API: api, Operator: operator, Web: web})

	tests := []struct {
		path string
		want string
		code int
	}{
		{path: "/v1/jobs", want: "api", code: http.StatusAccepted},
		{path: "/v1beta/models/demo:generateContent", want: "api", code: http.StatusAccepted},
		{path: "/protocols/seedream/v1/images", want: "api", code: http.StatusAccepted},
		{path: "/operator/v1/tenants", want: "operator", code: http.StatusNoContent},
		{path: "/settings", want: "web", code: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.code || response.Header().Get("X-Media2API-Route") != test.want {
				t.Fatalf("route %q = status %d, header %q; want %d, %q", test.path, response.Code, response.Header().Get("X-Media2API-Route"), test.code, test.want)
			}
		})
	}
}

func TestNewApplicationHandlerDoesNotExposeWebForMissingRoute(t *testing.T) {
	handler := NewApplicationHandler("test", Routes{Web: http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	})})
	request := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing API route status = %d, want 404", response.Code)
	}
}
