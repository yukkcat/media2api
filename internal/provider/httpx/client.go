// Package httpx contains the bounded HTTP exchange primitive used by provider
// adapters. It deliberately knows nothing about a provider payload. Its job
// is to preserve the evidence needed to classify a remote exchange safely.
package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/httpcapture"
	"github.com/yukkcat/media2api/internal/provider"
)

var (
	ErrRequestTooLarge  = errors.New("provider request exceeds the configured limit")
	ErrResponseTooLarge = errors.New("provider response exceeds the configured limit")
	ErrRedirect         = errors.New("provider endpoint redirected the request")
)

const (
	defaultTimeout          = 60 * time.Second
	defaultMaxRequestBytes  = 16 << 20
	defaultMaxResponseBytes = 128 << 20
	maxRetryAfter           = 24 * time.Hour
)

// Config controls one shared outbound HTTP client. A single Client should be
// reused by all adapters in a process so connection pooling remains bounded
// by the transport rather than by the number of Jobs.
type Config struct {
	Client             *http.Client
	Egress             *egress.Factory
	Timeout            time.Duration
	TimeoutResolver    func(context.Context) time.Duration
	MaxRequestBytes    int64
	MaxResponseBytes   int64
	UserAgent          string
	DisableCompression bool
}

// Client performs one outbound exchange. It never retries a request: a retry
// after request bytes were written could create a second paid provider call.
type Client struct {
	client           *http.Client
	timeout          time.Duration
	timeoutResolver  func(context.Context) time.Duration
	maxRequestBytes  int64
	maxResponseBytes int64
	userAgent        string
}

func New(config Config) (*Client, error) {
	if config.Timeout == 0 {
		config.Timeout = defaultTimeout
	}
	if config.MaxRequestBytes == 0 {
		config.MaxRequestBytes = defaultMaxRequestBytes
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = defaultMaxResponseBytes
	}
	if config.Timeout < time.Millisecond {
		return nil, fmt.Errorf("provider HTTP timeout must be at least one millisecond")
	}
	if config.MaxRequestBytes < 1 || config.MaxResponseBytes < 1 {
		return nil, fmt.Errorf("provider HTTP byte limits must be positive")
	}

	client := config.Client
	if client == nil {
		factory := config.Egress
		if factory == nil {
			factory = egress.NewFactory(egress.Selector{})
		}
		options := egress.TransportOptions{ForceAttemptHTTP2: true, DisableCompression: config.DisableCompression}
		client = factory.Client(egress.ClientOptions{Transport: options})
	} else {
		// Never mutate a caller-owned client. Adapters must not inherit a
		// redirect policy that could forward provider credentials elsewhere.
		clone := *client
		if clone.Transport == nil {
			factory := config.Egress
			if factory == nil {
				factory = egress.NewFactory(egress.Selector{})
			}
			clone.Transport = factory.Client(egress.ClientOptions{}).Transport
		}
		client = &clone
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	if config.DisableCompression {
		if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
			clone := transport.Clone()
			clone.DisableCompression = true
			client.Transport = clone
		}
	}
	return &Client{
		client:           client,
		timeout:          config.Timeout,
		timeoutResolver:  config.TimeoutResolver,
		maxRequestBytes:  config.MaxRequestBytes,
		maxResponseBytes: config.MaxResponseBytes,
		userAgent:        strings.TrimSpace(config.UserAgent),
	}, nil
}

// Request is an already encoded provider request. Body is consumed exactly
// once and is never replayed.
type Request struct {
	Method        string
	URL           string
	Header        http.Header
	Body          io.Reader
	ContentLength int64
	OnEvent       func(context.Context, provider.StreamEvent) error
}

