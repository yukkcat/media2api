// Package artifactfetch provides a bounded, SSRF-resistant HTTPS reader for
// remote media inputs. It deliberately knows nothing about Jobs or Providers;
// callers are expected to stream the returned body into the Artifact Ingress
// pipeline and validate the bytes there.
package artifactfetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/inputsource"
	"github.com/yukkcat/media2api/internal/netpolicy"
)

var (
	ErrInvalidURL           = errors.New("remote media URL is invalid")
	ErrBlockedAddress       = errors.New("remote media URL resolves to a blocked address")
	ErrResolutionFailed     = errors.New("remote media URL could not be resolved")
	ErrTooManyRedirects     = errors.New("remote media URL exceeded the redirect limit")
	ErrHTTPStatus           = errors.New("remote media endpoint returned a non-success status")
	ErrUnsupportedMIME      = errors.New("remote media response has an unsupported media type")
	ErrResponseTooLarge     = errors.New("remote media response exceeds the byte limit")
	ErrContentLength        = errors.New("remote media response content length is inconsistent")
	ErrContentEncoding      = errors.New("remote media response uses an unsupported content encoding")
	ErrEmptyResponse        = errors.New("remote media response is empty")
	ErrInvalidConfiguration = errors.New("remote media fetch policy is invalid")
)

const (
	defaultMaxBytes              int64 = 64 << 20
	defaultMaxURLBytes                 = 8192
	defaultMaxRedirects                = 3
	defaultRequestTimeout              = 60 * time.Second
	defaultDialTimeout                 = 10 * time.Second
	defaultTLSHandshakeTimeout         = 10 * time.Second
	defaultResponseHeaderTimeout       = 15 * time.Second
	defaultMaxResolvedAddresses        = 16
)

// IPResolver is the small part of net.Resolver used by Fetcher. Keeping it as
// an interface allows deterministic tests and lets deployments provide a
// resolver with their own DNS policy.
type IPResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

// AddressPolicy can explicitly allow an address for a trusted private
// network. The default policy rejects all non-public and special-use ranges.
// Implementations should still reject addresses they do not expect.
type AddressPolicy func(netip.Addr) bool

// DialContextFunc is optional. When supplied it receives an already validated
// pinned address. It is useful for custom network stacks and deterministic
// tests; the function must not perform a second DNS lookup.
type DialContextFunc func(context.Context, string, string) (net.Conn, error)

// FetchPolicy bounds every part of a remote media fetch. Zero values are
// replaced by conservative defaults by New.
type FetchPolicy struct {
	// Accept defaults to image/*. DisallowRedirects is useful for pinned
	// declaration sources which must not delegate reads to another URL.
	Accept                string
	DisallowRedirects     bool
	MaxBytes              int64
	MaxURLBytes           int
	MaxRedirects          int
	RequestTimeout        time.Duration
	DialTimeout           time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	MaxResolvedAddresses  int
	AllowedMIMEs          map[string]struct{}
	// AllowUnspecifiedMIME is for image acquisition whose caller validates
	// bytes. Missing and application/octet-stream headers become an empty
	// MediaType; explicit unsupported types (including HTML) remain rejected.
	AllowUnspecifiedMIME bool
	AllowedPorts         map[int]struct{}
	Resolver             IPResolver
	AllowAddress         AddressPolicy
	DialContext          DialContextFunc
	TLSClientConfig      *tls.Config
	Egress               *egress.Factory
}

// Result is returned after a successful response header exchange. Body must
// be closed by the caller. FinalURL is intentionally an ephemeral diagnostic
// value; it must not be persisted or emitted in ordinary logs because query
// strings can contain secrets.
type Result struct {
	Body          io.ReadCloser
	MediaType     string
	ContentLength int64
	FinalURL      string
}

// Fetcher performs bounded HTTPS GET requests and revalidates every redirect.
type Fetcher struct {
	policy FetchPolicy
}

