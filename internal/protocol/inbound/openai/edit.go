package openaiin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
	_ "golang.org/x/image/webp"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const (
	editPath          = "/v1/images/edits"
	editInputScope    = "/v1/images/edits#multipart-input-v1"
	maxEditImages     = 16
	maxEditFieldBytes = int64(128 << 10)
)

func (options *HandlerOptions) normalizeEditLimits() error {
	if options.MaxEditRequestBodyBytes == 0 {
		options.MaxEditRequestBodyBytes = 172 << 20
	}
	if options.MaxEditBodyInFlightBytes == 0 {
		options.MaxEditBodyInFlightBytes = 192 << 20
	}
	if options.MaxEditArtifactBytes == 0 {
		options.MaxEditArtifactBytes = 50 << 20
	}
	if options.MaxEditTotalBytes == 0 {
		options.MaxEditTotalBytes = 128 << 20
	}
	if options.MaxEditRequestBodyBytes < 1 || options.MaxEditBodyInFlightBytes < 1 || options.MaxEditArtifactBytes < 1 || options.MaxEditTotalBytes < options.MaxEditArtifactBytes {
		return errors.New("OpenAI edit upload byte limits are invalid")
	}
	return nil
}

type editFile struct {
	data      []byte
	mediaType string
}

// EditImage translates multipart input into the same Canonical Request used by
// all Client plugins. Files stay within the HTTP byte admission while parsing;
// only verified Artifact references cross the durable Job boundary.
func (adapter *Adapter) EditImage(ctx context.Context, request generated.EditImageRequestObject) (generated.EditImageResponseObject, error) {
	principal, ok := clienthttp.Principal(ctx)
	if !ok {
		return editResponse{errorObject(http.StatusUnauthorized, openAIError("invalid_client_key", "Client Key is invalid", "authentication_error", ""), 0, "")}, nil
	}
	command, projection, err := adapter.decodeEdit(ctx, principal, request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return editResponse{editErrorObject(err)}, nil
	}
	response, err := adapter.executeImage(ctx, principal, command, projection)
	if err != nil {
		return nil, err
	}
	return editResponse{response}, nil
}

// Adapt the generated response visitor without duplicating the rendering path.
type editResponse struct {
	generated.CreateImageResponseObject
}

func (response editResponse) VisitEditImageResponse(writer http.ResponseWriter) error {
	return response.VisitCreateImageResponse(writer)
}

func (adapter *Adapter) decodeEdit(ctx context.Context, principal intake.AuthenticatedClient, request generated.EditImageRequestObject) (intake.CreateCommand, jobcontrol.Projection, error) {
	if request.JSONBody != nil {
		return adapter.decodeJSONEdit(ctx, principal, *request.JSONBody)
	}
	fields, images, mask, err := adapter.readEdit(ctx, request.MultipartBody)
	if err != nil {
		return intake.CreateCommand{}, "", err
	}
	fields, extras, err := splitEditParameters(fields)
	if err != nil {
		return intake.CreateCommand{}, "", err
	}
	if err := adapter.editFieldSchema.VisitJSON(fields); err != nil {
		return intake.CreateCommand{}, "", editSchemaBadRequest(err)
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return intake.CreateCommand{}, "", err
	}
	var body generated.ImageGenerationRequest
	if err := json.Unmarshal(encoded, &body); err != nil {
		return intake.CreateCommand{}, "", err
	}
	command, projection, err := toCreateCommand(generated.CreateImageRequestObject{Body: &body})
	if err != nil {
		return intake.CreateCommand{}, "", err
	}
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.ExtraParameters = extras.Clone()
	command.CanonicalRequest.Inputs = make([]media.ArtifactReference, len(images))
	for index, file := range images {
		input, err := adapter.materializeEdit(ctx, principal, command, file, "image", index)
		if err != nil {
			return intake.CreateCommand{}, "", err
		}
		input.SourceFormat = "BASE64"
		command.CanonicalRequest.Inputs[index] = input
	}
	if mask != nil {
		input, err := adapter.materializeEdit(ctx, principal, command, *mask, "mask", 0)
		if err != nil {
			return intake.CreateCommand{}, "", err
		}
		input.SourceFormat = "BASE64"
		command.CanonicalRequest.Mask = &input
	}
	return command, projection, nil
}

