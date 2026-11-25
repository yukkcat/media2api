package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/egress"
)

const (
	defaultWebhookUserAgent   = "media2api/webhook"
	defaultWebhookMaxResponse = int64(1 << 20)
)

// HTTPSender validates a target immediately before every attempt. Direct
// routes pin validated addresses; selected proxies resolve the original
// hostname remotely. Redirects are disabled and the exact payload bytes sent
// are signed.
type HTTPSender struct {
	policy          TargetPolicy
	httpTimeout     time.Duration
	maxResponseSize int64
	userAgent       string
	clock           clock.Clock
	egress          *egress.Factory
}

type HTTPSenderConfig struct {
	HTTPTimeout      time.Duration
	MaxResponseBytes int64
	RequireHTTPS     bool
	Resolver         IPResolver
	UserAgent        string
	Clock            clock.Clock
	Egress           *egress.Factory
}

type IPResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

func NewHTTPSender(config HTTPSenderConfig) (*HTTPSender, error) {
	if config.HTTPTimeout < time.Millisecond {
		return nil, fmt.Errorf("webhook HTTP timeout must be at least one millisecond")
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = defaultWebhookMaxResponse
	}
	if config.MaxResponseBytes < 1 || config.MaxResponseBytes > 64<<20 {
		return nil, fmt.Errorf("webhook maximum response bytes must be between 1 and 67108864")
	}
	if config.UserAgent == "" {
		config.UserAgent = defaultWebhookUserAgent
	}
	if strings.TrimSpace(config.UserAgent) != config.UserAgent || strings.ContainsAny(config.UserAgent, "\r\n") {
		return nil, fmt.Errorf("webhook User-Agent is invalid")
	}
	if config.Resolver == nil {
		config.Resolver = net.DefaultResolver
	}
	if config.Egress == nil {
		config.Egress = egress.NewFactory(egress.Selector{})
	}
	sourceClock := config.Clock
	if sourceClock == nil {
		sourceClock = clock.System{}
	}
	return &HTTPSender{
		policy: TargetPolicy{
			Resolver:     config.Resolver,
			RequireHTTPS: config.RequireHTTPS,
		},
		httpTimeout:     config.HTTPTimeout,
		maxResponseSize: config.MaxResponseBytes,
		userAgent:       config.UserAgent,
		clock:           sourceClock,
		egress:          config.Egress,
	}, nil
}

