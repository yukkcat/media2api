// Package platformimage implements Media2API's caller-facing image protocol.
// It is deliberately separate from the official OpenAI and Gemini adapters:
// this route is the platform contract that normalizes richer image requests
// into the shared image intermediate state before Provider routing.
package platformimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

const (
	// ClientPrefix intentionally matches the public OpenAI Images path. The
	// caller-facing protocol is selected by Client Key policy; "platform" is
	// an internal protocol identity, not a URL namespace.
	ClientPrefix                = "/v1/images"
	defaultMaxBodyBytes         = int64(1 << 20)
	defaultMaxBodyInFlightBytes = int64(64 << 20)
	defaultMaxArtifactBytes     = int64(50 << 20)
	defaultMaxTotalBytes        = int64(128 << 20)
)

type Options struct {
	BodyAdmission                      *clienthttp.BodyAdmission
	Admission                          *clienthttp.Admission
	InputIngress                       artifactingress.Manager
	MaxBodyBytes, MaxBodyInFlightBytes int64
	MaxArtifactBytes, MaxTotalBytes    int64
	// DeliveryPolicy supplies the protocol fallback. Mutable platform and
	// channel settings are frozen with the selected execution Attempt.
	DeliveryPolicy DeliveryPolicy
}

type Handler struct {
	creator    intake.Creator
	controller jobcontrol.Controller
	waiter     *nativebridge.Waiter
	logger     *slog.Logger
	options    Options
	serve      http.Handler
}

func Identity() intake.ClientProtocolIdentity { return identity() }

func NewHandler(creator intake.Creator, controller jobcontrol.Controller, waiter *nativebridge.Waiter, authenticator clienthttp.Authenticator, logger *slog.Logger, supplied ...Options) (http.Handler, error) {
	if creator == nil || controller == nil || waiter == nil {
		return nil, errors.New("image intake, job control and waiter are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	opts := Options{MaxBodyBytes: defaultMaxBodyBytes, MaxBodyInFlightBytes: defaultMaxBodyInFlightBytes, MaxArtifactBytes: defaultMaxArtifactBytes, MaxTotalBytes: defaultMaxTotalBytes, DeliveryPolicy: DeliveryPolicyRequest}
	if len(supplied) > 1 {
		return nil, errors.New("only one platform image handler options value is allowed")
	}
	if len(supplied) == 1 {
		provided := supplied[0]
		if provided.MaxBodyBytes != 0 {
			opts.MaxBodyBytes = provided.MaxBodyBytes
		}
		if provided.MaxBodyInFlightBytes != 0 {
			opts.MaxBodyInFlightBytes = provided.MaxBodyInFlightBytes
		}
		if provided.MaxArtifactBytes != 0 {
			opts.MaxArtifactBytes = provided.MaxArtifactBytes
		}
		if provided.MaxTotalBytes != 0 {
			opts.MaxTotalBytes = provided.MaxTotalBytes
		}
		if provided.DeliveryPolicy != "" {
			opts.DeliveryPolicy = provided.DeliveryPolicy
		}
		opts.Admission, opts.BodyAdmission, opts.InputIngress = provided.Admission, provided.BodyAdmission, provided.InputIngress
	}
	if opts.MaxBodyBytes < 1 || opts.MaxBodyInFlightBytes < 1 || opts.MaxArtifactBytes < 1 || opts.MaxTotalBytes < opts.MaxArtifactBytes || !opts.DeliveryPolicy.Valid() {
		return nil, errors.New("platform image limits or delivery policy are invalid")
	}
	var err error
	if opts.Admission == nil {
		opts.Admission, err = clienthttp.NewAdmission(0)
		if err != nil {
			return nil, err
		}
	}
	bodyAdmission := opts.BodyAdmission
	if bodyAdmission != nil {
		bodyAdmission, err = bodyAdmission.WithRequestLimit(opts.MaxBodyBytes)
	} else {
		bodyAdmission, err = clienthttp.NewBodyAdmission(opts.MaxBodyInFlightBytes, opts.MaxBodyBytes)
	}
	if err != nil {
		return nil, err
	}
	handler := &Handler{creator: creator, controller: controller, waiter: waiter, logger: logger, options: opts}
	auth, err := clienthttp.BearerAuthentication(authenticator, logger, func(w http.ResponseWriter, r *http.Request, failure clienthttp.AuthFailure) {
		if failure == clienthttp.AuthFailureUnauthorized {
			writeError(w, r, http.StatusUnauthorized, "invalid_client_key", "Missing, invalid or disabled Client Key", false)
			return
		}
		writeError(w, r, http.StatusInternalServerError, "internal_error", "Authentication unavailable", false)
	})
	if err != nil {
		return nil, err
	}
	capacity, err := opts.Admission.Middleware(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusServiceUnavailable, "intake_capacity_exhausted", "Image intake is temporarily at capacity", true)
	})
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bodyAdmission.Middleware(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusServiceUnavailable, "body_capacity_exhausted", "Image request body capacity is temporarily exhausted", true)
	})
	if err != nil {
		return nil, err
	}
	wrapped := http.Handler(http.HandlerFunc(handler.serveHTTP))
	wrapped = clienthttp.ExposeRequestID(wrapped)
	wrapped = capacity(wrapped)
	wrapped = auth(wrapped)
	wrapped = bodyCapacity(wrapped)
	wrapped = clienthttp.LimitRequestBody(opts.MaxBodyBytes)(wrapped)
	handler.serve = clienthttp.ForProtocol(Protocol, wrapped)
	return handler, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.serve == nil {
		writeError(w, r, http.StatusInternalServerError, "internal_error", "Unexpected server failure", false)
		return
	}
	h.serve.ServeHTTP(w, r)
}

