package openaiin

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/go-chi/chi/v5"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
)

const (
	defaultMaxConcurrentRequests = 0
	defaultMaxRequestBodyBytes   = int64(1 << 20)
)

type HandlerOptions struct {
	MaxConcurrentRequests    int
	MaxRequestBodyBytes      int64
	Admission                *clienthttp.Admission
	BodyAdmission            *clienthttp.BodyAdmission
	InputIngress             artifactingress.Manager
	MaxEditRequestBodyBytes  int64
	MaxEditBodyInFlightBytes int64
	MaxEditArtifactBytes     int64
	MaxEditTotalBytes        int64
}

type Adapter struct {
	creator              intake.Creator
	controller           jobcontrol.Controller
	waiter               *nativebridge.Waiter
	logger               *slog.Logger
	inputIngress         artifactingress.Manager
	editFieldSchema      *openapi3.Schema
	maxEditArtifactBytes int64
	maxEditTotalBytes    int64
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
		return nil, errors.New("only one OpenAI Images handler options value is allowed")
	}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
	}
	if err := options.normalizeEditLimits(); err != nil {
		return nil, err
	}
	if options.MaxConcurrentRequests < 0 || options.MaxRequestBodyBytes < 1 {
		return nil, errors.New("OpenAI Images HTTP concurrency must not be negative and body limit must be positive")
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
			writeError(writer, request, http.StatusUnauthorized, openAIError("invalid_client_key", "Missing, invalid, or disabled Client Key", "authentication_error", ""))
			return
		}
		writeError(writer, request, http.StatusInternalServerError, internalError())
	})
	if err != nil {
		return nil, err
	}
	capacity, err := admission.Middleware(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Retry-After", "1")
		writeError(writer, request, http.StatusServiceUnavailable, openAIError("intake_capacity_exhausted", "Job intake is temporarily at capacity", "server_error", ""))
	})
	if err != nil {
		return nil, err
	}
	spec, err := generated.GetSpec()
	if err != nil {
		return nil, err
	}
	// Authentication already runs in BearerAuthentication. kin-openapi's
	// security validator buffers the whole body even for a no-op auth hook;
	// remove only that duplicate edit check from this private runtime spec.
	// The published contract continues to require a Client Key.
	spec.Paths.Value(editPath).Post.Security = &openapi3.SecurityRequirements{}
	spec.Paths.Value(variationPath).Post.Security = &openapi3.SecurityRequirements{}
	adapter := &Adapter{creator: creator, controller: controller, waiter: waiter, logger: logger,
		inputIngress: options.InputIngress, editFieldSchema: spec.Components.Schemas["ImageGenerationRequest"].Value,
		maxEditArtifactBytes: options.MaxEditArtifactBytes, maxEditTotalBytes: options.MaxEditTotalBytes}
	strict := generated.NewStrictHandlerWithOptions(adapter, nil, generated.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				writeEditBodyCapacity(writer, request)
				return
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, request, http.StatusRequestEntityTooLarge, openAIError("request_too_large", "Request exceeds the configured byte limit", "invalid_request_error", ""))
				return
			}
			writeError(writer, request, http.StatusBadRequest, openAIError("invalid_request", "Request body is invalid", "invalid_request_error", ""))
		},
		ResponseErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			logger.Error("OpenAI Images response failed", "request_id", clienthttp.RequestID(request.Context()), "error", err)
			writeError(writer, request, http.StatusInternalServerError, internalError())
		},
	})
	validatorOptions := &nethttpmiddleware.Options{
		// Preserve absence: delivery defaults are resolved when the channel is
		// selected, and must not become explicit caller intent during validation.
		Options:              openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, SkipSettingDefaults: true},
		DoNotValidateServers: true,
		ErrorHandlerWithOpts: func(ctx context.Context, err error, writer http.ResponseWriter, request *http.Request, _ nethttpmiddleware.ErrorHandlerOpts) {
			if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
				writeEditBodyCapacity(writer, request.WithContext(ctx))
				return
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, request.WithContext(ctx), http.StatusRequestEntityTooLarge, openAIError("request_too_large", "Request body exceeds the OpenAI Images JSON limit", "invalid_request_error", ""))
				return
			}
			writeError(writer, request.WithContext(ctx), http.StatusBadRequest, openAIError("invalid_request", "Request does not conform to the OpenAI Images contract", "invalid_request_error", ""))
		},
	}
	validator := nethttpmiddleware.OapiRequestValidatorWithOptions(spec, validatorOptions)
	editValidatorOptions := *validatorOptions
	editValidatorOptions.Options.ExcludeRequestBody = true
	editValidator := nethttpmiddleware.OapiRequestValidatorWithOptions(spec, &editValidatorOptions)
	// Multipart files are parsed once by the bounded edit decoder. The normal
	// validator still owns path/header validation, but must not buffer uploads.
	validate := func(next http.Handler) http.Handler {
		generation, edit := validator(next), editValidator(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isImageUploadPath(r.URL.Path) {
				mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || len(r.Header.Values("Content-Type")) != 1 || (mediaType != "multipart/form-data" && (r.URL.Path != editPath || mediaType != "application/json")) {
					writeError(w, r, http.StatusBadRequest, openAIError("invalid_edit_request", "Request Content-Type is invalid for this image endpoint", "invalid_request_error", ""))
					return
				}
				if mediaType == "application/json" {
					generation.ServeHTTP(w, r)
				} else {
					edit.ServeHTTP(w, r)
				}
			} else {
				generation.ServeHTTP(w, r)
			}
		})
	}
	var editAdmission *clienthttp.BodyAdmission
	if options.BodyAdmission != nil {
		editAdmission, err = options.BodyAdmission.WithRequestLimit(options.MaxEditRequestBodyBytes)
	} else {
		editAdmission, err = clienthttp.NewBodyAdmission(options.MaxEditBodyInFlightBytes, options.MaxEditRequestBodyBytes)
	}
	if err != nil {
		return nil, err
	}
	editCapacity, err := editAdmission.Middleware(writeEditBodyCapacity)
	if err != nil {
		return nil, err
	}
	generationAdmission, err := editAdmission.WithRequestLimit(options.MaxRequestBodyBytes)
	if err != nil {
		return nil, err
	}
	generationCapacity, err := generationAdmission.Middleware(writeEditBodyCapacity)
	if err != nil {
		return nil, err
	}
	limitBody := func(next http.Handler) http.Handler {
		generation := generationCapacity(clienthttp.LimitRequestBody(options.MaxRequestBodyBytes)(next))
		edit := editCapacity(clienthttp.LimitRequestBody(options.MaxEditRequestBodyBytes)(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isImageUploadPath(r.URL.Path) {
				if r.ContentLength > options.MaxEditRequestBodyBytes {
					writeError(w, r, http.StatusRequestEntityTooLarge, openAIError("request_too_large", "Multipart request exceeds the configured byte limit", "invalid_request_error", ""))
					return
				}
				edit.ServeHTTP(w, r)
			} else {
				generation.ServeHTTP(w, r)
			}
		})
	}
	openAIRouter := chi.NewRouter()
	openAIRouter.NotFound(func(writer http.ResponseWriter, request *http.Request) {
		writeError(writer, request, http.StatusNotFound, openAIError("route_not_found", "The requested OpenAI Images endpoint was not found", "invalid_request_error", ""))
	})
	openAIRouter.MethodNotAllowed(func(writer http.ResponseWriter, request *http.Request) {
		writeError(writer, request, http.StatusMethodNotAllowed, openAIError("method_not_allowed", "The HTTP method is not supported for this OpenAI Images endpoint", "invalid_request_error", ""))
	})
	return clienthttp.ForProtocol(clientProtocol, generated.HandlerWithOptions(strict, generated.ChiServerOptions{
		BaseRouter: openAIRouter,
		Middlewares: []generated.MiddlewareFunc{
			validate,
			captureParameters,
			limitBody,
			generated.MiddlewareFunc(authentication),
			generated.MiddlewareFunc(capacity),
			generated.MiddlewareFunc(clienthttp.ExposeRequestID),
		},
		ErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, _ error) {
			writeError(writer, request, http.StatusBadRequest, openAIError("invalid_request", "Request parameters are invalid", "invalid_request_error", ""))
		},
	})), nil
}

