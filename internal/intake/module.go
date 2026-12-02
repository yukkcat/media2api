package intake

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/inputsource"
	"github.com/yukkcat/media2api/internal/media"
)

var webhookSecretRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Module struct {
	repository Repository
	ids        idgen.Generator
	clock      clock.Clock
}

func NewModule(repository Repository, ids idgen.Generator, source clock.Clock) (*Module, error) {
	if repository == nil {
		return nil, fmt.Errorf("Intake Repository is required")
	}
	if ids == nil {
		return nil, fmt.Errorf("ID generator is required")
	}
	if source == nil {
		return nil, fmt.Errorf("clock is required")
	}
	return &Module{repository: repository, ids: ids, clock: source}, nil
}

func (m *Module) CreateJob(ctx context.Context, client AuthenticatedClient, command CreateCommand) (CreateResult, error) {
	if err := ctx.Err(); err != nil {
		return CreateResult{}, err
	}
	if err := client.Validate(); err != nil {
		return CreateResult{}, &Fault{Kind: FaultUnauthorized, Code: "invalid_client_key", Message: "Client Key is invalid", Cause: err}
	}
	if err := command.ClientProtocol.Validate(); err != nil {
		return CreateResult{}, fmt.Errorf("invalid Client Protocol identity: %w", err)
	}
	if channelID, ok := ctx.Value(targetChannelContextKey{}).(string); ok {
		command.CanonicalRequest.TargetChannelID = channelID
	}
	if !client.ProtocolIdentityAllowed(command.ClientProtocol) {
		return CreateResult{}, NewFault(FaultUnauthorized, "client_protocol_forbidden", "This Client Key does not allow the requested protocol", "")
	}
	if command.CanonicalRequest.RequestID != "" {
		return CreateResult{}, NewFault(FaultBadRequest, "request_id_not_allowed", "Canonical Request ID is assigned by Media2API", "request_id")
	}
	if command.CanonicalRequest.Kind == media.KindVideo {
		return CreateResult{}, NewFault(
			FaultUnprocessable,
			"unsupported_media_kind",
			"Video Job execution is not enabled",
			"media_kind",
		)
	}

	normalized, err := normalizeCommand(command)
	if err != nil {
		return CreateResult{}, err
	}
	revision, err := m.repository.ResolveModelRevision(ctx, client, normalized.CanonicalRequest.PublicModelID)
	if err != nil {
		return CreateResult{}, err
	}
	if err := revision.validateConfiguration(); err != nil {
		return CreateResult{}, fmt.Errorf("invalid Model Revision %q: %w", revision.ID, err)
	}
	if revision.TenantID != client.TenantID {
		return CreateResult{}, fmt.Errorf("resolved Model Revision belongs to another Tenant")
	}

	if err := revision.validateRequest(normalized.CanonicalRequest); err != nil {
		var violation *fieldViolation
		if errors.As(err, &violation) {
			return CreateResult{}, NewFault(FaultUnprocessable, "unsupported_model_capability", violation.message, violation.param)
		}
		return CreateResult{}, err
	}
	resolvableInputs, resolvableMask := excludePreparedReferences(
		normalized.CanonicalRequest.Inputs,
		normalized.CanonicalRequest.Mask,
		normalized.InputPreparations,
	)
	inputs, err := m.repository.ResolveInputArtifacts(ctx, client, resolvableInputs, resolvableMask)
	if err != nil {
		return CreateResult{}, err
	}
	if len(normalized.InputPreparations) != 0 {
		inputs.PreparationNeeded = true
		inputs.Preparations = append(inputs.Preparations, preparationRequestsToDurable(normalized.InputPreparations)...)
	}
	if err := bindResolvedImageArtifacts(&normalized.CanonicalRequest, inputs.Artifacts, normalized.ClientProtocol.Protocol); err != nil {
		return CreateResult{}, &Fault{Kind: FaultBadRequest, Code: "invalid_image_contract", Message: err.Error(), Cause: err}
	}
	acceptance, err := m.newAcceptance(client, normalized, revision, inputs)
	if err != nil {
		return CreateResult{}, err
	}
	if normalized.BeforeAcceptance != nil {
		if err := normalized.BeforeAcceptance(ctx, client.TenantID, acceptance.Job.ID); err != nil {
			return CreateResult{}, err
		}
	}
	committed, err := m.repository.CommitAcceptance(ctx, acceptance)
	if err != nil {
		return CreateResult{}, err
	}
	if committed.Job.ClientProtocol != normalized.ClientProtocol {
		return CreateResult{}, fmt.Errorf("committed Job Client Protocol identity does not match Intake command")
	}
	return CreateResult{Job: cloneJob(committed.Job)}, nil
}

