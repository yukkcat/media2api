// Package clienthttp contains the HTTP concerns shared by caller-facing
// protocol adapters. Protocol-specific request, response, and error envelopes
// deliberately remain in their own adapters.
package clienthttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/intake"
)

var ErrInvalidClientKey = clientkey.ErrInvalid

// ErrBodyAdmissionCapacity indicates that a request body could not obtain
// process-local byte capacity without waiting. Protocol adapters map it to
// their native temporary-capacity response.
var ErrBodyAdmissionCapacity = errors.New("request body capacity exhausted")

type Authenticator = clientkey.Authenticator
type AuthenticatorFunc = clientkey.AuthenticatorFunc
type Middleware func(http.Handler) http.Handler

type AuthFailure string

const (
	AuthFailureUnauthorized AuthFailure = "UNAUTHORIZED"
	AuthFailureInternal     AuthFailure = "INTERNAL"
)

type AuthFailureWriter func(http.ResponseWriter, *http.Request, AuthFailure)
type CapacityWriter func(http.ResponseWriter, *http.Request)
type tokenExtractor func(*http.Request) (string, bool)

type principalContextKey struct{}
type admissionContextKey struct{}
type bodyAdmissionContextKey struct{}

// BearerAuthentication validates exactly one Bearer token and stores the
// resulting Client Key principal in the request context. Error serialization
// is delegated so each protocol keeps its native error envelope.
func BearerAuthentication(authenticator Authenticator, logger *slog.Logger, writeFailure AuthFailureWriter) (Middleware, error) {
	return tokenAuthentication(authenticator, logger, writeFailure, func(request *http.Request) (string, bool) {
		values := request.Header.Values("Authorization")
		if len(values) != 1 {
			return "", false
		}
		parts := strings.Fields(values[0])
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
			return "", false
		}
		return parts[1], true
	})
}

// HeaderAuthentication validates exactly one non-empty Client Key header.
// It supports native protocols, such as Gemini, whose official authentication
// surface uses an API-key header instead of an Authorization Bearer token.
func HeaderAuthentication(
	authenticator Authenticator,
	logger *slog.Logger,
	headerName string,
	writeFailure AuthFailureWriter,
) (Middleware, error) {
	headerName = http.CanonicalHeaderKey(strings.TrimSpace(headerName))
	if headerName == "" {
		return nil, errors.New("Client Key header name is required")
	}
	return tokenAuthentication(authenticator, logger, writeFailure, func(request *http.Request) (string, bool) {
		values := request.Header.Values(headerName)
		if len(values) != 1 {
			return "", false
		}
		token := strings.TrimSpace(values[0])
		return token, token != ""
	})
}

func tokenAuthentication(
	authenticator Authenticator,
	logger *slog.Logger,
	writeFailure AuthFailureWriter,
	extract tokenExtractor,
) (Middleware, error) {
	if authenticator == nil {
		return nil, errors.New("Client Key authenticator is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if writeFailure == nil {
		return nil, errors.New("authentication failure writer is required")
	}
	if extract == nil {
		return nil, errors.New("authentication token extractor is required")
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			token, ok := extract(request)
			if !ok {
				writeFailure(writer, request, AuthFailureUnauthorized)
				return
			}
			principal, err := authenticator.Authenticate(request.Context(), token)
			if err != nil {
				if errors.Is(err, ErrInvalidClientKey) {
					writeFailure(writer, request, AuthFailureUnauthorized)
					return
				}
				logger.Error("Client Key authentication failed", "request_id", RequestID(request.Context()), "error", err)
				writeFailure(writer, request, AuthFailureInternal)
				return
			}
			if err := principal.Validate(); err != nil {
				logger.Error("Client Key authenticator returned invalid principal", "request_id", RequestID(request.Context()), "error", err)
				writeFailure(writer, request, AuthFailureInternal)
				return
			}
			if protocol, ok := request.Context().Value(protocolContextKey{}).(string); ok && !principal.ProtocolAllowed(protocol) {
				writeProtocolForbidden(writer, protocol)
				return
			}
			ctx := context.WithValue(request.Context(), principalContextKey{}, principal)
			if values := request.Header.Values("X-Media2API-Client-Key-ID"); len(values) > 0 {
				if len(values) != 1 || values[0] != principal.ClientKeyID {
					writeFailure(writer, request, AuthFailureUnauthorized)
					return
				}
			}
			if values := request.Header.Values("X-Media2API-Channel"); len(values) > 0 {
				channelID := strings.TrimPrefix(values[0], "chn_")
				id, parseErr := ulid.ParseStrict(channelID)
				if len(values) != 1 || values[0] != "chn_"+channelID || parseErr != nil || id.String() != channelID {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(writer).Encode(map[string]any{"error": map[string]string{"code": "invalid_channel", "message": "X-Media2API-Channel must contain one valid channel ID"}})
					return
				}
				ctx = intake.WithTargetChannel(ctx, channelID)
			}
			setExchangeTenant(ctx, principal.TenantID)
			next.ServeHTTP(writer, request.WithContext(ctx))
		})
	}, nil
}

