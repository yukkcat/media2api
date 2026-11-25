// Package imagepreview exposes bounded, credential-free protocol conversion.
// It calls production decoders, planners and encoders; it has no job store,
// HTTP client, artifact-ingress authority or template publication capability.
package imagepreview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	"github.com/yukkcat/media2api/internal/protocol/inbound/platformimage"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	geminiout "github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	openaiout "github.com/yukkcat/media2api/internal/provider/openai"
	customout "github.com/yukkcat/media2api/internal/provider/template"
)

const MaxDocumentBytes = 64 << 10

type Input struct {
	Direction        string            `json:"direction,omitempty"`
	ProviderResponse json.RawMessage   `json:"provider_response,omitempty"`
	ImageRules       []media.ImageRule `json:"image_rules,omitempty"`
	ClientOperation  string            `json:"client_operation,omitempty"`
	ClientProtocol   string            `json:"client_protocol"`
	ProviderProtocol string            `json:"provider_protocol"`
	PublicModel      string            `json:"public_model"`
	UpstreamModel    string            `json:"upstream_model"`
	Request          json.RawMessage   `json:"request,omitempty"`
	ClientTemplate   json.RawMessage   `json:"client_template,omitempty"`
	ProviderTemplate json.RawMessage   `json:"provider_template,omitempty"`
}

// Output keeps a successfully decoded IR even if the target cannot encode it.
// Conversion failures are data, making the failing stage visible to operators.
type Output struct {
	OriginalImageRequest json.RawMessage         `json:"original_image_request,omitempty"`
	RuleChanges          []media.ImageRuleChange `json:"rule_changes,omitempty"`
	OmittedFields        []media.ImageOmission   `json:"omitted_fields,omitempty"`
	SimulatedAssets      bool                    `json:"simulated_assets,omitempty"`
	CodecRevision        string                  `json:"codec_revision"`
	ImageRequest         json.RawMessage         `json:"image_request,omitempty"`
	ProviderRequest      json.RawMessage         `json:"provider_request,omitempty"`
	ImageResult          json.RawMessage         `json:"image_result,omitempty"`
	ClientResponse       json.RawMessage         `json:"client_response,omitempty"`
	Compatible           bool                    `json:"compatible"`
	Issue                *Issue                  `json:"issue,omitempty"`
}
type Issue struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

func Convert(input Input) Output {
	output := Output{CodecRevision: media.ImageCodecRevision}
	fail := func(stage string, err error) Output {
		output.Issue = &Issue{Stage: stage, Message: err.Error()}
		return output
	}
	for name, raw := range map[string]json.RawMessage{"request": input.Request, "provider_response": input.ProviderResponse, "client_template": input.ClientTemplate, "provider_template": input.ProviderTemplate} {
		if len(raw) > MaxDocumentBytes {
			return fail("input", fmt.Errorf("%s exceeds 64 KiB", name))
		}
	}
	if strings.TrimSpace(input.PublicModel) == "" || strings.TrimSpace(input.UpstreamModel) == "" || len(input.PublicModel) > 256 || len(input.UpstreamModel) > 256 {
		return fail("input", fmt.Errorf("public and upstream model names are required (maximum 256 bytes)"))
	}
	if input.Direction == "response" {
		return convertResponse(input, output)
	}
	if input.Direction != "" && input.Direction != "request" {
		return fail("input", fmt.Errorf("direction must be request or response"))
	}
	if input.ClientOperation != "" && (input.ClientProtocol != "STABILITY_IMAGES" || len(input.ClientOperation) > 128) {
		return fail("input", fmt.Errorf("client_operation is only supported for Stability (maximum 128 bytes)"))
	}
	body, err := decodeObject(input.Request, "request")
	if err != nil {
		return fail("input", err)
	}
	var request media.Request
	switch input.ClientProtocol {
	case "OPENAI":
		request, err = openaiin.DecodeImagePreview(input.Request, input.PublicModel)
	case "MEDIA2API":
		request, err = platformimage.DecodeImagePreview(input.Request, input.PublicModel)
	case "GEMINI":
		request, err = geminiin.DecodeImagePreview(input.Request, input.PublicModel)
	case "CUSTOM":
		var compiled *customin.Template
		compiled, err = customin.CompileJSON(input.ClientTemplate)
		if err == nil {
			command, mapErr := compiled.MapRequestBounded(body, "", MaxDocumentBytes)
			request, err = command.CanonicalRequest, mapErr
		}
	default:
		if vendor, ok := jsonimage.FromProtocol(input.ClientProtocol); ok {
			request, err = vendor.DecodePreviewOperation(input.Request, input.PublicModel, input.ClientOperation)
		} else {
			err = fmt.Errorf("unsupported client protocol")
		}
	}
	if err != nil {
		return fail("decode", err)
	}
	if request.ImageContract == nil {
		return fail("decode", fmt.Errorf("client template must map into image_contract"))
	}
	if request.PublicModelID != input.PublicModel {
		return fail("decode", fmt.Errorf("request model differs from public_model"))
	}
	if err := previewassets.Validate(request); err != nil {
		return fail("decode", err)
	}
	output.SimulatedAssets = len(request.ImageContract.Assets) != 0
	if len(input.ImageRules) > 0 {
		output.OriginalImageRequest, _ = json.Marshal(request.ImageContract)
		request, output.RuleChanges, err = media.ApplyImageRules(request, input.ImageRules)
		if err != nil {
			return fail("rules", err)
		}
	}
	output.ImageRequest, err = json.Marshal(request.ImageContract)
	if err != nil {
		return fail("decode", err)
	}
	_, output.OmittedFields = request.ImageTargetIntent(input.ProviderProtocol)
	switch input.ProviderProtocol {
	case "OPENAI":
		output.ProviderRequest, err = openaiout.PreviewImageRequest(request, input.UpstreamModel)
	case "MEDIA2API":
		output.ProviderRequest, err = openaiout.PreviewMedia2APIImageRequest(request, input.UpstreamModel)
	case "GEMINI":
		output.ProviderRequest, err = geminiout.PreviewImageRequest(request, input.UpstreamModel)
	case "CUSTOM":
		var compiled *customout.Template
		compiled, err = customout.CompileJSON(input.ProviderTemplate)
		if err == nil {
			output.ProviderRequest, err = compiled.PreviewImageRequest(request, input.UpstreamModel)
			if err == nil {
				output.OmittedFields, err = compiled.ImageOmissions(request)
			}
		}
	default:
		if vendor, ok := jsonimage.FromProtocol(input.ProviderProtocol); ok {
			output.ProviderRequest, output.OmittedFields, err = vendor.PreviewImageRequest(request, input.UpstreamModel)
		} else {
			err = fmt.Errorf("unsupported provider protocol")
		}
	}
	if err != nil {
		return fail("encode", err)
	}
	output.Compatible = true
	return output
}

func decodeObject(raw json.RawMessage, name string) (map[string]any, error) {
	var body map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&body); err != nil || body == nil {
		return nil, fmt.Errorf("%s must be a JSON object", name)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%s has trailing JSON", name)
	}
	return body, nil
}
