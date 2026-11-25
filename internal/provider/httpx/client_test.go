package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
)

type providerExchangeRecorder struct {
	exchange provider.ProviderHTTPExchange
	called   bool
}

func (recorder *providerExchangeRecorder) RecordProviderHTTPExchange(_ context.Context, exchange provider.ProviderHTTPExchange) error {
	recorder.exchange = exchange
	recorder.called = true
	return nil
}

func TestClientDoCapturesCompletedExchangeAndHeaders(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Test") != "ok" {
			t.Errorf("X-Test = %q", request.Header.Get("X-Test"))
		}
		writer.Header().Set("X-Request-ID", "req-123")
		writer.Header().Set("Retry-After", "3")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client, err := New(Config{Timeout: time.Second, MaxResponseBytes: 100})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(context.Background(), Request{
		Method: http.MethodPost,
		URL:    server.URL,
		Header: http.Header{"X-Test": []string{"ok"}},
		Body:   strings.NewReader("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if exchange.Err != nil || exchange.StatusCode != http.StatusOK || exchange.Stage != provider.ExchangeResponseCompleted {
		t.Fatalf("exchange = %+v", exchange)
	}
	if string(exchange.Body) != `{"ok":true}` || exchange.RequestID != "req-123" || exchange.RetryAfter != 3*time.Second {
		t.Fatalf("exchange payload = %+v", exchange)
	}
}

func TestClientRecordsRedactedProviderRequestAndResponseWithoutChangingWirePayload(t *testing.T) {
	t.Parallel()
	requestBody := `{"prompt":"a red boat","api_key":"private-key","inlineData":{"mimeType":"image/png","data":"abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789"}}`
	responseBody := `{"id":"result-1","url":"https://cdn.example.test/image.png?token=private","authorization":"Bearer private-token"}`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if string(body) != requestBody {
			t.Errorf("wire request body = %s", body)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Request-ID", "provider-request-1")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(responseBody))
	}))
	defer server.Close()

	recorder := &providerExchangeRecorder{}
	ctx := provider.WithHTTPExchangeCapture(context.Background(), provider.HTTPExchangeCapture{
		TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", JobID: "01ARZ3NDEKTSV4RRFFQ69G5FAW", AttemptID: "01ARZ3NDEKTSV4RRFFQ69G5FAX",
		Operation: "submit", Recorder: recorder,
	})
	client, err := New(Config{Timeout: time.Second, MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(ctx, Request{
		Method: http.MethodPost, URL: server.URL + "/images/generations?api_key=query-secret",
		Header: http.Header{"Content-Type": []string{"application/json"}, "Authorization": []string{"Bearer header-secret"}},
		Body:   strings.NewReader(requestBody), ContentLength: int64(len(requestBody)),
	})
	if err != nil || exchange.Err != nil || exchange.StatusCode != http.StatusOK {
		t.Fatalf("exchange=%+v err=%v", exchange, err)
	}
	if !recorder.called {
		t.Fatal("provider HTTP exchange was not recorded")
	}
	recorded := recorder.exchange
	if recorded.Operation != "submit" || recorded.Method != http.MethodPost || recorded.Path != "/images/generations" || recorded.ResponseStatus == nil || *recorded.ResponseStatus != http.StatusOK {
		t.Fatalf("exchange identity = %+v", recorded)
	}
	for _, secret := range []string{"private-key", "header-secret", "query-secret", "private-token", "abcdefghijklmnopqrstuvwxyz0123456789"} {
		if strings.Contains(recorded.RequestBody+recorded.ResponseBody+recorded.Path, secret) {
			t.Fatalf("recorded exchange contains sensitive value %q: %+v", secret, recorded)
		}
	}
	if !strings.Contains(recorded.RequestBody, "a red boat") || !strings.Contains(recorded.RequestBody, "image data omitted") ||
		!strings.Contains(recorded.ResponseBody, "result-1") || !strings.Contains(recorded.ResponseBody, "[redacted]") ||
		strings.Contains(recorded.ResponseBody, "cdn.example.test") || strings.Contains(recorded.ResponseBody, "/image.png") {
		t.Fatalf("redacted payloads missing expected fields: %+v", recorded)
	}
	if recorded.RequestBodyState != "complete" || recorded.ResponseBodyState != "complete" ||
		recorded.RequestHeaders["Authorization"] != "" {
		t.Fatalf("unsafe capture metadata: %+v", recorded)
	}
}

func TestClientCaptureDoesNotMarkNonJSONRequestInterrupted(t *testing.T) {
	t.Parallel()
	requestBody := "--boundary\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\nimage-bytes\r\n--boundary--\r\n"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil || string(body) != requestBody {
			t.Errorf("wire request body = %q, err=%v", body, err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	recorder := &providerExchangeRecorder{}
	ctx := provider.WithHTTPExchangeCapture(context.Background(), provider.HTTPExchangeCapture{
		TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", JobID: "01ARZ3NDEKTSV4RRFFQ69G5FAW", AttemptID: "01ARZ3NDEKTSV4RRFFQ69G5FAX",
		Operation: "submit", Recorder: recorder,
	})
	client, err := New(Config{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(ctx, Request{
		Method: http.MethodPost, URL: server.URL,
		Header: http.Header{"Content-Type": []string{"multipart/form-data; boundary=boundary"}},
		Body:   strings.NewReader(requestBody), ContentLength: int64(len(requestBody)),
	})
	if err != nil || exchange.Err != nil || !recorder.called {
		t.Fatalf("exchange=%+v recorded=%t err=%v", exchange, recorder.called, err)
	}
	if recorder.exchange.RequestBodyState != "non_json" || recorder.exchange.RequestBody != "" {
		t.Fatalf("multipart request state = %q, body=%q", recorder.exchange.RequestBodyState, recorder.exchange.RequestBody)
	}
}

func TestClientUsesProcessProxyForUpstreamRequest(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.String() != "http://upstream.example/v1/images" {
			t.Errorf("proxy received URL %q", request.URL)
		}
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("NO_PROXY", "")
	for _, key := range []string{"http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		t.Setenv(key, "")
	}

	client, err := New(Config{Timeout: time.Second, MaxResponseBytes: 100})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(context.Background(), Request{Method: http.MethodPost, URL: "http://upstream.example/v1/images"})
	if err != nil || exchange.Err != nil || exchange.StatusCode != http.StatusOK {
		t.Fatalf("proxy exchange=%+v err=%v", exchange, err)
	}
}

func TestClientDoRejectsOversizedRequestBeforeWrite(t *testing.T) {
	t.Parallel()
	var called atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		called.Store(true)
	}))
	defer server.Close()

	client, err := New(Config{MaxRequestBytes: 2, MaxResponseBytes: 100, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(context.Background(), Request{
		Method:        http.MethodPost,
		URL:           server.URL,
		Body:          strings.NewReader("123"),
		ContentLength: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(exchange.Err, ErrRequestTooLarge) || exchange.Stage != provider.ExchangeBeforeRequestWrite {
		t.Fatalf("exchange = %+v", exchange)
	}
	if called.Load() {
		t.Fatal("oversized request reached the server")
	}
}

func TestClientDoMarksResponseLimitAsIncomplete(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte("0123456789"))
	}))
	defer server.Close()

	client, err := New(Config{MaxRequestBytes: 100, MaxResponseBytes: 4, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := client.Do(context.Background(), Request{Method: http.MethodGet, URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(exchange.Err, ErrResponseTooLarge) || exchange.Stage != provider.ExchangeResponseStarted || !exchange.BodyLimited {
		t.Fatalf("exchange = %+v", exchange)
	}
}

func TestClientDoTimeoutAfterRequestWriteIsNotSafeToRetry(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(started)
		<-release
	}))
	defer server.Close()

	client, err := New(Config{MaxRequestBytes: 100, MaxResponseBytes: 100, Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		exchange Exchange
		err      error
	}
	resultCh := make(chan result, 1)
	go func() {
		exchange, err := client.Do(context.Background(), Request{
			Method:        http.MethodPost,
			URL:           server.URL,
			Body:          strings.NewReader("{}"),
			ContentLength: 2,
		})
		resultCh <- result{exchange: exchange, err: err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("server did not receive the request before timeout")
	}
	resultValue := <-resultCh
	close(release)
	exchange, err := resultValue.exchange, resultValue.err
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(exchange.Err, context.DeadlineExceeded) {
		t.Fatalf("Err = %v", exchange.Err)
	}
	if exchange.Stage == provider.ExchangeBeforeRequestWrite {
		t.Fatalf("timeout was incorrectly classified as not sent: %+v", exchange)
	}
}

func TestClientDoDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var targetCalled atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		targetCalled.Store(true)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Location", target.URL)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = writer.Write([]byte(`{"error":"moved"}`))
	}))
	defer redirect.Close()

	client, err := New(Config{Timeout: time.Second, MaxResponseBytes: 100})
	if err != nil {
		t.Fatal(err)
	}
	recorder := &providerExchangeRecorder{}
	ctx := provider.WithHTTPExchangeCapture(context.Background(), provider.HTTPExchangeCapture{
		TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", JobID: "01ARZ3NDEKTSV4RRFFQ69G5FAW", AttemptID: "01ARZ3NDEKTSV4RRFFQ69G5FAX",
		Operation: "submit", Recorder: recorder,
	})
	exchange, err := client.Do(ctx, Request{Method: http.MethodGet, URL: redirect.URL})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(exchange.Err, ErrRedirect) || !exchange.Redirected || exchange.StatusCode != http.StatusTemporaryRedirect || targetCalled.Load() {
		t.Fatalf("redirect exchange = %+v, targetCalled=%t", exchange, targetCalled.Load())
	}
	if !recorder.called || recorder.exchange.ResponseStatus == nil || *recorder.exchange.ResponseStatus != http.StatusTemporaryRedirect ||
		recorder.exchange.ResponseBodyState != "complete" || !strings.Contains(recorder.exchange.ResponseBody, "moved") {
		t.Fatalf("redirect response was not recorded: %+v", recorder.exchange)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)
	if got := ParseRetryAfter("2", now); got != 2*time.Second {
		t.Fatalf("delta = %s", got)
	}
	if got := ParseRetryAfter("999999999", now); got != maxRetryAfter {
		t.Fatalf("capped delta = %s", got)
	}
	if got := ParseRetryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now); got < 4*time.Second || got > 5*time.Second {
		t.Fatalf("date = %s", got)
	}
	if got := ParseRetryAfter("nope", now); got != 0 {
		t.Fatalf("invalid = %s", got)
	}
}

func TestJoinURLPreservesProxyPrefix(t *testing.T) {
	t.Parallel()
	got, err := JoinURL("https://relay.example/base/", "/images/generations")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://relay.example/base/images/generations" {
		t.Fatalf("URL = %q", got)
	}
	if _, err := JoinURL("https://user:pass@relay.example", "/x"); err == nil {
		t.Fatal("accepted base URL with credentials")
	}
}

var _ io.Reader = (*limitedReader)(nil)
