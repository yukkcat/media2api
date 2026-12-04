package clienthttp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/intake"
)

func TestBearerAuthenticationStoresValidatedPrincipal(t *testing.T) {
	t.Parallel()

	want := validPrincipal()
	auth, err := BearerAuthentication(AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_test" {
			return intake.AuthenticatedClient{}, ErrInvalidClientKey
		}
		return want, nil
	}), discardLogger(), func(http.ResponseWriter, *http.Request, AuthFailure) {
		t.Fatal("unexpected authentication failure")
	})
	if err != nil {
		t.Fatalf("BearerAuthentication() error = %v", err)
	}
	called := false
	handler := auth(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		called = true
		got, ok := Principal(request.Context())
		if !ok || !reflect.DeepEqual(got, want) {
			t.Fatalf("principal = %+v, found %v", got, ok)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "bEaReR m2a_live_test")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if !called || response.Code != http.StatusNoContent {
		t.Fatalf("called = %v status = %d", called, response.Code)
	}
}

func TestBearerAuthenticationRejectsInvalidAndInternalFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		headers    []string
		authResult error
		want       AuthFailure
	}{
		{name: "missing", want: AuthFailureUnauthorized},
		{name: "malformed", headers: []string{"Basic secret"}, want: AuthFailureUnauthorized},
		{name: "duplicate", headers: []string{"Bearer first", "Bearer second"}, want: AuthFailureUnauthorized},
		{name: "invalid token", headers: []string{"Bearer invalid"}, authResult: ErrInvalidClientKey, want: AuthFailureUnauthorized},
		{name: "backend error", headers: []string{"Bearer valid"}, authResult: errors.New("database unavailable"), want: AuthFailureInternal},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := AuthFailure("")
			auth, err := BearerAuthentication(AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) {
				if test.authResult != nil {
					return intake.AuthenticatedClient{}, test.authResult
				}
				return validPrincipal(), nil
			}), discardLogger(), func(writer http.ResponseWriter, _ *http.Request, failure AuthFailure) {
				got = failure
				writer.WriteHeader(http.StatusUnauthorized)
			})
			if err != nil {
				t.Fatalf("BearerAuthentication() error = %v", err)
			}
			handler := auth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("protected handler was called") }))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, value := range test.headers {
				request.Header.Add("Authorization", value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)
			if got != test.want {
				t.Fatalf("failure = %q, want %q", got, test.want)
			}
		})
	}
}

func TestHeaderAuthenticationStoresValidatedPrincipal(t *testing.T) {
	t.Parallel()

	want := validPrincipal()
	auth, err := HeaderAuthentication(AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_gemini" {
			return intake.AuthenticatedClient{}, ErrInvalidClientKey
		}
		return want, nil
	}), discardLogger(), "x-goog-api-key", func(http.ResponseWriter, *http.Request, AuthFailure) {
		t.Fatal("unexpected authentication failure")
	})
	if err != nil {
		t.Fatalf("HeaderAuthentication() error = %v", err)
	}
	handler := auth(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		got, ok := Principal(request.Context())
		if !ok || !reflect.DeepEqual(got, want) {
			t.Fatalf("principal = %+v, found %v", got, ok)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/v1beta/models/image-pro:generateContent", nil)
	request.Header.Set("x-goog-api-key", "m2a_live_gemini")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestHeaderAuthenticationRejectsMissingDuplicateAndEmptyValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		headers []string
	}{
		{name: "missing"},
		{name: "empty", headers: []string{"   "}},
		{name: "duplicate", headers: []string{"first", "second"}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			failure := AuthFailure("")
			auth, err := HeaderAuthentication(AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) {
				t.Fatal("authenticator was called")
				return intake.AuthenticatedClient{}, nil
			}), discardLogger(), "x-goog-api-key", func(writer http.ResponseWriter, _ *http.Request, got AuthFailure) {
				failure = got
				writer.WriteHeader(http.StatusUnauthorized)
			})
			if err != nil {
				t.Fatalf("HeaderAuthentication() error = %v", err)
			}
			handler := auth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("protected handler was called")
			}))
			request := httptest.NewRequest(http.MethodPost, "/", nil)
			for _, value := range test.headers {
				request.Header.Add("x-goog-api-key", value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)
			if failure != AuthFailureUnauthorized {
				t.Fatalf("failure = %q, want %q", failure, AuthFailureUnauthorized)
			}
		})
	}
}

