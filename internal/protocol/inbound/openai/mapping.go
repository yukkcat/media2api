package openaiin

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const (
	clientProtocol        = "OPENAI"
	clientAdapterRevision = "openai-images-client/v1"
)

func clientProtocolIdentity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{
		Protocol:        clientProtocol,
		AdapterRevision: clientAdapterRevision,
	}
}

func toCreateCommand(request generated.CreateImageRequestObject) (intake.CreateCommand, jobcontrol.Projection, error) {
	if request.Body == nil {
		return intake.CreateCommand{}, "", intake.NewFault(intake.FaultBadRequest, "missing_request_body", "Request body is required", "")
	}
	body := request.Body
	model := body.Model
	if model == "" {
		model = "gpt-image-1.5"
	}
	submissionID := clienthttp.NewSubmissionID("oai_")
	count := 1
	if body.N != nil {
		count = *body.N
	}
	command := intake.CreateCommand{
		SubmissionID:   submissionID,
		ClientProtocol: clientProtocolIdentity(),
		CanonicalRequest: media.Request{
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: model,
			Prompt:        body.Prompt,
			Output:        media.OutputOptions{Count: count},
			CountExplicit: body.N != nil,
		},
		Delivery: intake.DeliveryBase64,
	}
	projection := jobcontrol.ProjectionBase64
	if body.ResponseFormat != nil && *body.ResponseFormat == generated.ImageGenerationRequestResponseFormatUrl {
		command.Delivery = intake.DeliveryURL
		projection = jobcontrol.ProjectionURL
	}
	if body.ResponseFormat != nil {
		command.CanonicalRequest.RequestedDelivery = strings.ToUpper(string(command.Delivery))
	}
	if body.Quality != nil {
		command.CanonicalRequest.Output.Quality = string(*body.Quality)
	}
	if body.Size != nil && *body.Size != "auto" {
		width, height, err := parseSize(*body.Size)
		if err != nil {
			return intake.CreateCommand{}, "", intake.NewFault(intake.FaultBadRequest, "invalid_size", "Size must be auto or WIDTHxHEIGHT", "size")
		}
		command.CanonicalRequest.Output.Width = width
		command.CanonicalRequest.Output.Height = height
		command.CanonicalRequest.Output.AspectRatio = aspectRatio(width, height)
	}
	options := make(map[string]json.RawMessage)
	if body.Style != nil {
		addOption(options, "style", string(*body.Style))
	}
	if body.Background != nil {
		addOption(options, "background", string(*body.Background))
	}
	if body.OutputFormat != nil {
		addOption(options, "output_format", string(*body.OutputFormat))
	}
	if body.OutputCompression != nil {
		addOption(options, "output_compression", *body.OutputCompression)
	}
	if body.Moderation != nil {
		addOption(options, "moderation", string(*body.Moderation))
	}
	if body.User != nil {
		addOption(options, "user", *body.User)
	}
	if body.InputFidelity != nil {
		addOption(options, "input_fidelity", string(*body.InputFidelity))
	}
	if body.PartialImages != nil && (body.Stream == nil || !*body.Stream) {
		return intake.CreateCommand{}, "", intake.NewFault(intake.FaultBadRequest, "invalid_partial_images", "partial_images requires stream=true", "partial_images")
	}
	if body.Stream != nil && *body.Stream && body.ResponseFormat != nil && *body.ResponseFormat == generated.ImageGenerationRequestResponseFormatUrl {
		return intake.CreateCommand{}, "", intake.NewFault(intake.FaultBadRequest, "invalid_response_format", "Streaming image events return Base64 image data", "response_format")
	}
	if body.Stream != nil && *body.Stream {
		native := map[string]any{"stream": *body.Stream}
		if body.PartialImages != nil {
			native["partial_images"] = *body.PartialImages
		}
		encoded, _ := json.Marshal(native)
		command.CanonicalRequest.NativeRequest = &media.ProtocolPayload{Protocol: "OPENAI", Body: encoded, Stream: *body.Stream}
	}
	if len(options) != 0 {
		command.CanonicalRequest.ProviderOptions = options
	}
	semantics := command.CanonicalRequest.DownstreamImageSemantics(clientProtocol)
	command.CanonicalRequest.ImageSemantics = &semantics
	return command, projection, nil
}

func parseSize(value string) (int, int, error) {
	widthText, heightText, found := strings.Cut(value, "x")
	if !found || strings.Contains(heightText, "x") {
		return 0, 0, fmt.Errorf("invalid image size")
	}
	width, widthErr := strconv.Atoi(widthText)
	height, heightErr := strconv.Atoi(heightText)
	if widthErr != nil || heightErr != nil || width < 1 || height < 1 {
		return 0, 0, fmt.Errorf("invalid image size")
	}
	return width, height, nil
}

func aspectRatio(width, height int) string {
	divisor := greatestCommonDivisor(width, height)
	return strconv.Itoa(width/divisor) + ":" + strconv.Itoa(height/divisor)
}

func greatestCommonDivisor(left, right int) int {
	for right != 0 {
		left, right = right, left%right
	}
	return left
}

func addOption(options map[string]json.RawMessage, name string, value any) {
	encoded, err := json.Marshal(value)
	if err == nil {
		options[name] = encoded
	}
}
