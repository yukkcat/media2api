package clienthttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
)

func TestRequestSelectionHeadersValidateBeforeExecution(t *testing.T) {
	const channel = "chn_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	cases := []struct {
		name           string
		keys, channels []string
		status         int
	}{
		{name: "automatic", status: 204},
		{name: "matching key and channel", keys: []string{"ck_test"}, channels: []string{channel}, status: 204},
		{name: "wrong key", keys: []string{"ck_other"}, status: 401},
		{name: "duplicate key", keys: []string{"ck_test", "ck_test"}, status: 401},
		{name: "duplicate channel", channels: []string{channel, channel}, status: 400},
		{name: "missing prefix", channels: []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV"}, status: 400},
		{name: "malformed channel", channels: []string{"chn_not-valid"}, status: 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			auth, err := BearerAuthentication(AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) { return validPrincipal(), nil }), discardLogger(), func(w http.ResponseWriter, _ *http.Request, _ AuthFailure) { w.WriteHeader(401) })
			if err != nil {
				t.Fatal(err)
			}
			called := false
			handler := auth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true; w.WriteHeader(204) }))
			request := httptest.NewRequest("POST", "/v1/jobs", nil)
			request.Header.Set("Authorization", "Bearer test-key")
			for _, value := range tc.keys {
				request.Header.Add("X-Media2API-Client-Key-ID", value)
			}
			for _, value := range tc.channels {
				request.Header.Add("X-Media2API-Channel", value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || called != (tc.status == 204) {
				t.Fatalf("status %d, called %t", response.Code, called)
			}
		})
	}
}
