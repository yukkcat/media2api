package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func (adapter *Adapter) ListProtocolTemplates(ctx context.Context, request generated.ListProtocolTemplatesRequestObject) (generated.ListProtocolTemplatesResponseObject, error) {
	if adapter.templateCatalog == nil {
		return generated.ListProtocolTemplates503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "template_catalog_unavailable", "Template catalog is unavailable")}}, nil
	}
	status := ""
	if request.Params.Status != nil {
		status = string(*request.Params.Status)
	}
	page, err := adapter.templateCatalog.ListTemplates(ctx, controlplane.TemplateListQuery{Kind: string(request.Params.Kind), After: stringValue(request.Params.After), Status: status, Limit: intValue(request.Params.Limit)})
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.ListProtocolTemplates400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Invalid template catalog query"))}, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return nil, err
	}
	var response generated.ListProtocolTemplates200JSONResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	return response, nil
}

func (adapter *Adapter) GetProtocolTemplate(ctx context.Context, request generated.GetProtocolTemplateRequestObject) (generated.GetProtocolTemplateResponseObject, error) {
	if adapter.templateCatalog == nil {
		return generated.GetProtocolTemplate503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "template_catalog_unavailable", "Template catalog is unavailable")}}, nil
	}
	record, err := adapter.templateCatalog.GetTemplate(ctx, string(request.Kind), request.Revision)
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.GetProtocolTemplate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Invalid template identity"))}, nil
	}
	if errors.Is(err, controlplane.ErrTemplateNotFound) {
		return generated.GetProtocolTemplate404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "template_not_found", "Template was not found"))}, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var response generated.GetProtocolTemplate200JSONResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	return response, nil
}
