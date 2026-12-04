package custom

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

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

const (
	defaultMaxConcurrentRequests       = 0
	defaultMaxRequestBodyBytes   int64 = 1 << 20
	defaultMaxBodyInFlightBytes  int64 = 64 << 20
)

// HandlerOptions bounds the custom protocol adapter independently from the
// durable Job and Provider limits. Admission is process-local and should be
// shared with the built-in client adapters when they serve the same listener.
type HandlerOptions struct {
	MaxConcurrentRequests       int
	MaxRequestBodyBytes         int64
	MaxRequestBodyInFlightBytes int64
	Admission                   *clienthttp.Admission
	BodyAdmission               *clienthttp.BodyAdmission
}

// Handler is a small HTTP adapter around the common Intake, Job Control, and
// Native Bridge modules. It deliberately contains no persistence or provider
// logic, so a future PostgreSQL-backed Client Template catalog can replace the
// current in-memory catalog without changing this request path.
type Handler struct {
	creator    intake.Creator
	controller jobcontrol.Controller
	waiter     *nativebridge.Waiter
	catalog    Catalog
	logger     *slog.Logger
	serve      http.Handler
}

// Adapter is retained as a descriptive alias for callers that use the same
// naming convention as the OpenAI and Gemini adapters.
type Adapter = Handler

// NewHandler builds the custom Client Protocol HTTP adapter. The argument
// order mirrors the execution seams used by the other inbound adapters:
// Intake, Job Control, Native Bridge, Client Template Catalog, authenticator,
// then logger.
func NewHandler(
	creator intake.Creator,
	controller jobcontrol.Controller,
	waiter *nativebridge.Waiter,
	catalog Catalog,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	suppliedOptions ...HandlerOptions,
) (http.Handler, error) {
	if creator == nil || controller == nil || waiter == nil {
		return nil, errors.New("Intake, Job Control, and Native Bridge Modules are required")
	}
	if catalog == nil {
		return nil, errors.New("Client Template catalog is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one custom Client Template handler options value is allowed")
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
		return nil, errors.New("custom Client Template HTTP concurrency must not be negative and body limits must be positive")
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

	handler := &Handler{
		creator:    creator,
		controller: controller,
		waiter:     waiter,
		catalog:    catalog,
		logger:     logger,
	}
	authentication, err := clienthttp.BearerAuthentication(authenticator, logger, func(writer http.ResponseWriter, request *http.Request, failure clienthttp.AuthFailure) {
		if failure == clienthttp.AuthFailureUnauthorized {
			handler.writeError(writer, request, http.StatusUnauthorized, "invalid_client_key", "Missing, invalid, or disabled Client Key", "authentication_error", "", false, 0)
			return
		}
		handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0)
	})
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		handler.writeError(writer, request, http.StatusServiceUnavailable, "intake_capacity_exhausted", "Job intake is temporarily at capacity", "server_error", "", true, 1)
	})
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bodyAdmission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		handler.writeError(writer, request, http.StatusServiceUnavailable, "request_body_capacity_exhausted", "Request body processing is temporarily at capacity", "server_error", "", true, 1)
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
	return clienthttp.ForProtocol(intake.ClientProtocolCustom, handler), nil
}

// NewAdapter is a convenience alias for code that names protocol adapters
// explicitly. It has the same contract as NewHandler.
func NewAdapter(
	creator intake.Creator,
	controller jobcontrol.Controller,
	waiter *nativebridge.Waiter,
	catalog Catalog,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	suppliedOptions ...HandlerOptions,
) (http.Handler, error) {
	return NewHandler(creator, controller, waiter, catalog, authenticator, logger, suppliedOptions...)
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.serve == nil {
		writeStandaloneError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0)
		return
	}
	handler.serve.ServeHTTP(writer, request)
}

type customRoute struct {
	revision string
	jobID    string
	action   routeAction
}

type routeAction uint8

const (
	routeCreate routeAction = iota + 1
	routeGet
	routeCancel
)