func (request Request) Validate() error {
	if strings.TrimSpace(request.Method) == "" {
		return fmt.Errorf("provider HTTP method is required")
	}
	if request.Body == nil && request.ContentLength > 0 {
		return fmt.Errorf("provider HTTP content length has no body")
	}
	if request.ContentLength < -1 {
		return fmt.Errorf("provider HTTP content length is invalid")
	}
	parsed, err := url.Parse(strings.TrimSpace(request.URL))
	if err != nil {
		return fmt.Errorf("provider HTTP URL is invalid: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("provider HTTP URL scheme must be http or https")
	}
	if parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return fmt.Errorf("provider HTTP URL contains a forbidden component")
	}
	return nil
}

// Exchange is the complete evidence from one request. Transport errors are
// retained here so adapters can map them into a closed provider outcome.
type Exchange struct {
	redactions       []string
	ProcessingPolicy channelpolicy.Policy
	ResponseRules    provider.ResponseRules
	StatusCode       int
	Header           http.Header
	Body             []byte
	Stage            provider.ExchangeStage
	Err              error
	RequestID        string
	RetryAfter       time.Duration
	Redirected       bool
	BodyLimited      bool
}

// AcceptsStatus preserves the actual HTTP code and the plugin's default.
func (exchange Exchange) AcceptsStatus(pluginDefault bool) bool {
	if success, override := exchange.ResponseRules.Classify(exchange.StatusCode); override {
		return success
	}
	return pluginDefault
}

func (exchange Exchange) SuccessfulStatus() bool {
	return exchange.AcceptsStatus(exchange.StatusCode >= 200 && exchange.StatusCode < 300)
}

func (exchange Exchange) ResponseComplete() bool {
	return exchange.Err == nil && exchange.StatusCode > 0 && exchange.Stage == provider.ExchangeResponseCompleted
}

func (exchange Exchange) IsEventStream() bool {
	contentType, _, err := mime.ParseMediaType(exchange.Header.Get("Content-Type"))
	return err == nil && contentType == "text/event-stream"
}