func (adapter *Adapter) CreateImage(ctx context.Context, request generated.CreateImageRequestObject) (generated.CreateImageResponseObject, error) {
	principal, ok := clienthttp.Principal(ctx)
	if !ok {
		return errorObject(http.StatusUnauthorized, openAIError("invalid_client_key", "Client Key is invalid", "authentication_error", ""), 0, ""), nil
	}
	if request.Body != nil && request.Body.InputFidelity != nil {
		return errorObject(http.StatusBadRequest, openAIError("invalid_parameter", "input_fidelity is an image editing parameter", "invalid_request_error", "input_fidelity"), 0, ""), nil
	}
	command, projection, err := toCreateCommand(request)
	if err != nil {
		if fault, ok := intake.FaultFrom(err); ok {
			return intakeFaultObject(fault), nil
		}
		adapter.logger.Error("OpenAI Images request mapping failed", "request_id", clienthttp.RequestID(ctx), "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}
	command.CanonicalRequest.ExtraParameters = clienthttp.ProtocolExtras(ctx)
	return adapter.executeImage(ctx, principal, command, projection)
}

func isImageUploadPath(path string) bool {
	return path == editPath || path == variationPath
}

// Both native image endpoints share the same durable acceptance, wait and
// Artifact projection lifecycle. Protocol decoding never executes a Provider.
func (adapter *Adapter) executeImage(ctx context.Context, principal intake.AuthenticatedClient, command intake.CreateCommand, projection jobcontrol.Projection) (generated.CreateImageResponseObject, error) {
	accepted, reservation, err := nativebridge.AcceptJob(ctx, adapter.creator, adapter.waiter, principal, command)
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			message := "Native response wait capacity is temporarily exhausted; no new Job was accepted"
			if accepted.Job.ID != "" {
				message = "Native response wait capacity is temporarily exhausted; the Job continues"
			}
			return errorObject(http.StatusServiceUnavailable, openAIError("sync_wait_capacity_exhausted", message, "server_error", ""), 1, accepted.Job.ID), nil
		}
		if fault, ok := intake.FaultFrom(err); ok {
			return intakeFaultObject(fault), nil
		}
		adapter.logger.Error("OpenAI Images Intake failed", "request_id", clienthttp.RequestID(ctx), "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}

	// Wait capacity was reserved before acceptance. Release short-request capacity
	// while the bounded reservation follows the synchronous or streaming response.
	clienthttp.ReleaseAdmission(ctx)
	jobID := accepted.Job.ID
	if command.CanonicalRequest.NativeRequest != nil && command.CanonicalRequest.NativeRequest.Stream {
		return liveImageResponse{adapter: adapter, ctx: ctx, principal: principal, jobID: jobID, operation: command.CanonicalRequest.Operation, reservation: reservation}, nil
	}
	defer reservation.Release()
	current, err := reservation.Wait(ctx, principal, clientProtocolIdentity(), jobID)
	if err != nil {
		switch {
		case errors.Is(err, nativebridge.ErrCapacity):
			return errorObject(http.StatusServiceUnavailable, openAIError("sync_wait_capacity_exhausted", "Native response wait capacity is temporarily exhausted; the Job continues. Use X-Media2API-Job-ID to identify it.", "server_error", ""), 1, jobID), nil
		case errors.Is(err, nativebridge.ErrTimeout):
			return errorObject(http.StatusGatewayTimeout, openAIError("sync_wait_timeout", "Native response wait timed out; the Job continues. Repeating this POST creates a new Job.", "server_error", ""), 1, jobID), nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return nil, err
		default:
			adapter.logger.Error("OpenAI Images native wait failed", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
			return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
		}
	}

	switch current.Snapshot.Status {
	case job.StatusSucceeded:
		projection = current.ImageProjection(projection)
		artifacts, err := adapter.controller.ListArtifacts(reservation.ProjectionContext(ctx), principal, clientProtocolIdentity(), jobID, projection)
		if err != nil {
			return adapter.projectionError(ctx, jobID, err), nil
		}
		body, err := renderImages(current, artifacts.Artifacts, projection)
		if err != nil {
			artifacts.Release()
			adapter.logger.Error("OpenAI Images projection is invalid", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
			return errorObject(http.StatusServiceUnavailable, openAIError("artifact_projection_unavailable", "Completed image projection is temporarily unavailable", "server_error", ""), 1, jobID), nil
		}
		response := generated.CreateImage200JSONResponse{
			Body: body,
			Headers: generated.CreateImage200ResponseHeaders{
				XMedia2APIJobID: &jobID,
			},
		}
		return projectedResponse{body: response, release: artifacts.Release}, nil
	case job.StatusFailed:
		failure := openAIError("media_execution_failed", "Media execution failed", "provider_error", "")
		status := http.StatusBadGateway
		if current.Error != nil {
			failure = openAIError(current.Error.Code, current.Error.Message, current.Error.Type, current.Error.Param)
			fallback := http.StatusBadGateway
			if current.Error.Code == provider.UnsupportedProviderCapabilityCode {
				fallback = http.StatusBadRequest
			}
			status = clienthttp.NormalizeErrorStatus(current.Error.Status, fallback)
		}
		return errorObject(status, failure, 0, ""), nil
	case job.StatusCanceled:
		return errorObject(http.StatusConflict, openAIError("job_canceled", "The durable image Job was canceled", "invalid_request_error", ""), 0, ""), nil
	default:
		adapter.logger.Error("Native Bridge returned a nonterminal Job", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "status", current.Snapshot.Status)
		return errorObject(http.StatusInternalServerError, internalError(), 0, ""), nil
	}
}

func (adapter *Adapter) projectionError(ctx context.Context, jobID string, err error) generated.CreateImageResponseObject {
	switch {
	case errors.Is(err, jobcontrol.ErrProjectionTooLarge):
		return errorObject(http.StatusRequestEntityTooLarge, openAIError("artifact_projection_too_large", "Requested image projection exceeds the configured byte limit", "invalid_request_error", "response_format"), 0, "")
	case errors.Is(err, jobcontrol.ErrProjectionUnavailable), errors.Is(err, jobcontrol.ErrURLProjectionUnavailable):
		return errorObject(http.StatusServiceUnavailable, openAIError("artifact_projection_unavailable", "Requested image projection is temporarily unavailable", "server_error", "response_format"), 5, jobID)
	default:
		adapter.logger.Error("OpenAI Images Artifact projection failed", "request_id", clienthttp.RequestID(ctx), "job_id", jobID, "error", err)
		return errorObject(http.StatusInternalServerError, internalError(), 0, "")
	}
}

type projectedResponse struct {
	body    generated.CreateImage200JSONResponse
	release func()
}

func (response projectedResponse) VisitCreateImageResponse(writer http.ResponseWriter) error {
	defer response.release()
	return response.body.VisitCreateImageResponse(writer)
}

func openAIError(code, message, errorType, param string) generated.ErrorResponse {
	result := generated.ErrorResponse{Error: generated.OpenAIError{Code: code, Message: message, Type: errorType}}
	param = requestErrorParam(param)
	if param != "" {
		result.Error.Param = &param
	}
	return result
}

func internalError() generated.ErrorResponse {
	return openAIError("internal_error", "An unexpected server failure occurred", "server_error", "")
}

func intakeFaultObject(fault *intake.Fault) generated.CreateImageResponseObject {
	status := clienthttp.IntakeFaultStatus(fault.Kind)
	errorType := "invalid_request_error"
	switch fault.Kind {
	case intake.FaultUnauthorized:
		errorType = "authentication_error"
	case intake.FaultConflict:
		errorType = "conflict_error"
	case intake.FaultUnprocessable:
	case intake.FaultRateLimited:
		errorType = "rate_limit_error"
	case intake.FaultUnavailable:
		errorType = "server_error"
	}
	retryAfter := retryAfterSeconds(fault.RetryAfter)
	return errorObject(status, openAIError(fault.Code, fault.Message, errorType, fault.Param), retryAfter, "")
}

func errorObject(status int, body generated.ErrorResponse, retryAfter int, jobID string) generated.CreateImageResponseObject {
	status = clienthttp.NormalizeErrorStatus(status, http.StatusInternalServerError)
	switch status {
	case http.StatusBadRequest:
		return generated.CreateImage400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(body)}
	case http.StatusUnauthorized:
		return generated.CreateImage401JSONResponse{UnauthorizedJSONResponse: generated.UnauthorizedJSONResponse(body)}
	case http.StatusConflict:
		return generated.CreateImage409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(body)}
	case http.StatusRequestEntityTooLarge:
		return generated.CreateImage413JSONResponse{TooLargeJSONResponse: generated.TooLargeJSONResponse(body)}
	case http.StatusUnprocessableEntity:
		return generated.CreateImage422JSONResponse{UnprocessableJSONResponse: generated.UnprocessableJSONResponse(body)}
	case http.StatusTooManyRequests:
		return generated.CreateImage429JSONResponse{RateLimitedJSONResponse: generated.RateLimitedJSONResponse{
			Body: body, Headers: generated.RateLimitedResponseHeaders{RetryAfter: optionalPositiveInt(retryAfter)},
		}}
	case http.StatusBadGateway:
		return generated.CreateImage502JSONResponse{ProviderErrorJSONResponse: generated.ProviderErrorJSONResponse(body)}
	case http.StatusServiceUnavailable:
		return generated.CreateImage503JSONResponse{ServiceUnavailableJSONResponse: generated.ServiceUnavailableJSONResponse{
			Body: body,
			Headers: generated.ServiceUnavailableResponseHeaders{
				RetryAfter: optionalPositiveInt(retryAfter), XMedia2APIJobID: optionalString(jobID),
			},
		}}
	case http.StatusGatewayTimeout:
		return generated.CreateImage504JSONResponse{
			Body: body,
			Headers: generated.CreateImage504ResponseHeaders{
				RetryAfter: optionalPositiveInt(retryAfter), XMedia2APIJobID: optionalString(jobID),
			},
		}
	default:
		return statusJSONResponse{status: status, body: body, retryAfter: retryAfter, jobID: jobID}
	}
}

// The generated OpenAI contract names only common error statuses. Preserve
// other upstream HTTP statuses (for example 403, 404, and 415) while keeping
// the same OpenAI error envelope New API already understands.
type statusJSONResponse struct {
	status     int
	body       generated.ErrorResponse
	retryAfter int
	jobID      string
}

func (response statusJSONResponse) VisitCreateImageResponse(writer http.ResponseWriter) error {
	return clienthttp.WriteJSONError(writer, response.status, response.body, "", response.retryAfter, response.jobID)
}

func writeError(writer http.ResponseWriter, request *http.Request, status int, body generated.ErrorResponse) {
	_ = clienthttp.WriteJSONError(writer, status, body, clienthttp.RequestID(request.Context()), 0, "")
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
