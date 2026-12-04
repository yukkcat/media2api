package clienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/httpcapture"
)

type HTTPExchange struct {
	TenantID, JobID, RequestID string
	Method, Path               string
	RequestContentType         string
	RequestHeaders             map[string]string
	RequestBody                string
	RequestBodyState           string
	Status                     int
	ContentType                string
	Headers                    map[string]string
	Body                       string
	BodyState                  string
	CreatedAt                  time.Time
}

type HTTPExchangeRecorder func(context.Context, HTTPExchange) error

type exchangeContextKey struct{}

type exchangeContext struct {
	mu                 sync.RWMutex
	tenantID           string
	jobID              string
	requestContentType string
	requestCapture     *exchangeRequestBody
}

func sealExchangeRequest(ctx context.Context) {
	state, _ := ctx.Value(exchangeContextKey{}).(*exchangeContext)
	if state == nil {
		return
	}
	state.mu.RLock()
	capture := state.requestCapture
	contentType := state.requestContentType
	state.mu.RUnlock()
	if capture != nil {
		capture.seal(contentType)
	}
}

func setExchangeTenant(ctx context.Context, tenantID string) {
	state, _ := ctx.Value(exchangeContextKey{}).(*exchangeContext)
	if state == nil {
		return
	}
	state.mu.Lock()
	state.tenantID = tenantID
	state.mu.Unlock()
}

// BindExchangeJob associates the current HTTP exchange with an accepted Job even
// when a later terminal error response omits the X-Media2API-Job-ID wire header.
func BindExchangeJob(ctx context.Context, jobID string) {
	state, _ := ctx.Value(exchangeContextKey{}).(*exchangeContext)
	if state == nil {
		return
	}
	normalized := storedJobID(jobID)
	if normalized == "" && len(jobID) == 26 {
		if parsed, err := ulid.ParseStrict(jobID); err == nil && parsed.String() == jobID {
			normalized = jobID
		}
	}
	if normalized == "" {
		return
	}
	state.mu.Lock()
	state.jobID = normalized
	state.mu.Unlock()
}

func (state *exchangeContext) tenant() string {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.tenantID
}

func (state *exchangeContext) job() string {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.jobID
}

// CaptureHTTPExchanges stores bounded, redacted request/response evidence for
// authenticated, job-bound exchanges. Request bytes are captured while the
// protocol adapter reads them, so the original body is still delivered once.
func CaptureHTTPExchanges(next http.Handler, record HTTPExchangeRecorder, logger *slog.Logger) http.Handler {
	if next == nil || record == nil {
		return next
	}
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestContentType := boundedText(request.Header.Get("Content-Type"), 128)
		state := &exchangeContext{requestContentType: requestContentType}
		request = request.WithContext(context.WithValue(request.Context(), exchangeContextKey{}, state))
		hasRequestBody := request.ContentLength != 0 || len(request.TransferEncoding) > 0
		requestCapture := newExchangeRequestBody(request.Body, state, request.ContentLength, hasRequestBody)
		state.requestCapture = requestCapture
		request.Body = requestCapture
		started := time.Now().UTC()
		capture := &exchangeResponseWriter{ResponseWriter: writer, request: request, state: state}
		defer func() {
			capture.release()
			requestCapture.release()
		}()
		next.ServeHTTP(capture, request)
		tenantID := state.tenant()
		jobID := state.job()
		if jobID == "" {
			jobID = exchangeJobID(request, capture.Header().Get("X-Media2API-Job-ID"), capture.body.Bytes())
		}
		if tenantID == "" || jobID == "" {
			return
		}
		requestBody, requestBodyState := requestCapture.body(requestContentType)
		contentType := boundedText(capture.Header().Get("Content-Type"), 128)
		status := capture.status()
		body, bodyState := "", "interrupted"
		if !capture.wroteHead && request.Context().Err() != nil {
			status = 499
		} else if !capture.writeFailed {
			body, bodyState = httpcapture.JSONBodyWithLimit(capture.body.Bytes(), capture.tooLarge, contentType, httpcapture.MaxResponseBytes)
		}
		exchange := HTTPExchange{
			TenantID: tenantID, JobID: jobID, RequestID: "req_" + ulid.Make().String(),
			Method: boundedText(strings.ToUpper(request.Method), 16), Path: boundedText(request.URL.EscapedPath(), 2048),
			RequestContentType: requestContentType, RequestHeaders: safeRequestHeaders(request.Header),
			RequestBody: requestBody, RequestBodyState: requestBodyState,
			Status: status, ContentType: contentType, Headers: safeExchangeHeaders(capture.Header()),
			Body: body, BodyState: bodyState, CreatedAt: started,
		}
		recordContext, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 2*time.Second)
		defer cancel()
		if err := record(recordContext, exchange); err != nil {
			logger.Warn("Client HTTP exchange could not be recorded", "request_id", exchange.RequestID, "job_id", "job_"+exchange.JobID, "error", err)
		}
	})
}

