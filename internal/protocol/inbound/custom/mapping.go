package custom

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const (
	maxCustomInputArtifacts  = 64
	maxCustomProviderOptions = 32
	maxCustomMetadata        = 16
	clientAdapterRevision    = "custom-client-json/v1"
)

func (template *Template) clientProtocolIdentity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{
		Protocol:         intake.ClientProtocolCustom,
		AdapterRevision:  clientAdapterRevision,
		TemplateRevision: template.Revision(),
	}
}

// MapRequest converts one caller JSON document into the protocol-independent
// Intake command. It deliberately has no context and performs no I/O; URL or
// inline image inputs must first go through the shared Artifact Ingress seam.
func (template *Template) MapRequest(body map[string]any, submissionID string) (intake.CreateCommand, error) {
	return template.mapRequest(body, submissionID, nil)
}

// MapRequestBounded applies the same evaluator budget as RenderBounded while
// preserving the production request mapping and validation path.
func (template *Template) MapRequestBounded(body map[string]any, submissionID string, maxBytes int) (intake.CreateCommand, error) {
	budget, err := newRenderBudget(maxBytes)
	if err != nil {
		return intake.CreateCommand{}, err
	}
	return template.mapRequest(body, submissionID, budget)
}

func (template *Template) mapRequest(body map[string]any, submissionID string, budget *renderBudget) (intake.CreateCommand, error) {
	if template == nil {
		return intake.CreateCommand{}, ErrTemplateNotFound
	}
	if body == nil {
		return intake.CreateCommand{}, mappingFault("invalid_request", "Request body must be a JSON object", "")
	}
	mapping := template.definition.Request
	request := media.Request{Kind: mapping.Kind, Operation: mapping.Operation}

	model, found, err := mappedValue(body, mapping.ModelPath, "model")
	if err != nil {
		return intake.CreateCommand{}, err
	}
	if !found && template.imageRequest == nil {
		return intake.CreateCommand{}, mappingFault("model_required", "The mapped model field is required", "model")
	}
	if template.imageRequest == nil {
		request.PublicModelID, err = mappedString(model, "model", false)
		if err != nil {
			return intake.CreateCommand{}, err
		}
	}

	if request.Prompt, err = optionalMappedString(body, mapping.PromptPath, "input.prompt"); err != nil {
		return intake.CreateCommand{}, err
	}
	if request.NegativePrompt, err = optionalMappedString(body, mapping.NegativePromptPath, "input.negative_prompt"); err != nil {
		return intake.CreateCommand{}, err
	}
	if value, found, err := mappedValue(body, mapping.InputsPath, "input.artifacts"); err != nil {
		return intake.CreateCommand{}, err
	} else if found {
		request.Inputs, err = mappedArtifacts(value, "input.artifacts", false)
		if err != nil {
			return intake.CreateCommand{}, err
		}
	}
	if value, found, err := mappedValue(body, mapping.MaskPath, "input.mask"); err != nil {
		return intake.CreateCommand{}, err
	} else if found {
		mask, maskErr := mappedArtifacts(value, "input.mask", true)
		if maskErr != nil {
			return intake.CreateCommand{}, maskErr
		}
		request.Mask = &mask[0]
	}

	if request.Output.Count, err = optionalMappedInt(body, mapping.CountPath, "output.count"); err != nil {
		return intake.CreateCommand{}, err
	}
	_, request.CountExplicit, err = mappedValue(body, mapping.CountPath, "output.count")
	if err != nil {
		return intake.CreateCommand{}, err
	}
	if request.Output.Width, err = optionalMappedInt(body, mapping.WidthPath, "output.width"); err != nil {
		return intake.CreateCommand{}, err
	}
	if request.Output.Height, err = optionalMappedInt(body, mapping.HeightPath, "output.height"); err != nil {
		return intake.CreateCommand{}, err
	}
	if request.Output.AspectRatio, err = optionalMappedString(body, mapping.AspectRatioPath, "output.aspect_ratio"); err != nil {
		return intake.CreateCommand{}, err
	}
	if request.Output.Quality, err = optionalMappedString(body, mapping.QualityPath, "output.quality"); err != nil {
		return intake.CreateCommand{}, err
	}
	if value, found, lookupErr := mappedValue(body, mapping.DurationPath, "output.duration_seconds"); lookupErr != nil {
		return intake.CreateCommand{}, lookupErr
	} else if found {
		request.Output.DurationSeconds, err = mappedFloat(value, "output.duration_seconds")
		if err != nil {
			return intake.CreateCommand{}, err
		}
	}

	command := intake.CreateCommand{
		SubmissionID:     submissionID,
		ClientProtocol:   template.clientProtocolIdentity(),
		CanonicalRequest: request,
	}
	if value, found, lookupErr := mappedValue(body, mapping.DeliveryPath, "output.delivery"); lookupErr != nil {
		return intake.CreateCommand{}, lookupErr
	} else if found {
		delivery, deliveryErr := mappedString(value, "output.delivery", false)
		if deliveryErr != nil {
			return intake.CreateCommand{}, deliveryErr
		}
		command.Delivery = intake.Delivery(strings.ToLower(strings.TrimSpace(delivery)))
		if !command.Delivery.Valid() {
			return intake.CreateCommand{}, mappingFault("invalid_delivery", "Mapped delivery mode is invalid", "output.delivery")
		}
	}
	if value, found, lookupErr := mappedValue(body, mapping.WebhookPath, "webhook"); lookupErr != nil {
		return intake.CreateCommand{}, lookupErr
	} else if found {
		webhook, webhookErr := mappedWebhook(value)
		if webhookErr != nil {
			return intake.CreateCommand{}, webhookErr
		}
		command.Webhook = webhook
	}
	if value, found, lookupErr := mappedValue(body, mapping.MetadataPath, "metadata"); lookupErr != nil {
		return intake.CreateCommand{}, lookupErr
	} else if found {
		metadata, metadataErr := mappedMetadata(value)
		if metadataErr != nil {
			return intake.CreateCommand{}, metadataErr
		}
		command.Metadata = metadata
	}
	if value, found, lookupErr := mappedValue(body, mapping.ProviderOptionsPath, "provider_options"); lookupErr != nil {
		return intake.CreateCommand{}, lookupErr
	} else if found {
		options, optionsErr := mappedProviderOptions(value)
		if optionsErr != nil {
			return intake.CreateCommand{}, optionsErr
		}
		request.ProviderOptions = options
		command.CanonicalRequest.ProviderOptions = options
	}
	if template.imageRequest != nil {
		request, err := template.mapImageRequest(body, budget)
		if err != nil {
			return intake.CreateCommand{}, mappingFault("invalid_image_contract", err.Error(), "image_contract")
		}
		command.CanonicalRequest = request
	}
	if command.CanonicalRequest.Kind == media.KindImage {
		// Response templates compile to a fixed projection even when the
		// definition says "auto"; their response shape cannot be switched.
		semantics := media.ImageSemantics{Count: mapping.CountPath != "", CountDefaulted: mapping.CountPath != "" && !request.CountExplicit}
		if n := template.imageRequest; n != nil {
			semantics = templateImageSemantics(n, command.CanonicalRequest)
		}
		semantics.URLResult = template.Projection() == ProjectionURL
		semantics.Base64Result = template.Projection() == ProjectionBase64
		command.CanonicalRequest.ImageSemantics = &semantics
	}
	return command, nil
}

