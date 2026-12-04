// Package jsonimagein exposes vendor image formats through the
// same durable intake, image IR, execution and artifact projection as OpenAI.
package jsonimagein

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

type Options struct {
	BodyAdmission                                                       *clienthttp.BodyAdmission
	Admission                                                           *clienthttp.Admission
	InputIngress                                                        artifactingress.Manager
	MaxBodyBytes, MaxBodyInFlightBytes, MaxArtifactBytes, MaxTotalBytes int64
}

type adapter struct {
	vendor     codec.Vendor
	creator    intake.Creator
	controller jobcontrol.Controller
	waiter     *nativebridge.Waiter
	options    Options
}

func Identity(v codec.Vendor) intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: v.Protocol(), AdapterRevision: string(v) + "-client/v1"}
}

func NewHandler(v codec.Vendor, creator intake.Creator, controller jobcontrol.Controller, waiter *nativebridge.Waiter, authenticator clienthttp.Authenticator, logger *slog.Logger, opts Options) (http.Handler, error) {
	if creator == nil || controller == nil || waiter == nil {
		return nil, fmt.Errorf("image intake, job control and waiter are required")
	}
	if opts.MaxBodyBytes == 0 {
		opts.MaxBodyBytes = 32 << 20
	}
	if opts.MaxBodyInFlightBytes == 0 {
		opts.MaxBodyInFlightBytes = 64 << 20
	}
	if opts.MaxArtifactBytes == 0 {
		opts.MaxArtifactBytes = 16 << 20
	}
	if opts.MaxTotalBytes == 0 {
		opts.MaxTotalBytes = 24 << 20
	}
	if opts.MaxArtifactBytes < 1 || opts.MaxTotalBytes < 1 {
		return nil, fmt.Errorf("invalid image byte limits")
	}
	var err error
	if opts.Admission == nil {
		opts.Admission, err = clienthttp.NewAdmission(0)
		if err != nil {
			return nil, err
		}
	}
	writeAuthFailure := func(w http.ResponseWriter, r *http.Request, f clienthttp.AuthFailure) {
		if f == clienthttp.AuthFailureUnauthorized {
			writeError(w, 401, "invalid_client_key", "Missing, invalid or disabled Client Key")
		} else {
			writeError(w, 500, "internal_error", "Authentication unavailable")
		}
	}
	auth, err := clienthttp.BearerAuthentication(authenticator, logger, writeAuthFailure)
	if v == codec.Flux {
		auth, err = clienthttp.HeaderAuthentication(authenticator, logger, "X-Key", writeAuthFailure)
	}
	if v == codec.Ideogram {
		auth, err = clienthttp.HeaderAuthentication(authenticator, logger, "Api-Key", writeAuthFailure)
	}
	if err != nil {
		return nil, err
	}
	capacity, err := opts.Admission.Middleware(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		writeError(w, 503, "intake_capacity_exhausted", "Image intake is temporarily at capacity")
	})
	if err != nil {
		return nil, err
	}
	var bytes *clienthttp.BodyAdmission
	if opts.BodyAdmission != nil {
		bytes, err = opts.BodyAdmission.WithRequestLimit(opts.MaxBodyBytes)
	} else {
		bytes, err = clienthttp.NewBodyAdmission(opts.MaxBodyInFlightBytes, opts.MaxBodyBytes)
	}
	if err != nil {
		return nil, err
	}
	bodyCapacity, err := bytes.Middleware(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 503, "body_capacity_exhausted", "Image body capacity is temporarily exhausted")
	})
	if err != nil {
		return nil, err
	}
	a := &adapter{v, creator, controller, waiter, opts}
	return clienthttp.ForProtocol(v.Protocol(), clienthttp.ExposeRequestID(capacity(auth(bodyCapacity(clienthttp.LimitRequestBody(opts.MaxBodyBytes)(http.HandlerFunc(a.serve))))))), nil
}