func parseCustomRoute(path string, method string) (customRoute, bool) {
	route, ok := parseCustomRouteShape(path)
	if !ok {
		return customRoute{}, false
	}
	switch {
	case route.action == routeCreate && method == http.MethodPost:
		return route, true
	case route.action == routeGet && method == http.MethodGet:
		return route, true
	case route.action == routeCancel && method == http.MethodPost:
		return route, true
	default:
		return customRoute{}, false
	}
}

// parseCustomRouteShape validates only the resource shape and dynamic
// segments. Keeping this separate from method matching lets the HTTP adapter
// distinguish a malformed/unknown path (404) from a valid resource called with
// the wrong method (405).
func parseCustomRouteShape(path string) (customRoute, bool) {
	const prefix = "/v1/custom/"
	if !strings.HasPrefix(path, prefix) {
		return customRoute{}, false
	}
	parts := strings.Split(strings.TrimPrefix(path, prefix), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] != "jobs" {
		return customRoute{}, false
	}
	route := customRoute{revision: parts[0]}
	switch {
	case len(parts) == 2:
		route.action = routeCreate
	case len(parts) == 3 && parts[2] != "":
		route.action = routeGet
	case len(parts) == 4 && parts[2] != "" && parts[3] == "cancel":
		route.action = routeCancel
	default:
		return customRoute{}, false
	}
	if !validRouteSegment(route.revision) {
		return customRoute{}, false
	}
	if route.action != routeCreate && !validRouteSegment(parts[2]) {
		return customRoute{}, false
	}
	if route.action != routeCreate {
		route.jobID = parts[2]
	}
	return route, true
}

func allowedMethods(route customRoute) string {
	switch route.action {
	case routeCreate:
		return http.MethodPost
	case routeGet:
		return http.MethodGet
	case routeCancel:
		return http.MethodPost
	default:
		return ""
	}
}

func validRouteSegment(value string) bool {
	if value == "" || value == "." || value == ".." || len(value) > 256 {
		return false
	}
	return !strings.ContainsAny(value, "/\\%?#\x00\r\n\t")
}

func (handler *Handler) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	route, ok := parseCustomRoute(request.URL.Path, request.Method)
	if !ok {
		// A valid resource shape with an unsupported method is a method error;
		// malformed paths remain not-found responses.
		if shape, shapeOK := parseCustomRouteShape(request.URL.Path); shapeOK {
			if allow := allowedMethods(shape); allow != "" {
				writer.Header().Set("Allow", allow)
			}
			handler.writeError(writer, request, http.StatusMethodNotAllowed, "method_not_allowed", "The custom Client Template route does not support this method", "invalid_request_error", "", false, 0)
			return
		}
		handler.writeError(writer, request, http.StatusNotFound, "route_not_found", "The requested route was not found", "invalid_request_error", "", false, 0)
		return
	}
	template, createAllowed, found := handler.catalog.ResolveForIntake(route.revision)
	if !found || template == nil {
		handler.writeError(writer, request, http.StatusNotFound, "template_not_found", "The requested Client Template revision was not found", "invalid_request_error", "template_revision", false, 0)
		return
	}
	principal, found := clienthttp.Principal(request.Context())
	if !found {
		handler.writeError(writer, request, http.StatusUnauthorized, "invalid_client_key", "Client Key is invalid", "authentication_error", "", false, 0)
		return
	}
	switch route.action {
	case routeCreate:
		if !createAllowed {
			handler.writeError(writer, request, http.StatusNotFound, "template_not_found", "The requested Client Template revision was not found", "invalid_request_error", "template_revision", false, 0)
			return
		}
		handler.create(writer, request, principal, template)
	case routeGet:
		handler.get(writer, request, principal, template, route.jobID)
	case routeCancel:
		handler.cancel(writer, request, principal, template, route.jobID)
	default:
		handler.writeError(writer, request, http.StatusNotFound, "route_not_found", "The requested route was not found", "invalid_request_error", "", false, 0)
	}
}

