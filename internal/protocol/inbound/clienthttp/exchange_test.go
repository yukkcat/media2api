package clienthttp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/yukkcat/media2api/internal/httpcapture"
)

func TestCaptureHTTPExchangesStoresRedactedJSONWithoutChangingResponse(t *testing.T) {
	image := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("image", 80)))
	wire := `{"data":[{"b64_json":"` + image + `","url":"https://user:password@cdn.example.test/image.png?sig=secret"}],"api_key":"hidden","auth_token":"also hidden","inline":"Bearer abc.def.ghi","data_uri":"data:image/png;base64,` + image + `"}`
	var stored HTTPExchange
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		if _, err := io.ReadAll(request.Body); err != nil {
			t.Errorf("read request body: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_01J6FH8K9M7N2Q4R6S8T0V1W3X")
		writer.Header().Set("X-Request-Id", "req-http-1")
		writer.Header().Set("Set-Cookie", "must-not-be-captured")
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(wire))
	}), func(_ context.Context, exchange HTTPExchange) error {
		stored = exchange
		return nil
	}, nil)
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations?api_key=not-stored", strings.NewReader(`{"model":"image-v1","prompt":"hello","api_key":"hidden"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer client-secret")
	request.Header.Set("X-Request-ID", "caller-request-id")
	request.Header.Set("X-Trace-Source", "media2api-test")
	request.Header.Set("X-Custom-Secret", "hidden-header-secret")
	request.Header.Set("X-Private-Key", "hidden-private-key")
	request.Header.Set("Referer", "https://console.example.test/log?access_token=hidden-query")
	response := httptest.NewRecorder()
	middleware.RequestID(handler).ServeHTTP(response, request)

	if response.Code != http.StatusCreated || response.Body.String() != wire {
		t.Fatalf("response changed: status=%d body=%q", response.Code, response.Body.String())
	}
	if stored.TenantID != "tenant-raw" || stored.JobID != "01J6FH8K9M7N2Q4R6S8T0V1W3X" || stored.Method != http.MethodPost || stored.Path != "/v1/images/generations" {
		t.Fatalf("stored identity/path = %#v", stored)
	}
	if stored.RequestBodyState != "complete" || stored.RequestBody == "" || stored.RequestContentType != "application/json" || stored.RequestHeaders["Content-Type"] != "application/json" || stored.RequestHeaders["Authorization"] != "[redacted]" || stored.RequestHeaders["X-Request-Id"] != "caller-request-id" || stored.RequestHeaders["X-Trace-Source"] != "media2api-test" || stored.RequestHeaders["X-Custom-Secret"] != "[redacted]" || stored.RequestHeaders["X-Private-Key"] != "[redacted]" || strings.Contains(stored.RequestHeaders["Referer"], "hidden-query") || !strings.Contains(stored.RequestBody, `"model": "image-v1"`) || strings.Contains(stored.RequestBody, "hidden") {
		t.Fatalf("stored request was not safely projected: %#v", stored)
	}
	if stored.Status != http.StatusCreated || stored.BodyState != "complete" || !strings.HasPrefix(stored.RequestID, "req_") || strings.Contains(stored.Body, image) || strings.Contains(stored.Body, "secret") || strings.Contains(stored.Body, "hidden") || strings.Contains(stored.Body, "password") || strings.Contains(stored.Body, "abc.def.ghi") || strings.Contains(stored.Body, "data:image") {
		t.Fatalf("stored response was not safely projected: %#v", stored)
	}
	if _, exists := stored.Headers["Set-Cookie"]; exists {
		t.Fatalf("sensitive headers should be excluded: %#v", stored.Headers)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(stored.Body), &decoded); err != nil {
		t.Fatalf("stored JSON is invalid: %v", err)
	}
}

func TestExchangeRequestBodyMarksPartialReadInterrupted(t *testing.T) {
	state := &exchangeContext{}
	ctx := context.WithValue(context.Background(), exchangeContextKey{}, state)
	setExchangeTenant(ctx, "tenant-raw")
	value := `{"model":"image-v1"}`
	body := newExchangeRequestBody(io.NopCloser(strings.NewReader(value)), state, int64(len(value)), true)
	buffer := make([]byte, 5)
	if _, err := body.Read(buffer); err != nil {
		t.Fatalf("read partial request body: %v", err)
	}
	if captured, status := body.body("application/json"); captured != "" || status != "interrupted" {
		t.Fatalf("partial body capture = (%q, %q), want interrupted", captured, status)
	}
	body.release()
}