func (a *adapter) serve(w http.ResponseWriter, r *http.Request) {
	if a.uploadFirefly(w, r) {
		return
	}
	if a.currentTaskQuery(w, r) {
		return
	}
	if a.vendor == codec.Flux && r.URL.Path == a.vendor.ClientPrefix()+"/get_result" {
		a.queryFlux(w, r)
		return
	}
	if a.vendor.DashScope() && strings.HasPrefix(r.URL.Path, a.vendor.ClientPrefix()+"/tasks/") {
		a.queryDashScope(w, r)
		return
	}
	model, edit, valid := a.endpoint(r.URL.Path)
	if !valid {
		writeError(w, 404, "not_found", "Unknown image endpoint")
		return
	}
	if (a.vendor == codec.Stability || a.vendor == codec.Firefly) && r.Header.Get("X-Media2API-Model") != "" {
		if len(r.Header.Values("X-Media2API-Model")) != 1 {
			writeError(w, 400, "invalid_model", "Use one public model")
			return
		}
		model = r.Header.Get("X-Media2API-Model")
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method_not_allowed", "Use POST")
		return
	}
	async := a.vendor.DashScope() && r.URL.Path == a.vendor.ClientPrefix()+codec.DashScopeAsyncPath
	currentAsync := a.vendor == codec.Zhipu && r.URL.Path == a.vendor.ClientPrefix()+codec.ZhipuAsyncPath || a.vendor == codec.Stability && codec.StabilityAsync(strings.TrimPrefix(r.URL.Path, a.vendor.ClientPrefix()+"/stable-image/"))
	if a.vendor.DashScope() {
		header := r.Header.Get("X-DashScope-Async")
		if (async && (!strings.EqualFold(header, "enable") || len(r.Header.Values("X-DashScope-Async")) != 1)) || (!async && header != "") {
			writeError(w, 400, "invalid_async_header", "Use the image-generation endpoint with X-DashScope-Async: enable, or the multimodal-generation endpoint without this header")
			return
		}
	}
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	multipartVendor := a.vendor == codec.Ideogram || a.vendor == codec.Stability || a.vendor == codec.Recraft
	if err != nil || (t != "application/json" && (t != "multipart/form-data" || !multipartVendor)) {
		writeError(w, 415, "invalid_content_type", "Use the documented JSON or multipart request body")
		return
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, 401, "invalid_client_key", "Client Key is required")
		return
	}
	submissionID := clienthttp.NewSubmissionID("img_")
	body, err := a.readBody(r, t)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			writeError(w, 413, "request_too_large", "Image request exceeds byte limit")
		} else if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
			writeError(w, 503, "body_capacity_exhausted", "Image body capacity is temporarily exhausted")
		} else {
			writeError(w, 400, "invalid_request", "Invalid image request body")
		}
		return
	}
	if a.vendor == codec.Jimeng {
		if len(r.URL.Query()["Action"]) != 1 || len(r.URL.Query()["Version"]) != 1 || r.URL.Query().Get("Version") != codec.JimengVersion {
			writeError(w, 400, "invalid_action", "Use the documented Action and Version")
			return
		}
		if r.URL.Query().Get("Action") == codec.JimengPollAction {
			a.queryJimeng(w, r, principal, body)
			return
		}
		if r.URL.Query().Get("Action") != codec.JimengSubmitAction {
			writeError(w, 400, "invalid_action", "Unknown Jimeng action")
			return
		}
	}
	if a.vendor == codec.Hunyuan {
		if r.Header.Get("X-TC-Version") != codec.HunyuanVersion || len(r.Header.Values("X-TC-Version")) != 1 || len(r.Header.Values("X-TC-Action")) != 1 {
			writeError(w, 400, "invalid_version", "Use X-TC-Version: "+codec.HunyuanVersion)
			return
		}
		switch r.Header.Get("X-TC-Action") {
		case codec.HunyuanPollAction:
			var id string
			if json.Unmarshal(body["JobId"], &id) != nil {
				writeError(w, 400, "invalid_task_id", "JobId must be a string")
				return
			}
			a.queryImageTask(w, r, principal, id, model)
			return
		case codec.HunyuanSubmitAction:
		default:
			writeError(w, 400, "invalid_action", "Use the documented Hunyuan action")
			return
		}
	}
	if a.vendor == codec.Firefly && r.Header.Get("x-model-version") != "image5" {
		writeError(w, 400, "invalid_model_version", "Use x-model-version: image5")
		return
	}
	if model != "" && a.vendor != codec.Stability {
		body["model"], _ = json.Marshal(model)
	}
	format := "url"
	if raw, exists := body["response_format"]; exists {
		if json.Unmarshal(raw, &format) != nil {
			writeError(w, 400, "invalid_response_format", "Invalid response format")
			return
		}
		if a.vendor == codec.MiniMax && format == "base64" {
			format = "b64_json"
		}
		if format != "url" && format != "b64_json" {
			writeError(w, 400, "invalid_response_format", "Use url or b64_json")
			return
		}
	}
	if a.vendor == codec.Imagen || a.vendor == codec.Jimeng || a.vendor == codec.Stability {
		format = "b64_json"
	}
	if a.vendor == codec.Ideogram || a.vendor == codec.Zhipu || a.vendor == codec.Flux || a.vendor == codec.Hunyuan || a.vendor == codec.Firefly {
		format = "url"
	}
	if async {
		format = "url"
	}
	refs, err := a.vendor.ImageReferences(body)
	if err != nil {
		writeError(w, 400, "invalid_image", err.Error())
		return
	}
	if a.vendor == codec.Recraft && edit != (len(body["image_url"]) > 0 && string(body["image_url"]) != "null") {
		writeError(w, 400, "invalid_image", "Use /images/imageToImage with image_url or an image file; generation accepts style references without a source image")
		return
	}
	if (a.vendor == codec.Grok || a.vendor == codec.Ideogram) && edit != (len(refs) > 0) {
		message := "Use /images/edits with reference images, or /images/generations without them"
		if a.vendor == codec.Ideogram {
			message = "Use /remix with a reference image, or /generate without one"
		}
		writeError(w, 400, "invalid_image", message)
		return
	}
	inputs, preparations, inline, err := a.preflight(refs)
	if err != nil {
		writeError(w, 400, "invalid_image", err.Error())
		return
	}
	canonical, err := a.vendor.DecodeRequest(body, inputs)
	if a.vendor == codec.Stability {
		canonical, err = codec.DecodeStabilityRequest(body, inputs, model, strings.TrimPrefix(r.URL.Path, a.vendor.ClientPrefix()+"/stable-image/"))
	}
	if err != nil {
		writeError(w, 400, "invalid_request", err.Error())
		return
	}
	// Validate all fields and byte bounds before writing any input artifact.
	for i := range preparations {
		if canonical.Mask != nil && preparations[i].PlaceholderArtifactID == canonical.Mask.ArtifactID {
			preparations[i].Role, preparations[i].Position = intake.InputPreparationRoleMask, 0
		}
	}
	for index, data := range inline {
		if data == nil {
			continue
		}
		payload, _ := json.Marshal([]any{canonical.PublicModelID, r.URL.Path, submissionID, index})
		sum := sha256.Sum256(payload)
		input, err := artifactingress.MaterializeInline(r.Context(), a.options.InputIngress, principal, artifactingress.CreateCommand{IdempotencyScope: r.URL.Path + "#inline-v1", IdempotencyKey: "inl_" + hex.EncodeToString(sum[:]), Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: inputs[index].MediaType}, data)
		if err != nil {
			writeFailure(w, err)
			return
		}
		input.SourceFormat = inputs[index].SourceFormat
		canonical.RemapImageArtifact(inputs[index].ArtifactID, input.ArtifactID)
		for i := range canonical.Inputs {
			if canonical.Inputs[i].ArtifactID == inputs[index].ArtifactID {
				canonical.Inputs[i] = input
			}
		}
		if canonical.Mask != nil && canonical.Mask.ArtifactID == inputs[index].ArtifactID {
			canonical.Mask = &input
		}
	}
	projection, delivery := jobcontrol.ProjectionURL, intake.DeliveryURL
	if format == "b64_json" {
		projection, delivery = jobcontrol.ProjectionBase64, intake.DeliveryBase64
	}
	identity := Identity(a.vendor)
	if canonical.ImageSemantics != nil {
		canonical.ImageSemantics.URLResult = projection == jobcontrol.ProjectionURL
		canonical.ImageSemantics.Base64Result = projection == jobcontrol.ProjectionBase64
	}
	if canonical.ImageSemantics != nil && canonical.ImageSemantics.Delivery {
		if _, explicit := body["response_format"]; explicit {
			canonical.RequestedDelivery = strings.ToUpper(string(delivery))
		}
	}
	command := intake.CreateCommand{SubmissionID: submissionID, ClientProtocol: identity, CanonicalRequest: canonical, InputPreparations: preparations, Delivery: delivery}
	asyncResponse := currentAsync || async || a.vendor == codec.Firefly || a.vendor == codec.Flux || a.vendor == codec.Hunyuan || a.vendor == codec.Jimeng
	var accepted intake.CreateResult
	var reservation *nativebridge.Reservation
	if asyncResponse {
		accepted, err = a.creator.CreateJob(r.Context(), principal, command)
	} else {
		accepted, reservation, err = nativebridge.AcceptJob(r.Context(), a.creator, a.waiter, principal, command)
		defer reservation.Release()
	}
	if accepted.Job.ID != "" {
		clienthttp.BindExchangeJob(r.Context(), accepted.Job.ID)
		w.Header().Set("X-Media2API-Job-ID", accepted.Job.ID)
	}
	if err != nil {
		if errors.Is(err, nativebridge.ErrCapacity) {
			w.Header().Set("Retry-After", "1")
			message := "Image wait capacity is temporarily exhausted; no new Job was accepted"
			if accepted.Job.ID != "" {
				message = "Image wait capacity is temporarily exhausted; the accepted Job continues"
			}
			writeError(w, http.StatusServiceUnavailable, "sync_wait_capacity_exhausted", message)
			return
		}
		writeFailure(w, err)
		return
	}
	clienthttp.ReleaseAdmission(r.Context())
	w.Header().Set("X-Media2API-Job-ID", accepted.Job.ID)
	if a.vendor == codec.Firefly {
		a.writeFireflyAccepted(w, r, accepted.Job.ID)
		return
	}
	if currentAsync {
		a.writeCurrentTask(w, accepted.Job.ID, "PROCESSING")
		return
	}
	if a.vendor == codec.Flux || a.vendor == codec.Hunyuan {
		status := "Pending"
		if a.vendor == codec.Hunyuan {
			status = "1"
		}
		a.writeImageTask(w, r, accepted.Job.ID, status)
		return
	}
	if async {
		writeDashScopeTask(w, accepted.Job.ID, "PENDING")
		return
	}
	if a.vendor == codec.Jimeng {
		writeJimeng(w, 10000, "Success", map[string]any{"task_id": accepted.Job.ID})
		return
	}
	current, err := reservation.Wait(r.Context(), principal, identity, accepted.Job.ID)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeFailure(w, err)
		return
	}
	if current.Snapshot.Status != job.StatusSucceeded {
		if current.Error != nil {
			status := clienthttp.NormalizeErrorStatus(current.Error.Status, http.StatusBadGateway)
			writeError(w, status, current.Error.Code, current.Error.Message)
		} else if current.Snapshot.Status == job.StatusCanceled {
			writeError(w, 409, "job_canceled", "Image job was canceled")
		} else {
			writeError(w, 502, "media_execution_failed", "Image generation failed")
		}
		return
	}
	if canonical.ImageSemantics != nil && canonical.ImageSemantics.Delivery && current.MediaPolicy.ResponseFormatMode == "LOCAL" {
		projection = current.ImageProjection(projection)
	}
	artifacts, err := a.controller.ListArtifacts(reservation.ProjectionContext(r.Context()), principal, identity, accepted.Job.ID, projection)
	if err != nil {
		writeFailure(w, err)
		return
	}
	defer artifacts.Release()
	if a.vendor == codec.Stability && !strings.Contains(r.Header.Get("Accept"), "application/json") {
		if len(artifacts.Artifacts) == 0 || len(artifacts.Artifacts[0].Bytes) == 0 {
			writeError(w, 503, "artifact_projection_unavailable", "Image bytes are unavailable")
			return
		}
		output := artifacts.Artifacts[0]
		w.Header().Set("Content-Type", output.MediaType)
		w.Header().Set("finish-reason", "SUCCESS")
		_, _ = w.Write(output.Bytes)
		return
	}
	response, err := Render(a.vendor, current, artifacts.Artifacts, projection)
	if err != nil {
		writeError(w, 503, "artifact_projection_unavailable", "Completed image projection is unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func (a *adapter) preflight(refs []string) ([]media.ArtifactReference, []intake.InputPreparationRequest, [][]byte, error) {
	if len(refs) > 16 {
		return nil, nil, nil, fmt.Errorf("at most 16 input images are supported")
	}
	inputs := make([]media.ArtifactReference, len(refs))
	inline := make([][]byte, len(refs))
	var preparations []intake.InputPreparationRequest
	remaining := a.options.MaxTotalBytes
	for i, ref := range refs {
		id := fmt.Sprintf("vendor-image-%d", i)
		if a.vendor == codec.Firefly && strings.HasPrefix(ref, "artifact:") {
			inputs[i] = media.ArtifactReference{ArtifactID: strings.TrimPrefix(ref, "artifact:"), MediaType: "image/unknown"}
		} else if strings.HasPrefix(ref, "data:") {
			header, encoded, ok := strings.Cut(strings.TrimPrefix(ref, "data:"), ",")
			if !ok || !strings.HasSuffix(header, ";base64") {
				return nil, nil, nil, fmt.Errorf("image data URL must use Base64")
			}
			mt, err := artifact.CanonicalImageMediaType(strings.TrimSuffix(header, ";base64"))
			if err != nil {
				return nil, nil, nil, err
			}
			limit := min(a.options.MaxArtifactBytes, remaining)
			data, err := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)), limit+1))
			if err != nil || len(data) == 0 || int64(len(data)) > limit {
				return nil, nil, nil, fmt.Errorf("invalid image data or image byte limit exceeded")
			}
			remaining -= int64(len(data))
			inline[i] = data
			inputs[i] = media.ArtifactReference{ArtifactID: id, MediaType: mt, SourceFormat: "BASE64"}
			if a.options.InputIngress == nil {
				return nil, nil, nil, fmt.Errorf("input image storage is unavailable")
			}
		} else {
			prep := intake.InputPreparationRequest{PlaceholderArtifactID: id, SourceURL: ref, Role: intake.InputPreparationRoleInput, Position: i}
			if err := prep.Validate(); err != nil {
				return nil, nil, nil, err
			}
			preparations = append(preparations, prep)
			// MIME is unknown until the shared fetcher verifies the image. The
			// execution input resolver supplies that verified MIME to encoders.
			inputs[i] = media.ArtifactReference{ArtifactID: id, MediaType: "image/unknown", SourceFormat: "URL"}
		}
	}
	return inputs, preparations, inline, nil
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	_ = clienthttp.WriteJSONError(w, status, map[string]any{"error": map[string]string{"code": code, "message": message, "type": "request_error"}}, "", 0, "")
}

func writeFailure(w http.ResponseWriter, err error) {
	status, code, message := 503, "temporarily_unavailable", "Image processing is temporarily unavailable; the accepted Job may continue"
	if f, ok := intake.FaultFrom(err); ok {
		code, message = f.Code, f.Message
		status = clienthttp.IntakeFaultStatus(f.Kind)
	}
	if f, ok := artifactingress.FaultFrom(err); ok {
		message = f.Message
		switch f.Kind {
		case artifactingress.FaultBadRequest:
			status = 400
		case artifactingress.FaultConflict, artifactingress.FaultExpired:
			status = 409
		case artifactingress.FaultTooLarge:
			status = 413
		case artifactingress.FaultUnprocessable:
			status = 422
		}
	}
	if errors.Is(err, nativebridge.ErrTimeout) {
		status, code = 504, "sync_wait_timeout"
	}
	if errors.Is(err, jobcontrol.ErrProjectionTooLarge) {
		status, code, message = 413, "artifact_projection_too_large", "Requested image projection exceeds byte limit"
	}
	if status == 503 || status == 504 || status == 429 {
		w.Header().Set("Retry-After", "1")
	}
	writeError(w, status, code, message)
}
