package artifactfetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/egress"
)

func TestOpenRejectsUnsafeURLsBeforeResolution(t *testing.T) {
	t.Parallel()
	resolver := &recordingResolver{}
	fetcher, err := New(FetchPolicy{Resolver: resolver})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		url  string
		want error
	}{
		{name: "http", url: "http://example.com/image.png", want: ErrInvalidURL},
		{name: "localhost", url: "https://localhost/image.png", want: ErrBlockedAddress},
		{name: "localhost suffix", url: "https://a.localhost/image.png", want: ErrBlockedAddress},
		{name: "loopback", url: "https://127.0.0.1/image.png", want: ErrBlockedAddress},
		{name: "ipv6 loopback", url: "https://[::1]/image.png", want: ErrBlockedAddress},
		{name: "private", url: "https://10.0.0.1/image.png", want: ErrBlockedAddress},
		{name: "private ipv6", url: "https://[fd00::1]/image.png", want: ErrBlockedAddress},
		{name: "link local", url: "https://169.254.1.1/image.png", want: ErrBlockedAddress},
		{name: "metadata", url: "https://169.254.169.254/latest/meta-data", want: ErrBlockedAddress},
		{name: "shared cgnat", url: "https://100.64.0.1/image.png", want: ErrBlockedAddress},
		{name: "multicast", url: "https://224.0.0.1/image.png", want: ErrBlockedAddress},
		{name: "unspecified", url: "https://0.0.0.0/image.png", want: ErrBlockedAddress},
		{name: "bad port", url: "https://example.com:444/image.png", want: ErrInvalidURL},
		{name: "userinfo", url: "https://user:pass@example.com/image.png", want: ErrInvalidURL},
		{name: "fragment", url: "https://example.com/image.png#secret", want: ErrInvalidURL},
		{name: "whitespace", url: " https://example.com/image.png", want: ErrInvalidURL},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			_, openErr := fetcher.Open(context.Background(), test.url)
			if !errors.Is(openErr, test.want) {
				t.Fatalf("Open() error = %v, want %v", openErr, test.want)
			}
		})
	}
	if got := resolver.Calls(); got != 0 {
		t.Fatalf("unsafe literal URLs triggered %d DNS lookups", got)
	}
}