func (h *Handler) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == ClientPrefix+"/jobs" || strings.HasPrefix(r.URL.Path, ClientPrefix+"/jobs/") {
		h.serveJob(w, r)
		return
	}
	if r.Method != http.MethodPost || (r.URL.Path != ClientPrefix && r.URL.Path != ClientPrefix+"/" && r.URL.Path != ClientPrefix+"/generations" && r.URL.Path != ClientPrefix+"/edits" && r.URL.Path != ClientPrefix+"/variations") {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, r, http.StatusNotFound, "route_not_found", "Unknown platform image endpoint", false)
		return
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/json" && mediaType != "multipart/form-data") {
		writeError(w, r, http.StatusUnsupportedMediaType, "invalid_content_type", "Use application/json or multipart/form-data", false)
		return
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "invalid_client_key", "Client Key is required", false)
		return
	}
	submissionID := clienthttp.NewSubmissionID("platform_")
	var fields requestFields
	if mediaType == "multipart/form-data" {
		boundary := strings.TrimSpace(params["boundary"])
		if boundary == "" {
			writeError(w, r, http.StatusBadRequest, "invalid_request", "Multipart boundary is required", false)
			return
		}
		reader, readerErr := r.MultipartReader()
		if readerErr != nil {
			writeError(w, r, http.StatusBadRequest, "invalid_request", "Multipart body is invalid", false)
			return
		}
		fields, err = decodeMultipart(reader, h.options.MaxArtifactBytes, h.options.MaxTotalBytes)
	} else {
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			writeError(w, r, http.StatusBadRequest, "invalid_request", "Request body is invalid", false)
			return
		}
		fields, err = decodeBody(body)
	}
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), false)
		return
	}
	if err := validateEndpointOperation(r.URL.Path, len(fields.References)); err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), false)
		return
	}
	delivery, err := ResolveDelivery(h.options.DeliveryPolicy, fields.Response)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_response_format", err.Error(), false)
		return
	}
	if fields.Stream {
		delivery = intake.DeliveryBase64
	}
	refs, maskRef, preparations, err := materializeReferences(r.Context(), h.options.InputIngress, principal, fields.References, fields.Mask, r.URL.Path, submissionID, h.options.MaxArtifactBytes, h.options.MaxTotalBytes)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	canonical, err := buildCanonical(fields, refs, maskRef)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), false)
		return
	}
	command := intake.CreateCommand{SubmissionID: submissionID, ClientProtocol: identity(), CanonicalRequest: canonical, InputPreparations: preparations, Delivery: delivery}
	accepted, reservation, err := nativebridge.AcceptJob(r.Context(), h.creator, h.waiter, principal, command)
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			writeError(w, r, http.StatusServiceUnavailable, "sync_wait_capacity_exhausted", "Image wait capacity is temporarily exhausted", true)
			return
		}
		writeFailure(w, r, err)
		return
	}
	clienthttp.ReleaseAdmission(r.Context())
	if command.CanonicalRequest.NativeRequest != nil && command.CanonicalRequest.NativeRequest.Stream {
		h.stream(w, r, principal, accepted.Job.ID, command.CanonicalRequest.Operation, reservation)
		return
	}
	defer reservation.Release()
	w.Header().Set("X-Media2API-Job-ID", accepted.Job.ID)
	current, err := reservation.Wait(r.Context(), principal, identity(), accepted.Job.ID)
	if err != nil {
		if errors.Is(err, nativebridge.ErrTimeout) {
			writePending(w, r, accepted.Job.ID)
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		writeFailure(w, r, err)
		return
	}
	h.render(w, r.WithContext(reservation.ProjectionContext(r.Context())), principal, current, delivery)
}

// validateEndpointOperation keeps explicit edit/variation endpoints honest while
// allowing /v1/images and /v1/images/generations to promote to editing when a
// caller attaches reference images.
func validateEndpointOperation(path string, referenceCount int) error {
	switch path {
	case ClientPrefix + "/edits", ClientPrefix + "/variations":
		if referenceCount == 0 {
			return fmt.Errorf("edits endpoint requires at least one reference image")
		}
	}
	return nil
}