func editSchemaBadRequest(err error) error {
	var schemaError *openapi3.SchemaError
	if errors.As(err, &schemaError) {
		pointer := schemaError.JSONPointer()
		if len(pointer) > 0 {
			field := pointer[len(pointer)-1]
			if officialRequestField(field) {
				return editBadRequest("Edit field does not conform to the image request contract", field)
			}
		}
	}
	return editBadRequest("Edit fields do not conform to the image request contract", "")
}

func (adapter *Adapter) readEdit(ctx context.Context, reader *multipart.Reader) (map[string]any, []editFile, *editFile, error) {
	if reader == nil {
		return nil, nil, nil, editBadRequest("Request body must be multipart/form-data", "")
	}
	fields := make(map[string]any)
	var images []editFile
	var mask *editFile
	var total int64
	imageForm := ""
	for parts := 0; ; parts++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if parts >= 32 {
			return nil, nil, nil, editBadRequest("Too many multipart parts", "")
		}
		name := part.FormName()
		if len(part.Header.Values("Content-Disposition")) != 1 || len(part.Header.Values("Content-Type")) > 1 || part.Header.Get("Content-Transfer-Encoding") != "" {
			return nil, nil, nil, editBadRequest("Multipart part headers are invalid", name)
		}
		isFile := name == "image" || name == "image[]" || name == "mask"
		if !isFile {
			if part.FileName() != "" || name == "" || len(name) > 128 || (officialRequestField(name) && !editScalarField(name)) {
				return nil, nil, nil, editBadRequest("Unsupported edit field", name)
			}
			if _, exists := fields[name]; exists {
				return nil, nil, nil, editBadRequest("Duplicate edit field", name)
			}
			value, err := readEditBytes(part, maxEditFieldBytes)
			if err != nil {
				return nil, nil, nil, err
			}
			if !utf8.Valid(value) {
				return nil, nil, nil, editBadRequest("Edit fields must contain valid UTF-8", name)
			}
			switch name {
			case "n", "output_compression", "partial_images":
				if len(value) == 0 {
					return nil, nil, nil, editBadRequest("Integer edit field is invalid", name)
				}
				for _, digit := range value {
					if digit < '0' || digit > '9' {
						return nil, nil, nil, editBadRequest("Integer edit field is invalid", name)
					}
				}
				integer, err := strconv.ParseInt(string(value), 10, 32)
				if err != nil {
					return nil, nil, nil, editBadRequest("Integer edit field is invalid", name)
				}
				fields[name] = float64(integer)
			case "stream":
				if string(value) != "true" && string(value) != "false" {
					return nil, nil, nil, editBadRequest("stream must be true or false", name)
				}
				fields[name] = string(value) == "true"
			default:
				fields[name] = string(value)
			}
			continue
		}
		if part.FileName() == "" {
			return nil, nil, nil, editBadRequest("Image and mask parts must be file uploads", name)
		}
		if name == "mask" {
			if mask != nil {
				return nil, nil, nil, editBadRequest("Only one mask is supported", name)
			}
		} else {
			if len(images) >= maxEditImages || (imageForm != "" && (name != imageForm || name == "image")) {
				return nil, nil, nil, editBadRequest("Use one image file or at most 16 image[] files without mixing forms", name)
			}
			imageForm = name
		}
		limit := min(adapter.maxEditArtifactBytes, adapter.maxEditTotalBytes-total)
		if name == "mask" {
			limit = min(limit, 4<<20)
		}
		data, err := readEditBytes(part, limit)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(data) == 0 {
			return nil, nil, nil, editBadRequest("Image files must not be empty", name)
		}
		total += int64(len(data))
		mediaType := part.Header.Get("Content-Type")
		if mediaType != "" {
			mediaType, _, err = mime.ParseMediaType(mediaType)
			if err != nil {
				return nil, nil, nil, editBadRequest("Image Content-Type is invalid", name)
			}
		}
		if mediaType == "" || mediaType == "application/octet-stream" {
			mediaType = http.DetectContentType(data)
		}
		mediaType, err = artifact.CanonicalImageMediaType(mediaType)
		if err != nil || (mediaType != "image/png" && mediaType != "image/jpeg" && mediaType != "image/webp") || (name == "mask" && mediaType != "image/png") {
			return nil, nil, nil, &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Message: "Input images must be PNG, JPEG, or WebP; masks must be PNG", Param: name}
		}
		if name != "mask" {
			if detected, detectErr := artifact.CanonicalImageMediaType(http.DetectContentType(data)); detectErr == nil && (detected == "image/png" || detected == "image/jpeg" || detected == "image/webp") {
				mediaType = detected
			}
		}
		file := editFile{data: data, mediaType: mediaType}
		if name == "mask" {
			mask = &file
		} else {
			images = append(images, file)
		}
	}
	if len(images) == 0 {
		return nil, nil, nil, editBadRequest("At least one image file is required", "image")
	}
	if mask != nil {
		first, _, imageErr := image.DecodeConfig(bytes.NewReader(images[0].data))
		maskConfig, format, maskErr := image.DecodeConfig(bytes.NewReader(mask.data))
		if imageErr != nil || maskErr != nil || format != "png" || first.Width != maskConfig.Width || first.Height != maskConfig.Height {
			return nil, nil, nil, &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Message: "Mask must be a PNG with the same dimensions as the first image", Param: "mask"}
		}
	}
	return fields, images, mask, nil
}