func Principal(ctx context.Context) (intake.AuthenticatedClient, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(intake.AuthenticatedClient)
	return principal, ok
}

// Admission is an optional process-local request-count gate. A zero limit is
// unlimited; production image routes use that mode and rely on byte admission
// plus durable queueing for overload management.
type Admission struct {
	permits chan struct{}
}

func NewAdmission(limit int) (*Admission, error) {
	if limit < 0 {
		return nil, fmt.Errorf("maximum concurrent requests must not be negative")
	}
	// Zero means no request-count gate. Deployments still retain the separate
	// byte-based body admission, which protects memory without rejecting small
	// requests merely because many arrive together.
	if limit == 0 {
		return &Admission{}, nil
	}
	return &Admission{permits: make(chan struct{}, limit)}, nil
}

func (admission *Admission) Middleware(writeCapacity CapacityWriter) (Middleware, error) {
	if admission == nil {
		return nil, errors.New("HTTP admission gate is required")
	}
	if writeCapacity == nil {
		return nil, errors.New("HTTP admission capacity writer is required")
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if admission.permits == nil {
				next.ServeHTTP(writer, request)
				return
			}
			select {
			case admission.permits <- struct{}{}:
				lease := &admissionLease{release: sync.OnceFunc(func() { <-admission.permits })}
				defer lease.Release()
				ctx := context.WithValue(request.Context(), admissionContextKey{}, lease)
				next.ServeHTTP(writer, request.WithContext(ctx))
			default:
				writeCapacity(writer, request)
			}
		})
	}, nil
}

type admissionLease struct {
	release func()
}

func (lease *admissionLease) Release() {
	if lease != nil && lease.release != nil {
		lease.release()
	}
}

// ReleaseAdmission releases this request's process-level admission permit,
// in-flight request-body byte lease, and transient raw request capture buffer
// early. Native protocol bridges call it after durable Intake commits so their
// potentially long synchronous wait cannot starve new submissions.
func ReleaseAdmission(ctx context.Context) {
	if ctx == nil {
		return
	}
	lease, _ := ctx.Value(admissionContextKey{}).(*admissionLease)
	lease.Release()
	if body, _ := ctx.Value(bodyAdmissionContextKey{}).(*admittedBody); body != nil {
		body.releaseCapacity()
		_ = body.Close()
	}
	sealExchangeRequest(ctx)
}

func LimitRequestBody(limit int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			request.Body = http.MaxBytesReader(writer, request.Body, limit)
			next.ServeHTTP(writer, request)
		})
	}
}

// BodyAdmission bounds the amount of request-body data that can be resident
// while a caller-facing adapter parses a request. It is deliberately
// non-queueing: a request either obtains capacity immediately or receives the
// adapter's capacity response. Unknown-length (chunked) bodies reserve bytes
// incrementally through an io.ReadCloser wrapper.
type BodyAdmission struct {
	limit          int64
	maxRequestBody int64
	inFlight       *atomic.Int64
}

func NewBodyAdmission(limit, maxRequestBody int64) (*BodyAdmission, error) {
	if limit < 1 || maxRequestBody < 1 {
		return nil, errors.New("request body admission limits must be positive")
	}
	return &BodyAdmission{limit: limit, maxRequestBody: maxRequestBody, inFlight: new(atomic.Int64)}, nil
}

// WithRequestLimit shares one aggregate byte budget while keeping each
// protocol's own maximum body size, including incremental chunked reads.
func (admission *BodyAdmission) WithRequestLimit(maxRequestBody int64) (*BodyAdmission, error) {
	if admission == nil || maxRequestBody < 1 {
		return nil, errors.New("request body admission and positive limit are required")
	}
	return &BodyAdmission{limit: admission.limit, maxRequestBody: maxRequestBody, inFlight: admission.inFlight}, nil
}

