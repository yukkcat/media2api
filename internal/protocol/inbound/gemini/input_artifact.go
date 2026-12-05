package geminiin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/inputsource"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const (
	inlineArtifactScope = "/v1beta/models:generateContent#inline-input-v1"
	maxInputImages      = 16
)

// resolveInputs performs protocol-specific preflight before using the shared
// Ingress Module. The HTTP byte admission protects decoding as well as this
// step; images within a request are uploaded sequentially, without fan-out.
func (adapter *Adapter) resolveInputs(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand, images []generated.Blob) ([]media.ArtifactReference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, nil
	}
	if len(images) > maxInputImages {
		return nil, &artifactingress.Fault{Kind: artifactingress.FaultBadRequest, Message: "At most 16 input images are supported"}
	}
	var total int64
	prepared := make(map[int]intake.InputPreparationRequest, len(command.InputPreparations))
	for _, preparation := range command.InputPreparations {
		prepared[preparation.Position] = preparation
	}
	for index := range images {
		if _, found := prepared[index]; found {
			continue
		}
		size := int64(len(images[index].Data))
		if size == 0 {
			return nil, &artifactingress.Fault{Kind: artifactingress.FaultBadRequest, Message: "Inline image data must not be empty"}
		}
		if size > adapter.maxInlineArtifactBytes || size > adapter.maxInlineTotalBytes-total {
			return nil, &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Message: "Inline image data exceeds the configured byte limit"}
		}
		total += size
		mediaType, err := inputsource.CanonicalMultimodalInputMediaType(images[index].MimeType)
		if err != nil {
			return nil, &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Message: "Inline media type is unsupported"}
		}
		if strings.HasPrefix(mediaType, "image/") {
			if detected, detectErr := artifact.CanonicalImageMediaType(http.DetectContentType(images[index].Data)); detectErr == nil {
				mediaType = detected
			}
		} else {
			prefixLen := min(len(images[index].Data), 512)
			if _, detectErr := inputsource.DetectMultimodalInputMediaType(images[index].Data[:prefixLen], mediaType); detectErr != nil {
				return nil, &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Message: "Inline PDF or video data does not match its declared media type"}
			}
		}
		images[index].MimeType = mediaType
	}
	if adapter.inputIngress == nil && len(images) > len(prepared) {
		return nil, &artifactingress.Fault{Kind: artifactingress.FaultUnavailable, Message: "Image input storage is temporarily unavailable"}
	}
	inputs := make([]media.ArtifactReference, len(images))
	for index, image := range images {
		if preparation, found := prepared[index]; found {
			inputs[index] = media.ArtifactReference{ArtifactID: preparation.PlaceholderArtifactID, MediaType: preparation.DeclaredMediaType, SourceFormat: "URL"}
			continue
		}
		input, err := artifactingress.MaterializeInline(ctx, adapter.inputIngress, client, artifactingress.CreateCommand{
			IdempotencyScope: inlineArtifactScope,
			IdempotencyKey:   inlineArtifactKey(command.CanonicalRequest.PublicModelID, command.SubmissionID, index),
			Encoding:         artifactingress.EncodingRaw,
			MediaKind:        media.KindImage,
			MediaType:        image.MimeType,
			AllowMultimodal:  true,
		}, image.Data)
		if err != nil {
			return nil, err
		}
		input.SourceFormat = "BASE64"
		inputs[index] = input
	}
	return inputs, nil
}

func inlineArtifactKey(model, jobKey string, position int) string {
	// Content is deliberately excluded: changed bytes with the same logical
	// image position must conflict, not create a replacement Artifact.
	payload, _ := json.Marshal(struct {
		Model    string
		JobKey   string
		Position int
	}{model, jobKey, position})
	digest := sha256.Sum256(payload)
	return "inl_" + hex.EncodeToString(digest[:])
}

func ingressErrorObject(err error) generated.GenerateContentResponseObject {
	status, googleStatus, message := http.StatusServiceUnavailable, "UNAVAILABLE", "Image input storage is temporarily unavailable; submit the image request again"
	retryAfter := 1
	if errors.Is(err, artifactingress.ErrExpired) {
		status, googleStatus, message, retryAfter = http.StatusConflict, "ABORTED", "Image input session expired; submit the image request again", 0
	} else if fault, ok := artifactingress.FaultFrom(err); ok {
		switch fault.Kind {
		case artifactingress.FaultBadRequest:
			status, googleStatus, message, retryAfter = http.StatusBadRequest, "INVALID_ARGUMENT", fault.Message, 0
		case artifactingress.FaultConflict, artifactingress.FaultExpired:
			status, googleStatus, message, retryAfter = http.StatusConflict, "ABORTED", fault.Message, 0
		case artifactingress.FaultTooLarge:
			status, googleStatus, message, retryAfter = http.StatusRequestEntityTooLarge, "RESOURCE_EXHAUSTED", fault.Message, 0
		case artifactingress.FaultUnprocessable:
			status, googleStatus, message, retryAfter = http.StatusUnprocessableEntity, "FAILED_PRECONDITION", fault.Message, 0
		}
	}
	return errorObject(status, googleError(status, message, googleStatus), retryAfter, "")
}