// Do executes one bounded exchange. Configuration and request validation
// errors are returned directly. Network and body errors are returned in the
// Exchange so the provider adapter can preserve liability evidence.
func (client *Client) Do(parent context.Context, request Request) (exchange Exchange, err error) {
	defer func() {
		exchange.redactions = requestRedactions(request)
		if parent != nil {
			exchange.ResponseRules = provider.ResponseRulesFromContext(parent)
			exchange.ProcessingPolicy = channelpolicy.FromContext(parent)
		}
	}()
	if client == nil {
		return Exchange{}, fmt.Errorf("provider HTTP client is nil")
	}
	if parent == nil {
		return Exchange{}, fmt.Errorf("provider HTTP context is nil")
	}
	if err := request.Validate(); err != nil {
		return Exchange{}, err
	}
	if request.ContentLength > client.maxRequestBytes {
		return Exchange{Stage: provider.ExchangeBeforeRequestWrite, Err: ErrRequestTooLarge}, nil
	}
	capture, captureEnabled := provider.HTTPExchangeCaptureFromContext(parent)
	requestCapture := newRequestCapture(request, captureEnabled)

	timeout := client.timeout
	if client.timeoutResolver != nil {
		if resolved := client.timeoutResolver(parent); resolved >= time.Millisecond {
			timeout = resolved
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	stage := atomic.Int32{}
	stage.Store(stageIndex(provider.ExchangeBeforeRequestWrite))
	setStage := func(value provider.ExchangeStage) {
		stage.Store(stageIndex(value))
	}
	currentStage := func() provider.ExchangeStage {
		return stageFromIndex(stage.Load())
	}

	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			// Even a write error means the request may have reached the remote
			// side. The adapter must therefore treat it as ambiguous.
			setStage(provider.ExchangeRequestWriteStarted)
		},
		GotFirstResponseByte: func() {
			setStage(provider.ExchangeResponseStarted)
		},
	}
	ctx = httptrace.WithClientTrace(ctx, trace)

	body := request.Body
	if body == nil {
		body = http.NoBody
	}
	if request.ContentLength < 0 {
		body = &limitedReader{reader: body, remaining: client.maxRequestBytes + 1}
	}
	if requestCapture != nil {
		defer requestCapture.release()
		body = &capturingRequestReader{
			reader:        io.TeeReader(body, requestCapture),
			capture:       requestCapture,
			contentLength: request.ContentLength,
		}
	}
	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, request.URL, body)
	if err != nil {
		return Exchange{}, err
	}
	if request.ContentLength >= 0 {
		httpRequest.ContentLength = request.ContentLength
	}
	httpRequest.Header = cloneHeader(request.Header)
	if client.userAgent != "" && httpRequest.Header.Get("User-Agent") == "" {
		httpRequest.Header.Set("User-Agent", client.userAgent)
	}
	request.Header = httpRequest.Header.Clone()

	response, doErr := client.client.Do(httpRequest)
	if doErr != nil {
		if errors.Is(doErr, ErrRedirect) {
			exchange = Exchange{
				Stage:      currentStage(),
				Err:        ErrRedirect,
				Redirected: true,
			}
			if response != nil {
				exchange.StatusCode = response.StatusCode
				exchange.Header = cloneHeader(response.Header)
				exchange.RequestID = responseRequestID(response.Header)
				exchange.RetryAfter = ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())
			}
			client.recordProviderExchange(parent, capture, request, requestCapture, exchange)
			return exchange, nil
		}
		exchange = Exchange{Stage: currentStage(), Err: sanitizeTransportError(doErr)}
		client.recordProviderExchange(parent, capture, request, requestCapture, exchange)
		return exchange, nil
	}
	defer func() { _ = response.Body.Close() }()
	setStage(provider.ExchangeResponseStarted)
	reader := io.LimitReader(response.Body, client.maxResponseBytes+1)
	var responseBody []byte
	var readErr error
	if request.OnEvent != nil && response.StatusCode >= 200 && response.StatusCode < 300 && (Exchange{Header: response.Header}).IsEventStream() {
		responseBody, readErr = readStream(ctx, reader, client.maxResponseBytes, request.OnEvent)
	} else {
		responseBody, readErr = io.ReadAll(reader)
	}
	if readErr != nil {
		exchange = Exchange{
			StatusCode:  response.StatusCode,
			Header:      cloneHeader(response.Header),
			Stage:       currentStage(),
			Err:         sanitizeTransportError(readErr),
			BodyLimited: errors.Is(readErr, ErrResponseTooLarge),
			RequestID:   responseRequestID(response.Header),
			RetryAfter:  ParseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
		}
		client.recordProviderExchange(parent, capture, request, requestCapture, exchange)
		return exchange, nil
	}
	if int64(len(responseBody)) > client.maxResponseBytes {
		exchange = Exchange{
			StatusCode:  response.StatusCode,
			Header:      cloneHeader(response.Header),
			Body:        nil,
			Stage:       currentStage(),
			Err:         ErrResponseTooLarge,
			RequestID:   responseRequestID(response.Header),
			RetryAfter:  ParseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			BodyLimited: true,
		}
		client.recordProviderExchange(parent, capture, request, requestCapture, exchange)
		return exchange, nil
	}
	setStage(provider.ExchangeResponseCompleted)
	redirected := response.StatusCode >= 300 && response.StatusCode < 400 && response.Header.Get("Location") != ""
	exchange = Exchange{
		StatusCode:    response.StatusCode,
		ResponseRules: provider.ResponseRulesFromContext(parent),
		Header:        cloneHeader(response.Header),
		Body:          responseBody,
		Stage:         currentStage(),
		RequestID:     responseRequestID(response.Header),
		RetryAfter:    ParseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
		Redirected:    redirected,
	}
	if redirected {
		exchange.Err = ErrRedirect
	}
	client.recordProviderExchange(parent, capture, request, requestCapture, exchange)
	return exchange, nil
}

type capturingRequestReader struct {
	reader        io.Reader
	capture       *requestCapture
	contentLength int64
}