func TestExchangeRequestBodyRecognizesKnownLengthAfterSingleDecode(t *testing.T) {
	state := &exchangeContext{}
	ctx := context.WithValue(context.Background(), exchangeContextKey{}, state)
	setExchangeTenant(ctx, "tenant-raw")
	value := `{"model":"image-v1"}`
	body := newExchangeRequestBody(io.NopCloser(strings.NewReader(value)), state, int64(len(value)), true)
	var decoded map[string]string
	if err := json.NewDecoder(body).Decode(&decoded); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if captured, status := body.body("application/json"); status != "complete" || !strings.Contains(captured, `"model": "image-v1"`) {
		t.Fatalf("single-decode body capture = (%q, %q), want complete JSON", captured, status)
	}
	body.release()
}

func TestExchangeRequestBodyRecognizesUnknownLengthAfterSingleDecode(t *testing.T) {
	state := &exchangeContext{}
	ctx := context.WithValue(context.Background(), exchangeContextKey{}, state)
	setExchangeTenant(ctx, "tenant-raw")
	value := `{"model":"image-v1"}`
	body := newExchangeRequestBody(io.NopCloser(strings.NewReader(value)), state, -1, true)
	var decoded map[string]string
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("validate request body end: %v", err)
	}
	if captured, status := body.body("application/json"); status != "complete" || !strings.Contains(captured, `"model": "image-v1"`) {
		t.Fatalf("unknown-length body capture = (%q, %q), want complete JSON", captured, status)
	}
	body.release()
}

func TestCaptureRedactsLargeInputImagesWithoutDroppingRequestJSON(t *testing.T) {
	imageData := strings.Repeat("A", httpcapture.MaxBodyBytes+1)
	requestBody := `{"model":"image-edit","prompt":"keep the prompt","image":{"b64_json":"` + imageData + `"}}`
	var stored HTTPExchange
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		var decoded map[string]any
		if err := json.NewDecoder(request.Body).Decode(&decoded); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_01J6FH8K9M7N2Q4R6S8T0V1W3X")
		_, _ = io.WriteString(writer, `{"ok":true}`)
	}), func(_ context.Context, exchange HTTPExchange) error {
		stored = exchange
		return nil
	}, nil)
	request := httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader(requestBody))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if stored.RequestBodyState != "complete" || !strings.Contains(stored.RequestBody, `"prompt": "keep the prompt"`) || !strings.Contains(stored.RequestBody, "[image data omitted]") || strings.Contains(stored.RequestBody, imageData) {
		t.Fatalf("large image request was not redacted into useful JSON: state=%q body=%q", stored.RequestBodyState, stored.RequestBody)
	}
}

func TestCaptureRedactsLargeOutputImagesWithoutDroppingResponseJSON(t *testing.T) {
	imageData := strings.Repeat("A", httpcapture.MaxBodyBytes+64)
	responseBody := `{"created":1700000000,"data":[{"b64_json":"` + imageData + `","revised_prompt":"retained prompt"}]}`
	var stored HTTPExchange
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_01J6FH8K9M7N2Q4R6S8T0V1W3X")
		_, _ = io.WriteString(writer, responseBody)
	}), func(_ context.Context, exchange HTTPExchange) error {
		stored = exchange
		return nil
	}, nil)
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"image-pro","prompt":"draw"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Body.String() != responseBody {
		t.Fatalf("wire response changed: got %d bytes, want %d bytes", response.Body.Len(), len(responseBody))
	}
	if stored.BodyState != "complete" || !strings.Contains(stored.Body, `"revised_prompt": "retained prompt"`) || !strings.Contains(stored.Body, "[image data omitted]") || strings.Contains(stored.Body, imageData) {
		t.Fatalf("large image response was not redacted into useful JSON: state=%q body=%q", stored.BodyState, stored.Body)
	}
}

func TestCaptureUsesUniqueServerExchangeIDs(t *testing.T) {
	var ids []string
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_01J6FH8K9M7N2Q4R6S8T0V1W3X")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}), func(_ context.Context, exchange HTTPExchange) error {
		ids = append(ids, exchange.RequestID)
		return nil
	}, nil)
	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		request.Header.Set("X-Request-ID", "caller-controlled-duplicate")
		middleware.RequestID(handler).ServeHTTP(httptest.NewRecorder(), request)
	}
	if len(ids) != 2 || ids[0] == ids[1] || !strings.HasPrefix(ids[0], "req_") || !strings.HasPrefix(ids[1], "req_") {
		t.Fatalf("stored exchange IDs = %#v", ids)
	}
}

func TestCaptureSkipsUnauthenticatedJSONBuffering(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	response := httptest.NewRecorder()
	wrapped := &exchangeResponseWriter{ResponseWriter: response, request: request, state: &exchangeContext{}}
	wrapped.Header().Set("Content-Type", "application/json")
	_, _ = wrapped.Write([]byte(`{"ok":true}`))
	if wrapped.body.Len() != 0 {
		t.Fatalf("unauthenticated JSON buffered %d bytes", wrapped.body.Len())
	}
}