func (handler *Handler) create(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, template *Template) {
	body, err := decodeJSONObject(request)
	if err != nil {
		handler.writeDecodeError(writer, request, err)
		return
	}
	command, err := template.MapRequest(body, clienthttp.NewSubmissionID("cus_"))
	if err != nil {
		handler.writeCommandError(writer, request, err)
		return
	}
	var reservation *nativebridge.Reservation
	var accepted intake.CreateResult
	// The compiled response template fixes the format independently of a
	// caller's optional delivery field.
	switch template.Projection() {
	case ProjectionURL:
		command.Delivery = intake.DeliveryURL
	case ProjectionBase64:
		command.Delivery = intake.DeliveryBase64
	}
	if template.Mode() == ModeAsync {
		// Async templates return after durable acceptance and do not consume the
		// bounded native response wait pool.
		accepted, err = handler.creator.CreateJob(request.Context(), principal, command)
		if accepted.Job.ID != "" {
			clienthttp.BindExchangeJob(request.Context(), accepted.Job.ID)
		}
	} else {
		// Reserve synchronous presentation capacity before creating a durable Job.
		accepted, reservation, err = nativebridge.AcceptJob(request.Context(), handler.creator, handler.waiter, principal, command)
	}
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			message := "Native response wait capacity is temporarily exhausted; no new Job was accepted"
			if accepted.Job.ID != "" {
				message = "Native response wait capacity is temporarily exhausted; the Job continues"
			}
			handler.writeErrorWithJob(writer, request, http.StatusServiceUnavailable, "sync_wait_capacity_exhausted", message, "server_error", "", true, 1, accepted.Job.ID)
			return
		}
		handler.writeCommandError(writer, request, err)
		return
	}
	jobID := accepted.Job.ID
	acceptedJob := jobcontrol.Job{Snapshot: accepted.Job}
	if template.Mode() == ModeAsync {
		payload, renderErr := handler.render(template, PhaseAccepted, acceptedJob, principal, request)
		if renderErr != nil {
			handler.renderFailure(request, template, jobID, renderErr)
			handler.writeErrorWithJob(writer, request, http.StatusInternalServerError, "template_render_failed", "The Client Template response could not be rendered", "server_error", "", false, 0, jobID)
			return
		}
		handler.writePayload(writer, request, template.ResponseStatus(PhaseAccepted), payload, template, jobID, false)
		return
	}

	// The durable queue intent exists. Release short request admission before
	// entering the separate bounded wait pool so slow providers cannot starve
	// new submissions.
	clienthttp.ReleaseAdmission(request.Context())
	defer reservation.Release()
	current, waitErr := reservation.Wait(request.Context(), principal, template.clientProtocolIdentity(), jobID)
	if waitErr != nil {
		switch {
		case errors.Is(waitErr, nativebridge.ErrCapacity), errors.Is(waitErr, nativebridge.ErrTimeout):
			payload, renderErr := handler.render(template, PhasePending, acceptedJob, principal, request)
			if renderErr != nil {
				handler.renderFailure(request, template, jobID, renderErr)
				handler.writeErrorWithJob(writer, request, http.StatusInternalServerError, "template_render_failed", "The Client Template response could not be rendered", "server_error", "", false, 0, jobID)
				return
			}
			handler.writePayload(writer, request, template.ResponseStatus(PhasePending), payload, template, jobID, true)
			return
		case errors.Is(waitErr, context.Canceled), errors.Is(waitErr, context.DeadlineExceeded):
			return
		default:
			handler.logger.Error("custom Client Template native wait failed", "request_id", clienthttp.RequestID(request.Context()), "job_id", jobID, "error", waitErr)
			handler.writeErrorWithJob(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0, jobID)
			return
		}
	}
	handler.writeJobPhase(writer, request.WithContext(reservation.ProjectionContext(request.Context())), principal, template, current, true)
}

func (handler *Handler) get(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, template *Template, jobID string) {
	current, err := handler.controller.GetJob(request.Context(), principal, template.clientProtocolIdentity(), jobID)
	if err != nil {
		handler.writeControlError(writer, request, err, jobID)
		return
	}
	handler.writeJobPhase(writer, request, principal, template, current, false)
}

func (handler *Handler) cancel(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, template *Template, jobID string) {
	current, err := handler.controller.CancelJob(request.Context(), principal, template.clientProtocolIdentity(), jobID)
	if err != nil {
		handler.writeControlError(writer, request, err, jobID)
		return
	}
	handler.writeJobPhase(writer, request, principal, template, current, false)
}