func mappedValue(body map[string]any, path, param string) (any, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, nil
	}
	value, found, err := lookupPath(body, path)
	if err != nil {
		return nil, false, mappingFault("invalid_mapping_path", "A configured request mapping path is invalid", param)
	}
	return value, found, nil
}

func optionalMappedString(body map[string]any, path, param string) (string, error) {
	value, found, err := mappedValue(body, path, param)
	if err != nil || !found {
		return "", err
	}
	return mappedString(value, param, true)
}

func mappedString(value any, param string, allowEmpty bool) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", mappingFault("invalid_field_type", "Mapped field must be a string", param)
	}
	if !allowEmpty && strings.TrimSpace(text) == "" {
		return "", mappingFault("invalid_field_value", "Mapped field cannot be blank", param)
	}
	return text, nil
}

func optionalMappedInt(body map[string]any, path, param string) (int, error) {
	value, found, err := mappedValue(body, path, param)
	if err != nil || !found {
		return 0, err
	}
	return mappedInt(value, param)
}

func mappedInt(value any, param string) (int, error) {
	var integer int64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, mappingFault("invalid_field_value", "Mapped field must be an integer", param)
		}
		integer = parsed
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed > math.MaxInt64 || typed < math.MinInt64 {
			return 0, mappingFault("invalid_field_value", "Mapped field must be an integer", param)
		}
		integer = int64(typed)
	case float32:
		value64 := float64(typed)
		if math.IsNaN(value64) || math.IsInf(value64, 0) || math.Trunc(value64) != value64 {
			return 0, mappingFault("invalid_field_value", "Mapped field must be an integer", param)
		}
		integer = int64(typed)
	case int:
		return typed, nil
	case int8:
		return int(typed), nil
	case int16:
		return int(typed), nil
	case int32:
		return int(typed), nil
	case int64:
		integer = typed
	case uint:
		if uint64(typed) > uint64(^uint(0)>>1) {
			return 0, mappingFault("invalid_field_value", "Mapped field is out of range", param)
		}
		return int(typed), nil
	case uint8:
		return int(typed), nil
	case uint16:
		return int(typed), nil
	case uint32:
		if uint64(typed) > uint64(^uint(0)>>1) {
			return 0, mappingFault("invalid_field_value", "Mapped field is out of range", param)
		}
		return int(typed), nil
	case uint64:
		if typed > uint64(^uint(0)>>1) {
			return 0, mappingFault("invalid_field_value", "Mapped field is out of range", param)
		}
		return int(typed), nil
	default:
		return 0, mappingFault("invalid_field_type", "Mapped field must be an integer", param)
	}
	if strconv.IntSize == 32 && (integer > math.MaxInt32 || integer < math.MinInt32) {
		return 0, mappingFault("invalid_field_value", "Mapped field is out of range", param)
	}
	return int(integer), nil
}

