// Package artifactingressin exposes the small, streaming Input Artifact
// upload surface. It intentionally does not know about Jobs or provider
// protocols: callers receive an Artifact ID and can use it in any Client
// Protocol that supports canonical input references.
package artifactingressin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const (
	defaultMaxConcurrentRequests = 0
	defaultCreateBodyBytes       = 16 << 10
	defaultContentBodyBytes      = 96 << 20
	ingressIdempotencyScope      = "/v1/artifacts/ingress"
)

type HandlerOptions struct {
	MaxConcurrentRequests int
	MaxCreateBodyBytes    int64
	MaxContentBodyBytes   int64
	Admission             *clienthttp.Admission
}

type Handler struct {
	manager artifactingress.Manager
	logger  *slog.Logger
	options HandlerOptions
}

func NewHandler(
	manager artifactingress.Manager,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	suppliedOptions ...HandlerOptions,
) (http.Handler, error) {
	if manager == nil {
		return nil, errors.New("Artifact Ingress Module is required")
	}
	if authenticator == nil {
		return nil, errors.New("Client Key authenticator is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one Artifact Ingress handler options value is allowed")
	}
	options := HandlerOptions{
		MaxConcurrentRequests: defaultMaxConcurrentRequests,
		MaxCreateBodyBytes:    defaultCreateBodyBytes,
		MaxContentBodyBytes:   defaultContentBodyBytes,
	}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
		if options.MaxConcurrentRequests == 0 {
			options.MaxConcurrentRequests = defaultMaxConcurrentRequests
		}
		if options.MaxCreateBodyBytes == 0 {
			options.MaxCreateBodyBytes = defaultCreateBodyBytes
		}
		if options.MaxContentBodyBytes == 0 {
			options.MaxContentBodyBytes = defaultContentBodyBytes
		}
	}
	if options.MaxConcurrentRequests < 0 || options.MaxCreateBodyBytes < 1 || options.MaxContentBodyBytes < options.MaxCreateBodyBytes {
		return nil, errors.New("Artifact Ingress handler limits are invalid")
	}
	admission := options.Admission
	var err error
	if admission == nil {
		admission, err = clienthttp.NewAdmission(options.MaxConcurrentRequests)
		if err != nil {
			return nil, err
		}
	}
	authentication, err := clienthttp.BearerAuthentication(authenticator, logger, func(writer http.ResponseWriter, request *http.Request, failure clienthttp.AuthFailure) {
		if failure == clienthttp.AuthFailureUnauthorized {
			writeError(writer, request, http.StatusUnauthorized, apiError{
				Code: "invalid_client_key", Message: "Missing, invalid, or disabled Client Key", Type: "authentication_error",
			})
			return
		}
		writeError(writer, request, http.StatusInternalServerError, apiError{Code: "internal_error", Message: "An unexpected server failure occurred", Type: "server_error"})
	})
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Retry-After", "1")
		writeError(writer, request, http.StatusServiceUnavailable, apiError{
			Code: "artifact_ingress_capacity_exhausted", Message: "Artifact Ingress is temporarily at capacity", Type: "server_error", Retryable: true, RetryAfterSeconds: 1,
		})
	})
	if err != nil {
		return nil, err
	}
	adapter := &Handler{manager: manager, logger: logger, options: options}
	router := chi.NewRouter()
	router.Use(clienthttp.ExposeRequestID)
	router.Use(authentication)
	router.Use(capacity)
	router.Post("/v1/artifacts/ingress", adapter.create)
	router.Get("/v1/artifacts/ingress/{session_id}", adapter.get)
	router.Put("/v1/artifacts/ingress/{session_id}/content", adapter.upload)
	return router, nil
}

type createRequest struct {
	MediaKind string `json:"media_kind"`
	MediaType string `json:"media_type"`
	Encoding  string `json:"encoding"`
}

