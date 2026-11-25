package postgres

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/sdk/imagecontract"
)

type canonicalRequestDocument struct {
	SynchronousOutput  bool                        `json:"synchronous_output,omitempty"`
	Kind               media.Kind                  `json:"kind"`
	Operation          media.Operation             `json:"operation"`
	PublicModelID      string                      `json:"public_model_id"`
	TargetChannelID    string                      `json:"target_channel_id,omitempty"`
	Prompt             string                      `json:"prompt,omitempty"`
	NegativePrompt     string                      `json:"negative_prompt,omitempty"`
	Inputs             []string                    `json:"input_artifact_ids,omitempty"`
	Mask               *string                     `json:"mask_artifact_id,omitempty"`
	InputMetadata      []artifactReferenceMetadata `json:"input_metadata,omitempty"`
	MaskMetadata       *artifactReferenceMetadata  `json:"mask_metadata,omitempty"`
	Output             media.OutputOptions         `json:"output"`
	ProviderOptions    map[string]json.RawMessage  `json:"provider_options,omitempty"`
	ExtraParameters    *media.ProtocolExtras       `json:"extra_parameters,omitempty"`
	NativeRequest      *media.ProtocolPayload      `json:"native_request,omitempty"`
	ImageContract      *imagecontract.Request      `json:"image_contract,omitempty"`
	ImageCodecRevision string                      `json:"image_codec_revision,omitempty"`
	RequestedDelivery  string                      `json:"requested_delivery,omitempty"`
	ImageSemantics     *media.ImageSemantics       `json:"image_semantics,omitempty"`
}

type artifactReferenceMetadata struct {
	MediaType    string `json:"media_type,omitempty"`
	SourceFormat string `json:"source_format,omitempty"`
}

type capabilitiesDocument struct {
	MediaKind              media.Kind        `json:"media_kind"`
	Operations             []media.Operation `json:"operations"`
	MaxOutputs             int               `json:"max_outputs"`
	MaxInputs              int               `json:"max_inputs"`
	MaxWidth               int               `json:"max_width"`
	MaxHeight              int               `json:"max_height"`
	MaxDurationSeconds     float64           `json:"max_duration_seconds"`
	SupportsMask           bool              `json:"supports_mask"`
	AllowedAspectRatios    []string          `json:"allowed_aspect_ratios"`
	AllowedQualities       []string          `json:"allowed_qualities"`
	AllowedProviderOptions []string          `json:"allowed_provider_options"`
}

type inputLink struct {
	artifactID string
	role       string
	position   int32
}

type encodedInputPreparation struct {
	artifactID        string
	role              string
	position          int32
	sourceURL         string
	declaredMediaType string
}

type encodedAcceptance struct {
	tenantID          string
	clientKeyID       string
	modelRevisionID   string
	requestID         string
	jobID             string
	eventID           string
	outboxID          string
	request           []byte
	webhook           []byte
	metadata          []byte
	outboxPayload     []byte
	inputLinks        []inputLink
	inputPreparations []encodedInputPreparation
}

