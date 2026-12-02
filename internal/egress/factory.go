package egress

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrFakeIP = fmt.Errorf("system DNS returned a synthetic Fake-IP address")

type TransportOptions struct {
	DisableCompression     bool
	DisableKeepAlives      bool
	ForceAttemptHTTP2      bool
	DialTimeout            time.Duration
	MaxIdleConns           int
	MaxIdleConnsPerHost    int
	MaxConnsPerHost        int
	IdleConnTimeout        time.Duration
	TLSHandshakeTimeout    time.Duration
	ResponseHeaderTimeout  time.Duration
	ExpectContinueTimeout  time.Duration
	MaxResponseHeaderBytes int64
}

type ClientOptions struct {
	Timeout         time.Duration
	Transport       TransportOptions
	TLSClientConfig *tls.Config
	DialContext     func(context.Context, string, string) (net.Conn, error)
	Redirects       bool
}

type Factory struct {
	selector Selector
	mu       sync.Mutex
	pool     map[transportKey]*http.Transport
}

const maxCachedTransports = 32

type transportKey struct {
	proxy string
	opts  TransportOptions
}

func NewFactory(selector Selector) *Factory {
	return &Factory{selector: selector, pool: make(map[transportKey]*http.Transport)}
}

func (factory *Factory) Select(request *http.Request) (Route, error) {
	if factory == nil {
		return Route{}, fmt.Errorf("outbound client factory is unavailable")
	}
	return factory.selector.Select(request)
}