func (sender *HTTPSender) Send(ctx context.Context, delivery Delivery, secret []byte) (SendResult, error) {
	if sender == nil {
		return SendResult{}, fmt.Errorf("webhook sender is not configured")
	}
	if ctx == nil {
		return SendResult{}, fmt.Errorf("webhook send context is required")
	}
	if err := delivery.Validate(); err != nil {
		return SendResult{}, fmt.Errorf("validate webhook delivery: %w", err)
	}
	if len(secret) == 0 {
		return SendResult{}, ErrSecretUnavailable
	}
	target, err := sender.policy.parse(delivery.TargetURL)
	if err != nil {
		return SendResult{}, err
	}
	requestForRoute, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
	if err != nil {
		return SendResult{}, fmt.Errorf("build webhook route request: %w", err)
	}
	var route egress.Route
	if sender.egress != nil {
		route, err = sender.egress.Select(requestForRoute)
		if err != nil {
			return SendResult{}, fmt.Errorf("select webhook outbound route: %w", err)
		}
	}
	payload := append([]byte(nil), delivery.Payload...)
	timestamp := strconv.FormatInt(sender.clock.Now().UTC().Unix(), 10)
	signature := SignPayload(secret, timestamp, payload)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(string(payload)))
	if err != nil {
		return SendResult{}, fmt.Errorf("build webhook request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", sender.userAgent)
	request.Header.Set("X-Media2API-Event-Id", delivery.ID)
	request.Header.Set("X-Media2API-Timestamp", timestamp)
	request.Header.Set("X-Media2API-Signature", signature)

	options := egress.ClientOptions{Timeout: sender.httpTimeout, Transport: egress.TransportOptions{DisableKeepAlives: true, MaxIdleConns: 1, MaxIdleConnsPerHost: 1, TLSHandshakeTimeout: sender.httpTimeout, ResponseHeaderTimeout: sender.httpTimeout}, Redirects: false}
	var client *http.Client
	if route.ProxyURL != nil {
		if err := sender.policy.validateProxyTarget(target); err != nil {
			return SendResult{}, err
		}
		client = sender.egress.ClientForRoute(route, options)
	} else {
		_, addresses, resolveErr := sender.policy.resolve(ctx, target.String())
		if resolveErr != nil {
			return SendResult{}, resolveErr
		}
		pinned, pinErr := convertAddresses(addresses)
		if pinErr != nil {
			return SendResult{}, pinErr
		}
		client, err = sender.egress.PinnedClient(route, options, target.Hostname(), webhookTargetPort(target), pinned)
		if err != nil {
			return SendResult{}, fmt.Errorf("select webhook outbound route: %w", err)
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return SendResult{}, fmt.Errorf("send webhook request: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, sender.maxResponseSize+1))
	if readErr != nil {
		return SendResult{HTTPStatus: response.StatusCode}, fmt.Errorf("read webhook response: %w", readErr)
	}
	tooLarge := int64(len(body)) > sender.maxResponseSize
	if tooLarge {
		body = body[:sender.maxResponseSize]
	}
	return SendResult{
		HTTPStatus:       response.StatusCode,
		ResponseBody:     sanitizeResponseBody(body),
		ResponseTooLarge: tooLarge,
	}, nil
}

// ValidateTarget applies the same route-aware target checks as Send without
// issuing a request. Direct routes resolve and validate addresses locally.
func (sender *HTTPSender) ValidateTarget(ctx context.Context, rawTarget string) error {
	if sender == nil {
		return fmt.Errorf("webhook sender is not configured")
	}
	target, err := sender.policy.parse(rawTarget)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
	if err != nil {
		return rejectTarget("target URL is malformed")
	}
	route, err := sender.egress.Select(request)
	if err != nil {
		return fmt.Errorf("select webhook outbound route: %w", err)
	}
	if route.ProxyURL != nil {
		return sender.policy.validateProxyTarget(target)
	}
	_, _, err = sender.policy.resolve(ctx, target.String())
	return err
}

// SignPayload returns the wire value for X-Media2API-Signature. The signed
// message is timestamp + "." + raw JSON payload, allowing receivers to reject
// stale timestamps before comparing the HMAC.
func SignPayload(secret []byte, timestamp string, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func VerifySignature(secret []byte, timestamp string, payload []byte, received string) bool {
	expected := SignPayload(secret, timestamp, payload)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(received)))
}

// TargetPolicy validates callback targets. Direct routes pin approved IPs;
// proxy routes pass the hostname to the selected trusted egress proxy.
type TargetPolicy struct {
	Resolver     IPResolver
	RequireHTTPS bool
}

func (policy TargetPolicy) resolve(ctx context.Context, rawTarget string) (*url.URL, []net.IP, error) {
	if ctx == nil {
		return nil, nil, fmt.Errorf("webhook target context is required")
	}
	if rawTarget == "" || len(rawTarget) > maxTargetURLBytes || strings.TrimSpace(rawTarget) != rawTarget || strings.ContainsAny(rawTarget, "\x00\r\n#") {
		return nil, nil, rejectTarget("target URL is malformed")
	}
	target, err := policy.parse(rawTarget)
	if err != nil {
		return nil, nil, err
	}
	hostname := target.Hostname()
	if target.Port() != "" {
		port, portErr := strconv.Atoi(target.Port())
		if portErr != nil || port < 1 || port > 65535 {
			return nil, nil, rejectTarget("target port is invalid")
		}
	}
	var addresses []net.IP
	if literal := net.ParseIP(hostname); literal != nil {
		addresses = []net.IP{literal}
	} else {
		resolver := policy.Resolver
		if resolver == nil {
			return nil, nil, rejectTarget("target resolver is required")
		}
		resolved, lookupErr := resolver.LookupIPAddr(ctx, hostname)
		if lookupErr != nil {
			// DNS outages are transient and are intentionally not wrapped as a
			// permanent target rejection; the module will retry the delivery.
			return nil, nil, fmt.Errorf("resolve webhook target: %w", lookupErr)
		}
		for _, address := range resolved {
			if address.IP != nil {
				addresses = append(addresses, append(net.IP(nil), address.IP...))
			}
		}
	}
	if len(addresses) == 0 {
		return nil, nil, rejectTarget("target hostname has no usable addresses")
	}
	for _, address := range addresses {
		if blockedAddress(address) {
			return nil, nil, rejectTarget("target resolves to a loopback, private, link-local, metadata, or reserved address")
		}
	}
	return target, addresses, nil
}

func (policy TargetPolicy) parse(rawTarget string) (*url.URL, error) {
	if rawTarget == "" || len(rawTarget) > maxTargetURLBytes || strings.TrimSpace(rawTarget) != rawTarget || strings.ContainsAny(rawTarget, "\x00\r\n#") {
		return nil, rejectTarget("target URL is malformed")
	}
	target, err := url.ParseRequestURI(rawTarget)
	if err != nil || target == nil || !target.IsAbs() {
		return nil, rejectTarget("target URL is malformed")
	}
	scheme := strings.ToLower(target.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, rejectTarget("target URL scheme is not HTTP or HTTPS")
	}
	if policy.RequireHTTPS && scheme != "https" {
		return nil, rejectTarget("target URL must use HTTPS")
	}
	if target.Host == "" || target.User != nil || target.Fragment != "" || target.Opaque != "" {
		return nil, rejectTarget("target URL contains a forbidden host, credential, fragment, or opaque component")
	}
	hostname := target.Hostname()
	if hostname == "" || strings.ContainsAny(hostname, "\x00% \t") {
		return nil, rejectTarget("target hostname is invalid")
	}
	normalizedHost := strings.ToLower(strings.TrimSuffix(hostname, "."))
	if normalizedHost == "localhost" || strings.HasSuffix(normalizedHost, ".localhost") || strings.HasSuffix(normalizedHost, ".local") || strings.HasSuffix(normalizedHost, ".internal") {
		return nil, rejectTarget("target hostname is local or internal")
	}
	if target.Port() != "" {
		port, portErr := strconv.Atoi(target.Port())
		if portErr != nil || port < 1 || port > 65535 {
			return nil, rejectTarget("target port is invalid")
		}
	}
	return target, nil
}

func (policy TargetPolicy) validateProxyTarget(target *url.URL) error {
	if target == nil {
		return rejectTarget("target URL is malformed")
	}
	if literal := net.ParseIP(target.Hostname()); literal != nil && blockedAddress(literal) {
		return rejectTarget("target is a loopback, private, link-local, metadata, or reserved address")
	}
	return nil
}

func webhookTargetPort(target *url.URL) int {
	if target.Port() != "" {
		port, _ := strconv.Atoi(target.Port())
		return port
	}
	if strings.EqualFold(target.Scheme, "http") {
		return 80
	}
	return 443
}

func convertAddresses(addresses []net.IP) ([]netip.Addr, error) {
	converted := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		parsed, ok := netip.AddrFromSlice(address)
		if !ok {
			return nil, rejectTarget("target address is invalid")
		}
		converted = append(converted, parsed.Unmap())
	}
	return converted, nil
}
func blockedAddress(address net.IP) bool {
	if address == nil {
		return true
	}
	if mapped := address.To4(); mapped != nil {
		address = mapped
	}
	if address.IsUnspecified() || address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() {
		return true
	}
	// IsPrivate does not include shared CGNAT and documentation/benchmark
	// ranges. Block those too because they are not valid public webhook hosts
	// and are frequently used to reach internal services through a proxy.
	reserved := []*net.IPNet{
		mustCIDR("100.64.0.0/10"),
		mustCIDR("192.0.0.0/24"),
		mustCIDR("192.0.2.0/24"),
		mustCIDR("198.18.0.0/15"),
		mustCIDR("198.51.100.0/24"),
		mustCIDR("203.0.113.0/24"),
		mustCIDR("240.0.0.0/4"),
	}
	for _, network := range reserved {
		if network.Contains(address) {
			return true
		}
	}
	if address.To4() == nil {
		// IPv6 unique-local/link-local and special-use ranges. The explicit
		// methods above catch fc00::/7 and fe80::/10 on current Go versions;
		// the prefixes below cover transition/documentation networks as well.
		for _, cidr := range []string{
			"64:ff9b::/96",   // IPv4-embedded/NAT64 well-known prefix.
			"100::/64",       // discard-only prefix.
			"2001:0000::/32", // Teredo.
			"2001:0002::/48", // benchmarking.
			"2001:0010::/28", // ORCHID.
			"2001:0020::/28", // ORCHIDv2.
			"2001:db8::/32",  // documentation.
			"2002::/16",      // 6to4 transition addresses.
		} {
			if mustCIDR(cidr).Contains(address) {
				return true
			}
		}
		if !address.IsGlobalUnicast() {
			return true
		}
	}
	return false
}

func mustCIDR(value string) *net.IPNet {
	_, network, err := net.ParseCIDR(value)
	if err != nil {
		panic(err)
	}
	return network
}

func rejectTarget(message string) error {
	return fmt.Errorf("%w: %s", ErrTargetRejected, message)
}

func sanitizeResponseBody(body []byte) string {
	value := strings.TrimSpace(string(body))
	value = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 {
			return r
		}
		return ' '
	}, value)
	if len(value) > maxErrorMessageBytes {
		return value[:maxErrorMessageBytes]
	}
	return value
}

var _ Sender = (*HTTPSender)(nil)