func encodeAcceptance(acceptance intake.Acceptance) (encodedAcceptance, error) {
	encoded := encodedAcceptance{}
	required := []struct {
		value  string
		prefix string
		target *string
	}{
		{acceptance.Client.TenantID, idPrefixTenant, &encoded.tenantID},
		{acceptance.Client.ClientKeyID, idPrefixClientKey, &encoded.clientKeyID},
		{acceptance.Job.ModelRevisionID, idPrefixModelRevision, &encoded.modelRevisionID},
		{acceptance.Job.CanonicalRequest.RequestID, idPrefixRequest, &encoded.requestID},
		{acceptance.Job.ID, idPrefixJob, &encoded.jobID},
		{acceptance.Event.ID, idPrefixEvent, &encoded.eventID},
		{acceptance.Outbox.ID, idPrefixOutbox, &encoded.outboxID},
	}
	for _, identity := range required {
		raw, err := databaseID(identity.value, identity.prefix)
		if err != nil {
			return encodedAcceptance{}, err
		}
		*identity.target = raw
	}
	request, links, err := encodeCanonicalRequest(acceptance.Job.CanonicalRequest)
	if err != nil {
		return encodedAcceptance{}, err
	}
	encoded.request = request
	encoded.inputLinks = links
	encoded.inputPreparations = make([]encodedInputPreparation, 0, len(acceptance.InputPreparations))
	for index, preparation := range acceptance.InputPreparations {
		artifactID, err := databaseID(preparation.ArtifactID, idPrefixArtifact)
		if err != nil {
			return encodedAcceptance{}, fmt.Errorf("encode Input preparation %d Artifact: %w", index, err)
		}
		encoded.inputPreparations = append(encoded.inputPreparations, encodedInputPreparation{
			artifactID: artifactID, role: preparation.Role, position: int32(preparation.Position),
			sourceURL: preparation.SourceURL, declaredMediaType: preparation.DeclaredMediaType,
		})
	}
	if acceptance.Job.Webhook != nil {
		encoded.webhook, err = json.Marshal(acceptance.Job.Webhook)
		if err != nil {
			return encodedAcceptance{}, fmt.Errorf("encode Webhook: %w", err)
		}
	}
	metadata := acceptance.Job.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	encoded.metadata, err = json.Marshal(metadata)
	if err != nil {
		return encodedAcceptance{}, fmt.Errorf("encode Job metadata: %w", err)
	}
	encoded.outboxPayload, err = json.Marshal(scheduling.WorkItem{
		SchemaVersion: scheduling.WorkItemSchemaVersion,
		OutboxID:      encoded.outboxID,
		JobID:         encoded.jobID,
		JobVersion:    acceptance.Outbox.JobVersion,
		TenantID:      encoded.tenantID,
		Action:        scheduling.Action(acceptance.Outbox.Action),
		Priority:      0,
		AvailableAt:   acceptance.Outbox.AvailableAt.UTC(),
	})
	if err != nil {
		return encodedAcceptance{}, fmt.Errorf("encode Outbox payload: %w", err)
	}

	return encoded, nil
}

func encodeCanonicalRequest(request media.Request) ([]byte, []inputLink, error) {
	document := canonicalRequestDocument{
		SynchronousOutput:  request.SynchronousOutput,
		Kind:               request.Kind,
		Operation:          request.Operation,
		PublicModelID:      request.PublicModelID,
		TargetChannelID:    request.TargetChannelID,
		Prompt:             request.Prompt,
		NegativePrompt:     request.NegativePrompt,
		Output:             request.Output,
		ProviderOptions:    request.ProviderOptions,
		ExtraParameters:    request.ExtraParameters.Clone(),
		RequestedDelivery:  request.RequestedDelivery,
		ImageSemantics:     request.ImageSemantics,
		NativeRequest:      request.NativeRequest.Clone(),
		ImageContract:      media.CloneImageRequest(request.ImageContract),
		ImageCodecRevision: request.ImageCodecRevision,
	}
	links := make([]inputLink, 0, len(request.Inputs)+1)
	for index, input := range request.Inputs {
		artifactID, err := databaseID(input.ArtifactID, idPrefixArtifact)
		if err != nil {
			return nil, nil, fmt.Errorf("input Artifact %d: %w", index, err)
		}
		document.Inputs = append(document.Inputs, artifactID)
		document.InputMetadata = append(document.InputMetadata, artifactReferenceMetadata{MediaType: input.MediaType, SourceFormat: input.SourceFormat})
		links = append(links, inputLink{artifactID: artifactID, role: "INPUT", position: int32(index)})
	}
	if request.Mask != nil {
		artifactID, err := databaseID(request.Mask.ArtifactID, idPrefixArtifact)
		if err != nil {
			return nil, nil, fmt.Errorf("mask Artifact: %w", err)
		}
		document.Mask = &artifactID
		document.MaskMetadata = &artifactReferenceMetadata{MediaType: request.Mask.MediaType, SourceFormat: request.Mask.SourceFormat}
		links = append(links, inputLink{artifactID: artifactID, role: "MASK", position: 0})
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return nil, nil, fmt.Errorf("encode Canonical Request: %w", err)
	}
	return payload, links, nil
}