func (r *capturingRequestReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err == io.EOF && r.capture != nil {
		r.capture.seal(true, r.contentLength)
	}
	return n, err
}

type requestCapture struct {
	mu          sync.Mutex
	contentType string
	json        bool
	body        []byte
	readBytes   int64
	tooLarge    bool
	reserved    int64
	sealed      bool
	sealedBody  string
	sealedState string
}

func newRequestCapture(request Request, enabled bool) *requestCapture {
	if !enabled || request.Body == nil {
		return nil
	}
	contentType := request.Header.Get("Content-Type")
	jsonRequest := httpcapture.IsJSONContentType(contentType)
	capture := &requestCapture{contentType: contentType, json: jsonRequest}
	if jsonRequest {
		capture.body = make([]byte, 0, min(httpcapture.MaxBodyBytes, 4096))
	}
	return capture
}

func (capture *requestCapture) Write(value []byte) (int, error) {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	capture.readBytes += int64(len(value))
	if !capture.json || capture.sealed || capture.tooLarge {
		return len(value), nil
	}
	remaining := httpcapture.MaxRequestBytes - int64(len(capture.body))
	if int64(len(value)) > remaining {
		capture.tooLarge = true
		return len(value), nil
	}
	if !httpcapture.Reserve(int64(len(value))) {
		capture.tooLarge = true
		return len(value), nil
	}
	capture.reserved += int64(len(value))
	capture.body = append(capture.body, value...)
	return len(value), nil
}

func (capture *requestCapture) release() {
	if capture == nil {
		return
	}
	capture.mu.Lock()
	reserved := capture.reserved
	capture.reserved = 0
	capture.body = nil
	capture.mu.Unlock()
	httpcapture.Release(reserved)
}

func (capture *requestCapture) seal(hasBody bool, contentLength int64) (string, string) {
	capture.mu.Lock()
	if capture.sealed {
		body, state := capture.sealedBody, capture.sealedState
		capture.mu.Unlock()
		return body, state
	}
	requestBody, requestState := httpcapture.JSONBodyWithLimit(capture.body, capture.tooLarge, capture.contentType, httpcapture.MaxRequestBytes)
	if !hasBody {
		requestState = "empty"
	} else if capture.json && contentLength >= 0 && capture.readBytes < contentLength && !capture.tooLarge {
		requestBody, requestState = "", "interrupted"
	}
	reserved := capture.reserved
	capture.reserved = 0
	capture.body = nil
	capture.sealed = true
	capture.sealedBody = requestBody
	capture.sealedState = requestState
	capture.mu.Unlock()
	httpcapture.Release(reserved)
	return requestBody, requestState
}