func TestAdmissionRejectsWithoutQueueing(t *testing.T) {
	t.Parallel()

	admission, err := NewAdmission(1)
	if err != nil {
		t.Fatalf("NewAdmission() error = %v", err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	middleware, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	handler := middleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
		writer.WriteHeader(http.StatusNoContent)
	}))
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/first", nil))
		firstDone <- response
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first request did not enter")
	}
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/second", nil))
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d", second.Code)
	}
	close(release)
	if first := <-firstDone; first.Code != http.StatusNoContent {
		t.Fatalf("first status = %d", first.Code)
	}
}

func TestZeroAdmissionLimitAllowsOneThousandConcurrentRequests(t *testing.T) {
	t.Parallel()

	const requestCount = 1000
	admission, err := NewAdmission(0)
	if err != nil {
		t.Fatalf("NewAdmission() error = %v", err)
	}
	entered := make(chan struct{}, requestCount)
	rejected := make(chan struct{}, requestCount)
	release := make(chan struct{})
	middleware, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		rejected <- struct{}{}
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	handler := middleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
		writer.WriteHeader(http.StatusNoContent)
	}))

	var requests sync.WaitGroup
	requests.Add(requestCount)
	for range requestCount {
		go func() {
			defer requests.Done()
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/images", nil))
		}()
	}

	for range requestCount {
		select {
		case <-entered:
		case <-rejected:
			close(release)
			requests.Wait()
			t.Fatal("zero admission limit rejected a concurrent request")
		case <-time.After(10 * time.Second):
			close(release)
			requests.Wait()
			t.Fatalf("only %d/%d requests entered the handler", len(entered), requestCount)
		}
	}
	close(release)
	requests.Wait()
}

func TestAdmissionCanBeReleasedEarlyAndIdempotently(t *testing.T) {
	t.Parallel()

	admission, err := NewAdmission(1)
	if err != nil {
		t.Fatalf("NewAdmission() error = %v", err)
	}
	firstWaiting := make(chan struct{}, 1)
	finishFirst := make(chan struct{})
	var calls atomic.Int32
	middleware, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	handler := middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/first" {
			ReleaseAdmission(request.Context())
			ReleaseAdmission(request.Context())
			firstWaiting <- struct{}{}
			<-finishFirst
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	firstDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/first", nil))
		close(firstDone)
	}()
	select {
	case <-firstWaiting:
	case <-time.After(time.Second):
		t.Fatal("first request did not release admission")
	}
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/second", nil))
	if second.Code != http.StatusNoContent || calls.Load() != 2 {
		t.Fatalf("second status = %d calls = %d", second.Code, calls.Load())
	}
	close(finishFirst)
	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("first request did not finish")
	}
}

func TestBodyAdmissionRejectsKnownLengthWithoutWaitingAndReleases(t *testing.T) {
	t.Parallel()

	admission, err := NewBodyAdmission(5, 10)
	if err != nil {
		t.Fatalf("NewBodyAdmission() error = %v", err)
	}
	capacityCalls := atomic.Int32{}
	bodyGate, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		capacityCalls.Add(1)
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	handler := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		entered <- struct{}{}
		if _, err := io.ReadAll(request.Body); err != nil {
			t.Errorf("read admitted body: %v", err)
		}
		<-release
		writer.WriteHeader(http.StatusNoContent)
	}))
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		request := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("12345")))
		request.ContentLength = 5
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		firstDone <- response
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first body request did not enter")
	}
	started := time.Now()
	second := httptest.NewRecorder()
	secondRequest := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("x")))
	secondRequest.ContentLength = 1
	handler.ServeHTTP(second, secondRequest)
	if time.Since(started) > 200*time.Millisecond {
		t.Fatal("body capacity rejection waited instead of failing fast")
	}
	if second.Code != http.StatusServiceUnavailable || capacityCalls.Load() != 1 {
		t.Fatalf("second response = %d capacity calls = %d", second.Code, capacityCalls.Load())
	}
	close(release)
	if first := <-firstDone; first.Code != http.StatusNoContent {
		t.Fatalf("first response = %d", first.Code)
	}
	third := httptest.NewRecorder()
	thirdRequest := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("x")))
	thirdRequest.ContentLength = 1
	finished := make(chan struct{})
	go func() {
		handler.ServeHTTP(third, thirdRequest)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("body capacity was not released")
	}
	if third.Code != http.StatusNoContent {
		t.Fatalf("third response = %d", third.Code)
	}
}