func (handler *Handler) writeJobPhase(writer http.ResponseWriter, request *http.Request, principal intake.AuthenticatedClient, template *Template, current jobcontrol.Job, fromCreate bool) {
	phase := phaseForStatus(current.Snapshot.Status)
	payload, err := handler.render(template, phase, current, principal, request)
	if err != nil {
		handler.renderFailure(request, template, current.Snapshot.ID, err)
		handler.writeErrorWithJob(writer, request, http.StatusInternalServerError, "template_render_failed", "The Client Template response could not be rendered", "server_error", "", false, 0, current.Snapshot.ID)
		return
	}
	pending := phase == PhasePending
	if fromCreate && phase == PhaseAccepted {
		pending = false
	}
	handler.writePayload(writer, request, template.ResponseStatus(phase), payload, template, current.Snapshot.ID, pending)
}

func phaseForStatus(status job.Status) Phase {
	switch status {
	case job.StatusSucceeded:
		return PhaseSucceeded
	case job.StatusFailed:
		return PhaseFailed
	case job.StatusCanceled:
		return PhaseCanceled
	default:
		return PhasePending
	}
}

func (handler *Handler) render(template *Template, phase Phase, source jobcontrol.Job, principal intake.AuthenticatedClient, request *http.Request) ([]byte, error) {
	artifacts := source.Artifacts
	if phase == PhaseSucceeded {
		projection := jobcontrol.Projection(template.Projection())
		projected, err := handler.controller.ListArtifacts(request.Context(), principal, template.clientProtocolIdentity(), source.Snapshot.ID, projection)
		if err != nil {
			// A Controller may return a partially materialized projection together
			// with an error. Release it here too so process-wide projection budgets
			// cannot be stranded by a failed response.
			projected.Release()
			return nil, err
		}
		defer projected.Release()
		artifacts = projected.Artifacts
	}
	source.Artifacts = artifacts
	return template.Render(phase, source, artifacts, clienthttp.RequestID(request.Context()))
}

func (handler *Handler) writePayload(writer http.ResponseWriter, request *http.Request, status int, payload []byte, template *Template, jobID string, pending bool) {
	if status < 100 || status > 599 {
		status = http.StatusOK
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("x-request-id", clienthttp.RequestID(request.Context()))
	if jobID != "" {
		writer.Header().Set("Location", customJobLocation(template.Revision(), jobID))
		writer.Header().Set("X-Media2API-Job-ID", jobID)
	}
	if pending {
		writer.Header().Set("Retry-After", "1")
	}
	writer.WriteHeader(status)
	_, _ = writer.Write(payload)
}

func customJobLocation(revision, jobID string) string {
	return "/v1/custom/" + revision + "/jobs/" + jobID
}

func decodeJSONObject(request *http.Request) (map[string]any, error) {
	if request.Body == nil {
		return nil, errors.New("request body is required")
	}
	decoder := json.NewDecoder(request.Body)
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return nil, errors.New("request body contains trailing JSON")
		}
		return nil, err
	}
	if body == nil {
		return nil, errors.New("request body must be a JSON object")
	}
	return body, nil
}

func (handler *Handler) writeDecodeError(writer http.ResponseWriter, request *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		handler.writeError(writer, request, http.StatusRequestEntityTooLarge, "request_too_large", "Request body exceeds the custom Client Template JSON limit", "invalid_request_error", "", false, 0)
		return
	}
	if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
		handler.writeError(writer, request, http.StatusServiceUnavailable, "request_body_capacity_exhausted", "Request body processing is temporarily at capacity", "server_error", "", true, 1)
		return
	}
	handler.writeError(writer, request, http.StatusBadRequest, "invalid_request", "Request body must be a valid JSON object", "invalid_request_error", "", false, 0)
}