func (client *Client) recordProviderExchange(parent context.Context, capture provider.HTTPExchangeCapture, request Request, body *requestCapture, exchange Exchange) {
	if capture.Recorder == nil {
		return
	}
	if body == nil {
		body = &requestCapture{contentType: request.Header.Get("Content-Type")}
	}
	requestBody, requestState := body.seal(request.Body != nil, request.ContentLength)
	responseType := exchange.Header.Get("Content-Type")
	responseBody, responseState := httpcapture.ResponseJSONBody(exchange.Body, exchange.BodyLimited || errors.Is(exchange.Err, ErrResponseTooLarge), responseType)
	if exchange.StatusCode == 0 {
		responseState = "interrupted"
		responseBody = ""
	} else if exchange.Err != nil && exchange.Stage != provider.ExchangeResponseCompleted && !errors.Is(exchange.Err, ErrResponseTooLarge) {
		responseState = "interrupted"
		responseBody = ""
	}
	var status *int
	if exchange.StatusCode > 0 {
		value := exchange.StatusCode
		status = &value
	}
	createdAt := time.Now().UTC()
	item := provider.ProviderHTTPExchange{
		TenantID: capture.TenantID, JobID: capture.JobID, AttemptID: capture.AttemptID,
		RequestID: "req_" + ulid.Make().String(), Operation: capture.Operation,
		Method: request.Method, Path: provider.SafeProviderPath(request.URL),
		RequestContentType: body.contentType, RequestHeaders: httpcapture.SafeHeaders(request.Header, "Content-Type", "Accept", "User-Agent"),
		RequestBody: requestBody, RequestBodyState: requestState,
		ResponseStatus: status, ResponseContentType: responseType, ResponseHeaders: httpcapture.SafeHeaders(exchange.Header, "Content-Type", "X-Request-ID", "Retry-After"),
		ResponseBody: responseBody, ResponseBodyState: responseState, CreatedAt: createdAt,
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	if err := capture.Recorder.RecordProviderHTTPExchange(ctx, item); err != nil {
		slog.Warn("Provider HTTP exchange could not be recorded", "request_id", item.RequestID, "job_id", "job_"+item.JobID, "error", err)
	}
}

func (reader *limitedReader) Read(buffer []byte) (int, error) {
	if reader.remaining == 0 {
		return 0, ErrRequestTooLarge
	}
	if int64(len(buffer)) > reader.remaining {
		buffer = buffer[:int(reader.remaining)]
	}
	count, err := reader.reader.Read(buffer)
	reader.remaining -= int64(count)
	if reader.remaining == 0 && err == nil {
		return count, ErrRequestTooLarge
	}
	return count, err
}

type limitedReader struct {
	reader    io.Reader
	remaining int64
}

func cloneHeader(source http.Header) http.Header {
	if source == nil {
		return make(http.Header)
	}
	return source.Clone()
}

func responseRequestID(header http.Header) string {
	for _, name := range []string{"X-Request-ID", "Request-ID", "X-Goog-Request-ID"} {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func sanitizeTransportError(err error) error {
	if err == nil {
		return nil
	}
	// Keep the underlying sentinel for context cancellation and size checks,
	// but avoid carrying request URLs (which may contain signed query values).
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, ErrRequestTooLarge) {
		return ErrRequestTooLarge
	}
	if errors.Is(err, ErrResponseTooLarge) {
		return ErrResponseTooLarge
	}
	return errors.New("provider HTTP transport exchange failed")
}

// ParseRetryAfter accepts both the HTTP delta-seconds form and an HTTP date.
// Invalid or unreasonable values are ignored rather than allowing a provider
// to pin a Worker indefinitely.
func ParseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return 0
		}
		duration := time.Duration(seconds) * time.Second
		if duration > maxRetryAfter {
			return maxRetryAfter
		}
		return duration
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	if when.Before(now) {
		return 0
	}
	duration := when.Sub(now)
	if duration > maxRetryAfter {
		return maxRetryAfter
	}
	return duration
}

// JoinURL appends an endpoint path to a configured channel base URL while
// preserving a reverse-proxy path prefix.
func JoinURL(base, endpoint string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("provider base URL is invalid: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", fmt.Errorf("provider base URL must be an http(s) URL without credentials or fragment")
	}
	endpoint = "/" + strings.TrimLeft(strings.TrimSpace(endpoint), "/")
	basePath := strings.TrimRight(parsed.Path, "/")
	parsed.Path = basePath + endpoint
	parsed.RawPath = ""
	return parsed.String(), nil
}

func stageIndex(stage provider.ExchangeStage) int32 {
	switch stage {
	case provider.ExchangeRequestWriteStarted:
		return 1
	case provider.ExchangeResponseStarted:
		return 2
	case provider.ExchangeResponseCompleted:
		return 3
	default:
		return 0
	}
}

func stageFromIndex(index int32) provider.ExchangeStage {
	switch index {
	case 1:
		return provider.ExchangeRequestWriteStarted
	case 2:
		return provider.ExchangeResponseStarted
	case 3:
		return provider.ExchangeResponseCompleted
	default:
		return provider.ExchangeBeforeRequestWrite
	}
}
