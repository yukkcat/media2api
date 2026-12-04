package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

func TestImageProtocolRouterDispatchPreservesKeyPermissions(t *testing.T) {
	for _, test := range []struct {
		name       string
		allowed    []string
		selectors  []string
		authHeader []string
		status     int
		selected   string
		code       string
	}{
		{"unrestricted default", nil, nil, []string{"Bearer valid"}, 204, "OPENAI", ""},
		{"both default", []string{"OPENAI", "MEDIA2API"}, nil, []string{"Bearer valid"}, 204, "OPENAI", ""},
		{"platform default", []string{"MEDIA2API"}, nil, []string{"Bearer valid"}, 204, "MEDIA2API", ""},
		{"platform explicit", nil, []string{"MEDIA2API"}, []string{"Bearer valid"}, 204, "MEDIA2API", ""},
		{"openai explicit", []string{"OPENAI", "MEDIA2API"}, []string{"OPENAI"}, []string{"Bearer valid"}, 204, "OPENAI", ""},
		{"platform forbidden", []string{"OPENAI"}, []string{"MEDIA2API"}, []string{"Bearer valid"}, 403, "", "client_protocol_forbidden"},
		{"openai forbidden", []string{"MEDIA2API"}, []string{"OPENAI"}, []string{"Bearer valid"}, 403, "", "client_protocol_forbidden"},
		{"other protocol only", []string{"GEMINI"}, nil, []string{"Bearer valid"}, 403, "", "client_protocol_forbidden"},
		{"unknown selector", nil, []string{"GEMINI"}, []string{"Bearer valid"}, 400, "", "invalid_protocol"},
		{"lowercase selector", nil, []string{"media2api"}, []string{"Bearer valid"}, 400, "", "invalid_protocol"},
		{"empty selector", nil, []string{""}, []string{"Bearer valid"}, 400, "", "invalid_protocol"},
		{"duplicate selector", nil, []string{"MEDIA2API", "MEDIA2API"}, []string{"Bearer valid"}, 400, "", "invalid_protocol"},
		{"combined selectors", nil, []string{"OPENAI, MEDIA2API"}, []string{"Bearer valid"}, 400, "", "invalid_protocol"},
		{"missing key", nil, []string{"MEDIA2API"}, nil, 401, "", "invalid_api_key"},
		{"invalid key", nil, []string{"MEDIA2API"}, []string{"Bearer invalid"}, 401, "", "invalid_api_key"},
		{"duplicate key", nil, []string{"MEDIA2API"}, []string{"Bearer valid", "Bearer valid"}, 401, "", "invalid_api_key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			principal := intake.AuthenticatedClient{TenantID: "tenant-test", ClientKeyID: "key-test"}
			if test.allowed != nil {
				principal.ProtocolMode, principal.AllowedProtocols = "SELECTED", test.allowed
			}
			authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
				if token != "valid" {
					return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
				}
				return principal, nil
			})
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			leaf := func(protocol string) http.Handler {
				auth, err := clienthttp.BearerAuthentication(authenticator, logger, func(w http.ResponseWriter, _ *http.Request, _ clienthttp.AuthFailure) {
					http.Error(w, "invalid_api_key", http.StatusUnauthorized)
				})
				if err != nil {
					t.Fatal(err)
				}
				return clienthttp.ForProtocol(protocol, auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, ok := clienthttp.Principal(r.Context()); !ok {
						t.Error("selected adapter bypassed authentication")
					}
					w.Header().Set("Selected-Protocol", protocol)
					w.WriteHeader(http.StatusNoContent)
				})))
			}
			router, err := newImageProtocolRouter(leaf("OPENAI"), leaf("MEDIA2API"), authenticator, logger)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"lake"}`))
			for _, value := range test.authHeader {
				request.Header.Add("Authorization", value)
			}
			for _, value := range test.selectors {
				request.Header.Add("X-Media2API-Protocol", value)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.status || response.Header().Get("Selected-Protocol") != test.selected {
				t.Fatalf("response = %d %s %s", response.Code, response.Header().Get("Selected-Protocol"), response.Body.String())
			}
			if test.code != "" && !strings.Contains(response.Body.String(), test.code) {
				t.Fatalf("response omitted %s: %s", test.code, response.Body.String())
			}
		})
	}
}

func TestImageProtocolRouterRequiresRegisteredLeavesAndAuthentication(t *testing.T) {
	leaf := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	auth := clienthttp.AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) {
		return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
	})
	for _, leaves := range [][2]http.Handler{{nil, leaf}, {leaf, nil}} {
		if _, err := newImageProtocolRouter(leaves[0], leaves[1], auth, nil); err == nil {
			t.Fatal("router accepted an unregistered image direction")
		}
	}
	if _, err := newImageProtocolRouter(leaf, leaf, nil, nil); err == nil {
		t.Fatal("router accepted missing authentication")
	}
}

func TestImageProtocolRouterUsesConfiguredDefaultProtocol(t *testing.T) {
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		switch token {
		case "all":
			return intake.AuthenticatedClient{TenantID: "tenant-test", ClientKeyID: "key-all"}, nil
		case "openai-only":
			return intake.AuthenticatedClient{TenantID: "tenant-test", ClientKeyID: "key-openai", ProtocolMode: "SELECTED", AllowedProtocols: []string{"OPENAI"}}, nil
		case "m2a-only":
			return intake.AuthenticatedClient{TenantID: "tenant-test", ClientKeyID: "key-m2a", ProtocolMode: "SELECTED", AllowedProtocols: []string{"MEDIA2API"}}, nil
		default:
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	leaf := func(protocol string) http.Handler {
		auth, err := clienthttp.BearerAuthentication(authenticator, logger, func(w http.ResponseWriter, _ *http.Request, _ clienthttp.AuthFailure) {
			http.Error(w, "invalid_api_key", http.StatusUnauthorized)
		})
		if err != nil {
			t.Fatal(err)
		}
		return clienthttp.ForProtocol(protocol, auth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Selected-Protocol", protocol)
			w.WriteHeader(http.StatusNoContent)
		})))
	}
	currentDefault := "MEDIA2API"
	router, err := newImageProtocolRouterWithDefault(leaf("OPENAI"), leaf("MEDIA2API"), authenticator, logger, func(context.Context) string {
		return currentDefault
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name           string
		defaultSetting string
		token          string
		header         string
		want           string
	}{
		{"m2a setting routes unrestricted key to MEDIA2API", "MEDIA2API", "all", "", "MEDIA2API"},
		{"openai setting routes unrestricted key to OPENAI", "OPENAI", "all", "", "OPENAI"},
		{"explicit header overrides m2a setting", "MEDIA2API", "all", "OPENAI", "OPENAI"},
		{"openai-only key still routes to OPENAI under m2a setting", "MEDIA2API", "openai-only", "", "OPENAI"},
		{"m2a-only key still routes to MEDIA2API under openai setting", "OPENAI", "m2a-only", "", "MEDIA2API"},
	} {
		t.Run(test.name, func(t *testing.T) {
			currentDefault = test.defaultSetting
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"lake"}`))
			req.Header.Set("Authorization", "Bearer "+test.token)
			if test.header != "" {
				req.Header.Set("X-Media2API-Protocol", test.header)
			}
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != http.StatusNoContent || res.Header().Get("Selected-Protocol") != test.want {
				t.Fatalf("got %d %q, want 204 %q", res.Code, res.Header().Get("Selected-Protocol"), test.want)
			}
		})
	}
}
