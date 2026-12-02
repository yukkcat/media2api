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
	"testing"

	"github.com/yukkcat/media2api/internal/egress"
)

func TestReaderPreservesHTTPStatusAndClassifiesRealResponses(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		status, err := strconv.Atoi(strings.TrimPrefix(request.URL.Path, "/"))
		if err != nil {
			t.Errorf("invalid status route: %v", err)
			return
		}
		writer.Header().Set("Content-Type", "text/plain")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte("provider-private-response-body"))
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	reader := mustLocalFetcher(t, portOf(t, parsed), 1024)
	for _, test := range []struct {
		status int
		retry  bool
	}{
		{300, false}, {400, false}, {401, false}, {403, false}, {404, false},
		{408, true}, {425, true}, {429, true}, {500, true}, {502, true}, {503, true}, {599, true},
	} {
		t.Run(strconv.Itoa(test.status), func(t *testing.T) {
			source := fmt.Sprintf("%s/%d?signature=private-signed-query", server.URL, test.status)
			result, err := reader.Open(t.Context(), source)
			var status *HTTPStatusError
			if !errors.As(err, &status) || status.StatusCode != test.status || !errors.Is(err, ErrHTTPStatus) {
				t.Fatalf("Open() result=%+v error=%v status=%+v", result, err, status)
			}
			if result.Body != nil || IsRetryable(fmt.Errorf("acquire output: %w", err)) != test.retry {
				t.Fatalf("body=%v retry=%t want=%t", result.Body, IsRetryable(err), test.retry)
			}
			if strings.Contains(err.Error(), "private-signed-query") || strings.Contains(err.Error(), "provider-private-response-body") || strings.Contains(err.Error(), server.URL) {
				t.Fatalf("HTTP failure leaked source or body: %v", err)
			}
		})
	}
}

func TestReaderRetryClassificationKeepsPolicyErrorsPermanent(t *testing.T) {
	t.Parallel()
	if IsRetryable(nil) {
		t.Fatal("nil error is retryable")
	}
	for _, sentinel := range []error{ErrInvalidConfiguration, ErrInvalidURL, ErrBlockedAddress, ErrTooManyRedirects, ErrUnsupportedMIME, ErrResponseTooLarge, ErrContentEncoding} {
		if IsRetryable(fmt.Errorf("fetch: %w", sentinel)) {
			t.Errorf("permanent policy failure was retryable: %v", sentinel)
		}
	}
	for _, transient := range []error{io.ErrUnexpectedEOF, io.ErrClosedPipe, ErrResolutionFailed, ErrContentLength, ErrEmptyResponse, errors.New("temporary object read failed")} {
		if !IsRetryable(fmt.Errorf("read media: %w", transient)) {
			t.Errorf("transient acquisition failure was permanent: %v", transient)
		}
	}
}

func TestReaderTransportErrorsPreserveCauseWithoutSignedSource(t *testing.T) {
	t.Parallel()
	transportFailure := errors.New("deliberate dial failure")
	reader, err := New(FetchPolicy{
		Egress:       egress.NewFactory(egress.Selector{Direct: true}),
		AllowAddress: func(address netip.Addr) bool { return address.IsLoopback() },
		DialContext:  func(context.Context, string, string) (net.Conn, error) { return nil, transportFailure },
	})
	if err != nil {
		t.Fatal(err)
	}
	const source = "https://127.0.0.1/image?signature=private-transport-signature"
	_, err = reader.Open(t.Context(), source)
	if !errors.Is(err, transportFailure) || !IsRetryable(err) {
		t.Fatalf("transport error=%v retry=%t", err, IsRetryable(err))
	}
	if strings.Contains(err.Error(), "private-transport-signature") || strings.Contains(err.Error(), source) || strings.Contains(err.Error(), "signature=") {
		t.Fatalf("transport error leaked signed source: %v", err)
	}
	var signedRequestError *url.Error
	if errors.As(err, &signedRequestError) {
		t.Fatalf("transport failure retained URL wrapper: %+v", signedRequestError)
	}
}

func TestReaderUnspecifiedMIMERequiresExplicitByteValidationMode(t *testing.T) {
	const payload = "\x89PNG\r\n\x1a\nimage-bytes-for-the-caller"
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		contentType := request.URL.Query().Get("mime")
		if contentType == "" {
			writer.Header()["Content-Type"] = nil // suppress net/http automatic sniffing
		} else {
			writer.Header().Set("Content-Type", contentType)
		}
		_, _ = writer.Write([]byte(payload))
	}))
	defer server.Close()
	for _, test := range []struct {
		name, header, wantMIME string
		allow, reject          bool
	}{
		{name: "missing strict", reject: true},
		{name: "generic strict", header: "application/octet-stream", reject: true},
		{name: "missing image mode", allow: true},
		{name: "generic image mode", header: "application/octet-stream", allow: true},
		{name: "generic parameters", header: "application/octet-stream; charset=binary", allow: true},
		{name: "HTML still forbidden", header: "text/html", allow: true, reject: true},
		{name: "text still forbidden", header: "text/plain", allow: true, reject: true},
		{name: "jpg alias", header: "image/jpg", wantMIME: "image/jpeg"},
		{name: "jpg alias image mode", header: "IMAGE/JPG; charset=binary", allow: true, wantMIME: "image/jpeg"},
		{name: "AVIF outside shared image set", header: "image/avif", reject: true},
		{name: "AVIF still forbidden in image mode", header: "image/avif", allow: true, reject: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := readerTLSFetcher(t, server, test.allow)
			result, err := reader.Open(t.Context(), server.URL+"?"+url.Values{"mime": []string{test.header}}.Encode())
			if test.reject {
				if !errors.Is(err, ErrUnsupportedMIME) || IsRetryable(err) {
					t.Fatalf("Open() error=%v retry=%t", err, IsRetryable(err))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = result.Body.Close() }()
			body, err := io.ReadAll(result.Body)
			if err != nil || string(body) != payload || result.MediaType != test.wantMIME {
				t.Fatalf("MIME=%q want=%q body=%q error=%v", result.MediaType, test.wantMIME, body, err)
			}
		})
	}
}

func TestReaderUsesSharedURLSyntaxBeforeNetworkResolution(t *testing.T) {
	t.Parallel()
	resolver := &recordingResolver{}
	reader, err := New(FetchPolicy{Resolver: resolver})
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"https://cdn.example/image#", "https://cdn.example:0/image", "https://cdn.example:65536/image", "https://cdn.example:/image"} {
		if _, err := reader.Open(t.Context(), source); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("Open(%q) = %v", source, err)
		}
	}
	if resolver.Calls() != 0 {
		t.Fatalf("invalid source triggered %d lookups", resolver.Calls())
	}
	const signed = "https://cdn.example/a%2Fb?signature=a%2Fb%2BC"
	parsed, err := parseURL(signed, len(signed))
	if err != nil || parsed.String() != signed {
		t.Fatalf("signed URL changed: %v, %v", parsed, err)
	}
}

func readerTLSFetcher(t *testing.T, server *httptest.Server, allowUnspecified bool) *Fetcher {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := New(FetchPolicy{
		MaxBytes: 1024, AllowedPorts: map[int]struct{}{portOf(t, parsed): {}},
		AllowAddress:         func(address netip.Addr) bool { return address.IsLoopback() },
		TLSClientConfig:      &tls.Config{InsecureSkipVerify: true}, // local TLS fixture only
		Egress:               egress.NewFactory(egress.Selector{Direct: true}),
		AllowUnspecifiedMIME: allowUnspecified,
	})
	if err != nil {
		t.Fatal(err)
	}
	return reader
}