// New constructs a Fetcher with fail-closed defaults.
func New(policy FetchPolicy) (*Fetcher, error) {
	if policy.Accept == "" {
		policy.Accept = "image/*"
	}
	if len(policy.Accept) > 256 || strings.ContainsAny(policy.Accept, "\r\n") {
		return nil, ErrInvalidConfiguration
	}
	if policy.MaxBytes == 0 {
		policy.MaxBytes = defaultMaxBytes
	}
	if policy.MaxURLBytes == 0 {
		policy.MaxURLBytes = defaultMaxURLBytes
	}
	if policy.MaxRedirects == 0 {
		policy.MaxRedirects = defaultMaxRedirects
	}
	if policy.RequestTimeout == 0 {
		policy.RequestTimeout = defaultRequestTimeout
	}
	if policy.DialTimeout == 0 {
		policy.DialTimeout = defaultDialTimeout
	}
	if policy.TLSHandshakeTimeout == 0 {
		policy.TLSHandshakeTimeout = defaultTLSHandshakeTimeout
	}
	if policy.ResponseHeaderTimeout == 0 {
		policy.ResponseHeaderTimeout = defaultResponseHeaderTimeout
	}
	if policy.MaxResolvedAddresses == 0 {
		policy.MaxResolvedAddresses = defaultMaxResolvedAddresses
	}
	if policy.MaxBytes < 1 || policy.MaxURLBytes < 128 || policy.MaxRedirects < 0 ||
		policy.RequestTimeout <= 0 || policy.DialTimeout <= 0 || policy.TLSHandshakeTimeout <= 0 ||
		policy.ResponseHeaderTimeout <= 0 || policy.MaxResolvedAddresses < 1 {
		return nil, ErrInvalidConfiguration
	}
	if policy.AllowedPorts == nil {
		policy.AllowedPorts = map[int]struct{}{443: {}}
	} else {
		ports := make(map[int]struct{}, len(policy.AllowedPorts))
		for port := range policy.AllowedPorts {
			if port < 1 || port > 65535 {
				return nil, ErrInvalidConfiguration
			}
			ports[port] = struct{}{}
		}
		if len(ports) == 0 {
			return nil, ErrInvalidConfiguration
		}
		policy.AllowedPorts = ports
	}
	if policy.AllowedMIMEs == nil {
		policy.AllowedMIMEs = defaultMIMEs()
	} else {
		mimes := make(map[string]struct{}, len(policy.AllowedMIMEs))
		for value := range policy.AllowedMIMEs {
			canonical, err := canonicalMIME(value)
			if err != nil {
				return nil, ErrInvalidConfiguration
			}
			mimes[canonical] = struct{}{}
		}
		if len(mimes) == 0 {
			return nil, ErrInvalidConfiguration
		}
		policy.AllowedMIMEs = mimes
	}
	if policy.Resolver == nil {
		policy.Resolver = net.DefaultResolver
	}
	if policy.Egress == nil {
		policy.Egress = egress.NewFactory(egress.Selector{})
	}
	if policy.TLSClientConfig != nil {
		policy.TLSClientConfig = policy.TLSClientConfig.Clone()
	}
	return &Fetcher{policy: policy}, nil
}

// NewFetcher is an explicit-name alias for New.
func NewFetcher(policy FetchPolicy) (*Fetcher, error) { return New(policy) }

