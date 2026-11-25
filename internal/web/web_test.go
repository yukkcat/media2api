package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesShellAndSpaRoutes(t *testing.T) {
	handler := Handler()
	for _, test := range []struct {
		name string
		path string
	}{
		{name: "root", path: "/"},
		{name: "client route", path: "/settings"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", response.Code)
			}
			if body, _ := io.ReadAll(response.Result().Body); !strings.Contains(string(body), "Media2API") {
				t.Fatalf("body does not contain application title: %q", body)
			}
		})
	}
}

func TestHandlerRejectsUnsupportedMethods(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", nil)
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", response.Code)
	}
}