type exchangeRequestBody struct {
	mu            sync.Mutex
	source        io.ReadCloser
	state         *exchangeContext
	hasBody       bool
	buffer        bytes.Buffer
	capturedBytes int64
	tooLarge      bool
	readStarted   bool
	readComplete  bool
	readBytes     int64
	readErr       error
	expectedBytes int64
	sealed        bool
	sealedBody    string
	sealedState   string
}

func newExchangeRequestBody(source io.ReadCloser, state *exchangeContext, expectedBytes int64, hasBody bool) *exchangeRequestBody {
	if source == nil {
		source = http.NoBody
	}
	return &exchangeRequestBody{source: source, state: state, expectedBytes: expectedBytes, hasBody: hasBody}
}

func (body *exchangeRequestBody) Read(p []byte) (int, error) {
	read, err := body.source.Read(p)
	tenant := body.state.tenant()
	body.mu.Lock()
	body.readStarted = true
	body.readBytes += int64(read)
	if err == io.EOF {
		body.readComplete = body.expectedBytes < 0 || body.readBytes == body.expectedBytes
		if !body.readComplete {
			body.readErr = io.ErrUnexpectedEOF
		}
	} else if body.expectedBytes >= 0 && body.readBytes == body.expectedBytes {
		body.readComplete = true
	}
	if read > 0 && !body.sealed && !body.tooLarge && tenant != "" {
		if body.capturedBytes+int64(read) > httpcapture.MaxRequestBytes || !httpcapture.Reserve(int64(read)) {
			body.tooLarge = true
		} else {
			body.capturedBytes += int64(read)
			_, _ = body.buffer.Write(p[:read])
		}
	}
	if err != nil && err != io.EOF {
		body.readErr = err
	}
	body.mu.Unlock()
	return read, err
}

func (body *exchangeRequestBody) Close() error { return body.source.Close() }

func (body *exchangeRequestBody) release() {
	body.mu.Lock()
	captured := body.capturedBytes
	body.capturedBytes = 0
	body.buffer = bytes.Buffer{}
	body.mu.Unlock()
	if captured > 0 {
		httpcapture.Release(captured)
	}
}

func (body *exchangeRequestBody) seal(contentType string) {
	body.mu.Lock()
	if body.sealed {
		body.mu.Unlock()
		return
	}
	var outBody, outState string
	switch {
	case body.readErr != nil:
		outBody, outState = "", "interrupted"
	case !body.readStarted:
		if body.hasBody {
			outBody, outState = "", "not_recorded"
		} else {
			outBody, outState = "", "empty"
		}
	case !body.readComplete && (body.expectedBytes < 0 || body.readBytes != body.expectedBytes):
		outBody, outState = "", "interrupted"
	default:
		outBody, outState = httpcapture.JSONBodyWithLimit(body.buffer.Bytes(), body.tooLarge, contentType, httpcapture.MaxRequestBytes)
	}
	captured := body.capturedBytes
	body.capturedBytes = 0
	body.buffer = bytes.Buffer{}
	body.sealed = true
	body.sealedBody = outBody
	body.sealedState = outState
	body.mu.Unlock()
	if captured > 0 {
		httpcapture.Release(captured)
	}
}

func (body *exchangeRequestBody) body(contentType string) (string, string) {
	body.seal(contentType)
	body.mu.Lock()
	defer body.mu.Unlock()
	return body.sealedBody, body.sealedState
}

type exchangeResponseWriter struct {
	http.ResponseWriter
	request       *http.Request
	state         *exchangeContext
	body          bytes.Buffer
	capturedBytes int64
	statusCode    int
	tooLarge      bool
	writeFailed   bool
	wroteHead     bool
}