func (h *Handler) serveJob(w http.ResponseWriter, r *http.Request) {
	id, cancel, ok := parseJobPath(r.URL.Path)
	if !ok {
		writeError(w, r, http.StatusNotFound, "job_not_found", "Unknown image job", false)
		return
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "invalid_client_key", "Client Key is required", false)
		return
	}
	if !cancel && r.Method != http.MethodGet || cancel && r.Method != http.MethodPost {
		writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "Unsupported job method", false)
		return
	}
	if cancel {
		job, err := h.controller.CancelJob(r.Context(), principal, identity(), id)
		if err != nil {
			writeFailure(w, r, err)
			return
		}
		h.render(w, r, principal, job, job.Snapshot.Delivery)
		return
	}
	current, err := h.controller.GetJob(r.Context(), principal, identity(), id)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	h.render(w, r, principal, current, current.Snapshot.Delivery)
}

func parseJobPath(path string) (id string, cancel, ok bool) {
	suffix, found := strings.CutPrefix(path, ClientPrefix+"/jobs/")
	if !found || suffix == "" {
		return "", false, false
	}
	parts := strings.Split(suffix, "/")
	if len(parts) == 1 && parts[0] != "" {
		return parts[0], false, true
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "cancel" {
		return parts[0], true, true
	}
	return "", false, false
}

func requestedDelivery(value intake.Delivery) string {
	switch value {
	case intake.DeliveryBase64:
		return "b64_json"
	case intake.DeliveryURL:
		return "url"
	default:
		return ""
	}
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, principal intake.AuthenticatedClient, current jobcontrol.Job, delivery intake.Delivery) {
	if current.Snapshot.Status != job.StatusSucceeded {
		if current.Snapshot.Status == job.StatusCanceled {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": current.Snapshot.ID, "status": "canceled"})
			return
		}
		if current.Snapshot.Status == job.StatusFailed {
			if current.Error != nil && current.Error.Status >= 400 && current.Error.Status <= 599 {
				writeError(w, r, clienthttp.NormalizeErrorStatus(current.Error.Status, http.StatusBadGateway), current.Error.Code, current.Error.Message, current.Error.Retryable)
				return
			}
			writeError(w, r, http.StatusBadGateway, "media_execution_failed", "Image generation failed", false)
			return
		}
		writePending(w, r, current.Snapshot.ID)
		return
	}
	projection := jobcontrol.ProjectionURL
	if delivery == intake.DeliveryBase64 {
		projection = jobcontrol.ProjectionBase64
	}
	projection = current.ImageProjection(projection)
	artifacts, err := h.controller.ListArtifacts(r.Context(), principal, identity(), current.Snapshot.ID, projection)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	defer artifacts.Release()
	result, err := RenderImageResult(current, artifacts.Artifacts, projection)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func writePending(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "1")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "status": "pending"})
}
func writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := http.StatusServiceUnavailable, "temporarily_unavailable", "Image processing is temporarily unavailable"
	if fault, ok := intake.FaultFrom(err); ok {
		code, message = fault.Code, fault.Message
		status = clienthttp.IntakeFaultStatus(fault.Kind)
	} else if errors.Is(err, artifactingress.ErrExpired) {
		status, code, message = http.StatusConflict, "artifact_ingress_expired", "Image input session expired; submit the image request again"
	} else if fault, ok := artifactingress.FaultFrom(err); ok {
		status, code, message = http.StatusBadRequest, "invalid_image_input", fault.Message
		switch fault.Kind {
		case artifactingress.FaultBadRequest:
		case artifactingress.FaultTooLarge:
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		case artifactingress.FaultConflict, artifactingress.FaultExpired:
			status, code = http.StatusConflict, "artifact_ingress_conflict"
		case artifactingress.FaultUnprocessable:
			status = http.StatusUnprocessableEntity
		default:
			status, code, message = http.StatusServiceUnavailable, "artifact_ingress_unavailable", "Image input storage is temporarily unavailable; submit the image request again"
		}
	}
	if errors.Is(err, jobcontrol.ErrProjectionTooLarge) {
		status, code, message = http.StatusRequestEntityTooLarge, "artifact_projection_too_large", "Requested image projection exceeds the byte limit"
	}
	writeError(w, r, status, code, message, status >= 500 || status == http.StatusTooManyRequests)
}
func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string, retryable bool) {
	retryAfter := 0
	if retryable {
		retryAfter = 1
	}
	_ = clienthttp.WriteJSONError(w, status, map[string]any{"error": map[string]any{"code": code, "message": message, "type": "request_error", "retryable": retryable}}, clienthttp.RequestID(r.Context()), retryAfter, "")
}

var _ http.Handler = (*Handler)(nil)