// Open performs a GET and returns a bounded response body. It never follows a
// redirect without re-validating the new URL and its route-specific address
// policy. Direct routes also validate and pin DNS answers.
func (fetcher *Fetcher) Open(ctx context.Context, rawURL string) (Result, error) {
	if fetcher == nil {
		return Result{}, ErrInvalidConfiguration
	}
	if ctx == nil {
		return Result{}, ErrInvalidURL
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(rawURL) == 0 || len(rawURL) > fetcher.policy.MaxURLBytes || strings.TrimSpace(rawURL) != rawURL ||
		strings.ContainsAny(rawURL, "\r\n\t") {
		return Result{}, ErrInvalidURL
	}
	current, err := parseURL(rawURL, fetcher.policy.MaxURLBytes)
	if err != nil {
		return Result{}, err
	}

	requestContext, cancel := context.WithTimeout(ctx, fetcher.policy.RequestTimeout)
	ownedBody := false
	defer func() {
		if !ownedBody {
			cancel()
		}
	}()

	for redirectCount := 0; ; redirectCount++ {
		request, err := http.NewRequestWithContext(requestContext, http.MethodGet, current.String(), nil)
		if err != nil {
			return Result{}, ErrInvalidURL
		}
		request.Header.Set("Accept", fetcher.policy.Accept)
		request.Header.Set("Accept-Encoding", "identity")
		request.Header.Set("User-Agent", "media2api-artifact-fetch/1")

		route, routeErr := fetcher.policy.Egress.Select(request)
		if routeErr != nil {
			return Result{}, fmt.Errorf("select remote media outbound route: %w", routeErr)
		}
		options := egress.ClientOptions{
			Timeout:         fetcher.policy.RequestTimeout,
			TLSClientConfig: fetcher.policy.TLSClientConfig,
			Transport: egress.TransportOptions{
				DisableCompression:     true,
				TLSHandshakeTimeout:    fetcher.policy.TLSHandshakeTimeout,
				ResponseHeaderTimeout:  fetcher.policy.ResponseHeaderTimeout,
				ExpectContinueTimeout:  time.Second,
				MaxIdleConns:           2,
				MaxIdleConnsPerHost:    1,
				MaxResponseHeaderBytes: 32 << 10,
				DialTimeout:            fetcher.policy.DialTimeout,
			},
			Redirects: false,
		}
		var client *http.Client
		if route.ProxyURL != nil {
			if validateErr := fetcher.validateProxyTarget(current); validateErr != nil {
				return Result{}, validateErr
			}
			client = fetcher.policy.Egress.ClientForRoute(route, options)
		} else {
			addresses, port, resolveErr := fetcher.resolveAndValidate(requestContext, current)
			if resolveErr != nil {
				return Result{}, resolveErr
			}
			options.DialContext = fetcher.policy.DialContext
			client, err = fetcher.policy.Egress.PinnedClient(route, options, current.Hostname(), port, addresses)
			if err != nil {
				return Result{}, fmt.Errorf("select remote media outbound route: %w", err)
			}
		}
		response, roundTripErr := client.Do(request)
		if roundTripErr != nil {
			closeClientIdleConnections(client)
			if requestContext.Err() != nil {
				return Result{}, requestContext.Err()
			}
			// net/http wraps transport failures with the full request URL. Strip
			// it so signed query strings cannot enter durable errors or logs.
			var urlErr *url.Error
			if errors.As(roundTripErr, &urlErr) {
				roundTripErr = urlErr.Err
			}
			return Result{}, fmt.Errorf("remote media request failed: %w", roundTripErr)
		}
		if response == nil || response.Body == nil {
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			closeClientIdleConnections(client)
			return Result{}, fmt.Errorf("%w: empty response", ErrHTTPStatus)
		}

		if isRedirect(response.StatusCode) {
			if fetcher.policy.DisallowRedirects || redirectCount >= fetcher.policy.MaxRedirects {
				_ = response.Body.Close()
				closeClientIdleConnections(client)
				return Result{}, ErrTooManyRedirects
			}
			location := response.Header.Get("Location")
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			if location == "" || len(location) > fetcher.policy.MaxURLBytes {
				return Result{}, ErrInvalidURL
			}
			next, resolveErr := current.Parse(location)
			if resolveErr != nil {
				return Result{}, ErrInvalidURL
			}
			current, err = parseURL(next.String(), fetcher.policy.MaxURLBytes)
			if err != nil {
				return Result{}, err
			}
			continue
		}

		if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			return Result{}, &HTTPStatusError{StatusCode: response.StatusCode}
		}
		mediaType, mimeErr := responseMIME(response.Header.Get("Content-Type"), fetcher.policy.AllowedMIMEs)
		if mimeErr != nil && fetcher.policy.AllowUnspecifiedMIME {
			value := strings.TrimSpace(response.Header.Get("Content-Type"))
			if canonical, _ := canonicalMIME(value); value == "" || canonical == "application/octet-stream" {
				mediaType, mimeErr = "", nil
			}
		}
		if mimeErr != nil {
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			return Result{}, mimeErr
		}
		if encoding := strings.TrimSpace(strings.ToLower(response.Header.Get("Content-Encoding"))); encoding != "" && encoding != "identity" {
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			return Result{}, ErrContentEncoding
		}
		if response.ContentLength == 0 {
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			return Result{}, ErrEmptyResponse
		}
		if response.ContentLength > fetcher.policy.MaxBytes {
			_ = response.Body.Close()
			closeClientIdleConnections(client)
			return Result{}, ErrResponseTooLarge
		}
		body := &responseBody{
			ctx: requestContext, source: response.Body, cancel: cancel, transport: clientTransportCloser(client),
			maxBytes: fetcher.policy.MaxBytes, expectedLength: response.ContentLength,
		}
		ownedBody = true
		return Result{Body: body, MediaType: mediaType, ContentLength: response.ContentLength, FinalURL: current.String()}, nil
	}
}