func (factory *Factory) Client(options ClientOptions) *http.Client {
	if options.Transport == (TransportOptions{}) {
		options.Transport = TransportOptions{ForceAttemptHTTP2: true}
	}
	client := &http.Client{Transport: &routeRoundTripper{factory: factory, options: options.Transport}, Timeout: options.Timeout}
	if !options.Redirects {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client
}

func (factory *Factory) ClientForRoute(route Route, options ClientOptions) *http.Client {
	if options.Transport == (TransportOptions{}) {
		options.Transport = TransportOptions{ForceAttemptHTTP2: true}
	}
	transport := factory.transport(route, options.Transport)
	var roundTripper http.RoundTripper = sharedRoundTripper{transport: transport}
	if options.TLSClientConfig != nil || options.DialContext != nil {
		transport = transport.Clone()
		if options.TLSClientConfig != nil {
			transport.TLSClientConfig = options.TLSClientConfig.Clone()
		}
		if options.DialContext != nil {
			transport.DialContext = options.DialContext
		}
		roundTripper = ownedRoundTripper{transport: transport}
	}
	client := &http.Client{Transport: roundTripper, Timeout: options.Timeout}
	if !options.Redirects {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client
}

func (factory *Factory) ClientForRequest(request *http.Request, options ClientOptions) (*http.Client, error) {
	route, err := factory.Select(request)
	if err != nil {
		return nil, err
	}
	return factory.ClientForRoute(route, options), nil
}

func (factory *Factory) transport(route Route, options TransportOptions) *http.Transport {
	proxy := ""
	if route.ProxyURL != nil {
		proxy = route.ProxyURL.String()
	}
	key := transportKey{proxy: proxy, opts: options}
	factory.mu.Lock()
	defer factory.mu.Unlock()
	if transport := factory.pool[key]; transport != nil {
		return transport
	}
	if len(factory.pool) >= maxCachedTransports {
		for _, cached := range factory.pool {
			cached.CloseIdleConnections()
		}
		clear(factory.pool)
	}
	var transport *http.Transport
	if standard, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = standard.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = nil
	if route.ProxyURL != nil {
		transport.Proxy = http.ProxyURL(route.ProxyURL)
	} else {
		transport.DialContext = directDialContext(options.DialTimeout)
	}
	if options.DisableCompression {
		transport.DisableCompression = true
	}
	if options.DisableKeepAlives {
		transport.DisableKeepAlives = true
	}
	if options.ForceAttemptHTTP2 {
		transport.ForceAttemptHTTP2 = true
	}
	if options.MaxIdleConns > 0 {
		transport.MaxIdleConns = options.MaxIdleConns
	}
	if options.MaxIdleConnsPerHost > 0 {
		transport.MaxIdleConnsPerHost = options.MaxIdleConnsPerHost
	}
	if options.MaxConnsPerHost > 0 {
		transport.MaxConnsPerHost = options.MaxConnsPerHost
	}
	if options.IdleConnTimeout > 0 {
		transport.IdleConnTimeout = options.IdleConnTimeout
	}
	if options.TLSHandshakeTimeout > 0 {
		transport.TLSHandshakeTimeout = options.TLSHandshakeTimeout
	}
	if options.ResponseHeaderTimeout > 0 {
		transport.ResponseHeaderTimeout = options.ResponseHeaderTimeout
	}
	if options.ExpectContinueTimeout > 0 {
		transport.ExpectContinueTimeout = options.ExpectContinueTimeout
	}
	if options.MaxResponseHeaderBytes > 0 {
		transport.MaxResponseHeaderBytes = options.MaxResponseHeaderBytes
	}
	factory.pool[key] = transport
	return transport
}

func (factory *Factory) CloseIdleConnections() {
	if factory == nil {
		return
	}
	factory.mu.Lock()
	defer factory.mu.Unlock()
	for _, transport := range factory.pool {
		transport.CloseIdleConnections()
	}
}

type routeRoundTripper struct {
	factory *Factory
	options TransportOptions
}

func (roundTripper *routeRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	route, err := roundTripper.factory.Select(request)
	if err != nil {
		return nil, err
	}
	return roundTripper.factory.transport(route, roundTripper.options).RoundTrip(request)
}

func (roundTripper *routeRoundTripper) CloseIdleConnections() {
	roundTripper.factory.CloseIdleConnections()
}

type sharedRoundTripper struct {
	transport *http.Transport
}

func IsPooled(transport http.RoundTripper) bool {
	_, ok := transport.(interface{ EgressPooled() })
	return ok
}

func (*routeRoundTripper) EgressPooled() {}
func (sharedRoundTripper) EgressPooled() {}

func (roundTripper sharedRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper.transport.RoundTrip(request)
}

func (roundTripper sharedRoundTripper) CloseIdleConnections() {
	roundTripper.transport.CloseIdleConnections()
}

type ownedRoundTripper struct{ transport *http.Transport }

func (roundTripper ownedRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper.transport.RoundTrip(request)
}

func (roundTripper ownedRoundTripper) CloseIdleConnections() {
	roundTripper.transport.CloseIdleConnections()
}

func directDialContext(timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if literal, parseErr := netip.ParseAddr(strings.Trim(host, "[]")); parseErr == nil {
			if isFakeIP(literal) {
				return nil, ErrFakeIP
			}
			dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
			return dialer.DialContext(ctx, network, net.JoinHostPort(literal.String(), port))
		}
		answers, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(answers) == 0 {
			return nil, fmt.Errorf("DNS returned no addresses for %s", host)
		}
		dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		var lastErr error
		for _, address := range answers {
			if isFakeIP(address) {
				return nil, ErrFakeIP
			}
			if network == "tcp4" && !address.Is4() || network == "tcp6" && !address.Is6() {
				continue
			}
			connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("no address for network %s", network)
		}
		return nil, lastErr
	}
}

func isFakeIP(address netip.Addr) bool {
	if !address.IsValid() {
		return false
	}
	address = address.Unmap()
	if netip.MustParsePrefix("198.18.0.0/15").Contains(address) {
		return true
	}
	translated := netip.MustParsePrefix("::ffff:0:0:0/96")
	if translated.Contains(address) {
		bytes := address.As16()
		return netip.MustParsePrefix("198.18.0.0/15").Contains(netip.AddrFrom4([4]byte{bytes[12], bytes[13], bytes[14], bytes[15]}))
	}
	return false
}

func (factory *Factory) PinnedClient(route Route, options ClientOptions, host string, port int, addresses []netip.Addr) (*http.Client, error) {
	if route.ProxyURL != nil {
		return nil, fmt.Errorf("pinned clients require a direct outbound route")
	}
	if host == "" || port < 1 || port > 65535 || len(addresses) == 0 {
		return nil, fmt.Errorf("pinned outbound target is invalid")
	}
	for _, address := range addresses {
		if !address.IsValid() || isFakeIP(address) {
			return nil, ErrFakeIP
		}
	}
	transport := factory.transport(route, options.Transport).Clone()
	transport.Proxy = nil
	transport.DialTLSContext = nil
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = nil
	if options.TLSClientConfig != nil {
		transport.TLSClientConfig = options.TLSClientConfig.Clone()
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	if options.DialContext != nil {
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			targetHost, targetPort, splitErr := net.SplitHostPort(address)
			if splitErr != nil || !strings.EqualFold(strings.TrimSuffix(targetHost, "."), strings.TrimSuffix(host, ".")) || targetPort != strconv.Itoa(port) {
				return nil, fmt.Errorf("pinned outbound target changed unexpectedly")
			}
			var lastErr error
			for _, candidate := range addresses {
				if network == "tcp4" && !candidate.Is4() || network == "tcp6" && !candidate.Is6() {
					continue
				}
				connection, err := options.DialContext(ctx, network, net.JoinHostPort(candidate.String(), strconv.Itoa(port)))
				if err == nil {
					return connection, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("no validated address for network %s", network)
			}
			return nil, lastErr
		}
	} else {
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			targetHost, targetPort, splitErr := net.SplitHostPort(address)
			if splitErr != nil || !strings.EqualFold(strings.TrimSuffix(targetHost, "."), strings.TrimSuffix(host, ".")) || targetPort != strconv.Itoa(port) {
				return nil, fmt.Errorf("pinned outbound target changed unexpectedly")
			}
			dialer := &net.Dialer{Timeout: options.Transport.DialTimeout, KeepAlive: 30 * time.Second}
			if options.Transport.DialTimeout <= 0 {
				dialer.Timeout = 10 * time.Second
			}
			var lastErr error
			for _, candidate := range addresses {
				if network == "tcp4" && !candidate.Is4() || network == "tcp6" && !candidate.Is6() {
					continue
				}
				connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.String(), strconv.Itoa(port)))
				if err == nil {
					return connection, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("no validated address for network %s", network)
			}
			return nil, lastErr
		}
	}
	client := &http.Client{Transport: transport, Timeout: options.Timeout}
	if !options.Redirects {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client, nil
}

func RouteRequest(ctx context.Context, method, rawURL string) (*http.Request, error) {
	return http.NewRequestWithContext(ctx, method, rawURL, nil)
}

var _ http.RoundTripper = (*routeRoundTripper)(nil)