type sessionResponse struct {
	ID                string `json:"session_id"`
	ArtifactID        string `json:"artifact_id"`
	Status            string `json:"status"`
	Encoding          string `json:"encoding"`
	MediaKind         string `json:"media_kind"`
	MediaType         string `json:"media_type"`
	MaxBytes          int64  `json:"max_bytes"`
	SizeBytes         int64  `json:"size_bytes,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	ChecksumSHA256    string `json:"checksum_sha256,omitempty"`
	ExpiresAt         string `json:"expires_at"`
	ArtifactExpiresAt string `json:"artifact_expires_at"`
	UploadURL         string `json:"upload_url"`
}

type createResponse struct {
	Object  string          `json:"object"`
	Session sessionResponse `json:"session"`
}

type apiError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Type              string `json:"type"`
	Param             string `json:"param,omitempty"`
	Retryable         bool   `json:"retryable,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

type errorEnvelope struct {
	Error     apiError `json:"error"`
	RequestID string   `json:"request_id"`
}

func (handler *Handler) create(writer http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(writer, request.Body, handler.options.MaxCreateBodyBytes)
	var body createRequest
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(writer, request, http.StatusRequestEntityTooLarge, apiError{Code: "request_too_large", Message: "Ingress creation body exceeds the byte limit", Type: "invalid_request_error"})
			return
		}
		writeError(writer, request, http.StatusBadRequest, apiError{Code: "invalid_request", Message: "Ingress creation body is invalid", Type: "invalid_request_error"})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(writer, request, http.StatusRequestEntityTooLarge, apiError{Code: "request_too_large", Message: "Ingress creation body exceeds the byte limit", Type: "invalid_request_error"})
			return
		}
		writeError(writer, request, http.StatusBadRequest, apiError{Code: "invalid_request", Message: "Ingress creation body must contain one JSON object", Type: "invalid_request_error"})
		return
	}
	result, err := handler.manager.CreateSession(request.Context(), principal(request), artifactingress.CreateCommand{
		IdempotencyScope: ingressIdempotencyScope,
		Encoding:         artifactingress.Encoding(strings.ToUpper(strings.TrimSpace(body.Encoding))),
		MediaKind:        media.Kind(strings.ToLower(strings.TrimSpace(body.MediaKind))),
		MediaType:        strings.TrimSpace(body.MediaType),
	})
	if err != nil {
		handler.writeManagerError(writer, request, err)
		return
	}
	location := "/v1/artifacts/ingress/" + result.Session.ID
	writer.Header().Set("Location", location)
	writeJSON(writer, http.StatusCreated, createResponse{Object: "artifact_ingress_session", Session: toSessionResponse(result.Session)})
}

func (handler *Handler) get(writer http.ResponseWriter, request *http.Request) {
	sessionID := chi.URLParam(request, "session_id")
	session, err := handler.manager.GetSession(request.Context(), principal(request), sessionID)
	if err != nil {
		handler.writeManagerError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, struct {
		Object  string          `json:"object"`
		Session sessionResponse `json:"session"`
	}{Object: "artifact_ingress_session", Session: toSessionResponse(session)})
}

func (handler *Handler) upload(writer http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(writer, request.Body, handler.options.MaxContentBodyBytes)
	session, err := handler.manager.Upload(request.Context(), principal(request), artifactingress.UploadCommand{
		SessionID: chi.URLParam(request, "session_id"), Body: request.Body,
	})
	if err != nil {
		handler.writeManagerError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, struct {
		Object  string          `json:"object"`
		Session sessionResponse `json:"session"`
	}{Object: "artifact_ingress_session", Session: toSessionResponse(session)})
}

func principal(request *http.Request) intake.AuthenticatedClient {
	value, _ := clienthttp.Principal(request.Context())
	return value
}

