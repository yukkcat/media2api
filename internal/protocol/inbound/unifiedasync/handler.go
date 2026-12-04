package unifiedasyncin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/yukkcat/media2api/internal/artifactingress"
	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const maxRequestBodyBytes int64 = 20 << 20

const defaultMaxConcurrentRequests = 0

const defaultMaxRequestBodyInFlightBytes int64 = 64 << 20

type HandlerOptions struct {
	MaxConcurrentRequests       int
	Admission                   *clienthttp.Admission
	BodyAdmission               *clienthttp.BodyAdmission
	MaxRequestBodyInFlightBytes int64
	InputIngress                artifactingress.Manager
	// EnableURLPreparation is deliberately opt-in until the application wires
	// the durable Worker preparation engine. When false, URL inputs fail closed.
	EnableURLPreparation   bool
	MaxInlineArtifactBytes int64
	MaxInlineTotalBytes    int64
	MaxInlineInFlightBytes int64
}

type Adapter struct {
	creator             intake.Creator
	controller          jobcontrol.Controller
	inputs              *inputArtifactResolver
	allowURLPreparation bool
	logger              *slog.Logger
}

func NewHandler(creator intake.Creator, controller jobcontrol.Controller, authenticator Authenticator, logger *slog.Logger, suppliedOptions ...HandlerOptions) (http.Handler, error) {
	if creator == nil {
		return nil, errors.New("Intake Module is required")
	}
	if controller == nil {
		return nil, errors.New("Job Control Module is required")
	}
	if authenticator == nil {
		return nil, errors.New("Client Key authenticator is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	options := HandlerOptions{
		MaxConcurrentRequests:       defaultMaxConcurrentRequests,
		MaxRequestBodyInFlightBytes: defaultMaxRequestBodyInFlightBytes,
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one Unified Async handler options value is allowed")
	}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
		if options.MaxRequestBodyInFlightBytes == 0 {
			options.MaxRequestBodyInFlightBytes = defaultMaxRequestBodyInFlightBytes
		}
	}
	if options.MaxConcurrentRequests < 0 {
		return nil, errors.New("maximum concurrent requests must not be negative")
	}
	var bodyAdmission *clienthttp.BodyAdmission
	var err error
	if options.BodyAdmission != nil {
		bodyAdmission, err = options.BodyAdmission.WithRequestLimit(maxRequestBodyBytes)
	} else {
		bodyAdmission, err = clienthttp.NewBodyAdmission(options.MaxRequestBodyInFlightBytes, maxRequestBodyBytes)
	}
	if err != nil {
		return nil, err
	}
	inputResolver, err := newInputArtifactResolver(
		options.InputIngress,
		options.MaxInlineArtifactBytes,
		options.MaxInlineTotalBytes,
		options.MaxInlineInFlightBytes,
	)
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bodyAdmission.Middleware(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, errorResponse(
			requestID(r.Context()),
			"request_body_capacity_exhausted",
			"Request body processing is temporarily at capacity",
			"server_error",
			"",
			true,
			1,
		))
	})
	if err != nil {
		return nil, err
	}
	admission := options.Admission
	if admission == nil {
		admission, err = clienthttp.NewAdmission(options.MaxConcurrentRequests)
		if err != nil {
			return nil, err
		}
	}
	authentication, err := authenticateRequests(authenticator, logger)
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(w http.ResponseWriter, r *http.Request) {
		retryAfter := 1
		response := errorResponse(
			requestID(r.Context()),
			"intake_capacity_exhausted",
			"Job intake is temporarily at capacity",
			"server_error",
			"",
			true,
			retryAfter,
		)
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, response)
	})
	if err != nil {
		return nil, err
	}
	spec, err := generated.GetSpec()
	if err != nil {
		return nil, err
	}
	adapter := &Adapter{creator: creator, controller: controller, inputs: inputResolver, allowURLPreparation: options.EnableURLPreparation, logger: logger}
	strict := generated.NewStrictHandlerWithOptions(adapter, nil, generated.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusServiceUnavailable, errorResponse(
					requestID(r.Context()),
					"request_body_capacity_exhausted",
					"Request body processing is temporarily at capacity",
					"server_error",
					"",
					true,
					1,
				))
				return
			}
			writeError(w, http.StatusBadRequest, errorResponse(requestID(r.Context()), "invalid_request", "Request body is invalid", "invalid_request_error", "", false, 0))
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			logger.Error("Unified Async response failed", "request_id", requestID(r.Context()), "error", err)
			writeError(w, http.StatusInternalServerError, internalError(requestID(r.Context())))
		},
	})
	validator := nethttpmiddleware.OapiRequestValidatorWithOptions(spec, &nethttpmiddleware.Options{
		Options: openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
		DoNotValidateServers: true,
		ErrorHandlerWithOpts: func(ctx context.Context, err error, w http.ResponseWriter, _ *http.Request, _ nethttpmiddleware.ErrorHandlerOpts) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusServiceUnavailable, errorResponse(
					requestID(ctx),
					"request_body_capacity_exhausted",
					"Request body processing is temporarily at capacity",
					"server_error",
					"",
					true,
					1,
				))
				return
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, errorResponse(requestID(ctx), "request_too_large", "Request body exceeds the inline media limit", "invalid_request_error", "", false, 0))
				return
			}
			writeError(w, http.StatusBadRequest, errorResponse(requestID(ctx), "invalid_request", "Request does not conform to the Unified Async contract", "invalid_request_error", "", false, 0))
		},
	})
	return clienthttp.ForProtocol(clientProtocol, generated.HandlerWithOptions(strict, generated.ChiServerOptions{
		Middlewares: []generated.MiddlewareFunc{
			validator,
			generated.MiddlewareFunc(clienthttp.LimitRequestBody(maxRequestBodyBytes)),
			generated.MiddlewareFunc(bodyCapacity),
			generated.MiddlewareFunc(authentication),
			generated.MiddlewareFunc(capacity),
			generated.MiddlewareFunc(clienthttp.ExposeRequestID),
		},
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
			writeError(w, http.StatusBadRequest, errorResponse(requestID(r.Context()), "invalid_request", "Request parameters are invalid", "invalid_request_error", "", false, 0))
		},
	})), nil
}