func editScalarField(name string) bool {
	switch name {
	case "model", "prompt", "n", "quality", "size", "response_format", "background", "output_format", "output_compression", "user", "input_fidelity", "moderation", "stream", "partial_images":
		return true
	default:
		return false
	}
}

func readEditBytes(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Message: "Multipart input exceeds the configured byte limit"}
	}
	return data, nil
}

func editBadRequest(message, param string) error {
	return intake.NewFault(intake.FaultBadRequest, "invalid_edit_request", message, param)
}

func editArtifactKey(model, jobKey, role string, position int) string {
	// Filenames, boundaries and content are excluded from identity. Upload runs
	// again for the same submission, so changed bytes at the same position conflict.
	payload, _ := json.Marshal(struct {
		Model, JobKey, Role string
		Position            int
	}{model, jobKey, role, position})
	digest := sha256.Sum256(payload)
	return "edt_" + hex.EncodeToString(digest[:])
}

func (adapter *Adapter) materializeEdit(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand, file editFile, role string, index int) (media.ArtifactReference, error) {
	input, err := artifactingress.MaterializeInline(ctx, adapter.inputIngress, client, artifactingress.CreateCommand{
		IdempotencyScope: editInputScope, IdempotencyKey: editArtifactKey(command.CanonicalRequest.PublicModelID, command.SubmissionID, role, index),
		Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: file.mediaType,
	}, file.data)
	if err != nil {
		if _, ok := artifactingress.FaultFrom(err); !ok && !errors.Is(err, artifactingress.ErrExpired) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			err = &artifactingress.Fault{Kind: artifactingress.FaultUnavailable, Message: "Image input storage is temporarily unavailable", Cause: err}
		}
	}
	return input, err
}

func editErrorObject(err error) generated.CreateImageResponseObject {
	if fault, ok := intake.FaultFrom(err); ok {
		return intakeFaultObject(fault)
	}
	if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
		return errorObject(http.StatusServiceUnavailable, openAIError("upload_capacity_exhausted", "Image upload capacity is temporarily exhausted", "server_error", ""), 1, "")
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errorObject(http.StatusRequestEntityTooLarge, openAIError("request_too_large", "Multipart request exceeds the configured byte limit", "invalid_request_error", ""), 0, "")
	}
	status, code, message, param := http.StatusBadRequest, "invalid_edit_request", "Multipart request is invalid", ""
	retryAfter := 0
	if errors.Is(err, artifactingress.ErrExpired) {
		status, code, message = http.StatusConflict, "artifact_ingress_expired", "Image input session expired; submit the image request again"
	} else if fault, ok := artifactingress.FaultFrom(err); ok {
		message, param = fault.Message, fault.Param
		switch fault.Kind {
		case artifactingress.FaultBadRequest:
		case artifactingress.FaultTooLarge:
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		case artifactingress.FaultConflict, artifactingress.FaultExpired:
			status, code = http.StatusConflict, "artifact_ingress_conflict"
		case artifactingress.FaultUnprocessable:
			status, code = http.StatusUnprocessableEntity, "invalid_image_input"
		default:
			status, code, message, retryAfter = http.StatusServiceUnavailable, "artifact_ingress_unavailable", "Image input storage is temporarily unavailable; submit the image request again", 1
		}
	}
	errorType := "invalid_request_error"
	if status >= 500 {
		errorType = "server_error"
	}
	return errorObject(status, openAIError(code, message, errorType, param), retryAfter, "")
}

func writeEditBodyCapacity(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Retry-After", "1")
	writeError(writer, request, http.StatusServiceUnavailable, openAIError("upload_capacity_exhausted", "Image upload capacity is temporarily exhausted", "server_error", ""))
}