func (writer *exchangeResponseWriter) WriteHeader(status int) {
	if writer.wroteHead {
		return
	}
	writer.wroteHead = true
	writer.statusCode = status
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *exchangeResponseWriter) Write(body []byte) (int, error) {
	if !writer.wroteHead {
		writer.WriteHeader(http.StatusOK)
	}
	written, err := writer.ResponseWriter.Write(body)
	if err != nil || written != len(body) {
		writer.writeFailed = true
		if err == nil {
			err = io.ErrShortWrite
		}
	}
	if !writer.writeFailed && written > 0 && !writer.tooLarge && writer.captureEligible() && httpcapture.IsJSONContentType(writer.Header().Get("Content-Type")) {
		if writer.capturedBytes+int64(written) > httpcapture.MaxResponseBytes || !httpcapture.Reserve(int64(written)) {
			writer.tooLarge = true
		} else {
			writer.capturedBytes += int64(written)
			_, _ = writer.body.Write(body[:written])
		}
	}
	return written, err
}

func (writer *exchangeResponseWriter) captureEligible() bool {
	if writer.state.tenant() == "" || writer.request == nil || writer.request.URL == nil {
		return false
	}
	if writer.state.job() != "" || storedJobID(writer.Header().Get("X-Media2API-Job-ID")) != "" {
		return true
	}
	for _, segment := range strings.Split(writer.request.URL.Path, "/") {
		if storedJobID(segment) != "" {
			return true
		}
	}
	return writer.request.Method == http.MethodPost && writer.request.URL.Path == "/v1/jobs"
}

func (writer *exchangeResponseWriter) release() {
	if writer.capturedBytes > 0 {
		httpcapture.Release(writer.capturedBytes)
	}
}

func (writer *exchangeResponseWriter) Flush() {
	_ = writer.FlushError()
}

func (writer *exchangeResponseWriter) FlushError() error {
	if !writer.wroteHead {
		writer.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *exchangeResponseWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func (writer *exchangeResponseWriter) status() int {
	if writer.statusCode == 0 {
		return http.StatusOK
	}
	return writer.statusCode
}

func storedJobID(value string) string {
	raw, ok := strings.CutPrefix(value, "job_")
	if !ok || len(raw) != 26 {
		return ""
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil || parsed.String() != raw {
		return ""
	}
	return raw
}

func exchangeJobID(request *http.Request, responseHeader string, responseBody []byte) string {
	if id := storedJobID(responseHeader); id != "" {
		return id
	}
	if request != nil && request.URL != nil {
		for _, segment := range strings.Split(request.URL.Path, "/") {
			if id := storedJobID(segment); id != "" {
				return id
			}
		}
	}
	var response struct {
		ID    string `json:"id"`
		JobID string `json:"job_id"`
		Job   *struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if json.Unmarshal(responseBody, &response) != nil {
		return ""
	}
	for _, candidate := range []string{response.ID, response.JobID} {
		if id := storedJobID(candidate); id != "" {
			return id
		}
	}
	if response.Job != nil {
		return storedJobID(response.Job.ID)
	}
	return ""
}

func safeExchangeHeaders(headers http.Header) map[string]string {
	return httpcapture.SafeHeaders(headers, "Content-Type", "X-Request-Id", "X-Media2API-Job-ID", "Retry-After")
}

func safeRequestHeaders(headers http.Header) map[string]string {
	const maxHeaders = 64
	result := make(map[string]string, min(len(headers), maxHeaders))
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, http.CanonicalHeaderKey(name))
	}
	sort.Strings(names)
	for _, name := range names {
		if _, exists := result[name]; exists {
			continue
		}
		if len(result) == maxHeaders {
			break
		}
		value := httpcapture.SafeHeaderValue(strings.Join(headers.Values(name), ", "))
		if sensitiveRequestHeader(name) {
			value = "[redacted]"
		}
		if value != "" {
			result[name] = value
		}
	}
	return result
}

func sensitiveRequestHeader(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "idempotency-key", "x-media2api-client-key-id":
		return false
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key", "x-goog-api-key", "x-key":
		return true
	}
	for _, marker := range []string{"authorization", "api-key", "apikey", "key", "access-token", "auth-token", "refresh-token", "client-secret", "secret", "password", "credential", "signature", "cookie", "token"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func boundedText(value string, limit int) string {
	if len(value) > limit {
		return value[:limit]
	}
	return value
}