func (a *Adapter) CreateJob(ctx context.Context, request generated.CreateJobRequestObject) (generated.CreateJobResponseObject, error) {
	principal, ok := principalFromContext(ctx)
	if !ok {
		return createJobFaultResponse(requestID(ctx), intake.NewFault(intake.FaultUnauthorized, "invalid_client_key", "Client Key is invalid", "")), nil
	}
	command, err := toCreateCommand(ctx, principal, request, a.inputs, a.allowURLPreparation)
	if err != nil {
		var tooLarge *inlineInputTooLargeError
		if errors.As(err, &tooLarge) {
			return generated.CreateJob413JSONResponse(errorResponse(
				requestID(ctx),
				"inline_input_too_large",
				tooLarge.message,
				"invalid_request_error",
				tooLarge.param,
				false,
				0,
			)), nil
		}
		if errors.Is(err, errArtifactIngressUnavailable) {
			return generated.CreateJob503JSONResponse{ServiceUnavailableJSONResponse: unavailableResponse(requestID(ctx), "artifact_ingress_unavailable", "Artifact Ingress Module is not ready")}, nil
		}
		if fault, ok := intake.FaultFrom(err); ok {
			return createJobFaultResponse(requestID(ctx), fault), nil
		}
		a.logger.Error("Unified Async request mapping failed", "request_id", requestID(ctx), "error", err)
		return generated.CreateJob500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID(ctx)))}, nil
	}
	result, err := a.creator.CreateJob(ctx, principal, command)
	if result.Job.ID != "" {
		clienthttp.BindExchangeJob(ctx, result.Job.ID)
	}
	if err != nil {
		if fault, ok := intake.FaultFrom(err); ok {
			return createJobFaultResponse(requestID(ctx), fault), nil
		}
		a.logger.Error("Intake Module failed", "request_id", requestID(ctx), "error", err)
		return generated.CreateJob500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID(ctx)))}, nil
	}
	location := "/v1/jobs/" + result.Job.ID
	return generated.CreateJob202JSONResponse{
		Body: toJob(result.Job),
		Headers: generated.CreateJob202ResponseHeaders{
			Location: &location,
		},
	}, nil
}