func parseURL(raw string, maxBytes int) (*url.URL, error) {
	parsed, err := inputsource.ParseHTTPSURL(raw, maxBytes)
	if err != nil {
		return nil, ErrInvalidURL
	}
	parsed.Scheme = "https"
	hostname := parsed.Hostname()
	if hostname == "" || strings.Contains(hostname, "%") || len(parsed.String()) > maxBytes {
		return nil, ErrInvalidURL
	}
	normalizedHost := strings.ToLower(strings.TrimSuffix(hostname, "."))
	if normalizedHost == "localhost" || strings.HasSuffix(normalizedHost, ".localhost") || normalizedHost == "localhost.localdomain" || strings.HasSuffix(normalizedHost, ".local") || strings.HasSuffix(normalizedHost, ".internal") {
		return nil, ErrBlockedAddress
	}
	portText := parsed.Port()
	if portText != "" {
		port, portErr := strconv.Atoi(portText)
		if portErr != nil || port < 1 || port > 65535 {
			return nil, ErrInvalidURL
		}
	}
	return parsed, nil
}

func (fetcher *Fetcher) resolveAndValidate(ctx context.Context, parsed *url.URL) ([]netip.Addr, int, error) {
	hostname := parsed.Hostname()
	port := 443
	if value := parsed.Port(); value != "" {
		parsedPort, err := strconv.Atoi(value)
		if err != nil {
			return nil, 0, ErrInvalidURL
		}
		port = parsedPort
	}
	if _, ok := fetcher.policy.AllowedPorts[port]; !ok {
		return nil, 0, ErrInvalidURL
	}

	var candidates []netip.Addr
	if literal := net.ParseIP(hostname); literal != nil {
		address, ok := netip.AddrFromSlice(literal)
		if !ok {
			return nil, 0, ErrBlockedAddress
		}
		candidates = []netip.Addr{address.Unmap()}
	} else {
		answers, err := fetcher.policy.Resolver.LookupIPAddr(ctx, hostname)
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			return nil, 0, ErrResolutionFailed
		}
		if len(answers) == 0 || len(answers) > fetcher.policy.MaxResolvedAddresses {
			return nil, 0, ErrResolutionFailed
		}
		candidates = make([]netip.Addr, 0, len(answers))
		for _, answer := range answers {
			address, ok := netip.AddrFromSlice(answer.IP)
			if !ok {
				return nil, 0, ErrBlockedAddress
			}
			candidates = append(candidates, address.Unmap())
		}
	}
	if len(candidates) == 0 {
		return nil, 0, ErrResolutionFailed
	}
	for _, address := range candidates {
		if !address.IsValid() || (fetcher.policy.AllowAddress == nil && blockedAddress(address)) ||
			(fetcher.policy.AllowAddress != nil && !fetcher.policy.AllowAddress(address)) {
			return nil, 0, ErrBlockedAddress
		}
	}
	return candidates, port, nil
}

func (fetcher *Fetcher) validateProxyTarget(parsed *url.URL) error {
	port := 443
	if value := parsed.Port(); value != "" {
		parsedPort, err := strconv.Atoi(value)
		if err != nil {
			return ErrInvalidURL
		}
		port = parsedPort
	}
	if _, ok := fetcher.policy.AllowedPorts[port]; !ok {
		return ErrInvalidURL
	}
	if literal := net.ParseIP(parsed.Hostname()); literal != nil {
		address, ok := netip.AddrFromSlice(literal)
		if !ok || (fetcher.policy.AllowAddress == nil && blockedAddress(address)) ||
			(fetcher.policy.AllowAddress != nil && !fetcher.policy.AllowAddress(address.Unmap())) {
			return ErrBlockedAddress
		}
	}
	return nil
}

type roundTripperWithClose interface {
	http.RoundTripper
	CloseIdleConnections()
}

