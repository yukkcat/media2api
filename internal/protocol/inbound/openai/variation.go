package openaiin

import (
	"context"
	"encoding/json"
	"net/http"

	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const variationPath = "/v1/images/variations"

type variationResponse struct {
	generated.CreateImageResponseObject
}

func (response variationResponse) VisitCreateImageVariationResponse(w http.ResponseWriter) error {
	return response.VisitCreateImageResponse(w)
}

func (adapter *Adapter) CreateImageVariation(ctx context.Context, request generated.CreateImageVariationRequestObject) (generated.CreateImageVariationResponseObject, error) {
	principal, ok := clienthttp.Principal(ctx)
	if !ok {
		return variationResponse{errorObject(http.StatusUnauthorized, openAIError("invalid_client_key", "Client Key is invalid", "authentication_error", ""), 0, "")}, nil
	}
	fields, images, mask, err := adapter.readEdit(ctx, request.Body)
	if err != nil {
		return variationResponse{editErrorObject(err)}, nil
	}
	if len(images) != 1 || mask != nil {
		return variationResponse{editErrorObject(editBadRequest("Variations require exactly one image without a mask", "image"))}, nil
	}
	fields, extras, err := splitEditParameters(fields)
	if err != nil {
		return variationResponse{editErrorObject(err)}, nil
	}
	for name := range fields {
		switch name {
		case "model", "n", "response_format", "size", "user":
		default:
			return variationResponse{editErrorObject(editBadRequest("Unsupported variation field", name))}, nil
		}
	}
	if _, ok := fields["model"]; !ok {
		fields["model"] = "dall-e-2"
	}
	// Reuse the common scalar schema, then remove the schema-only prompt before
	// persisting the canonical variation request.
	fields["prompt"] = "variation"
	if err := adapter.editFieldSchema.VisitJSON(fields); err != nil {
		return variationResponse{editErrorObject(editBadRequest("Invalid variation parameters", ""))}, nil
	}
	encoded, _ := json.Marshal(fields)
	var body generated.ImageGenerationRequest
	if err := json.Unmarshal(encoded, &body); err != nil {
		return nil, err
	}
	command, projection, err := toCreateCommand(generated.CreateImageRequestObject{Body: &body})
	if err != nil {
		return variationResponse{editErrorObject(err)}, nil
	}
	command.CanonicalRequest.Operation = media.OperationVariation
	command.CanonicalRequest.ExtraParameters = extras.Clone()
	command.CanonicalRequest.Prompt = ""
	input, err := adapter.materializeEdit(ctx, principal, command, images[0], "variation", 0)
	if err != nil {
		return variationResponse{editErrorObject(err)}, nil
	}
	input.SourceFormat = "BASE64"
	command.CanonicalRequest.Inputs = []media.ArtifactReference{input}
	response, err := adapter.executeImage(ctx, principal, command, projection)
	if err != nil {
		return nil, err
	}
	return variationResponse{response}, nil
}
