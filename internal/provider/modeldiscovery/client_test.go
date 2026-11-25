package modeldiscovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
)

func localClient(t *testing.T) *Client {
	t.Helper()
	client, err := New(Config{Egress: egress.NewFactory(egress.Selector{Direct: true})})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestOpenAIUsesSavedEndpointAndCredentialAndDeduplicates(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/relay/v1/models" || r.Header.Get("Authorization") != "Bearer saved-key" || r.Header.Get("X-Tenant") != "tenant" {
			t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL.Path)
		}
		if _, err := fmt.Fprint(w, `{"data":[{"id":"z-model"},{"id":"a-model","display_name":"Image model"},{"id":"a-model"}]}`); err != nil {
			t.Errorf("write test response: %v", err)
		}
	}))
	defer server.Close()
	result, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: server.URL + "/relay/v1", APIKey: "saved-key", Headers: http.Header{"X-Tenant": []string{"tenant"}}})
	if err != nil || len(result.Models) != 2 || result.Models[0].ID != "a-model" || result.Models[0].DisplayName != "Image model" || result.Truncated {
		t.Fatalf("discovery = %+v, %v", result, err)
	}
}

func TestDiscoveryUsesConfiguredProxyWithHostname(t *testing.T) {
	t.Parallel()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.String() != "http://catalog.example/v1/models" {
			t.Errorf("unexpected proxied request: %s %s", r.Method, r.URL)
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"proxy-model"}]}`)
	}))
	defer proxy.Close()
	client, err := New(Config{Egress: egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) { return proxy.URL, nil }})})
	if err != nil {
		t.Fatal(err)
	}

	result, err := client.DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: "http://catalog.example/v1"})
	if err != nil || len(result.Models) != 1 || result.Models[0].ID != "proxy-model" {
		t.Fatalf("discovery=%+v err=%v", result, err)
	}
}

func TestDiscoveryUsesProxyHostnameWhenSystemDNSReturnsFakeIP(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.String() != "http://catalog.example/v1/models" {
			t.Errorf("unexpected proxied request: %s %s", r.Method, r.URL)
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"proxy-fake-ip-model"}]}`)
	}))
	defer proxy.Close()
	client, err := New(Config{Egress: egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) { return proxy.URL, nil }})})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: "http://catalog.example/v1"})
	if err != nil || len(result.Models) != 1 || result.Models[0].ID != "proxy-fake-ip-model" {
		t.Fatalf("discovery=%+v err=%v", result, err)
	}
}

func TestGeminiPaginatesFixedModelsEndpointAndPreservesAuth(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != "header-key" || r.URL.Query().Get("pageSize") != "100" {
			t.Errorf("unexpected Gemini request: %s", r.URL)
		}
		if r.URL.Query().Get("pageToken") == "" {
			if _, err := fmt.Fprint(w, `{"models":[{"name":"models/image-a","displayName":"Image A"}],"nextPageToken":"next&value=1"}`); err != nil {
				t.Errorf("write test response: %v", err)
			}
			return
		}
		if r.URL.Query().Get("pageToken") != "next&value=1" {
			t.Errorf("page token was not escaped")
		}
		if _, err := fmt.Fprint(w, `{"models":[{"name":"models/image-b"}]}`); err != nil {
			t.Errorf("write test response: %v", err)
		}
	}))
	defer server.Close()
	result, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "GEMINI", BaseURL: server.URL, APIKey: "fallback-key", Headers: http.Header{"X-Goog-Api-Key": []string{"header-key"}}})
	if err != nil || calls.Load() != 2 || len(result.Models) != 2 || result.Models[1].ID != "image-b" || result.Truncated {
		t.Fatalf("result=%+v calls=%d err=%v", result, calls.Load(), err)
	}
}