func decodeCanonicalRequest(payload []byte, requestID string) (media.Request, error) {
	var raw struct {
		ImageContract json.RawMessage `json:"image_contract"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return media.Request{}, err
	}
	if len(raw.ImageContract) > 0 {
		// The stored contract already passed ingress admission. Revalidate its
		// full schema without applying the SDK's independent wire-size default.
		if _, err := media.DecodeImageRequestBounded(raw.ImageContract, len(raw.ImageContract)); err != nil {
			return media.Request{}, fmt.Errorf("stored image contract: %w", err)
		}
	}
	var document canonicalRequestDocument
	if err := json.Unmarshal(payload, &document); err != nil {
		return media.Request{}, fmt.Errorf("decode Canonical Request: %w", err)
	}
	publicRequestID, err := publicID(requestID, idPrefixRequest)
	if err != nil {
		return media.Request{}, err
	}
	request := media.Request{
		SynchronousOutput:  document.SynchronousOutput,
		RequestID:          publicRequestID,
		Kind:               document.Kind,
		Operation:          document.Operation,
		PublicModelID:      document.PublicModelID,
		TargetChannelID:    document.TargetChannelID,
		Prompt:             document.Prompt,
		NegativePrompt:     document.NegativePrompt,
		Output:             document.Output,
		ProviderOptions:    document.ProviderOptions,
		ExtraParameters:    document.ExtraParameters.Clone(),
		RequestedDelivery:  document.RequestedDelivery,
		ImageSemantics:     document.ImageSemantics,
		NativeRequest:      document.NativeRequest.Clone(),
		ImageContract:      media.CloneImageRequest(document.ImageContract),
		ImageCodecRevision: document.ImageCodecRevision,
	}
	for index, raw := range document.Inputs {
		artifactID, err := publicID(raw, idPrefixArtifact)
		if err != nil {
			return media.Request{}, fmt.Errorf("decode input Artifact %d: %w", index, err)
		}
		ref := media.ArtifactReference{ArtifactID: artifactID}
		if index < len(document.InputMetadata) {
			ref.MediaType = document.InputMetadata[index].MediaType
			ref.SourceFormat = document.InputMetadata[index].SourceFormat
		}
		request.Inputs = append(request.Inputs, ref)
	}
	if document.Mask != nil {
		artifactID, err := publicID(*document.Mask, idPrefixArtifact)
		if err != nil {
			return media.Request{}, fmt.Errorf("decode mask Artifact: %w", err)
		}
		request.Mask = &media.ArtifactReference{ArtifactID: artifactID}
		if document.MaskMetadata != nil {
			request.Mask.MediaType = document.MaskMetadata.MediaType
			request.Mask.SourceFormat = document.MaskMetadata.SourceFormat
		}
	}
	if err := request.Validate(); err != nil {
		return media.Request{}, fmt.Errorf("stored Canonical Request is invalid: %w", err)
	}
	return request, nil
}

func decodeCapabilities(payload []byte) (intake.Capabilities, error) {
	var document capabilitiesDocument
	if err := json.Unmarshal(payload, &document); err != nil {
		return intake.Capabilities{}, fmt.Errorf("decode Model Revision capabilities: %w", err)
	}
	return intake.Capabilities{
		MediaKind:              document.MediaKind,
		Operations:             document.Operations,
		MaxOutputs:             document.MaxOutputs,
		MaxInputs:              document.MaxInputs,
		MaxWidth:               document.MaxWidth,
		MaxHeight:              document.MaxHeight,
		MaxDurationSeconds:     document.MaxDurationSeconds,
		SupportsMask:           document.SupportsMask,
		AllowedAspectRatios:    document.AllowedAspectRatios,
		AllowedQualities:       document.AllowedQualities,
		AllowedProviderOptions: document.AllowedProviderOptions,
	}, nil
}

func encodeClientProtocolIdentity(identity intake.ClientProtocolIdentity) (string, string, *string, error) {
	if err := identity.Validate(); err != nil {
		return "", "", nil, fmt.Errorf("invalid Client Protocol identity: %w", err)
	}
	var templateRevision *string
	if identity.TemplateRevision != "" {
		value := identity.TemplateRevision
		templateRevision = &value
	}
	return identity.Protocol, identity.AdapterRevision, templateRevision, nil
}

func decodeClientProtocolIdentity(protocol, adapterRevision, templateRevision string) (intake.ClientProtocolIdentity, error) {
	identity := intake.ClientProtocolIdentity{
		Protocol:         protocol,
		AdapterRevision:  adapterRevision,
		TemplateRevision: templateRevision,
	}
	if err := identity.Validate(); err != nil {
		return intake.ClientProtocolIdentity{}, fmt.Errorf("stored Client Protocol identity is invalid: %w", err)
	}
	return identity, nil
}

func optionalTimestamptz(value pgtype.Timestamptz) time.Time {
	if !value.Valid {
		return time.Time{}
	}
	return value.Time.UTC()
}

func timestamptz(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}

func nullableTimestamptz(value time.Time) pgtype.Timestamptz {
	if value.IsZero() {
		return pgtype.Timestamptz{}
	}
	return timestamptz(value)
}