func TestCaptureMarksFailedResponseWriteInterrupted(t *testing.T) {
	var stored HTTPExchange
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_01J6FH8K9M7N2Q4R6S8T0V1W3X")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}), func(_ context.Context, exchange HTTPExchange) error {
		stored = exchange
		return nil
	}, nil)
	handler.ServeHTTP(&shortWriteResponseWriter{header: make(http.Header)}, httptest.NewRequest(http.MethodPost, "/v1/jobs", nil))
	if stored.BodyState != "interrupted" || stored.Body != "" {
		t.Fatalf("failed write was stored as a complete response: %#v", stored)
	}
}

type shortWriteResponseWriter struct{ header http.Header }

func (writer *shortWriteResponseWriter) Header() http.Header { return writer.header }
func (*shortWriteResponseWriter) WriteHeader(int)            {}
func (*shortWriteResponseWriter) Write(body []byte) (int, error) {
	return len(body) / 2, io.ErrShortWrite
}

func TestCapturedJSONResponseStates(t *testing.T) {
	tests := []struct {
		name        string
		body        []byte
		tooLarge    bool
		contentType string
		want        string
	}{
		{name: "empty", contentType: "application/json", want: "empty"},
		{name: "non-json", body: []byte("image"), contentType: "image/png", want: "non_json"},
		{name: "invalid", body: []byte("{"), contentType: "application/json", want: "invalid_json"},
		{name: "large", body: []byte(`{"ok":true}`), tooLarge: true, contentType: "application/json", want: "too_large"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, state := httpcapture.JSONBody(test.body, test.tooLarge, test.contentType)
			if state != test.want || body != "" {
				t.Fatalf("capturedJSON = (%q, %q), want empty body and %q", body, state, test.want)
			}
		})
	}
}

func TestCaptureRequiresAuthenticatedJobAssociation(t *testing.T) {
	calls := 0
	handler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}), func(context.Context, HTTPExchange) error { calls++; return nil }, nil)
	middleware.RequestID(handler).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/jobs", nil))
	if calls != 0 {
		t.Fatalf("recorded %d exchanges without authenticated job association", calls)
	}
}

func TestExchangeJobIDUsesRequestPathOrJSONResponse(t *testing.T) {
	jobID := "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"
	if got := exchangeJobID(httptest.NewRequest(http.MethodGet, "/v1/jobs/"+jobID, nil), "", nil); got != strings.TrimPrefix(jobID, "job_") {
		t.Fatalf("path job ID = %q", got)
	}
	if got := exchangeJobID(httptest.NewRequest(http.MethodPost, "/v1/jobs", nil), "", []byte(`{"id":"`+jobID+`"}`)); got != strings.TrimPrefix(jobID, "job_") {
		t.Fatalf("response job ID = %q", got)
	}
}

func TestCaptureHTTPExchangesRecordsBoundJobErrorAndDisconnectWithoutJobHeader(t *testing.T) {
	jobID := "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"
	var failed HTTPExchange
	errorHandler := CaptureHTTPExchanges(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		BindExchangeJob(request.Context(), jobID)
		_, _ = io.ReadAll(request.Body)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusBadGateway)
		_, _ = writer.Write([]byte(`{"error":{"code":"upstream_failed","message":"Provider returned HTTP 500","type":"provider_error"}}`))
	}), func(_ context.Context, exchange HTTPExchange) error {
		failed = exchange
		return nil
	}, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"boat"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	middleware.RequestID(errorHandler).ServeHTTP(res, req)
	if failed.JobID != "01J6FH8K9M7N2Q4R6S8T0V1W3X" || failed.Status != http.StatusBadGateway || failed.BodyState != "complete" || !strings.Contains(failed.Body, "upstream_failed") {
		t.Fatalf("bound error exchange = %#v", failed)
	}

	var disconnected HTTPExchange
	ctx, cancel := context.WithCancel(context.Background())
	cancelHandler := CaptureHTTPExchanges(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		setExchangeTenant(request.Context(), "tenant-raw")
		BindExchangeJob(request.Context(), jobID)
		_, _ = io.ReadAll(request.Body)
		cancel()
	}), func(_ context.Context, exchange HTTPExchange) error {
		disconnected = exchange
		return nil
	}, nil)
	disconnectReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"boat"}`)).WithContext(ctx)
	disconnectReq.Header.Set("Content-Type", "application/json")
	middleware.RequestID(cancelHandler).ServeHTTP(httptest.NewRecorder(), disconnectReq)
	if disconnected.JobID != "01J6FH8K9M7N2Q4R6S8T0V1W3X" || disconnected.Status != 499 || disconnected.BodyState != "interrupted" {
		t.Fatalf("disconnected exchange = %#v", disconnected)
	}
}