func (handler *Handler) writeCommandError(writer http.ResponseWriter, request *http.Request, err error) {
	if fault, ok := intake.FaultFrom(err); ok {
		status := clienthttp.IntakeFaultStatus(fault.Kind)
		typ := "invalid_request_error"
		retryable := false
		switch fault.Kind {
		case intake.FaultUnauthorized:
			typ = "authentication_error"
		case intake.FaultConflict:
			typ = "conflict_error"
		case intake.FaultUnprocessable:
			typ = "policy_error"
		case intake.FaultRateLimited:
			typ, retryable = "rate_limit_error", true
		case intake.FaultUnavailable:
			typ, retryable = "server_error", true
		}
		handler.writeError(writer, request, status, fault.Code, fault.Message, typ, fault.Param, retryable, retryAfterSeconds(fault.RetryAfter))
		return
	}
	if errors.Is(err, ErrTemplateNotFound) {
		handler.writeError(writer, request, http.StatusNotFound, "template_not_found", "The requested Client Template revision was not found", "invalid_request_error", "template_revision", false, 0)
		return
	}
	handler.logger.Error("custom Client Template Intake failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
	handler.writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0)
}

func (handler *Handler) writeControlError(writer http.ResponseWriter, request *http.Request, err error, jobID string) {
	if errors.Is(err, jobcontrol.ErrNotFound) {
		handler.writeErrorWithJob(writer, request, http.StatusNotFound, "job_not_found", "Job was not found", "invalid_request_error", "job_id", false, 0, jobID)
		return
	}
	handler.logger.Error("custom Client Template Job Control failed", "request_id", clienthttp.RequestID(request.Context()), "job_id", jobID, "error", err)
	handler.writeErrorWithJob(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0, jobID)
}

func (handler *Handler) renderFailure(request *http.Request, template *Template, jobID string, err error) {
	if errors.Is(err, jobcontrol.ErrProjectionTooLarge) {
		handler.logger.Warn("custom Client Template artifact projection exceeded limits", "request_id", clienthttp.RequestID(request.Context()), "template_revision", template.Revision(), "job_id", jobID)
		return
	}
	handler.logger.Error("custom Client Template response rendering failed", "request_id", clienthttp.RequestID(request.Context()), "template_revision", template.Revision(), "job_id", jobID, "error", err)
}

func (handler *Handler) writeError(writer http.ResponseWriter, request *http.Request, status int, code, message, typ, param string, retryable bool, retryAfter int) {
	writeStandaloneError(writer, request, status, code, message, typ, param, retryable, retryAfter)
}

func (handler *Handler) writeErrorWithJob(writer http.ResponseWriter, request *http.Request, status int, code, message, typ, param string, retryable bool, retryAfter int, jobID string) {
	if jobID != "" {
		writer.Header().Set("Location", customJobLocation(routeRevision(request.URL.Path), jobID))
		writer.Header().Set("X-Media2API-Job-ID", jobID)
	}
	handler.writeError(writer, request, status, code, message, typ, param, retryable, retryAfter)
}

func routeRevision(path string) string {
	const prefix = "/v1/custom/"
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(path, prefix), "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

type errorEnvelope struct {
	Error     errorBody `json:"error"`
	RequestID string    `json:"request_id"`
}

type errorBody struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Type              string `json:"type"`
	Param             string `json:"param,omitempty"`
	Retryable         bool   `json:"retryable"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func writeStandaloneError(writer http.ResponseWriter, request *http.Request, status int, code, message, typ, param string, retryable bool, retryAfter int) {
	if status < 100 || status > 599 {
		status = http.StatusInternalServerError
	}
	requestID := "unknown"
	if request != nil {
		requestID = clienthttp.RequestID(request.Context())
	}
	body := errorEnvelope{Error: errorBody{Code: code, Message: message, Type: typ, Param: param, Retryable: retryable, RetryAfterSeconds: retryAfter}, RequestID: requestID}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("x-request-id", requestID)
	if retryAfter > 0 {
		writer.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
	}
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body)
}

func retryAfterSeconds(duration time.Duration) int {
	if duration <= 0 {
		return 0
	}
	seconds := duration / time.Second
	if duration%time.Second != 0 {
		seconds++
	}
	maxInt := int64(^uint(0) >> 1)
	if int64(seconds) > maxInt {
		return int(maxInt)
	}
	return int(seconds)
}