func (a *Adapter) GetJob(ctx context.Context, request generated.GetJobRequestObject) (generated.GetJobResponseObject, error) {
	principal, ok := principalFromContext(ctx)
	if !ok {
		return generated.GetJob401JSONResponse{UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(unauthorizedError(requestID(ctx)))}, nil
	}
	result, err := a.controller.GetJob(ctx, principal, clientProtocolIdentity(), request.JobId)
	if err != nil {
		if errors.Is(err, jobcontrol.ErrNotFound) {
			return generated.GetJob404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(notFoundError(requestID(ctx)))}, nil
		}
		a.logger.Error("Job query failed", "request_id", requestID(ctx), "error", err)
		return generated.GetJob500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID(ctx)))}, nil
	}
	return generated.GetJob200JSONResponse(toControlledJob(result)), nil
}

func (a *Adapter) ListJobArtifacts(ctx context.Context, request generated.ListJobArtifactsRequestObject) (generated.ListJobArtifactsResponseObject, error) {
	principal, ok := principalFromContext(ctx)
	if !ok {
		return generated.ListJobArtifacts401JSONResponse{UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(unauthorizedError(requestID(ctx)))}, nil
	}
	var projection jobcontrol.Projection
	if request.Params.Projection != nil {
		projection = jobcontrol.Projection(*request.Params.Projection)
	}
	result, err := a.controller.ListArtifacts(ctx, principal, clientProtocolIdentity(), request.JobId, projection)
	if err != nil {
		switch {
		case errors.Is(err, jobcontrol.ErrNotFound):
			return generated.ListJobArtifacts404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(notFoundError(requestID(ctx)))}, nil
		case errors.Is(err, jobcontrol.ErrProjectionTooLarge):
			body := errorResponse(requestID(ctx), "artifact_projection_too_large", "Requested Base64 projection exceeds the configured limit", "invalid_request_error", "projection", false, 0)
			return generated.ListJobArtifacts413JSONResponse(body), nil
		case errors.Is(err, jobcontrol.ErrProjectionUnavailable), errors.Is(err, jobcontrol.ErrURLProjectionUnavailable):
			return generated.ListJobArtifacts503JSONResponse{ServiceUnavailableJSONResponse: unavailableResponse(requestID(ctx), "artifact_projection_unavailable", "Artifact projection is temporarily unavailable")}, nil
		default:
			a.logger.Error("Artifact projection failed", "request_id", requestID(ctx), "error", err)
			return generated.ListJobArtifacts500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID(ctx)))}, nil
		}
	}
	return listJobArtifactsResponse{
		body:    generated.ListJobArtifacts200JSONResponse{Object: "list", Data: toArtifacts(result.Artifacts)},
		release: result.Release,
	}, nil
}

type listJobArtifactsResponse struct {
	body    generated.ListJobArtifacts200JSONResponse
	release func()
}

func (response listJobArtifactsResponse) VisitListJobArtifactsResponse(writer http.ResponseWriter) error {
	defer response.release()
	return response.body.VisitListJobArtifactsResponse(writer)
}

func (a *Adapter) CancelJob(ctx context.Context, request generated.CancelJobRequestObject) (generated.CancelJobResponseObject, error) {
	principal, ok := principalFromContext(ctx)
	if !ok {
		return generated.CancelJob401JSONResponse{UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(unauthorizedError(requestID(ctx)))}, nil
	}
	result, err := a.controller.CancelJob(ctx, principal, clientProtocolIdentity(), request.JobId)
	if err != nil {
		if errors.Is(err, jobcontrol.ErrNotFound) {
			return generated.CancelJob404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(notFoundError(requestID(ctx)))}, nil
		}
		a.logger.Error("Job cancellation failed", "request_id", requestID(ctx), "error", err)
		return generated.CancelJob500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID(ctx)))}, nil
	}
	return generated.CancelJob200JSONResponse(toControlledJob(result)), nil
}

func authenticateRequests(authenticator Authenticator, logger *slog.Logger) (clienthttp.Middleware, error) {
	return clienthttp.BearerAuthentication(authenticator, logger, func(w http.ResponseWriter, r *http.Request, failure clienthttp.AuthFailure) {
		if failure == clienthttp.AuthFailureUnauthorized {
			writeError(w, http.StatusUnauthorized, unauthorizedError(requestID(r.Context())))
			return
		}
		writeError(w, http.StatusInternalServerError, internalError(requestID(r.Context())))
	})
}

