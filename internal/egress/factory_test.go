package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestSelectorUsesConfiguredProxyBeforeEnvironment(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://environment.invalid:8080")
	selector := Selector{URL: func(context.Context) (string, error) { return "http://configured.invalid:8080", nil }}
	request, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	route, err := selector.Select(request)
	if err != nil {
		t.Fatal(err)
	}
	if route.Source != "application" || route.ProxyURL == nil || route.ProxyURL.Host != "configured.invalid:8080" {
		t.Fatalf("route=%+v", route)
	}
}

func TestSelectorUsesSystemProxyAfterEnvironmentIsAbsent(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(key, "")
	}
	selector := Selector{OS: func(context.Context, *url.URL) (*url.URL, error) {
		return ParseProxyURL("socks5h://127.0.0.1:1080")
	}}
	request, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	route, err := selector.Select(request)
	if err != nil {
		t.Fatal(err)
	}
	if route.Source != "system" || route.ProxyURL == nil || route.ProxyURL.Scheme != "socks5" {
		t.Fatalf("route=%+v", route)
	}
}

func TestSelectorDoesNotFallbackAfterConfiguredProxyError(t *testing.T) {
	selector := Selector{URL: func(context.Context) (string, error) { return "http://proxy.invalid/path", nil }, OS: func(context.Context, *url.URL) (*url.URL, error) {
		return ParseProxyURL("http://system.invalid:8080")
	}}
	request, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if _, err := selector.Select(request); err == nil {
		t.Fatal("invalid configured proxy was accepted")
	}
}

func TestFactoryReusesTransportForSameRoute(t *testing.T) {
	factory := NewFactory(Selector{URL: func(context.Context) (string, error) { return "http://proxy.invalid:8080", nil }})
	request, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	route, err := factory.Select(request)
	if err != nil {
		t.Fatal(err)
	}
	first := factory.transport(route, TransportOptions{})
	second := factory.transport(route, TransportOptions{})
	if first != second {
		t.Fatal("same route did not reuse transport")
	}
}

func TestDirectDialRejectsFakeIP(t *testing.T) {
	for _, address := range []string{"198.18.0.1:443", "[::ffff:198.18.0.1]:443"} {
		_, err := directDialContext(time.Second)(context.Background(), "tcp", address)
		if !errors.Is(err, ErrFakeIP) {
			t.Errorf("directDialContext(%q) error = %v, want ErrFakeIP", address, err)
		}
	}
}

func TestFactoryClientSelectsConfiguredProxyForEachRequest(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
	var firstCalls, secondCalls atomic.Int32
	newProxy := func(calls *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			calls.Add(1)
			writer.WriteHeader(http.StatusNoContent)
		}))
	}
	first, second := newProxy(&firstCalls), newProxy(&secondCalls)
	defer first.Close()
	defer second.Close()

	selected := first.URL
	factory := NewFactory(Selector{URL: func(context.Context) (string, error) { return selected, nil }})
	client := factory.Client(ClientOptions{Timeout: time.Second})
	for _, proxyURL := range []string{first.URL, second.URL} {
		selected = proxyURL
		response, err := client.Get("http://upstream.example/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
	}
	if firstCalls.Load() != 1 || secondCalls.Load() != 1 {
		t.Fatalf("proxy requests=%d/%d, want 1/1", firstCalls.Load(), secondCalls.Load())
	}
}

func TestFactoryBoundsTransportPool(t *testing.T) {
	factory := NewFactory(Selector{})
	for index := 0; index < maxCachedTransports+5; index++ {
		proxy, err := ParseProxyURL(fmt.Sprintf("http://proxy-%d.example:8080", index))
		if err != nil {
			t.Fatal(err)
		}
		factory.transport(Route{ProxyURL: proxy}, TransportOptions{})
	}
	if len(factory.pool) > maxCachedTransports {
		t.Fatalf("transport pool size=%d, limit=%d", len(factory.pool), maxCachedTransports)
	}
	factory.CloseIdleConnections()
}

func TestPinnedClientRequiresDirectRoute(t *testing.T) {
	factory := NewFactory(Selector{})
	proxy, _ := ParseProxyURL("http://proxy.example:8080")
	_, err := factory.PinnedClient(Route{ProxyURL: proxy}, ClientOptions{}, "upstream.example", 443, []netip.Addr{netip.MustParseAddr("8.8.8.8")})
	if err == nil {
		t.Fatal("pinned client accepted a proxy route")
	}
}

func TestPinnedClientUsesHTTP11WhenTLSConfigOffersHTTP2(t *testing.T) {
	negotiatedProtocols := make(chan string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		negotiatedProtocols <- request.TLS.NegotiatedProtocol
		writer.WriteHeader(http.StatusNoContent)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	server.StartTLS()
	defer server.Close()

	_, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	var dialedAddress string
	factory := NewFactory(Selector{})
	tlsConfig := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	client, err := factory.PinnedClient(Route{}, ClientOptions{
		TLSClientConfig: tlsConfig,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialedAddress = address
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}, "example.com", port, []netip.Addr{netip.MustParseAddr("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}

	response, err := client.Get("https://example.com:" + portText)
	if err != nil {
		t.Fatalf("pinned request failed: %v", err)
	}
	_ = response.Body.Close()
	negotiatedProtocol := <-negotiatedProtocols
	if response.ProtoMajor != 1 || negotiatedProtocol != "http/1.1" {
		t.Fatalf("protocol=%q, HTTP major=%d; want HTTP/1.1", negotiatedProtocol, response.ProtoMajor)
	}
	if want := net.JoinHostPort("127.0.0.1", portText); dialedAddress != want {
		t.Fatalf("dialed address=%q, want pinned address %q", dialedAddress, want)
	}
}
