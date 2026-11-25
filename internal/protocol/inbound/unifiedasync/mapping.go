package unifiedasyncin

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const (
	clientProtocol        = "UNIFIED_ASYNC"
	clientAdapterRevision = "unified-async/v1"
)

func clientProtocolIdentity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{
		Protocol:        clientProtocol,
		AdapterRevision: clientAdapterRevision,
	}
}

func toCreateCommand(
	ctx context.Context,
	client intake.AuthenticatedClient,
	request generated.CreateJobRequestObject,
	inputs *inputArtifactResolver,
	allowURLPreparation bool,
) (intake.CreateCommand, error) {
	if request.Body == nil {
		return intake.CreateCommand{}, intake.NewFault(intake.FaultBadRequest, "missing_request_body", "Request body is required", "")
	}
	body := request.Body
	submissionID := clienthttp.NewSubmissionID("async_")
	command := intake.CreateCommand{
		SubmissionID:   submissionID,
		ClientProtocol: clientProtocolIdentity(),
		CanonicalRequest: media.Request{
			Kind:          media.Kind(body.MediaKind),
			Operation:     media.Operation(body.Operation),
			PublicModelID: body.Model,
			CountExplicit: body.Output != nil && body.Output.Count != nil,
		},
	}
	if body.Input.Prompt != nil {
		command.CanonicalRequest.Prompt = *body.Input.Prompt
	}
	if body.Input.NegativePrompt != nil {
		command.CanonicalRequest.NegativePrompt = *body.Input.NegativePrompt
	}
	var sources []inputArtifactSource
	if body.Input.Artifacts != nil {
		sources = make([]inputArtifactSource, 0, len(*body.Input.Artifacts)+1)
		for index, input := range *body.Input.Artifacts {
			source, err := toInputArtifactSource(input, fmt.Sprintf("input.artifacts.%d", index), inputRoleImage, index)
			if err != nil {
				return intake.CreateCommand{}, err
			}
			sources = append(sources, source)
		}
	}
	maskIndex := -1
	if body.Input.Mask != nil {
		mask, err := toInputArtifactSource(*body.Input.Mask, "input.mask", inputRoleMask, 0)
		if err != nil {
			return intake.CreateCommand{}, err
		}
		maskIndex = len(sources)
		sources = append(sources, mask)
	}
	if body.Output != nil {
		if body.Output.Count != nil {
			command.CanonicalRequest.Output.Count = *body.Output.Count
		}
		if body.Output.Width != nil {
			command.CanonicalRequest.Output.Width = *body.Output.Width
		}
		if body.Output.Height != nil {
			command.CanonicalRequest.Output.Height = *body.Output.Height
		}
		if body.Output.AspectRatio != nil {
			command.CanonicalRequest.Output.AspectRatio = *body.Output.AspectRatio
		}
		if body.Output.Quality != nil {
			command.CanonicalRequest.Output.Quality = *body.Output.Quality
		}
		if body.Output.DurationSeconds != nil {
			command.CanonicalRequest.Output.DurationSeconds = float64(*body.Output.DurationSeconds)
		}
		if body.Output.Delivery != nil {
			command.Delivery = intake.Delivery(*body.Output.Delivery)
			switch command.Delivery {
			case intake.DeliveryURL, intake.DeliveryBase64:
				command.CanonicalRequest.RequestedDelivery = strings.ToUpper(string(command.Delivery))
			}
		}
	}
	if body.ProviderOptions != nil {
		command.CanonicalRequest.ProviderOptions = make(map[string]json.RawMessage, len(*body.ProviderOptions))
		for key, value := range *body.ProviderOptions {
			command.CanonicalRequest.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	if body.Webhook != nil {
		command.Webhook = &intake.Webhook{URL: body.Webhook.Url, SecretRef: body.Webhook.SecretRef}
	}
	if body.Metadata != nil {
		command.Metadata = make(map[string]string, len(*body.Metadata))
		for key, value := range *body.Metadata {
			command.Metadata[key] = value
		}
	}
	if len(sources) != 0 {
		if inputs == nil {
			return intake.CreateCommand{}, errArtifactIngressUnavailable
		}
		var references []media.ArtifactReference
		var preparations []intake.InputPreparationRequest
		var err error
		if allowURLPreparation {
			references, preparations, err = inputs.ResolveWithPreparations(ctx, client, submissionID, sources)
		} else {
			references, err = inputs.Resolve(ctx, client, submissionID, sources)
		}
		if err != nil {
			return intake.CreateCommand{}, err
		}
		command.InputPreparations = preparations
		inputCount := len(references)
		if maskIndex >= 0 {
			inputCount--
			mask := references[maskIndex]
			command.CanonicalRequest.Mask = &mask
		}
		command.CanonicalRequest.Inputs = append([]media.ArtifactReference(nil), references[:inputCount]...)
	}
	semantics := command.CanonicalRequest.DownstreamImageSemantics(clientProtocol)
	command.CanonicalRequest.ImageSemantics = &semantics
	return command, nil
}

func toJob(snapshot intake.JobSnapshot) generated.Job {
	jobID := snapshot.ID
	metadata := cloneMetadata(snapshot.Metadata)
	result := generated.Job{
		Id:              jobID,
		Object:          "media.job",
		Status:          generated.JobStatus(snapshot.Status),
		Model:           snapshot.CanonicalRequest.PublicModelID,
		MediaKind:       generated.JobMediaKind(snapshot.CanonicalRequest.Kind),
		Operation:       generated.JobOperation(snapshot.CanonicalRequest.Operation),
		CreatedAt:       snapshot.CreatedAt,
		UpdatedAt:       snapshot.UpdatedAt,
		CancelRequested: snapshot.CancelRequested,
		Metadata:        metadata,
		Links: generated.JobLinks{
			Self:      "/v1/jobs/" + jobID,
			Artifacts: "/v1/jobs/" + jobID + "/artifacts",
			Cancel:    "/v1/jobs/" + jobID + "/cancel",
		},
	}

	if !snapshot.StartedAt.IsZero() {
		startedAt := snapshot.StartedAt
		result.StartedAt = &startedAt
	}
	if !snapshot.CompletedAt.IsZero() {
		completedAt := snapshot.CompletedAt
		result.CompletedAt = &completedAt
	}
	return result
}

func toControlledJob(source jobcontrol.Job) generated.Job {
	result := toJob(source.Snapshot)
	if source.Result != nil {
		artifacts := toArtifacts(source.Artifacts)
		projection := &generated.JobResult{
			ArtifactCount: len(artifacts),
			Artifacts:     artifacts,
		}
		if source.Result.RevisedPrompt != "" {
			revisedPrompt := source.Result.RevisedPrompt
			projection.RevisedPrompt = &revisedPrompt
		}
		if len(source.Result.Warnings) > 0 {
			warnings := append([]string(nil), source.Result.Warnings...)
			projection.Warnings = &warnings
		}
		result.Result = projection
	}
	if source.Error != nil {
		public := generated.PublicError{
			Code:      source.Error.Code,
			Message:   source.Error.Message,
			Type:      source.Error.Type,
			Retryable: source.Error.Retryable,
		}
		if source.Error.RetryAfterSeconds > 0 {
			retryAfter := source.Error.RetryAfterSeconds
			public.RetryAfterSeconds = &retryAfter
		}
		if source.Error.Param != "" {
			param := source.Error.Param
			public.Param = &param
		}
		result.Error = &public
	}
	return result
}

func toArtifacts(source []jobcontrol.Artifact) []generated.Artifact {
	result := make([]generated.Artifact, 0, len(source))
	for _, artifact := range source {
		result = append(result, toArtifact(artifact))
	}
	return result
}

func toArtifact(source jobcontrol.Artifact) generated.Artifact {
	result := generated.Artifact{
		Id:            source.ID,
		Object:        "media.artifact",
		Kind:          generated.ArtifactKind(strings.ToLower(source.Kind)),
		ContentStatus: generated.ArtifactContentStatus(source.ContentStatus),
		CreatedAt:     source.CreatedAt,
	}
	if source.RetentionStatus != "" {
		retention := generated.ArtifactRetentionStatus(source.RetentionStatus)
		result.RetentionStatus = &retention
	}
	if source.MediaType != "" {
		mediaType := source.MediaType
		result.MediaType = &mediaType
	}
	if source.SizeBytes >= 0 && (!source.External || source.SizeBytes > 0) {
		sizeBytes := source.SizeBytes
		result.SizeBytes = &sizeBytes
	}
	if source.ChecksumSHA256 != ([32]byte{}) {
		checksum := hex.EncodeToString(source.ChecksumSHA256[:])
		result.ChecksumSha256 = &checksum
	}
	if source.Width > 0 {
		width := source.Width
		result.Width = &width
	}
	if source.Height > 0 {
		height := source.Height
		result.Height = &height
	}
	if source.DurationMillis > 0 {
		duration := float32(source.DurationMillis) / 1000
		result.DurationSeconds = &duration
	}
	if source.URL != "" {
		url := source.URL
		result.Url = &url
	}
	if !source.URLExpiresAt.IsZero() {
		expiresAt := source.URLExpiresAt
		result.UrlExpiresAt = &expiresAt
	}
	if source.Bytes != nil {
		payload := source.Bytes
		result.B64Json = &payload
	}
	if !source.ExpiresAt.IsZero() {
		expiresAt := source.ExpiresAt
		result.ExpiresAt = &expiresAt
	}
	return result
}

func cloneMetadata(source map[string]string) *map[string]string {
	if len(source) == 0 {
		return nil
	}
	clone := make(map[string]string, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return &clone
}