func createJobFaultResponse(requestID string, fault *intake.Fault) generated.CreateJobResponseObject {
	retryable := fault.Kind == intake.FaultRateLimited || fault.Kind == intake.FaultUnavailable
	retryAfter := retryAfterSeconds(fault.RetryAfter)
	publicType := "invalid_request_error"
	switch fault.Kind {
	case intake.FaultUnauthorized:
		publicType = "authentication_error"
	case intake.FaultConflict:
		publicType = "conflict_error"
	case intake.FaultUnprocessable:
		publicType = "policy_error"
	case intake.FaultRateLimited:
		publicType = "rate_limit_error"
	case intake.FaultUnavailable:
		publicType = "server_error"
	}
	body := errorResponse(requestID, fault.Code, fault.Message, publicType, fault.Param, retryable, retryAfter)
	switch clienthttp.IntakeFaultStatus(fault.Kind) {
	case http.StatusBadRequest:
		return generated.CreateJob400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(body)}
	case http.StatusUnauthorized:
		return generated.CreateJob401JSONResponse{UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(body)}
	case http.StatusConflict:
		return generated.CreateJob409JSONResponse(body)
	case http.StatusUnprocessableEntity:
		return generated.CreateJob422JSONResponse{UnprocessableEntityJSONResponse: generated.UnprocessableEntityJSONResponse(body)}
	case http.StatusTooManyRequests:
		return generated.CreateJob429JSONResponse{RateLimitedJSONResponse: generated.RateLimitedJSONResponse{
			Body: body,
			Headers: generated.RateLimitedResponseHeaders{
				RetryAfter: optionalPositiveInt(retryAfter),
			},
		}}
	case http.StatusServiceUnavailable:
		return generated.CreateJob503JSONResponse{ServiceUnavailableJSONResponse: generated.ServiceUnavailableJSONResponse{
			Body: body,
			Headers: generated.ServiceUnavailableResponseHeaders{
				RetryAfter: optionalPositiveInt(retryAfter),
			},
		}}
	default:
		return generated.CreateJob500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(internalError(requestID))}
	}
}

func errorResponse(requestID, code, message, publicType, param string, retryable bool, retryAfter int) generated.ErrorResponse {
	public := generated.PublicError{
		Code:      code,
		Message:   message,
		Type:      publicType,
		Retryable: retryable,
	}
	if param != "" {
		public.Param = &param
	}
	if retryAfter > 0 {
		public.RetryAfterSeconds = &retryAfter
	}
	return generated.ErrorResponse{Error: public, RequestId: requestID}
}

func unauthorizedError(requestID string) generated.ErrorResponse {
	return errorResponse(requestID, "invalid_client_key", "Missing, invalid, or disabled Client Key", "authentication_error", "", false, 0)
}

func notFoundError(requestID string) generated.ErrorResponse {
	return errorResponse(requestID, "job_not_found", "Job was not found", "invalid_request_error", "job_id", false, 0)
}

func internalError(requestID string) generated.ErrorResponse {
	return errorResponse(requestID, "internal_error", "An unexpected server failure occurred", "server_error", "", false, 0)
}

func unavailableResponse(requestID, code, message string) generated.ServiceUnavailableJSONResponse {
	retryAfter := 5
	return generated.ServiceUnavailableJSONResponse{
		Body: errorResponse(requestID, code, message, "server_error", "", true, retryAfter),
		Headers: generated.ServiceUnavailableResponseHeaders{
			RetryAfter: &retryAfter,
		},
	}
}

func requestID(ctx context.Context) string {
	return clienthttp.RequestID(ctx)
}

func retryAfterSeconds(duration time.Duration) int {
	if duration <= 0 {
		return 0
	}
	return int((duration + time.Second - 1) / time.Second)
}

func optionalPositiveInt(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func writeError(w http.ResponseWriter, status int, response generated.ErrorResponse) {
	_ = clienthttp.WriteJSONError(w, status, response, response.RequestId, 0, "")
}

var _ generated.StrictServerInterface = (*Adapter)(nil)