func TestDiscoveryNeverFollowsRedirectOrReturnsUpstreamErrorBody(t *testing.T) {
	t.Parallel()
	var redirected atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer receiver.Close()
	for _, status := range []int{http.StatusFound, http.StatusUnauthorized, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", receiver.URL)
				w.WriteHeader(status)
				if _, err := fmt.Fprint(w, "secret-upstream-response"); err != nil {
					t.Errorf("write test response: %v", err)
				}
			}))
			defer server.Close()
			_, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: server.URL, APIKey: "secret-key"})
			if !errors.Is(err, controlplane.ErrModelDiscoveryUpstream) || strings.Contains(err.Error(), "secret") || redirected.Load() != 0 {
				t.Fatalf("unsafe discovery error=%v redirects=%d", err, redirected.Load())
			}
			var failure *controlplane.ModelDiscoveryFailure
			if !errors.As(err, &failure) || failure.UpstreamStatus != status {
				t.Fatalf("failure classification=%+v, want status %d", failure, status)
			}
		})
	}
}

func TestDiscoveryClassifiesMalformedCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"data":[{"id":"bad\nmodel"}]}`)
	}))
	defer server.Close()
	_, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: server.URL})
	var failure *controlplane.ModelDiscoveryFailure
	if !errors.As(err, &failure) || failure.Reason != controlplane.ModelDiscoveryFailureFormat {
		t.Fatalf("failure=%+v err=%v, want format classification", failure, err)
	}
}

func TestDiscoveryRejectsOversizedMalformedAndMissingLists(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{"oversized": strings.Repeat(" ", maxBytes+1), "html": "<html>login</html>", "missing-list": "{}", "null-list": `{"data":null}`, "invalid-id": `{"data":[{"id":"bad\nmodel"}]}`} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Errorf("write test response: %v", err)
				}
			}))
			defer server.Close()
			_, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: server.URL})
			if !errors.Is(err, controlplane.ErrModelDiscoveryUpstream) {
				t.Fatalf("expected safe failure, got %v", err)
			}
		})
	}
}

func TestDiscoveryCapsModelsAndPages(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := calls.Add(1)
		if _, err := fmt.Fprint(w, `{"models":[`); err != nil {
			t.Errorf("write test response: %v", err)
		}
		for i := 0; i < 101; i++ {
			if i > 0 {
				if _, err := fmt.Fprint(w, ","); err != nil {
					t.Errorf("write test response: %v", err)
				}
			}
			if _, err := fmt.Fprintf(w, `{"name":"models/m-%03d"}`, (int(page)-1)*101+i); err != nil {
				t.Errorf("write test response: %v", err)
			}
		}
		if _, err := fmt.Fprintf(w, `],"nextPageToken":"%d"}`, page); err != nil {
			t.Errorf("write test response: %v", err)
		}
	}))
	defer server.Close()
	result, err := localClient(t).DiscoverModels(context.Background(), controlplane.ModelDiscoveryTarget{Protocol: "GEMINI", BaseURL: server.URL})
	if err != nil || !result.Truncated || len(result.Models) != 500 || calls.Load() != 5 {
		t.Fatalf("result count=%d truncated=%v calls=%d err=%v", len(result.Models), result.Truncated, calls.Load(), err)
	}
}

func TestDiscoveryHonorsCancellation(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := localClient(t).DiscoverModels(ctx, controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: server.URL})
	if !errors.Is(err, controlplane.ErrModelDiscoveryUpstream) || time.Since(start) > time.Second {
		t.Fatalf("cancellation failed: %v", err)
	}
}

func TestModelURLsRejectInjectedComponents(t *testing.T) {
	for _, base := range []string{"http://u:p@example.test", "file:///etc/passwd", "https://example.test?next=private", "https://example.test/#secret", "https://example.test/%2fprivate"} {
		if _, err := modelsURL(controlplane.ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: base}); !errors.Is(err, controlplane.ErrModelDiscoveryTarget) {
			t.Errorf("accepted %s", base)
		}
	}
}