func toSessionResponse(session artifactingress.Session) sessionResponse {
	mediaType := session.MediaType
	if mediaType == "" {
		mediaType = session.DeclaredMediaType
	}
	return sessionResponse{
		ID: session.ID, ArtifactID: session.ArtifactID, Status: string(session.Status),
		Encoding: string(session.Encoding), MediaKind: string(session.MediaKind), MediaType: mediaType,
		MaxBytes: session.MaxBytes, SizeBytes: session.SizeBytes, Width: session.Width, Height: session.Height,
		ChecksumSHA256: checksumString(session.ChecksumSHA256), ExpiresAt: session.ExpiresAt.UTC().Format(time.RFC3339Nano),
		ArtifactExpiresAt: session.ArtifactExpiresAt.UTC().Format(time.RFC3339Nano),
		UploadURL:         "/v1/artifacts/ingress/" + session.ID + "/content",
	}
}

func (handler *Handler) writeManagerError(writer http.ResponseWriter, request *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(writer, request, http.StatusRequestEntityTooLarge, apiError{Code: "request_too_large", Message: "Input Artifact body exceeds the HTTP byte limit", Type: "invalid_request_error", Param: "body"})
		return
	}
	if errors.Is(err, artifactingress.ErrNotFound) {
		writeError(writer, request, http.StatusNotFound, apiError{Code: "ingress_session_not_found", Message: "Artifact Ingress Session was not found", Type: "invalid_request_error"})
		return
	}
	if errors.Is(err, artifactingress.ErrExpired) {
		writeError(writer, request, http.StatusGone, apiError{Code: "ingress_session_expired", Message: "Artifact Ingress Session has expired", Type: "invalid_request_error"})
		return
	}
	if fault, ok := artifactingress.FaultFrom(err); ok {
		status := http.StatusInternalServerError
		switch fault.Kind {
		case artifactingress.FaultBadRequest:
			status = http.StatusBadRequest
		case artifactingress.FaultConflict:
			status = http.StatusConflict
		case artifactingress.FaultTooLarge:
			status = http.StatusRequestEntityTooLarge
		case artifactingress.FaultUnprocessable:
			status = http.StatusUnprocessableEntity
		case artifactingress.FaultExpired:
			status = http.StatusGone
		case artifactingress.FaultUnavailable:
			status = http.StatusServiceUnavailable
		}
		retryable := fault.Kind == artifactingress.FaultUnavailable
		response := apiError{Code: fault.Code, Message: fault.Message, Type: faultType(fault.Kind), Param: fault.Param, Retryable: retryable}
		if retryable {
			response.RetryAfterSeconds = 2
			writer.Header().Set("Retry-After", "2")
		}
		writeError(writer, request, status, response)
		return
	}
	if errors.Is(err, artifactingress.ErrStateConflict) {
		writeError(writer, request, http.StatusConflict, apiError{Code: "ingress_state_conflict", Message: "Artifact Ingress Session changed concurrently; retry the operation", Type: "conflict_error", Retryable: true})
		return
	}
	handler.logger.Error("Artifact Ingress request failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
	writeError(writer, request, http.StatusInternalServerError, apiError{Code: "internal_error", Message: "An unexpected server failure occurred", Type: "server_error"})
}

func faultType(kind artifactingress.FaultKind) string {
	switch kind {
	case artifactingress.FaultConflict:
		return "conflict_error"
	case artifactingress.FaultUnavailable:
		return "server_error"
	case artifactingress.FaultUnprocessable:
		return "policy_error"
	case artifactingress.FaultTooLarge:
		return "invalid_request_error"
	default:
		return "invalid_request_error"
	}
}

func checksumString(value [32]byte) string {
	if value == ([32]byte{}) {
		return ""
	}
	return fmt.Sprintf("%x", value[:])
}

func writeError(writer http.ResponseWriter, request *http.Request, status int, body apiError) {
	requestID := clienthttp.RequestID(request.Context())
	_ = clienthttp.WriteJSONError(writer, status, errorEnvelope{Error: body, RequestID: requestID}, requestID, body.RetryAfterSeconds, "")
}

func writeJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body)
}
