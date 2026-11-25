package artifactfetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/egress"
)

func TestMediaProxyPreservesValidatedDestinationAndFailsClosed(t *testing.T) {
	var originCalls, proxyCalls atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		if r.Host != "example.com" {
			t.Errorf("origin Host = %q, want original hostname", r.Host)
		}
		if r.TLS.ServerName != "example.com" || r.URL.RequestURI() != "/image.png?size=1" {
			t.Errorf("origin SNI=%q target=%q", r.TLS.ServerName, r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "image bytes")
	}))
	defer origin.Close()
	proxy := newMediaTestProxy(t, origin, &proxyCalls)
	defer proxy.Close()
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	selectionFailure := errors.New("proxy configuration unavailable")
	for _, test := range []struct {
		name          string
		addresses     []net.IPAddr
		selectionErr  error
		wantErr       error
		wantSelection int32
		wantHTTP      int32
	}{
		{name: "public destination uses selected proxy", addresses: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, wantSelection: 1, wantHTTP: 1},
		{name: "selection error cannot fall back to direct", addresses: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, selectionErr: selectionFailure, wantErr: selectionFailure, wantSelection: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			beforeProxy, beforeOrigin := proxyCalls.Load(), originCalls.Load()
			var selections atomic.Int32
			fetcher, err := New(FetchPolicy{
				Resolver:        &staticResolver{answers: map[string][]net.IPAddr{"example.com": test.addresses}},
				TLSClientConfig: &tls.Config{RootCAs: roots},
				Egress: egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) {
					selections.Add(1)
					return proxy.URL, test.selectionErr
				}}),
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := fetcher.Open(context.Background(), "https://example.com/image.png?size=1")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("Open() error = %v, want %v", err, test.wantErr)
			}
			if err == nil {
				body, readErr := io.ReadAll(result.Body)
				closeErr := result.Body.Close()
				if readErr != nil || closeErr != nil || string(body) != "image bytes" {
					t.Fatalf("body=%q read=%v close=%v", body, readErr, closeErr)
				}
			}
			if selections.Load() != test.wantSelection || proxyCalls.Load()-beforeProxy != test.wantHTTP || originCalls.Load()-beforeOrigin != test.wantHTTP {
				t.Fatalf("selection=%d proxy=%d origin=%d, want selection=%d HTTP=%d", selections.Load(), proxyCalls.Load()-beforeProxy, originCalls.Load()-beforeOrigin, test.wantSelection, test.wantHTTP)
			}
		})
	}
}

func TestMediaProxyRevalidatesRedirectURL(t *testing.T) {
	for _, test := range []struct {
		name     string
		location string
		wantErr  error
	}{
		{name: "HTTPS downgrade", location: "http://example.com/image.png", wantErr: ErrInvalidURL},
		{name: "credentials", location: "https://user:pass@example.com/image.png", wantErr: ErrInvalidURL},
		{name: "localhost", location: "https://localhost/image.png", wantErr: ErrBlockedAddress},
		{name: "local domain", location: "https://media.local/image.png", wantErr: ErrBlockedAddress},
		{name: "internal domain", location: "https://media.internal/image.png", wantErr: ErrBlockedAddress},
		{name: "fragment", location: "https://example.com/image.png#secret", wantErr: ErrInvalidURL},
		{name: "relative HTTPS destination", location: "/image.png"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var originCalls, proxyCalls atomic.Int32
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originCalls.Add(1)
				if r.URL.Path == "/start" {
					w.Header().Set("Location", r.URL.Query().Get("location"))
					w.WriteHeader(http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				_, _ = io.WriteString(w, "image bytes")
			}))
			defer origin.Close()
			proxy := newMediaTestProxy(t, origin, &proxyCalls)
			defer proxy.Close()
			roots := x509.NewCertPool()
			roots.AddCert(origin.Certificate())
			resolver := &recordingResolver{}
			fetcher, err := New(FetchPolicy{
				Resolver:        resolver,
				TLSClientConfig: &tls.Config{RootCAs: roots},
				Egress: egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) {
					return proxy.URL, nil
				}}),
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := fetcher.Open(context.Background(), "https://example.com/start?location="+url.QueryEscape(test.location))
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("Open() error = %v, want %v", err, test.wantErr)
			}
			wantCalls := int32(1)
			if err == nil {
				body, readErr := io.ReadAll(result.Body)
				closeErr := result.Body.Close()
				if readErr != nil || closeErr != nil || string(body) != "image bytes" {
					t.Fatalf("body=%q read=%v close=%v", body, readErr, closeErr)
				}
				wantCalls = 2
			}
			if proxyCalls.Load() != wantCalls || originCalls.Load() != wantCalls || resolver.Calls() != 0 {
				t.Fatalf("proxy=%d origin=%d DNS=%d, want HTTP=%d DNS=0", proxyCalls.Load(), originCalls.Load(), resolver.Calls(), wantCalls)
			}
		})
	}
}

func newMediaTestProxy(t *testing.T, origin *httptest.Server, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodConnect || r.Host != "example.com:443" {
			t.Errorf("proxy request = %s %s, want CONNECT to original hostname", r.Method, r.Host)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		// Never resolve or dial the requested destination: tunnel only to the local mock.
		upstream, err := net.Dial("tcp", strings.TrimPrefix(origin.URL, "https://"))
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer func() { _ = upstream.Close() }()
		client, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = client.Close() }()
		_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { _, _ = io.Copy(upstream, buffered); _ = upstream.Close() }()
		_, _ = io.Copy(client, upstream)
	}))
}