func TestBodyAdmissionSharesAggregateCapacityAcrossProtocolLimits(t *testing.T) {
	shared, err := NewBodyAdmission(10, 10)
	if err != nil {
		t.Fatal(err)
	}
	first, err := shared.WithRequestLimit(8)
	if err != nil {
		t.Fatal(err)
	}
	second, err := shared.WithRequestLimit(4)
	if err != nil {
		t.Fatal(err)
	}
	capacity := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	firstMiddleware, err := first.Middleware(capacity)
	if err != nil {
		t.Fatal(err)
	}
	secondMiddleware, err := second.Middleware(capacity)
	if err != nil {
		t.Fatal(err)
	}
	secondCalls := 0
	secondHandler := secondMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { secondCalls++; w.WriteHeader(http.StatusOK) }))
	firstHandler := firstMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := httptest.NewRecorder()
		secondHandler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/second", strings.NewReader("1234")))
		if response.Code != http.StatusServiceUnavailable || secondCalls != 0 {
			t.Fatalf("other protocol bypassed shared budget: %d calls=%d", response.Code, secondCalls)
		}
		w.WriteHeader(http.StatusOK)
	}))
	firstHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/first", strings.NewReader("12345678")))
	response := httptest.NewRecorder()
	secondHandler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/second", strings.NewReader("1234")))
	if response.Code != http.StatusOK || secondCalls != 1 || shared.inFlight.Load() != 0 {
		t.Fatalf("shared bytes were not released: status=%d calls=%d bytes=%d", response.Code, secondCalls, shared.inFlight.Load())
	}
	if first.maxRequestBody != 8 || second.maxRequestBody != 4 {
		t.Fatal("per-protocol body limits were lost")
	}
}

func TestBodyAdmissionLimitsUnknownLengthIncrementally(t *testing.T) {
	t.Parallel()

	admission, err := NewBodyAdmission(4, 10)
	if err != nil {
		t.Fatalf("NewBodyAdmission() error = %v", err)
	}
	bodyGate, err := admission.Middleware(func(http.ResponseWriter, *http.Request) {
		t.Fatal("capacity writer should not run for an admitted request")
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	var firstRead []byte
	handler := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		buffer := make([]byte, 8)
		count, readErr := request.Body.Read(buffer)
		if readErr != nil || count != 4 {
			t.Errorf("first read = %d/%v, want 4/nil", count, readErr)
		}
		firstRead = append(firstRead, buffer[:count]...)
		count, readErr = request.Body.Read(buffer)
		if !errors.Is(readErr, ErrBodyAdmissionCapacity) || count != 0 {
			t.Errorf("second read = %d/%v, want 0/body capacity", count, readErr)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("123456")))
	request.ContentLength = -1
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || string(firstRead) != "1234" {
		t.Fatalf("response = %d body = %q", response.Code, firstRead)
	}
}

func TestBodyAdmissionClosesRejectedAndAcceptedBodies(t *testing.T) {
	t.Parallel()

	admission, err := NewBodyAdmission(1, 10)
	if err != nil {
		t.Fatalf("NewBodyAdmission() error = %v", err)
	}
	if !admission.tryAcquire(1) {
		t.Fatal("failed to reserve test capacity")
	}
	body := &trackingBody{Reader: strings.NewReader("x")}
	bodyGate, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	rejected := bodyGate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("rejected body reached handler")
	}))
	request := httptest.NewRequest(http.MethodPost, "/", body)
	request.ContentLength = 1
	rejected.ServeHTTP(httptest.NewRecorder(), request)
	if !body.closed.Load() {
		t.Fatal("rejected request body was not closed")
	}

	admission.release(1)
	acceptedBody := &trackingBody{Reader: strings.NewReader("x")}
	accepted := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNoContent)
	}))
	acceptedRequest := httptest.NewRequest(http.MethodPost, "/", acceptedBody)
	acceptedRequest.ContentLength = 1
	response := httptest.NewRecorder()
	accepted.ServeHTTP(response, acceptedRequest)
	if response.Code != http.StatusNoContent {
		t.Fatalf("accepted response = %d", response.Code)
	}
	if !acceptedBody.closed.Load() {
		t.Fatal("accepted request body was not closed")
	}
}

