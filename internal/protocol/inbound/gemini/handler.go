package geminiin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/getkin/kin-openapi/openapi3filter"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
)

const (
	defaultMaxConcurrentRequests  = 0
	defaultMaxRequestBodyBytes    = int64(172 << 20)
	defaultMaxBodyInFlightBytes   = int64(192 << 20)
	defaultMaxInlineArtifactBytes = int64(50 << 20)
	defaultMaxInlineTotalBytes    = int64(128 << 20)
)

type HandlerOptions struct {
	MaxConcurrentRequests       int
	MaxRequestBodyBytes         int64
	Admission                   *clienthttp.Admission
	BodyAdmission               *clienthttp.BodyAdmission
	MaxRequestBodyInFlightBytes int64
	InputIngress                artifactingress.Manager
	MaxInlineArtifactBytes      int64
	MaxInlineTotalBytes         int64
}

type Adapter struct {
	creator                intake.Creator
	controller             jobcontrol.Controller
	waiter                 *nativebridge.Waiter
	logger                 *slog.Logger
	inputIngress           artifactingress.Manager
	maxInlineArtifactBytes int64
	maxInlineTotalBytes    int64
}

func NewHandler(
	creator intake.Creator,
	controller jobcontrol.Controller,
	waiter *nativebridge.Waiter,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	suppliedOptions ...HandlerOptions,
) (http.Handler, error) {
	if creator == nil || controller == nil || waiter == nil {
		return nil, errors.New("Intake, Job Control, and Native Bridge Modules are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	options := HandlerOptions{
		MaxConcurrentRequests: defaultMaxConcurrentRequests,
		MaxRequestBodyBytes:   defaultMaxRequestBodyBytes,
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one Gemini Images handler options value is allowed")
	}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
	}
	if options.MaxRequestBodyInFlightBytes == 0 {
		options.MaxRequestBodyInFlightBytes = defaultMaxBodyInFlightBytes
	}
	if options.MaxInlineArtifactBytes == 0 {
		options.MaxInlineArtifactBytes = defaultMaxInlineArtifactBytes
	}
	if options.MaxInlineTotalBytes == 0 {
		options.MaxInlineTotalBytes = defaultMaxInlineTotalBytes
	}
	if options.MaxInlineArtifactBytes < 1 || options.MaxInlineTotalBytes < options.MaxInlineArtifactBytes {
		return nil, errors.New("Gemini inline image byte limits are invalid")
	}
	if options.MaxConcurrentRequests < 0 || options.MaxRequestBodyBytes < 1 {
		return nil, errors.New("Gemini Images HTTP concurrency must not be negative and body limit must be positive")
	}
	admission := options.Admission
	var err error
	if admission == nil {
		admission, err = clienthttp.NewAdmission(options.MaxConcurrentRequests)
		if err != nil {
			return nil, err
		}
	}
	authentication, err := clienthttp.HeaderAuthentication(
		authenticator,
		logger,
		"x-goog-api-key",
		func(writer http.ResponseWriter, request *http.Request, failure clienthttp.AuthFailure) {
			if failure == clienthttp.AuthFailureUnauthorized {
				writeError(writer, request, http.StatusUnauthorized, googleError(
					http.StatusUnauthorized,
					"Missing, invalid, or disabled Client Key",
					"UNAUTHENTICATED",
				))
				return
			}
			writeError(writer, request, http.StatusInternalServerError, internalError())
		},
	)
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Retry-After", "1")
		writeError(writer, request, http.StatusServiceUnavailable, googleError(
			http.StatusServiceUnavailable,
			"Job intake is temporarily at capacity",
			"UNAVAILABLE",
		))
	})
	if err != nil {
		return nil, err
	}
	spec, err := generated.GetSpec()
	if err != nil {
		return nil, err
	}
	var bodyAdmission *clienthttp.BodyAdmission
	if options.BodyAdmission != nil {
		bodyAdmission, err = options.BodyAdmission.WithRequestLimit(options.MaxRequestBodyBytes)
	} else {
		bodyAdmission, err = clienthttp.NewBodyAdmission(options.MaxRequestBodyInFlightBytes, options.MaxRequestBodyBytes)
	}
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bodyAdmission.Middleware(writeBodyCapacity)
	if err != nil {
		return nil, err
	}
	adapter := &Adapter{creator: creator, controller: controller, waiter: waiter, logger: logger,
		inputIngress: options.InputIngress, maxInlineArtifactBytes: options.MaxInlineArtifactBytes,
		maxInlineTotalBytes: options.MaxInlineTotalBytes}
	strict := generated.NewStrictHandlerWithOptions(adapter, nil, generated.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				writeBodyCapacity(writer, request)
				return
			}
			writeError(writer, request, http.StatusBadRequest, googleError(
				http.StatusBadRequest,
				"Request body is invalid",
				"INVALID_ARGUMENT",
			))
		},
		ResponseErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			logger.Error("Gemini Images response failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
			writeError(writer, request, http.StatusInternalServerError, internalError())
		},
	})
	validator := nethttpmiddleware.OapiRequestValidatorWithOptions(spec, &nethttpmiddleware.Options{
		Options:              openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		DoNotValidateServers: true,
		ErrorHandlerWithOpts: func(ctx context.Context, err error, writer http.ResponseWriter, request *http.Request, _ nethttpmiddleware.ErrorHandlerOpts) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				writeBodyCapacity(writer, request.WithContext(ctx))
				return
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, request.WithContext(ctx), http.StatusRequestEntityTooLarge, googleError(
					http.StatusRequestEntityTooLarge,
					"Request body exceeds the Gemini Images JSON limit",
					"RESOURCE_EXHAUSTED",
				))
				return
			}
			writeError(writer, request.WithContext(ctx), http.StatusBadRequest, googleError(
				http.StatusBadRequest,
				"Request does not conform to the Gemini generateContent image contract",
				"INVALID_ARGUMENT",
			))
		},
	})
	geminiRouter := chi.NewRouter()
	geminiRouter.NotFound(func(writer http.ResponseWriter, request *http.Request) {
		writeError(writer, request, http.StatusNotFound, googleError(http.StatusNotFound, "The requested Gemini generateContent endpoint was not found", "NOT_FOUND"))
	})
	geminiRouter.MethodNotAllowed(func(writer http.ResponseWriter, request *http.Request) {
		writeError(writer, request, http.StatusMethodNotAllowed, googleError(http.StatusMethodNotAllowed, "The HTTP method is not supported for this Gemini generateContent endpoint", "UNIMPLEMENTED"))
	})
	handler := generated.HandlerWithOptions(strict, generated.ChiServerOptions{
		BaseRouter: geminiRouter,
		Middlewares: []generated.MiddlewareFunc{
			validator,
			generated.MiddlewareFunc(clienthttp.LimitRequestBody(options.MaxRequestBodyBytes)),
			generated.MiddlewareFunc(bodyCapacity),
			generated.MiddlewareFunc(authentication),
			generated.MiddlewareFunc(capacity),
			generated.MiddlewareFunc(clienthttp.ExposeRequestID),
		},
		ErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, _ error) {
			writeError(writer, request, http.StatusBadRequest, googleError(
				http.StatusBadRequest,
				"Request parameters are invalid",
				"INVALID_ARGUMENT",
			))
		},
	})
	return clienthttp.ForProtocol(clientProtocol, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/v1/models/") {
			request = request.Clone(context.WithValue(request.Context(), nativeVersionContextKey{}, "v1"))
			request.URL.Path = "/v1beta/models/" + strings.TrimPrefix(request.URL.Path, "/v1/models/")
			routeContext := chi.NewRouteContext()
			routeContext.RoutePath = request.URL.Path
			request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
		} else if strings.HasPrefix(request.URL.Path, "/v1beta/models/") {
			request = request.WithContext(context.WithValue(request.Context(), nativeVersionContextKey{}, "v1beta"))
		}
		handler.ServeHTTP(writer, request)
	})), nil
}