func mappedFloat(value any, param string) (float64, error) {
	var result float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, mappingFault("invalid_field_value", "Mapped field must be a number", param)
		}
		result = parsed
	case float64:
		result = typed
	case float32:
		result = float64(typed)
	case int:
		result = float64(typed)
	case int64:
		result = float64(typed)
	case uint64:
		result = float64(typed)
	default:
		return 0, mappingFault("invalid_field_type", "Mapped field must be a number", param)
	}
	if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
		return 0, mappingFault("invalid_field_value", "Mapped field must be a finite non-negative number", param)
	}
	return result, nil
}

func mappedArtifacts(value any, param string, single bool) ([]media.ArtifactReference, error) {
	items, ok := value.([]any)
	if single {
		if object, objectOK := value.(map[string]any); objectOK {
			items = []any{object}
			ok = true
		}
	}
	if !ok {
		return nil, mappingFault("invalid_input_artifacts", "Mapped image inputs must be an array of artifact_id objects", param)
	}
	if len(items) == 0 || len(items) > maxCustomInputArtifacts || single && len(items) != 1 {
		return nil, mappingFault("invalid_input_artifacts", "Mapped image inputs contain an invalid number of artifacts", param)
	}
	result := make([]media.ArtifactReference, 0, len(items))
	for index, item := range items {
		object, objectOK := item.(map[string]any)
		if !objectOK {
			return nil, mappingFault("input_artifact_id_required", "Each image input must be an object containing artifact_id", fmt.Sprintf("%s[%d]", param, index))
		}
		for key := range object {
			if key == "url" || key == "base64" || key == "data" || key == "image_url" {
				return nil, mappingFault("input_ingress_required", "URL or inline image inputs must be uploaded through Artifact Ingress first", fmt.Sprintf("%s[%d].%s", param, index, key))
			}
			if key != "artifact_id" {
				return nil, mappingFault("invalid_input_artifacts", "Only artifact_id is accepted for custom image inputs", fmt.Sprintf("%s[%d]", param, index))
			}
		}
		identifier, exists := object["artifact_id"]
		if !exists {
			return nil, mappingFault("input_artifact_id_required", "Each image input must contain artifact_id", fmt.Sprintf("%s[%d].artifact_id", param, index))
		}
		artifactID, idErr := mappedString(identifier, fmt.Sprintf("%s[%d].artifact_id", param, index), false)
		if idErr != nil {
			return nil, idErr
		}
		if strings.ContainsAny(artifactID, "\x00\r\n\t") || len(artifactID) > 256 {
			return nil, mappingFault("invalid_input_artifact_id", "artifact_id is invalid", fmt.Sprintf("%s[%d].artifact_id", param, index))
		}
		result = append(result, media.ArtifactReference{ArtifactID: artifactID})
	}
	return result, nil
}