func bindResolvedImageArtifacts(request *media.Request, artifacts []ResolvedInputArtifact, protocol string) error {
	verified := make([]media.VerifiedImageArtifact, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact.ArtifactID != "" && artifact.MediaType != "" {
			verified = append(verified, media.VerifiedImageArtifact{ArtifactID: artifact.ArtifactID, MediaType: artifact.MediaType})
		}
	}
	return request.BindVerifiedImageArtifacts(protocol, verified)
}

func normalizeCommand(command CreateCommand) (CreateCommand, error) {
	normalized := command
	normalized.CanonicalRequest = cloneRequest(command.CanonicalRequest)
	normalized.InputPreparations = append([]InputPreparationRequest(nil), command.InputPreparations...)
	normalized.Metadata = cloneStringMap(command.Metadata)
	if command.Webhook != nil {
		webhook := *command.Webhook
		normalized.Webhook = &webhook
	}
	if err := normalizeInputPreparationRequests(&normalized.CanonicalRequest, normalized.InputPreparations); err != nil {
		return CreateCommand{}, &Fault{Kind: FaultBadRequest, Code: "invalid_input_preparations", Message: err.Error(), Param: "input.preparations", Cause: err}
	}
	if normalized.Delivery == "" {
		normalized.Delivery = DeliveryArtifact
	}
	if !normalized.Delivery.Valid() {
		return CreateCommand{}, NewFault(FaultBadRequest, "invalid_delivery", "Delivery mode is invalid", "output.delivery")
	}
	if normalized.CanonicalRequest.Output.Count == 0 {
		normalized.CanonicalRequest.Output.Count = 1
	}
	options, err := normalizeRawMessages(normalized.CanonicalRequest.ProviderOptions)
	if err != nil {
		return CreateCommand{}, &Fault{Kind: FaultBadRequest, Code: "invalid_provider_options", Message: err.Error(), Param: "provider_options", Cause: err}
	}
	normalized.CanonicalRequest.ProviderOptions = options
	if err := normalized.CanonicalRequest.BindImageContract(normalized.ClientProtocol.Protocol); err != nil {
		return CreateCommand{}, &Fault{Kind: FaultBadRequest, Code: "invalid_image_contract", Message: err.Error(), Cause: err}
	}
	if err := normalized.CanonicalRequest.ValidatePayload(); err != nil {
		return CreateCommand{}, &Fault{Kind: FaultBadRequest, Code: "invalid_canonical_request", Message: err.Error(), Cause: err}
	}
	if utf8.RuneCountInString(normalized.CanonicalRequest.Prompt) > 100_000 {
		return CreateCommand{}, NewFault(FaultBadRequest, "invalid_prompt", "Prompt exceeds 100000 characters", "input.prompt")
	}
	if utf8.RuneCountInString(normalized.CanonicalRequest.NegativePrompt) > 100_000 {
		return CreateCommand{}, NewFault(FaultBadRequest, "invalid_negative_prompt", "Negative prompt exceeds 100000 characters", "input.negative_prompt")
	}
	if len(normalized.CanonicalRequest.ProviderOptions) > 32 {
		return CreateCommand{}, NewFault(FaultBadRequest, "invalid_provider_options", "Provider options cannot contain more than 32 entries", "provider_options")
	}
	if len(normalized.Metadata) > 16 {
		return CreateCommand{}, NewFault(FaultBadRequest, "invalid_metadata", "Metadata cannot contain more than 16 entries", "metadata")
	}
	for key, value := range normalized.Metadata {
		if utf8.RuneCountInString(key) > 64 || utf8.RuneCountInString(value) > 512 {
			return CreateCommand{}, NewFault(FaultBadRequest, "invalid_metadata", "Metadata key or value exceeds its limit", "metadata")
		}
	}
	if normalized.Webhook != nil {
		parsed, err := url.ParseRequestURI(normalized.Webhook.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || len(normalized.Webhook.URL) > 2048 {
			return CreateCommand{}, NewFault(FaultBadRequest, "invalid_webhook", "Webhook URL must be an HTTP or HTTPS URI", "webhook.url")
		}
		if !webhookSecretRefPattern.MatchString(normalized.Webhook.SecretRef) {
			return CreateCommand{}, NewFault(FaultBadRequest, "invalid_webhook", "Webhook secret_ref must contain 1-128 letters, digits, underscores, or hyphens", "webhook.secret_ref")
		}
	}
	return normalized, nil
}

func normalizeInputPreparationRequests(request *media.Request, preparations []InputPreparationRequest) error {
	if err := validateInputPreparationRequests(*request, preparations); err != nil {
		return err
	}
	for index := range preparations {
		preparation := &preparations[index]
		source, err := inputsource.NormalizeURLImage(preparation.SourceURL, preparation.DeclaredMediaType)
		if err != nil {
			return fmt.Errorf("Input preparation %d: %w", index, err)
		}
		var reference *media.ArtifactReference
		if preparation.Role == InputPreparationRoleMask {
			reference = request.Mask
		} else {
			reference = &request.Inputs[preparation.Position]
		}
		mergeMediaType := func(value string) error {
			if value == "" || value == "image/unknown" {
				return nil
			}
			mediaType, err := inputsource.CanonicalImageMediaType(value)
			if err != nil {
				return err
			}
			if source.MediaType != "" && source.MediaType != mediaType {
				return fmt.Errorf("media type differs from its input declaration")
			}
			source.MediaType = mediaType
			return nil
		}
		if err := mergeMediaType(reference.MediaType); err != nil {
			return fmt.Errorf("Input preparation %d reference media type: %w", index, err)
		}
		var contractAssets []int
		if request.ImageContract != nil {
			for assetIndex, asset := range request.ImageContract.Assets {
				if asset.Source.Kind != "artifact" || asset.Source.ArtifactID != preparation.PlaceholderArtifactID {
					continue
				}
				if err := mergeMediaType(asset.MediaType); err != nil {
					return fmt.Errorf("Input preparation %d contract asset media type: %w", index, err)
				}
				contractAssets = append(contractAssets, assetIndex)
			}
		}
		preparation.SourceURL, preparation.DeclaredMediaType = source.URL, source.MediaType
		if source.MediaType != "" {
			reference.MediaType = source.MediaType
			for _, assetIndex := range contractAssets {
				request.ImageContract.Assets[assetIndex].MediaType = source.MediaType
			}
		}
	}
	return nil
}

// validateInputPreparationRequests binds each URL descriptor to exactly one
// canonical input slot and the later Worker preparation record.
func validateInputPreparationRequests(request media.Request, preparations []InputPreparationRequest) error {
	if len(preparations) == 0 {
		return nil
	}
	seenArtifacts := make(map[string]struct{}, len(preparations))
	seenSlots := make(map[string]struct{}, len(preparations))
	for index, preparation := range preparations {
		if err := preparation.Validate(); err != nil {
			return fmt.Errorf("Input preparation %d: %w", index, err)
		}
		if _, exists := seenArtifacts[preparation.PlaceholderArtifactID]; exists {
			return fmt.Errorf("Input preparation Artifact ID %q is duplicated", preparation.PlaceholderArtifactID)
		}
		seenArtifacts[preparation.PlaceholderArtifactID] = struct{}{}
		slot := fmt.Sprintf("%s:%d", preparation.Role, preparation.Position)
		if _, exists := seenSlots[slot]; exists {
			return fmt.Errorf("Input preparation slot %s is duplicated", slot)
		}
		seenSlots[slot] = struct{}{}
		var reference string
		switch preparation.Role {
		case InputPreparationRoleInput:
			if preparation.Position >= len(request.Inputs) {
				return fmt.Errorf("Input preparation %d points outside input artifacts", index)
			}
			reference = request.Inputs[preparation.Position].ArtifactID
		case InputPreparationRoleMask:
			if request.Mask == nil {
				return fmt.Errorf("Input mask preparation has no canonical mask slot")
			}
			reference = request.Mask.ArtifactID
		}
		if reference != preparation.PlaceholderArtifactID {
			return fmt.Errorf("Input preparation %d does not match its canonical Artifact slot", index)
		}
	}
	return nil
}

func preparationRequestsToDurable(requests []InputPreparationRequest) []InputPreparation {
	if len(requests) == 0 {
		return nil
	}
	result := make([]InputPreparation, 0, len(requests))
	for _, request := range requests {
		result = append(result, InputPreparation{
			ArtifactID:        request.PlaceholderArtifactID,
			SourceURL:         request.SourceURL,
			DeclaredMediaType: request.DeclaredMediaType,
			Role:              request.Role,
			Position:          request.Position,
		})
	}
	return result
}

func excludePreparedReferences(inputs []media.ArtifactReference, mask *media.ArtifactReference, preparations []InputPreparationRequest) ([]media.ArtifactReference, *media.ArtifactReference) {
	if len(preparations) == 0 {
		return inputs, mask
	}
	prepared := make(map[string]struct{}, len(preparations))
	for _, preparation := range preparations {
		prepared[preparation.PlaceholderArtifactID] = struct{}{}
	}
	filteredInputs := make([]media.ArtifactReference, 0, len(inputs))
	for _, input := range inputs {
		if _, isPrepared := prepared[input.ArtifactID]; !isPrepared {
			filteredInputs = append(filteredInputs, input)
		}
	}
	if mask != nil {
		if _, isPrepared := prepared[mask.ArtifactID]; isPrepared {
			return filteredInputs, nil
		}
	}
	return filteredInputs, mask
}

func (m *Module) newAcceptance(client AuthenticatedClient, command CreateCommand, revision ModelRevision, inputs InputResolution) (Acceptance, error) {
	requestID, err := m.ids.New("req")
	if err != nil {
		return Acceptance{}, fmt.Errorf("generate Canonical Request ID: %w", err)
	}
	jobID, err := m.ids.New("job")
	if err != nil {
		return Acceptance{}, fmt.Errorf("generate Job ID: %w", err)
	}
	eventID, err := m.ids.New("evt")
	if err != nil {
		return Acceptance{}, fmt.Errorf("generate Job event ID: %w", err)
	}
	outboxID, err := m.ids.New("out")
	if err != nil {
		return Acceptance{}, fmt.Errorf("generate Outbox ID: %w", err)
	}

	request := cloneRequest(command.CanonicalRequest)
	durablePreparations := make([]InputPreparation, 0, len(inputs.Preparations))
	for index, preparation := range inputs.Preparations {
		if err := preparation.Validate(); err != nil {
			return Acceptance{}, fmt.Errorf("validate Input preparation %d: %w", index, err)
		}
		artifactID, err := m.ids.New("art")
		if err != nil {
			return Acceptance{}, fmt.Errorf("generate Input Artifact ID: %w", err)
		}
		if err := replacePreparationReference(&request, preparation, artifactID); err != nil {
			return Acceptance{}, err
		}
		durablePreparations = append(durablePreparations, InputPreparation{
			ArtifactID:        artifactID,
			SourceURL:         preparation.SourceURL,
			DeclaredMediaType: preparation.DeclaredMediaType,
			Role:              preparation.Role,
			Position:          preparation.Position,
		})
	}
	if len(durablePreparations) != 0 {
		inputs.PreparationNeeded = true
	}
	now := m.clock.Now().UTC()
	status := job.StatusQueued
	action := OutboxExecute
	if inputs.PreparationNeeded {
		status = job.StatusPreparingInputs
		action = OutboxPrepareInputs
	}
	request.RequestID = requestID
	snapshot := JobSnapshot{
		PartialOutputPolicy: revision.PartialOutputPolicy,
		ID:                  jobID,
		TenantID:            client.TenantID,
		ClientKeyID:         client.ClientKeyID,
		ClientProtocol:      command.ClientProtocol,

		ModelRevisionID:    revision.ID,
		SchedulingDomainID: revision.SchedulingDomainID,
		CanonicalRequest:   request,
		Delivery:           command.Delivery,
		Webhook:            command.Webhook,
		Metadata:           command.Metadata,
		Status:             status,
		Version:            1,

		CreatedAt: now,
		UpdatedAt: now,
	}
	acceptance := Acceptance{
		Client:            client,
		Job:               snapshot,
		InputPreparations: durablePreparations,

		Event: JobEvent{
			ID:         eventID,
			JobID:      jobID,
			JobVersion: 1,
			Type:       EventJobAccepted,
			OccurredAt: now,
		},
		Outbox: OutboxRecord{
			ID:                 outboxID,
			JobID:              jobID,
			JobVersion:         1,
			SchedulingDomainID: revision.SchedulingDomainID,
			Action:             action,
			AvailableAt:        now,
		},
	}

	return acceptance, nil
}

func replacePreparationReference(request *media.Request, preparation InputPreparation, artifactID string) error {
	if request == nil || artifactID == "" {
		return fmt.Errorf("Input preparation replacement is invalid")
	}
	switch preparation.Role {
	case InputPreparationRoleInput:
		if preparation.Position < 0 || preparation.Position >= len(request.Inputs) || request.Inputs[preparation.Position].ArtifactID != preparation.ArtifactID {
			return fmt.Errorf("Input preparation does not match its canonical input slot")
		}
		request.Inputs[preparation.Position].ArtifactID = artifactID
	case InputPreparationRoleMask:
		if request.Mask == nil || preparation.Position != 0 || request.Mask.ArtifactID != preparation.ArtifactID {
			return fmt.Errorf("Input preparation does not match its canonical mask slot")
		}
		request.Mask.ArtifactID = artifactID
	default:
		return fmt.Errorf("Input preparation role %q is invalid", preparation.Role)
	}
	request.RemapImageArtifact(preparation.ArtifactID, artifactID)
	return nil
}

var _ Creator = (*Module)(nil)