type streamContextKey struct{}
type sseContextKey struct{}
type nativeVersionContextKey struct{}

func (adapter *Adapter) StreamGenerateContent(ctx context.Context, request generated.StreamGenerateContentRequestObject) (generated.StreamGenerateContentResponseObject, error) {
	sse := request.Params.Alt != nil && string(*request.Params.Alt) == "sse"
	streamContext := context.WithValue(ctx, streamContextKey{}, true)
	streamContext = context.WithValue(streamContext, sseContextKey{}, sse)
	response, err := adapter.GenerateContent(streamContext, generated.GenerateContentRequestObject{
		Model: request.Model, Body: request.Body,
	})
	if err != nil {
		return nil, err
	}
	return streamResponse{response}, nil
}

type streamResponse struct {
	generated.GenerateContentResponseObject
}

func (response streamResponse) VisitStreamGenerateContentResponse(writer http.ResponseWriter) error {
	return response.VisitGenerateContentResponse(writer)
}

func (adapter *Adapter) GenerateContent(
	ctx context.Context,
	request generated.GenerateContentRequestObject,
) (generated.GenerateContentResponseObject, error) {
	principal, ok := clienthttp.Principal(ctx)
	if !ok {
		return errorObject(http.StatusUnauthorized, googleError(
			http.StatusUnauthorized,
			"Client Key is invalid",
			"UNAUTHENTICATED",
		), 0, ""), nil
	}
	command, images, err := toCreateCommand(request)
	if err != nil {
		if fault, ok := intake.FaultFrom(err); ok {
			return intakeFaultObject(fault), nil
		}
		adapter.logger.Error("Gemini Images request mapping failed", "request_id", clienthttp.RequestID(ctx), "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}
	if _, stream := ctx.Value(streamContextKey{}).(bool); stream {
		command.CanonicalRequest.NativeRequest.Stream = true
	}
	if version, ok := ctx.Value(nativeVersionContextKey{}).(string); ok {
		command.CanonicalRequest.NativeRequest.APIVersion = version
	}
	command.CanonicalRequest.Inputs, err = adapter.resolveInputs(ctx, principal, command, images)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return ingressErrorObject(err), nil
	}
	accepted, reservation, err := nativebridge.AcceptJob(ctx, adapter.creator, adapter.waiter, principal, command)
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			message := "Native response wait capacity is temporarily exhausted; no new Job was accepted"
			if accepted.Job.ID != "" {
				message = "Native response wait capacity is temporarily exhausted; the Job continues"
			}
			return errorObject(http.StatusServiceUnavailable, googleError(http.StatusServiceUnavailable, message, "UNAVAILABLE"), 1, accepted.Job.ID), nil
		}
		if fault, ok := intake.FaultFrom(err); ok {
			return intakeFaultObject(fault), nil
		}
		adapter.logger.Error("Gemini Images Intake failed", "request_id", clienthttp.RequestID(ctx), "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}

	// Wait capacity was reserved before acceptance; the durable queue intent now
	// lets us release short-request admission while waiting for the provider.
	clienthttp.ReleaseAdmission(ctx)
	jobID := accepted.Job.ID
	if stream, _ := ctx.Value(streamContextKey{}).(bool); stream {
		sse, _ := ctx.Value(sseContextKey{}).(bool)
		return liveGeminiResponse{adapter: adapter, ctx: ctx, principal: principal, jobID: jobID, sse: sse, reservation: reservation}, nil
	}
	defer reservation.Release()
	current, err := reservation.Wait(ctx, principal, clientProtocolIdentity(), jobID)
	if err != nil {
		switch {
		case errors.Is(err, nativebridge.ErrCapacity):
			return errorObject(http.StatusServiceUnavailable, googleError(
				http.StatusServiceUnavailable,
				"Native response wait capacity is temporarily exhausted; the Job continues. Use X-Media2API-Job-ID to identify it.",
				"UNAVAILABLE",
			), 1, jobID), nil
		case errors.Is(err, nativebridge.ErrTimeout):
			return errorObject(http.StatusGatewayTimeout, googleError(
				http.StatusGatewayTimeout,
				"Native response wait timed out; the Job continues. Repeating this request creates a new Job.",
				"DEADLINE_EXCEEDED",
			), 1, jobID), nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return nil, err
		default:
			adapter.logger.Error("Gemini Images native wait failed", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
			return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
		}
	}

	switch current.Snapshot.Status {
	case job.StatusSucceeded:
		artifacts, err := adapter.controller.ListArtifacts(reservation.ProjectionContext(ctx), principal, clientProtocolIdentity(), jobID, jobcontrol.ProjectionBase64)
		if err != nil {
			return adapter.projectionError(ctx, jobID, err), nil
		}
		if current.Result != nil && current.Result.NativeResponse != nil && current.Result.NativeResponse.Protocol == clientProtocol {
			body, renderErr := restoreNativeResponse(current.Result.NativeResponse, artifacts.Artifacts)
			if renderErr != nil {
				artifacts.Release()
				return adapter.projectionError(ctx, jobID, renderErr), nil
			}
			return nativeProjectedResponse{body: body, jobID: jobID, release: artifacts.Release}, nil
		}
		body, err := renderContent(current, artifacts.Artifacts)
		if err != nil {
			artifacts.Release()
			adapter.logger.Error("Gemini Images projection is invalid", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
			return errorObject(http.StatusServiceUnavailable, googleError(
				http.StatusServiceUnavailable,
				"Completed image projection is temporarily unavailable",
				"UNAVAILABLE",
			), 1, jobID), nil
		}
		response := generated.GenerateContent200JSONResponse{
			Body: body,
			Headers: generated.GenerateContent200ResponseHeaders{
				XMedia2APIJobID: &jobID,
			},
		}
		return projectedResponse{body: response, release: artifacts.Release}, nil
	case job.StatusFailed:
		message := "Media execution failed"
		status := http.StatusBadGateway
		if current.Error != nil {
			if current.Error.Message != "" {
				message = current.Error.Message
			}
			fallback := http.StatusBadGateway
			if current.Error.Code == provider.UnsupportedProviderCapabilityCode {
				fallback = http.StatusBadRequest
			}
			status = clienthttp.NormalizeErrorStatus(current.Error.Status, fallback)
		}
		return errorObject(status, googleError(
			status,
			message,
			googleRPCStatus(status),
		), 0, ""), nil
	case job.StatusCanceled:
		return errorObject(http.StatusConflict, googleError(
			http.StatusConflict,
			"The durable image Job was canceled",
			"ABORTED",
		), 0, ""), nil
	default:
		adapter.logger.Error("Native Bridge returned a nonterminal Job", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "status", current.Snapshot.Status)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}
}

func (adapter *Adapter) projectionError(ctx context.Context, jobID string, err error) generated.GenerateContentResponseObject {
	switch {
	case errors.Is(err, jobcontrol.ErrProjectionTooLarge):
		return errorObject(http.StatusRequestEntityTooLarge, googleError(
			http.StatusRequestEntityTooLarge,
			"Requested image projection exceeds the configured byte limit",
			"RESOURCE_EXHAUSTED",
		), 0, "")
	case errors.Is(err, jobcontrol.ErrProjectionUnavailable), errors.Is(err, jobcontrol.ErrURLProjectionUnavailable):
		return errorObject(http.StatusServiceUnavailable, googleError(
			http.StatusServiceUnavailable,
			"Requested image projection is temporarily unavailable",
			"UNAVAILABLE",
		), 5, jobID)
	default:
		adapter.logger.Error("Gemini Images Artifact projection failed", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, "")
	}
}

type projectedResponse struct {
	body    generated.GenerateContent200JSONResponse
	release func()
}

func (response projectedResponse) VisitGenerateContentResponse(writer http.ResponseWriter) error {
	defer response.release()
	return response.body.VisitGenerateContentResponse(writer)
}

func googleError(code int, message, status string) generated.GoogleErrorResponse {
	return generated.GoogleErrorResponse{Error: generated.GoogleError{
		Code:    code,
		Message: message,
		Status:  status,
	}}
}

func internalError() generated.GoogleErrorResponse {
	return googleError(http.StatusInternalServerError, "An unexpected server failure occurred", "INTERNAL")
}

// googleRPCStatus mirrors the canonical Google RPC status names in the
// protocol-specific error envelope while the HTTP code remains authoritative.
func googleRPCStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnsupportedMediaType:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusGone:
		return "NOT_FOUND"
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusRequestTimeout:
		return "DEADLINE_EXCEEDED"
	case http.StatusConflict:
		return "ABORTED"
	case http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusUnprocessableEntity:
		return "FAILED_PRECONDITION"
	case http.StatusInternalServerError:
		return "INTERNAL"
	case http.StatusBadGateway:
		return "UNKNOWN"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	default:
		return "UNKNOWN"
	}
}

func intakeFaultObject(fault *intake.Fault) generated.GenerateContentResponseObject {
	status := clienthttp.IntakeFaultStatus(fault.Kind)
	return errorObject(
		status,
		googleError(status, fault.Message, googleRPCStatus(status)),
		retryAfterSeconds(fault.RetryAfter),
		"",
	)
}

func errorObject(
	status int,
	body generated.GoogleErrorResponse,
	retryAfter int,
	jobID string,
) generated.GenerateContentResponseObject {
	status = clienthttp.NormalizeErrorStatus(status, http.StatusInternalServerError)
	switch status {
	case http.StatusBadRequest:
		return generated.GenerateContent400JSONResponse{
			BadRequestJSONResponse: generated.BadRequestJSONResponse(body),
		}
	case http.StatusUnauthorized:
		return generated.GenerateContent401JSONResponse{
			UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(body),
		}
	case http.StatusConflict:
		return generated.GenerateContent409JSONResponse{
			ConflictJSONResponse: generated.ConflictJSONResponse(body),
		}
	case http.StatusRequestEntityTooLarge:
		return generated.GenerateContent413JSONResponse{
			TooLargeJSONResponse: generated.TooLargeJSONResponse(body),
		}
	case http.StatusUnprocessableEntity:
		return generated.GenerateContent422JSONResponse{
			UnprocessableJSONResponse: generated.UnprocessableJSONResponse(body),
		}
	case http.StatusTooManyRequests:
		return generated.GenerateContent429JSONResponse{RateLimitedJSONResponse: generated.RateLimitedJSONResponse{
			Body:    body,
			Headers: generated.RateLimitedResponseHeaders{RetryAfter: optionalPositiveInt(retryAfter)},
		}}
	case http.StatusBadGateway:
		return generated.GenerateContent502JSONResponse{
			ProviderErrorJSONResponse: generated.ProviderErrorJSONResponse(body),
		}
	case http.StatusServiceUnavailable:
		return generated.GenerateContent503JSONResponse{ServiceUnavailableJSONResponse: generated.ServiceUnavailableJSONResponse{
			Body: body,
			Headers: generated.ServiceUnavailableResponseHeaders{
				RetryAfter:      optionalPositiveInt(retryAfter),
				XMedia2APIJobID: optionalString(jobID),
			},
		}}
	case http.StatusGatewayTimeout:
		return generated.GenerateContent504JSONResponse{
			Body: body,
			Headers: generated.GenerateContent504ResponseHeaders{
				RetryAfter:      optionalPositiveInt(retryAfter),
				XMedia2APIJobID: optionalString(jobID),
			},
		}
	default:
		return statusErrorResponse{status: status, body: body, retryAfter: retryAfter, jobID: jobID}
	}
}

type statusErrorResponse struct {
	status     int
	body       generated.GoogleErrorResponse
	retryAfter int
	jobID      string
}

func (response statusErrorResponse) VisitGenerateContentResponse(writer http.ResponseWriter) error {
	return clienthttp.WriteJSONError(writer, response.status, response.body, "", response.retryAfter, response.jobID)
}

func (response statusErrorResponse) VisitStreamGenerateContentResponse(writer http.ResponseWriter) error {
	return clienthttp.WriteJSONError(writer, response.status, response.body, "", response.retryAfter, response.jobID)
}

func writeError(writer http.ResponseWriter, request *http.Request, status int, body generated.GoogleErrorResponse) {
	_ = clienthttp.WriteJSONError(writer, status, body, clienthttp.RequestID(request.Context()), 0, "")
}

func writeBodyCapacity(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Retry-After", "1")
	writeError(writer, request, http.StatusServiceUnavailable, googleError(http.StatusServiceUnavailable,
		"Request body processing is temporarily at capacity", "UNAVAILABLE"))
}

func retryAfterSeconds(duration time.Duration) int {
	if duration <= 0 {
		return 0
	}
	return int((duration + time.Second - 1) / time.Second)
}

func optionalPositiveInt(value int) *int {
	if value < 1 {
		return nil
	}
	return &value
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

var _ generated.StrictServerInterface = (*Adapter)(nil)