func clientTransportCloser(client *http.Client) roundTripperWithClose {
	if client == nil || client.Transport == nil || egress.IsPooled(client.Transport) {
		return nil
	}
	closer, _ := client.Transport.(roundTripperWithClose)
	return closer
}

func closeClientIdleConnections(client *http.Client) {
	if closer := clientTransportCloser(client); closer != nil {
		closer.CloseIdleConnections()
	}
}

func responseMIME(header string, allowed map[string]struct{}) (string, error) {
	if strings.TrimSpace(header) == "" {
		return "", ErrUnsupportedMIME
	}
	canonical, err := canonicalMIME(header)
	if err != nil {
		return "", ErrUnsupportedMIME
	}
	if _, ok := allowed[canonical]; ok {
		return canonical, nil
	}
	major := strings.SplitN(canonical, "/", 2)[0] + "/*"
	if _, ok := allowed[major]; ok {
		return canonical, nil
	}
	return "", ErrUnsupportedMIME
}

func canonicalMIME(value string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "", err
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || !strings.Contains(mediaType, "/") {
		return "", errors.New("invalid media type")
	}
	if imageType, imageErr := inputsource.CanonicalImageMediaType(mediaType); imageErr == nil {
		return imageType, nil
	}
	return mediaType, nil
}

func defaultMIMEs() map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, mediaType := range inputsource.SupportedImageMediaTypes() {
		allowed[mediaType] = struct{}{}
	}
	return allowed
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func blockedAddress(address netip.Addr) bool {
	return netpolicy.BlockedAddress(address)
}

type responseBody struct {
	ctx            context.Context
	source         io.ReadCloser
	cancel         context.CancelFunc
	transport      roundTripperWithClose
	maxBytes       int64
	expectedLength int64
	readBytes      int64
	finished       bool
	terminalError  error
	pendingError   error
}

func (body *responseBody) Read(buffer []byte) (int, error) {
	if body == nil || body.source == nil {
		return 0, ErrEmptyResponse
	}
	if body.finished {
		if body.terminalError != nil {
			return 0, body.terminalError
		}
		return 0, io.EOF
	}
	if err := body.ctx.Err(); err != nil {
		return 0, body.finish(err)
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	if body.pendingError != nil {
		err := body.pendingError
		body.pendingError = nil
		return 0, body.finish(err)
	}
	remaining := body.maxBytes - body.readBytes
	if remaining < 0 {
		return 0, body.finish(ErrResponseTooLarge)
	}
	readLimit := remaining + 1
	if int64(len(buffer)) > readLimit {
		buffer = buffer[:readLimit]
	}
	count, err := body.source.Read(buffer)
	if count < 0 || count > len(buffer) {
		return 0, body.finish(ErrResponseTooLarge)
	}
	if int64(count) > remaining {
		allowed := int(remaining)
		body.readBytes = body.maxBytes
		return allowed, body.finish(ErrResponseTooLarge)
	}
	body.readBytes += int64(count)
	if err != nil {
		if errors.Is(err, io.EOF) {
			if count > 0 {
				body.pendingError = body.contentLengthError()
				if body.pendingError == nil {
					body.pendingError = io.EOF
				}
				return count, nil
			}
			if body.readBytes == 0 {
				return 0, body.finish(ErrEmptyResponse)
			}
			return 0, body.finish(body.contentLengthError())
		}
		if count > 0 {
			body.pendingError = err
			return count, nil
		}
		return 0, body.finish(err)
	}
	if count == 0 {
		return 0, nil
	}
	return count, nil
}

func (body *responseBody) contentLengthError() error {
	if body.expectedLength >= 0 && body.readBytes != body.expectedLength {
		return ErrContentLength
	}
	return io.EOF
}

func (body *responseBody) finish(err error) error {
	if body.finished {
		return body.terminalError
	}
	body.finished = true
	body.terminalError = err
	_ = body.source.Close()
	if body.transport != nil {
		body.transport.CloseIdleConnections()
	}
	if body.cancel != nil {
		body.cancel()
	}
	return err
}

func (body *responseBody) Close() error {
	if body == nil || body.source == nil {
		return nil
	}
	if body.finished {
		return nil
	}
	err := body.source.Close()
	body.finished = true
	body.terminalError = err
	if body.transport != nil {
		body.transport.CloseIdleConnections()
	}
	if body.cancel != nil {
		body.cancel()
	}
	return err
}