func TestBodyAdmissionRejectsInvalidReaderCountsWithoutLeakingCapacity(t *testing.T) {
	t.Parallel()

	admission, err := NewBodyAdmission(4, 10)
	if err != nil {
		t.Fatalf("NewBodyAdmission() error = %v", err)
	}
	bad := &trackingBody{Reader: invalidCountReader{}}
	bodyGate, err := admission.Middleware(func(http.ResponseWriter, *http.Request) {
		t.Fatal("capacity writer should not run for an admitted request")
	})
	if err != nil {
		t.Fatalf("Middleware() error = %v", err)
	}
	var readErr error
	handler := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		buffer := make([]byte, 4)
		_, readErr = request.Body.Read(buffer)
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/", bad)
	request.ContentLength = -1
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || readErr == nil {
		t.Fatalf("response = %d read error = %v, want invalid reader error", response.Code, readErr)
	}
	if !bad.closed.Load() {
		t.Fatal("invalid reader body was not closed")
	}

	// The invalid read must release its reservation so a subsequent request can
	// acquire the full process-local byte budget immediately.
	accepted := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNoContent)
	}))
	nextBody := &trackingBody{Reader: strings.NewReader("1234")}
	nextRequest := httptest.NewRequest(http.MethodPost, "/", nextBody)
	nextRequest.ContentLength = 4
	nextResponse := httptest.NewRecorder()
	accepted.ServeHTTP(nextResponse, nextRequest)
	if nextResponse.Code != http.StatusNoContent {
		t.Fatalf("subsequent response = %d", nextResponse.Code)
	}
}

func TestReleaseAdmissionFreesBodyAdmissionDuringSyncWait(t *testing.T) {
	t.Parallel()

	admission, err := NewBodyAdmission(4, 4)
	if err != nil {
		t.Fatal(err)
	}
	bodyGate, err := admission.Middleware(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	})
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	unblock := make(chan struct{})
	firstDone := make(chan struct{})
	handler := bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.ReadAll(request.Body)
		ReleaseAdmission(request.Context())
		ReleaseAdmission(request.Context())
		select {
		case <-released:
		default:
			close(released)
		}
		<-unblock
		writer.WriteHeader(http.StatusOK)
	}))
	go func() {
		defer close(firstDone)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("1234"))
		req.ContentLength = 4
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-released

	secondReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("5678"))
	secondReq.ContentLength = 4
	secondRes := httptest.NewRecorder()
	bodyGate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.ReadAll(request.Body)
		writer.WriteHeader(http.StatusCreated)
	})).ServeHTTP(secondRes, secondReq)
	close(unblock)
	<-firstDone
	if secondRes.Code != http.StatusCreated {
		t.Fatalf("second request during first sync wait got %d, want 201", secondRes.Code)
	}
	if admission.inFlight.Load() != 0 {
		t.Fatalf("inFlight leaked bytes = %d", admission.inFlight.Load())
	}
}

func validPrincipal() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_test", ClientKeyID: "ck_test",
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type trackingBody struct {
	io.Reader
	closed atomic.Bool
}

func (body *trackingBody) Close() error {
	body.closed.Store(true)
	return nil
}

type invalidCountReader struct{}

func (invalidCountReader) Read([]byte) (int, error) {
	return -1, nil
}