func mappedWebhook(value any) (*intake.Webhook, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, mappingFault("invalid_webhook", "Mapped webhook must be an object", "webhook")
	}
	for key := range object {
		if key != "url" && key != "secret_ref" {
			return nil, mappingFault("invalid_webhook", "Webhook may contain only url and secret_ref", "webhook")
		}
	}
	urlValue, ok := object["url"]
	if !ok {
		return nil, mappingFault("invalid_webhook", "Webhook url is required", "webhook.url")
	}
	urlText, err := mappedString(urlValue, "webhook.url", false)
	if err != nil {
		return nil, err
	}
	secretValue, ok := object["secret_ref"]
	if !ok {
		return nil, mappingFault("invalid_webhook", "Webhook secret_ref is required", "webhook.secret_ref")
	}
	secretText, err := mappedString(secretValue, "webhook.secret_ref", false)
	if err != nil {
		return nil, err
	}
	return &intake.Webhook{URL: urlText, SecretRef: secretText}, nil
}

func mappedMetadata(value any) (map[string]string, error) {
	object, ok := value.(map[string]any)
	if !ok || len(object) > maxCustomMetadata {
		return nil, mappingFault("invalid_metadata", "Mapped metadata must be an object with at most 16 entries", "metadata")
	}
	result := make(map[string]string, len(object))
	for key, raw := range object {
		if strings.TrimSpace(key) == "" {
			return nil, mappingFault("invalid_metadata", "Metadata keys cannot be blank", "metadata")
		}
		text, err := mappedString(raw, "metadata."+key, true)
		if err != nil {
			return nil, err
		}
		result[key] = text
	}
	return result, nil
}

func mappedProviderOptions(value any) (map[string]json.RawMessage, error) {
	object, ok := value.(map[string]any)
	if !ok || len(object) > maxCustomProviderOptions {
		return nil, mappingFault("invalid_provider_options", "Mapped provider_options must be an object with at most 32 entries", "provider_options")
	}
	result := make(map[string]json.RawMessage, len(object))
	for key, raw := range object {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, " \t\r\n") {
			return nil, mappingFault("invalid_provider_options", "Provider option names are invalid", "provider_options")
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil, mappingFault("invalid_provider_options", "Provider option cannot be encoded", "provider_options."+key)
		}
		result[key] = encoded
	}
	return result, nil
}

func mappingFault(code, message, param string) error {
	return intake.NewFault(intake.FaultBadRequest, code, message, param)
}