func (admission *BodyAdmission) Middleware(writeCapacity CapacityWriter) (Middleware, error) {
	if admission == nil {
		return nil, errors.New("request body admission gate is required")
	}
	if writeCapacity == nil {
		return nil, errors.New("request body admission capacity writer is required")
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			body := request.Body
			if body == nil {
				next.ServeHTTP(writer, request)
				return
			}
			admitted := &admittedBody{source: body, admission: admission}
			if request.ContentLength > 0 {
				reserve := request.ContentLength
				if reserve > admission.maxRequestBody {
					reserve = admission.maxRequestBody
				}
				if !admission.tryAcquire(reserve) {
					// The request is rejected before the downstream handler owns the
					// body. Close it here so a rejected upload cannot keep a socket or
					// other transport resource alive until the server reaps it.
					_ = body.Close()
					writeCapacity(writer, request)
					return
				}
				admitted.held = reserve
				admitted.declared = true
			}
			request.Body = admitted
			request = request.WithContext(context.WithValue(request.Context(), bodyAdmissionContextKey{}, admitted))
			// OpenAPI validation is allowed to close and replace request.Body
			// before the generated handler decodes it. Keep the byte lease at the
			// middleware scope until ReleaseAdmission or response completion so
			// replacement cannot release capacity before intake finishes, and close
			// the original body even when the downstream stack replaces it.
			defer func() {
				admitted.releaseCapacity()
				_ = admitted.Close()
			}()
			next.ServeHTTP(writer, request)
		})
	}, nil
}

func (admission *BodyAdmission) tryAcquire(size int64) bool {
	if size <= 0 {
		return true
	}
	for {
		current := admission.inFlight.Load()
		if current > admission.limit-size {
			return false
		}
		if admission.inFlight.CompareAndSwap(current, current+size) {
			return true
		}
	}
}

func (admission *BodyAdmission) tryAcquireUpTo(size int64) int64 {
	if size <= 0 {
		return 0
	}
	for {
		current := admission.inFlight.Load()
		available := admission.limit - current
		if available <= 0 {
			return 0
		}
		if size > available {
			size = available
		}
		if admission.inFlight.CompareAndSwap(current, current+size) {
			return size
		}
	}
}

func (admission *BodyAdmission) release(size int64) {
	if size > 0 {
		admission.inFlight.Add(-size)
	}
}

type admittedBody struct {
	mu        sync.Mutex
	source    io.ReadCloser
	admission *BodyAdmission
	held      int64
	read      int64
	declared  bool
	released  bool
	closeOnce sync.Once
}

func (body *admittedBody) releaseCapacity() {
	if body == nil {
		return
	}
	body.mu.Lock()
	held := body.held
	body.held = 0
	body.released = true
	body.mu.Unlock()
	body.admission.release(held)
}

func (body *admittedBody) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	body.mu.Lock()
	released := body.released
	declared := body.declared
	readSoFar := body.read
	body.mu.Unlock()
	if released {
		_ = body.Close()
		return 0, io.EOF
	}
	if declared {
		count, err := body.source.Read(buffer)
		if count < 0 || count > len(buffer) {
			_ = body.Close()
			return 0, fmt.Errorf("request body Reader returned invalid count %d", count)
		}
		return count, err
	}
	remaining := body.admission.maxRequestBody - readSoFar
	if remaining <= 0 {
		return 0, &http.MaxBytesError{Limit: body.admission.maxRequestBody}
	}
	if int64(len(buffer)) > remaining {
		buffer = buffer[:remaining]
	}
	reserved := body.admission.tryAcquireUpTo(int64(len(buffer)))
	if reserved == 0 {
		// No handler can make progress while this request is over the process
		// byte budget. Close the source immediately; the middleware defer still
		// releases any bytes acquired by earlier reads.
		_ = body.Close()
		return 0, ErrBodyAdmissionCapacity
	}
	count, err := body.source.Read(buffer[:reserved])
	if count < 0 || int64(count) > reserved {
		body.admission.release(reserved)
		_ = body.Close()
		return 0, fmt.Errorf("request body Reader returned invalid count %d", count)
	}
	if int64(count) < reserved {
		body.admission.release(reserved - int64(count))
	}
	if count > 0 {
		body.mu.Lock()
		if body.released {
			body.mu.Unlock()
			body.admission.release(int64(count))
		} else {
			body.held += int64(count)
			body.read += int64(count)
			body.mu.Unlock()
		}
	}
	return count, err
}

func (body *admittedBody) Close() error {
	var err error
	body.closeOnce.Do(func() {
		err = body.source.Close()
	})
	return err
}

// ExposeRequestID mirrors the server-generated request identity on every
// protocol response that reaches the shared middleware chain.
func ExposeRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("x-request-id", RequestID(request.Context()))
		next.ServeHTTP(writer, request)
	})
}

func RequestID(ctx context.Context) string {
	if id := middleware.GetReqID(ctx); id != "" {
		return id
	}
	return "unknown"
}
