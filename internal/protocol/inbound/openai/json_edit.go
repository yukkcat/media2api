package openaiin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

func (adapter *Adapter) decodeJSONEdit(ctx context.Context, principal intake.AuthenticatedClient, request generated.ImageEditJSONRequest) (intake.CreateCommand, jobcontrol.Projection, error) {
	return mapJSONEdit(request, adapter.maxEditArtifactBytes, adapter.maxEditTotalBytes, func(command intake.CreateCommand, file editFile, role string, index int) (media.ArtifactReference, error) {
		return adapter.materializeEdit(ctx, principal, command, file, role, index)
	}, clienthttp.ProtocolExtras(ctx))
}

// The same pure mapping is used for production ingress and bounded sample previews.
func mapJSONEdit(request generated.ImageEditJSONRequest, maxArtifactBytes, maxTotalBytes int64, materialize func(intake.CreateCommand, editFile, string, int) (media.ArtifactReference, error), suppliedExtras ...*media.ProtocolExtras) (intake.CreateCommand, jobcontrol.Projection, error) {
	var extras *media.ProtocolExtras
	if len(suppliedExtras) > 0 {
		extras = suppliedExtras[0]
		if err := extras.Validate(); err != nil {
			return intake.CreateCommand{}, "", editBadRequest("Extra edit parameters are invalid", "")
		}
	}
	encoded, err := json.Marshal(request)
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
	submissionID := command.SubmissionID
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.ExtraParameters = extras.Clone()
	if len(request.Images) < 1 || len(request.Images) > maxEditImages {
		return intake.CreateCommand{}, "", editBadRequest("Provide between 1 and 16 images", "images")
	}
	native := make(map[string]any)
	if command.CanonicalRequest.NativeRequest != nil {
		_ = json.Unmarshal(command.CanonicalRequest.NativeRequest.Body, &native)
	}
	total := int64(0)
	mapReference := func(reference generated.ImageReference, role string, index int) (map[string]any, error) {
		if (reference.ImageUrl == nil) == (reference.FileId == nil) {
			return nil, editBadRequest("Provide exactly one of image_url or file_id", role)
		}
		if reference.FileId != nil {
			if strings.TrimSpace(*reference.FileId) == "" {
				return nil, editBadRequest("file_id cannot be empty", role)
			}
			return map[string]any{"file_id": *reference.FileId}, nil
		}
		value := *reference.ImageUrl
		if !strings.HasPrefix(value, "data:") {
			parsed, err := url.Parse(value)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
				return nil, editBadRequest("image_url must be an absolute HTTPS URL or a Base64 image data URL", role)
			}
			// Keep URL fetching behind the shared Input Preparation seam. The
			// provider must only ever see a durable Artifact ID, never a
			// caller-controlled URL.
			position := len(command.CanonicalRequest.Inputs)
			preparationRole := intake.InputPreparationRoleInput
			placeholder := pendingEditArtifactID(submissionID, value, role, position)
			input := media.ArtifactReference{ArtifactID: placeholder, SourceFormat: "URL"}
			if role == "mask" {
				preparationRole = intake.InputPreparationRoleMask
				position = 0
				placeholder = pendingEditArtifactID(submissionID, value, role, position)
				input = media.ArtifactReference{ArtifactID: placeholder, SourceFormat: "URL"}
				command.CanonicalRequest.Mask = &input
			} else {
				command.CanonicalRequest.Inputs = append(command.CanonicalRequest.Inputs, input)
			}
			command.InputPreparations = append(command.InputPreparations, intake.InputPreparationRequest{
				PlaceholderArtifactID: placeholder,
				SourceURL:             value,
				Role:                  preparationRole,
				Position:              position,
			})
			if role == "mask" {
				return map[string]any{"artifact_mask": true}, nil
			}
			return map[string]any{"artifact_index": position}, nil
		}
		header, data, ok := strings.Cut(value, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return nil, editBadRequest("Invalid Base64 image data URL", role)
		}
		mediaType := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
		if (mediaType != "image/png" && mediaType != "image/jpeg" && mediaType != "image/webp") || (role == "mask" && mediaType != "image/png") {
			return nil, editBadRequest("Image references must be PNG, JPEG, or WebP; masks must be PNG", role)
		}
		limit := min(maxArtifactBytes, maxTotalBytes-total)
		if role == "mask" {
			limit = min(limit, 4<<20)
		}
		if int64(base64.StdEncoding.DecodedLen(len(data))) > limit+2 {
			return nil, editBadRequest("Image reference exceeds the configured byte limit", role)
		}
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(decoded) == 0 || int64(len(decoded)) > limit {
			return nil, editBadRequest("Invalid or oversized image data URL", role)
		}
		if role != "mask" {
			if detected, detectErr := artifact.CanonicalImageMediaType(http.DetectContentType(decoded)); detectErr == nil && (detected == "image/png" || detected == "image/jpeg" || detected == "image/webp") {
				mediaType = detected
			}
		}
		total += int64(len(decoded))
		input, err := materialize(command, editFile{data: decoded, mediaType: mediaType}, role, index)
		if err != nil {
			return nil, err
		}
		input.SourceFormat = "BASE64"
		if role == "mask" {
			command.CanonicalRequest.Mask = &input
			return map[string]any{"artifact_mask": true}, nil
		}
		position := len(command.CanonicalRequest.Inputs)
		command.CanonicalRequest.Inputs = append(command.CanonicalRequest.Inputs, input)
		return map[string]any{"artifact_index": position}, nil
	}
	images := make([]map[string]any, 0, len(request.Images))
	for i, reference := range request.Images {
		mapped, err := mapReference(reference, "image", i)
		if err != nil {
			return intake.CreateCommand{}, "", fmt.Errorf("image reference %d: %w", i, err)
		}
		images = append(images, mapped)
	}
	native["images"] = images
	if request.Mask != nil {
		mapped, err := mapReference(*request.Mask, "mask", 0)
		if err != nil {
			return intake.CreateCommand{}, "", err
		}
		native["mask"] = mapped
	}
	encoded, _ = json.Marshal(native)
	command.CanonicalRequest.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: encoded, Stream: request.Stream != nil && *request.Stream}
	return command, projection, nil
}

func pendingEditArtifactID(submissionID, sourceURL, role string, position int) string {
	payload := fmt.Sprintf("openai-json-edit-url-v1\x00%s\x00%s\x00%s\x00%d", submissionID, role, sourceURL, position)
	digest := sha256.Sum256([]byte(payload))
	return "pending_" + hex.EncodeToString(digest[:])
}
