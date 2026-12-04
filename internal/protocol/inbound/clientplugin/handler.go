// Package clientplugin mounts one trusted public Client Protocol bridge on a
// host-owned HTTP prefix. The bridge owns only decoding/rendering; Intake,
// Job Control, authentication, admission, and synchronous waiting remain
// host concerns.
package clientplugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/sdk/plugin"
)

const (
	defaultMaxConcurrentRequests = 0
	defaultMaxRequestBodyBytes   = int64(1 << 20)
	defaultMaxBodyInFlightBytes  = int64(64 << 20)
)

// HandlerOptions bounds a trusted Client Protocol route. Admission may be
// shared with the built-in adapters serving the same listener.
type HandlerOptions struct {
	MaxConcurrentRequests       int
	MaxRequestBodyBytes         int64
	MaxRequestBodyInFlightBytes int64
	Admission                   *clienthttp.Admission
	BodyAdmission               *clienthttp.BodyAdmission
}

// Handler is the host-owned HTTP adapter for one exact Client bridge.
type Handler struct {
	client     *pluginbridge.Client
	prefix     string
	creator    intake.Creator
	controller jobcontrol.Controller
	waiter     *nativebridge.Waiter
	logger     *slog.Logger
	serve      http.Handler
}

// ValidatePrefix accepts a route prefix that can be mounted in the host
// ServeMux. Prefix routes must end with a slash so a registration cannot
// accidentally claim a sibling path.
func ValidatePrefix(prefix string) error {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || !strings.HasPrefix(prefix, "/") || !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("Client Protocol route prefix must be an absolute path ending with /")
	}
	if len(prefix) > 512 || strings.ContainsAny(prefix, "\x00\r\n?#[\\]") {
		return fmt.Errorf("Client Protocol route prefix is invalid")
	}
	if prefix == "/" {
		return fmt.Errorf("Client Protocol route prefix cannot be /")
	}
	return nil
}

// NewHandler constructs a host adapter for one trusted Client bridge. The
// route supports POST creation on the registered prefix and durable GET/
// cancel operations under prefix + "jobs/{id}".
func NewHandler(
	client *pluginbridge.Client,
	prefix string,
	creator intake.Creator,
	controller jobcontrol.Controller,
	waiter *nativebridge.Waiter,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	suppliedOptions ...HandlerOptions,
) (http.Handler, error) {
	if client == nil || creator == nil || controller == nil || waiter == nil {
		return nil, errors.New("Client bridge, Intake, Job Control, and Native Bridge are required")
	}
	prefix = strings.TrimSpace(prefix)
	if err := ValidatePrefix(prefix); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one trusted Client Protocol handler options value is allowed")
	}
	options := HandlerOptions{
		MaxConcurrentRequests:       defaultMaxConcurrentRequests,
		MaxRequestBodyBytes:         defaultMaxRequestBodyBytes,
		MaxRequestBodyInFlightBytes: defaultMaxBodyInFlightBytes,
	}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
		if options.MaxConcurrentRequests == 0 {
			options.MaxConcurrentRequests = defaultMaxConcurrentRequests
		}
		if options.MaxRequestBodyBytes == 0 {
			options.MaxRequestBodyBytes = defaultMaxRequestBodyBytes
		}
		if options.MaxRequestBodyInFlightBytes == 0 {
			options.MaxRequestBodyInFlightBytes = defaultMaxBodyInFlightBytes
		}
	}
	if options.MaxConcurrentRequests < 0 || options.MaxRequestBodyBytes < 1 || options.MaxRequestBodyInFlightBytes < 1 {
		return nil, errors.New("trusted Client Protocol HTTP concurrency must not be negative and body limits must be positive")
	}
	admission := options.Admission
	var err error
	if admission == nil {
		admission, err = clienthttp.NewAdmission(options.MaxConcurrentRequests)
		if err != nil {
			return nil, err
		}
	}
	bodyAdmission := options.BodyAdmission
	if bodyAdmission != nil {
		bodyAdmission, err = bodyAdmission.WithRequestLimit(options.MaxRequestBodyBytes)
		if err != nil {
			return nil, err
		}
	} else {
		bodyAdmission, err = clienthttp.NewBodyAdmission(options.MaxRequestBodyInFlightBytes, options.MaxRequestBodyBytes)
		if err != nil {
			return nil, err
		}
	}
	handler := &Handler{client: client, prefix: prefix, creator: creator, controller: controller, waiter: waiter, logger: logger}
	authentication, err := clienthttp.BearerAuthentication(authenticator, logger, func(writer http.ResponseWriter, request *http.Request, failure clienthttp.AuthFailure) {
		if failure == clienthttp.AuthFailureUnauthorized {
			handler.writeError(writer, request, http.StatusUnauthorized, "invalid_client_key", "Missing, invalid, or disabled Client Key", true)
			return
		}
		handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", false)
	})
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		handler.writeError(writer, request, http.StatusServiceUnavailable, "intake_capacity_exhausted", "Job intake is temporarily at capacity", true)
	})
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bodyAdmission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		handler.writeError(writer, request, http.StatusServiceUnavailable, "request_body_capacity_exhausted", "Request body processing is temporarily at capacity", true)
	})
	if err != nil {
		return nil, err
	}
	var wrapped http.Handler = http.HandlerFunc(handler.serveHTTP)
	wrapped = clienthttp.ExposeRequestID(wrapped)
	wrapped = capacity(wrapped)
	wrapped = authentication(wrapped)
	wrapped = bodyCapacity(wrapped)
	wrapped = clienthttp.LimitRequestBody(options.MaxRequestBodyBytes)(wrapped)
	handler.serve = wrapped
	return clienthttp.ForProtocol(client.Identity().Protocol, handler), nil
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.serve == nil {
		(&Handler{}).writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", false)
		return
	}
	handler.serve.ServeHTTP(writer, request)
}