func TestOpenPinsDialToValidatedAddressAndStreamsBody(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.Header.Get("Accept-Encoding") != "identity" {
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "image/png; charset=binary")
		_, _ = writer.Write([]byte("png-bytes"))
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := portOf(t, parsed)
	var dialedMu sync.Mutex
	var dialed []string
	fetcher, err := New(FetchPolicy{
		MaxBytes:        1024,
		AllowedPorts:    map[int]struct{}{port: {}},
		AllowAddress:    func(address netip.Addr) bool { return address.IsLoopback() },
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test server only
		Egress:          egress.NewFactory(egress.Selector{Direct: true}),
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialedMu.Lock()
			dialed = append(dialed, address)
			dialedMu.Unlock()
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, address)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := fetcher.Open(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = result.Body.Close() }()
	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "png-bytes" || result.MediaType != "image/png" || result.ContentLength != int64(len(body)) {
		t.Fatalf("result = %+v body=%q", result, body)
	}
	dialedMu.Lock()
	defer dialedMu.Unlock()
	if len(dialed) == 0 || strings.Contains(dialed[0], "127.0.0.1:") == false {
		t.Fatalf("dial targets = %v, want pinned IP target", dialed)
	}
}

func TestOpenRedirectRevalidatesDestination(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Location", "https://private.test:443/secret")
		writer.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	resolver := &staticResolver{answers: map[string][]net.IPAddr{
		"public.test":  {{IP: net.ParseIP("127.0.0.1")}},
		"private.test": {{IP: net.ParseIP("10.0.0.1")}},
	}}
	initial := "https://public.test:" + serverURL.Port() + "/start"
	fetcher, err := New(FetchPolicy{
		AllowedPorts:    map[int]struct{}{portOf(t, serverURL): {}, 443: {}},
		Resolver:        resolver,
		AllowAddress:    func(address netip.Addr) bool { return address.IsLoopback() },
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test server only
		Egress:          egress.NewFactory(egress.Selector{Direct: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = fetcher.Open(context.Background(), initial)
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("redirect error = %v, want %v", err, ErrBlockedAddress)
	}
	if resolver.CallsFor("private.test") != 1 {
		t.Fatalf("private redirect lookups = %d, want 1", resolver.CallsFor("private.test"))
	}
}

func TestOpenRejectsUnsupportedResponseAndEncoding(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/text":
			writer.Header().Set("Content-Type", "text/plain")
		case "/gzip":
			writer.Header().Set("Content-Type", "image/png")
			writer.Header().Set("Content-Encoding", "gzip")
		default:
			writer.Header().Set("Content-Type", "image/png")
		}
		_, _ = writer.Write([]byte("body"))
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	fetcher := mustLocalFetcher(t, portOf(t, parsed), 1024)
	for _, test := range []struct {
		path string
		want error
	}{
		{path: "/text", want: ErrUnsupportedMIME},
		{path: "/gzip", want: ErrContentEncoding},
	} {
		_, err := fetcher.Open(context.Background(), server.URL+test.path)
		if !errors.Is(err, test.want) {
			t.Errorf("path %s error = %v, want %v", test.path, err, test.want)
		}
	}
}

func TestOpenDetectsOversizedChunkedBody(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		writer.Header().Del("Content-Length")
		for index := 0; index < 4; index++ {
			_, _ = writer.Write([]byte("abcd"))
			if flusher, ok := writer.(http.Flusher); ok {
				flusher.Flush()
			}
		}
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	fetcher := mustLocalFetcher(t, portOf(t, parsed), 7)
	result, err := fetcher.Open(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = result.Body.Close() }()
	body, err := io.ReadAll(result.Body)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("ReadAll() error = %v, want %v", err, ErrResponseTooLarge)
	}
	if len(body) != 7 {
		t.Fatalf("read %d bytes before overflow, want 7", len(body))
	}
}

func TestOpenHonorsCancellationDuringBodyRead(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write([]byte("first"))
		if flusher, ok := writer.(http.Flusher); ok {
			flusher.Flush()
		}
		close(started)
		<-request.Context().Done()
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	fetcher := mustLocalFetcher(t, portOf(t, parsed), 1024)
	ctx, cancel := context.WithCancel(context.Background())
	result, err := fetcher.Open(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 5)
	if _, err := io.ReadFull(result.Body, buffer); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	var probe [1]byte
	if _, err := result.Body.Read(probe[:]); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read() after cancellation = %v, want context.Canceled", err)
	}
	_ = result.Body.Close()
}

func TestBlockedAddressCoversSpecialRanges(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		"169.254.170.2", "100.100.100.200", "192.0.0.192", "198.18.0.1",
		"192.0.2.1", "203.0.113.1", "2001:db8::1", "2001:2::1",
	} {
		address, err := netip.ParseAddr(value)
		if err != nil {
			t.Fatal(err)
		}
		if !blockedAddress(address) {
			t.Errorf("blockedAddress(%s) = false", value)
		}
	}
}

func mustLocalFetcher(t *testing.T, port int, maxBytes int64) *Fetcher {
	t.Helper()
	fetcher, err := New(FetchPolicy{
		MaxBytes:        maxBytes,
		AllowedPorts:    map[int]struct{}{port: {}},
		AllowAddress:    func(address netip.Addr) bool { return address.IsLoopback() },
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test server only
		Egress:          egress.NewFactory(egress.Selector{Direct: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fetcher
}

func portOf(t *testing.T, parsed *url.URL) int {
	t.Helper()
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

type recordingResolver struct {
	mu    sync.Mutex
	calls int
}

func TestOpenRejectsMixedPublicAndPrivateDNSBeforeDial(t *testing.T) {
	r := &staticResolver{answers: map[string][]net.IPAddr{
		"private.example.com": {{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("127.0.0.1")}},
	}}
	f, err := New(FetchPolicy{Resolver: r, Egress: egress.NewFactory(egress.Selector{Direct: true}), DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("attempted to dial a rejected destination")
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open(t.Context(), "https://private.example.com/p.png"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("expected blocked address, got %v", err)
	}
}

func (resolver *recordingResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	resolver.mu.Lock()
	resolver.calls++
	resolver.mu.Unlock()
	return nil, fmt.Errorf("unexpected lookup")
}

func (resolver *recordingResolver) Calls() int {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	return resolver.calls
}

type staticResolver struct {
	mu      sync.Mutex
	answers map[string][]net.IPAddr
	calls   map[string]int
}

func (resolver *staticResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	if resolver.calls == nil {
		resolver.calls = make(map[string]int)
	}
	resolver.calls[host]++
	answers := resolver.answers[host]
	if len(answers) == 0 {
		return nil, fmt.Errorf("host not found")
	}
	return append([]net.IPAddr(nil), answers...), nil
}

func (resolver *staticResolver) CallsFor(host string) int {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	return resolver.calls[host]
}
