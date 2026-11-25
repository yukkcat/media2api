package operatorhttp

import (
	"context"
	"encoding/json"

	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/imagepreview"
)

func (adapter *Adapter) PreviewImageConversion(ctx context.Context, request generated.PreviewImageConversionRequestObject) (generated.PreviewImageConversionResponseObject, error) {
	if request.Body == nil {
		return generated.PreviewImageConversion400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Preview body is required"))}, nil
	}
	b := request.Body
	input := imagepreview.Input{ClientProtocol: string(b.ClientProtocol), ProviderProtocol: string(b.ProviderProtocol), PublicModel: b.PublicModel, UpstreamModel: b.UpstreamModel}
	if b.Direction != nil {
		input.Direction = string(*b.Direction)
	}
	if b.Request != nil {
		input.Request = *b.Request
	}
	if b.ProviderResponse != nil {
		input.ProviderResponse = *b.ProviderResponse
	}
	if b.ImageRules != nil {
		raw, err := json.Marshal(b.ImageRules)
		if err != nil {
			return nil, err
		}
		var rules []media.ImageRule
		if err = json.Unmarshal(raw, &rules); err != nil {
			return nil, err
		}
		input.ImageRules = rules
	}
	if b.ClientOperation != nil {
		input.ClientOperation = *b.ClientOperation
	}
	if b.ClientTemplate != nil {
		input.ClientTemplate = *b.ClientTemplate
	}
	if b.ProviderTemplate != nil {
		input.ProviderTemplate = *b.ProviderTemplate
	}
	result := imagepreview.Convert(input)
	// Keep the versioned OpenAPI DTO as the HTTP boundary.
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var response generated.PreviewImageConversion200JSONResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	return response, nil
}