type route struct {
	action string
	jobID  string
}

func (handler *Handler) parseRoute(path, method string) (route, bool) {
	if handler == nil || !strings.HasPrefix(path, handler.prefix) {
		return route{}, false
	}
	suffix := strings.TrimPrefix(path, handler.prefix)
	suffix = strings.TrimPrefix(suffix, "/")
	parts := strings.Split(suffix, "/")
	if suffix == "" || (len(parts) == 1 && method == http.MethodPost && parts[0] != "jobs") {
		return route{action: "create"}, method == http.MethodPost
	}
	if len(parts) == 2 && parts[0] == "jobs" && validSegment(parts[1]) {
		return route{action: "get", jobID: parts[1]}, method == http.MethodGet
	}
	if len(parts) == 3 && parts[0] == "jobs" && validSegment(parts[1]) && parts[2] == "cancel" {
		return route{action: "cancel", jobID: parts[1]}, method == http.MethodPost
	}
	// Any other POST under the prefix is a plugin-defined creation path. This
	// lets a protocol expose /generate, /edit, etc. without changing Core.
	if method == http.MethodPost && len(parts) > 0 && parts[0] != "jobs" {
		for _, part := range parts {
			if !validSegment(part) {
				return route{}, false
			}
		}
		return route{action: "create"}, true
	}
	return route{}, false
}

func validSegment(value string) bool {
	if value == "" || value == "." || value == ".." || len(value) > 256 {
		return false
	}
	return !strings.ContainsAny(value, "\\%?#\x00\r\n\t")
}

func (handler *Handler) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	route, ok := handler.parseRoute(request.URL.Path, request.Method)
	if !ok {
		handler.writeError(writer, request, http.StatusNotFound, "route_not_found", "The requested route was not found", false)
		return
	}
	principal, ok := clienthttp.Principal(request.Context())
	if !ok {
		handler.writeError(writer, request, http.StatusUnauthorized, "invalid_client_key", "Client Key is invalid", true)
		return
	}
	switch route.action {
	case "create":
		handler.create(writer, request, principal)
	case "get":
		handler.get(writer, request, principal, route.jobID)
	case "cancel":
		handler.cancel(writer, request, principal, route.jobID)
	default:
		handler.writeError(writer, request, http.StatusNotFound, "route_not_found", "The requested route was not found", false)
	}
}

func (handler *Handler) create(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient) {
	result, err := handler.client.DecodeCommand(request.Context(), plugin.InboundRequest{
		Method: request.Method, Path: request.URL.Path, ContentType: request.Header.Get("Content-Type"), Body: request.Body,
	})
	if err != nil {
		handler.writeError(writer, request, http.StatusBadRequest, "invalid_request", "The Client Protocol request could not be decoded", false)
		return
	}
	// SDK renderers receive artifact identifiers and metadata. Declare their
	// actual capability even when the host gives them a built-in protocol name;
	// they cannot consume the native adapters' request-local URLs or bytes.
	semantics := result.Command.CanonicalRequest.DownstreamImageSemantics(intake.ClientProtocolCustom)
	result.Command.CanonicalRequest.ImageSemantics = &semantics
	var accepted intake.CreateResult
	var reservation *nativebridge.Reservation
	if strings.EqualFold(strings.TrimSpace(result.ResponseMode), "sync") {
		// Synchronous presentation capacity is reserved before Intake creates a
		// durable Job.
		accepted, reservation, err = nativebridge.AcceptJob(request.Context(), handler.creator, handler.waiter, principal, result.Command)
	} else {
		accepted, err = handler.creator.CreateJob(request.Context(), principal, result.Command)
		if accepted.Job.ID != "" {
			clienthttp.BindExchangeJob(request.Context(), accepted.Job.ID)
		}
	}
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			if accepted.Job.ID != "" {
				pending := jobcontrol.Job{Snapshot: accepted.Job}
				handler.render(writer, request, pending, true)
				return
			}
			handler.writeError(writer, request, http.StatusServiceUnavailable, "sync_wait_capacity_exhausted", "Native response wait capacity is temporarily exhausted; no new Job was accepted", true)
			return
		}
		handler.writeIntakeError(writer, request, err)
		return
	}
	jobID := accepted.Job.ID
	current := jobcontrol.Job{Snapshot: accepted.Job}
	if !strings.EqualFold(strings.TrimSpace(result.ResponseMode), "sync") {
		handler.render(writer, request, current, true)
		return
	}
	clienthttp.ReleaseAdmission(request.Context())
	defer reservation.Release()
	current, err = reservation.Wait(request.Context(), principal, handler.client.Identity(), jobID)
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) || errors.Is(err, nativebridge.ErrTimeout) {
			pending := jobcontrol.Job{Snapshot: accepted.Job}
			handler.render(writer, request, pending, true)
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", false)
		return
	}
	handler.render(writer, request, current, true)
}

func (handler *Handler) get(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, jobID string) {
	current, err := handler.controller.GetJob(request.Context(), principal, handler.client.Identity(), jobID)
	if err != nil {
		handler.writeControlError(writer, request, err)
		return
	}
	handler.render(writer, request, current, false)
}

func (handler *Handler) cancel(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, jobID string) {
	current, err := handler.controller.CancelJob(request.Context(), principal, handler.client.Identity(), jobID)
	if err != nil {
		handler.writeControlError(writer, request, err)
		return
	}
	handler.render(writer, request, current, false)
}

func (handler *Handler) render(writer http.ResponseWriter, request *http.Request, source jobcontrol.Job, fromCreate bool) {
	response, err := handler.client.RenderJob(request.Context(), source, source.Artifacts, nil)
	if err != nil {
		handler.logger.Error("trusted Client Protocol render failed", "request_id", clienthttp.RequestID(request.Context()), "job_id", source.Snapshot.ID, "error", err)
		handler.writeError(writer, request, http.StatusInternalServerError, "render_failed", "The Client Protocol response could not be rendered", false)
		return
	}
	defer func() { _ = response.Body.Close() }()
	status := response.StatusCode
	if fromCreate && source.Snapshot.Status.IsTerminal() && status == http.StatusAccepted {
		status = http.StatusOK
	}
	if status < 100 || status > 599 {
		status = http.StatusInternalServerError
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("X-Media2API-Job-ID", source.Snapshot.ID)
	writer.Header().Set("Location", handler.prefix+"jobs/"+source.Snapshot.ID)
	if !source.Snapshot.Status.IsTerminal() {
		writer.Header().Set("Retry-After", "1")
	}
	writer.WriteHeader(status)
	_, _ = io.Copy(writer, response.Body)
}

func (handler *Handler) writeIntakeError(writer http.ResponseWriter, request *http.Request, err error) {
	if fault, ok := intake.FaultFrom(err); ok {
		status := clienthttp.IntakeFaultStatus(fault.Kind)
		handler.writeError(writer, request, status, fault.Code, fault.Message, fault.RetryAfter > 0)
		return
	}
	handler.logger.Error("trusted Client Protocol Intake failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
	handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", false)
}

func (handler *Handler) writeControlError(writer http.ResponseWriter, request *http.Request, err error) {
	if errors.Is(err, jobcontrol.ErrNotFound) {
		handler.writeError(writer, request, http.StatusNotFound, "job_not_found", "Job was not found", false)
		return
	}
	handler.logger.Error("trusted Client Protocol Job Control failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
	handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", false)
}

type errorEnvelope struct {
	Error     errorBody `json:"error"`
	RequestID string    `json:"request_id"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (handler *Handler) writeError(writer http.ResponseWriter, request *http.Request, status int, code, message string, retryable bool) {
	requestID := clienthttp.RequestID(contextFromRequest(request))
	retryAfter := 0
	if retryable {
		retryAfter = 1
	}
	_ = clienthttp.WriteJSONError(writer, status, errorEnvelope{Error: errorBody{Code: code, Message: message, Retryable: retryable}, RequestID: requestID}, requestID, retryAfter, "")
}

func contextFromRequest(request *http.Request) context.Context {
	if request == nil {
		return context.Background()
	}
	return request.Context()
}

var _ http.Handler = (*Handler)(nil)
