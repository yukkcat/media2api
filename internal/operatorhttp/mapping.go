package operatorhttp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/media"
)

func toCanonicalRequest(source generated.CanonicalImageRequest) (media.Request, error) {
	request := media.Request{
		RequestID:     "operator-route-simulation",
		Kind:          media.Kind(source.Kind),
		Operation:     media.Operation(source.Operation),
		PublicModelID: source.PublicModelId,
		Output:        media.OutputOptions{Count: source.Output.Count},
	}
	if source.Prompt != nil {
		request.Prompt = *source.Prompt
	}
	if source.NegativePrompt != nil {
		request.NegativePrompt = *source.NegativePrompt
	}
	if source.InputArtifactIds != nil {
		request.Inputs = make([]media.ArtifactReference, 0, len(*source.InputArtifactIds))
		for _, id := range *source.InputArtifactIds {
			request.Inputs = append(request.Inputs, media.ArtifactReference{ArtifactID: id})
		}
	}
	if source.MaskArtifactId != nil {
		request.Mask = &media.ArtifactReference{ArtifactID: *source.MaskArtifactId}
	}
	if source.Output.Width != nil {
		request.Output.Width = *source.Output.Width
	}
	if source.Output.Height != nil {
		request.Output.Height = *source.Output.Height
	}
	if source.Output.AspectRatio != nil {
		request.Output.AspectRatio = *source.Output.AspectRatio
	}
	if source.Output.Quality != nil {
		request.Output.Quality = *source.Output.Quality
	}
	if source.Output.DurationSeconds != nil {
		request.Output.DurationSeconds = *source.Output.DurationSeconds
	}
	if source.ProviderOptions != nil {
		request.ProviderOptions = make(map[string]json.RawMessage, len(*source.ProviderOptions))
		for key, value := range *source.ProviderOptions {
			request.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	if err := request.Validate(); err != nil {
		return media.Request{}, fmt.Errorf("%w: canonical request: %w", controlplane.ErrInvalidArgument, err)
	}
	return request, nil
}

func toTenantPage(source controlplane.Page[controlplane.Tenant]) generated.TenantPage {
	data := make([]generated.Tenant, 0, len(source.Data))
	for _, item := range source.Data {
		data = append(data, generated.Tenant{Id: item.ID, Name: item.Name, Status: generated.TenantStatus(item.Status), CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt})
	}
	return generated.TenantPage{Object: generated.TenantPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toClientKeyPage(source controlplane.Page[controlplane.ClientKey]) generated.ClientKeyPage {
	data := make([]generated.ClientKey, 0, len(source.Data))
	for _, item := range source.Data {
		data = append(data, generated.ClientKey{
			Id: item.ID, TenantId: item.TenantID,
			KeyPrefix: item.KeyPrefix, Status: generated.ClientKeyStatus(item.Status), ConfigVersion: item.ConfigVersion,

			ProtocolMode: clientKeyProtocolMode(item.ProtocolMode), AllowedProtocols: clientKeyProtocols(item.AllowedProtocols),
			AllowedModels: append([]string{}, item.AllowedModels...),
			CreatedAt:     item.CreatedAt, UpdatedAt: item.UpdatedAt, LastUsedAt: item.LastUsedAt,
		})
	}
	return generated.ClientKeyPage{Object: generated.ClientKeyPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toPublicModelPage(source controlplane.Page[controlplane.PublicModel]) generated.PublicModelPage {
	data := make([]generated.PublicModel, 0, len(source.Data))
	for _, item := range source.Data {
		data = append(data, generated.PublicModel{Id: item.ID, TenantId: item.TenantID, PublicId: item.PublicID, Status: generated.PublicModelStatus(item.Status), ActiveRevisionId: item.ActiveRevisionID, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt})
	}
	return generated.PublicModelPage{Object: generated.PublicModelPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toModelRevisionPage(source controlplane.Page[controlplane.ModelRevision]) generated.ModelRevisionPage {
	data := make([]generated.ModelRevision, 0, len(source.Data))
	for _, item := range source.Data {
		operations := make([]generated.CapabilitiesOperations, 0, len(item.Capabilities.Operations))
		for _, operation := range item.Capabilities.Operations {
			operations = append(operations, generated.CapabilitiesOperations(operation))
		}
		data = append(data, generated.ModelRevision{
			Id: item.ID, TenantId: item.TenantID, PublicModelId: item.PublicModelID, Revision: item.Revision,
			Status: generated.ModelRevisionStatus(item.Status), SchedulingDomainId: item.SchedulingDomainID,
			Capabilities: generated.Capabilities{
				MediaKind: generated.CapabilitiesMediaKind(item.Capabilities.MediaKind), Operations: operations,
				MaxOutputs: item.Capabilities.MaxOutputs, MaxInputs: item.Capabilities.MaxInputs,
				MaxWidth: item.Capabilities.MaxWidth, MaxHeight: item.Capabilities.MaxHeight,
				MaxDurationSeconds: item.Capabilities.MaxDurationSeconds, SupportsMask: item.Capabilities.SupportsMask,
				AllowedAspectRatios:    append([]string(nil), item.Capabilities.AllowedAspectRatios...),
				AllowedQualities:       append([]string(nil), item.Capabilities.AllowedQualities...),
				AllowedProviderOptions: append([]string(nil), item.Capabilities.AllowedProviderOptions...),
			},
			CreatedAt: item.CreatedAt,
		})
	}
	return generated.ModelRevisionPage{Object: generated.ModelRevisionPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toChannelPage(source controlplane.Page[controlplane.Channel]) generated.ChannelPage {
	data := make([]generated.Channel, 0, len(source.Data))
	for _, item := range source.Data {
		data = append(data, generated.Channel{Id: item.ID, TenantId: item.TenantID, Name: item.Name, Protocol: generated.ChannelProtocol(item.Protocol), AdapterRevision: optionalString(item.AdapterRevision), TemplateRevision: optionalString(item.TemplateRevision), PluginId: optionalString(item.PluginID), PluginVersion: optionalString(item.PluginVersion), BaseUrl: item.BaseURL, Status: generated.ChannelStatus(item.Status), ConfigVersion: item.ConfigVersion, Priority: item.Priority, Weight: item.Weight, MaxRemoteOperations: item.MaxRemoteOperations, ModelCount: item.ModelCount, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt})
	}
	return generated.ChannelPage{Object: generated.ChannelPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter), TotalCount: source.TotalCount}
}

func toCredential(source controlplane.Credential) generated.Credential {
	return generated.Credential{
		Id: source.ID, TenantId: source.TenantID, ChannelId: source.ChannelID, Name: source.Name,
		SecretConfigured: source.SecretConfigured, KeyVersion: source.KeyVersion,
		Status: generated.CredentialStatus(source.Status), ConfigVersion: source.ConfigVersion,
		CreatedAt: source.CreatedAt, UpdatedAt: source.UpdatedAt,
	}
}

func toRoutePage(source controlplane.Page[controlplane.Route]) generated.RoutePage {
	data := make([]generated.Route, 0, len(source.Data))
	for _, item := range source.Data {
		data = append(data, generated.Route{
			TenantId: item.TenantID, ModelRevisionId: item.ModelRevisionID, ChannelId: item.ChannelID,
			Priority: item.Priority, Weight: item.Weight, UpstreamModelId: item.UpstreamModelID,
			AdapterRevision: item.AdapterRevision, TemplateRevision: optionalString(item.TemplateRevision),

			Status: generated.RouteStatus(item.Status), CreatedAt: item.CreatedAt,
		})
	}
	return generated.RoutePage{Object: generated.RoutePageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toUsageLogPage(source controlplane.Page[controlplane.UsageLog]) generated.UsageLogPage {
	data := make([]generated.UsageLog, 0, len(source.Data))
	for _, item := range source.Data {
		var artifacts *[]generated.UsageArtifact
		if item.Artifacts != nil {
			values := toUsageArtifacts(item.Artifacts)
			artifacts = &values
		}
		var previewURLs *[]string
		if len(item.PreviewURLs) > 0 {
			values := append([]string(nil), item.PreviewURLs...)
			previewURLs = &values
		}
		var deliveryMode *generated.UsageLogDeliveryMode
		if item.DeliveryMode != "" {
			value := generated.UsageLogDeliveryMode(item.DeliveryMode)
			deliveryMode = &value
		}
		var upstreamDeliveryFormat *generated.UsageLogUpstreamDeliveryFormat
		if item.UpstreamDeliveryFormat != "" {
			value := generated.UsageLogUpstreamDeliveryFormat(item.UpstreamDeliveryFormat)
			upstreamDeliveryFormat = &value
		}
		isStream := item.IsStream
		data = append(data, generated.UsageLog{
			Id: item.ID, TenantId: item.TenantID, ClientKeyId: item.ClientKeyID,
			ClientKeyPrefix: item.ClientKeyPrefix, PublicModelId: item.PublicModelID,
			RequestId: item.RequestID, ClientProtocol: item.ClientProtocol,
			MediaKind: item.MediaKind, Operation: item.Operation, IsStream: &isStream,
			Status: item.Status, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
			TerminalAt: item.TerminalAt, ExpectedOutputs: item.ExpectedOutputs,
			ArtifactCount: item.ArtifactCount, DeliveredOutputs: item.DeliveredOutputs, DeliveryMode: deliveryMode,
			UpstreamDeliveryFormat: upstreamDeliveryFormat, StorageProfileName: optionalString(item.StorageProfileName),
			ClientStatusCode:   item.ClientStatusCode,
			UpstreamStatusCode: item.UpstreamStatusCode, InputTokens: item.InputTokens,
			OutputTokens: item.OutputTokens, ResponseFormat: optionalString(item.ResponseFormat), ChannelId: item.ChannelID,
			ChannelName: item.ChannelName, ProviderProtocol: item.ProviderProtocol,
			UpstreamModelId: item.UpstreamModelID, Artifacts: artifacts, PreviewUrls: previewURLs,
		})
	}
	return generated.UsageLogPage{Object: generated.UsageLogPageObject("list"), Data: data, NextAfter: optionalString(source.NextAfter)}
}

func toUsageArtifacts(source []controlplane.UsageArtifact) []generated.UsageArtifact {
	data := make([]generated.UsageArtifact, 0, len(source))
	for _, item := range source {
		var storageLocation *generated.UsageArtifactStorageLocation
		if item.StorageLocation != "" {
			value := generated.UsageArtifactStorageLocation(item.StorageLocation)
			storageLocation = &value
		}
		data = append(data, generated.UsageArtifact{
			Id: item.ID, ContentStatus: item.ContentStatus, RetentionStatus: item.RetentionStatus,
			MediaType: item.MediaType, SizeBytes: item.SizeBytes, Width: item.Width,
			Height: item.Height, CreatedAt: item.CreatedAt, StorageLocation: storageLocation,

			ExpiresAt: item.ExpiresAt,
		})
	}
	return data
}

func toRouteSimulation(source controlplane.Simulation) generated.RouteSimulation {
	result := generated.RouteSimulation{
		TenantId: source.TenantID, ModelRevisionId: source.ModelRevisionID,
		PolicyRevision: source.PolicyRevision, SelectionSeed: source.SelectionSeed,
		Outcome:                    generated.RouteSimulationOutcome(source.Outcome),
		ChannelCandidatesTruncated: source.ChannelCandidatesTruncated,
		HealthApplied:              source.HealthApplied,
		HealthGeneration:           optionalString(source.HealthGeneration),
		HealthCapturedAt:           source.HealthCapturedAt,
		RetryAt:                    source.RetryAt,
		Evaluations:                make([]generated.RouteEvaluation, 0, len(source.Evaluations)),
		Exclusions:                 make([]generated.RouteExclusion, 0, len(source.Exclusions)),
		UnavailableReason:          optionalString(source.UnavailableReason),
	}
	if source.Route != nil {
		route := toRouteSnapshot(*source.Route)
		result.Route = &route
	}
	if source.RejectionIssue != nil {
		issue := toCapabilityIssue(*source.RejectionIssue)
		result.RejectionIssue = &issue
	}
	for _, evaluation := range source.Evaluations {
		credentials := make([]generated.RouteCredentialCandidate, 0, len(evaluation.CredentialCandidates))
		for _, credential := range evaluation.CredentialCandidates {
			credentials = append(credentials, generated.RouteCredentialCandidate{CredentialId: credential.CredentialID})
		}
		coolingCredentials := make([]generated.RouteCredentialCooldown, 0, len(evaluation.CredentialCooldowns))
		for _, cooling := range evaluation.CredentialCooldowns {
			coolingCredentials = append(coolingCredentials, generated.RouteCredentialCooldown{
				Candidate: generated.RouteCredentialCandidate{
					CredentialId: cooling.Candidate.CredentialID,
				},
				Cooldown: toRouteCooldownEvidence(cooling.Cooldown),
			})
		}
		var channelCooldown *generated.RouteCooldownEvidence
		if evaluation.ChannelCooldown != nil {
			value := toRouteCooldownEvidence(*evaluation.ChannelCooldown)
			channelCooldown = &value
		}
		encoded := generated.RouteEvaluation{
			Candidate: toRouteChannelCandidate(evaluation.Candidate),
			Outcome:   generated.RouteEvaluationOutcome(evaluation.Outcome), CredentialCandidates: credentials,
			ChannelCooldown: channelCooldown, CredentialCooldowns: coolingCredentials,
		}
		if evaluation.Capability != nil {
			capability := toCapabilityDecision(*evaluation.Capability)
			encoded.Capability = &capability
		}
		result.Evaluations = append(result.Evaluations, encoded)
	}
	for _, exclusion := range source.Exclusions {
		result.Exclusions = append(result.Exclusions, generated.RouteExclusion{Candidate: toRouteChannelCandidate(exclusion.Candidate), Issue: toCapabilityIssue(exclusion.Issue)})
	}
	return result
}

func toRouteCooldownEvidence(source controlplane.RouteCooldownEvidence) generated.RouteCooldownEvidence {
	return generated.RouteCooldownEvidence{
		Signal:       generated.RouteCooldownEvidenceSignal(source.Signal),
		Until:        source.Until,
		LastSequence: source.LastSequence,
	}
}

func toRouteSnapshot(source controlplane.RouteSnapshot) generated.RouteSnapshot {
	return generated.RouteSnapshot{
		Protocol: source.Protocol, ChannelId: source.ChannelID, CredentialId: source.CredentialID,
		UpstreamModelId: source.UpstreamModelID, AdapterRevision: source.AdapterRevision,
		TemplateRevision: optionalString(source.TemplateRevision),

		MaxChannelRemoteOperations: source.MaxChannelRemoteOperations,
	}
}

func toRouteChannelCandidate(source controlplane.RouteChannelCandidate) generated.RouteChannelCandidate {
	return generated.RouteChannelCandidate{
		Protocol: source.Protocol, ChannelId: source.ChannelID, UpstreamModelId: source.UpstreamModelID,
		AdapterRevision: source.AdapterRevision, TemplateRevision: optionalString(source.TemplateRevision),
		Priority: source.Priority, Weight: source.Weight,

		MaxChannelRemoteOperations: source.MaxChannelRemoteOperations,
	}
}

func toCapabilityDecision(source controlplane.CapabilityDecision) generated.CapabilityDecision {
	result := generated.CapabilityDecision{Disposition: generated.CapabilityDecisionDisposition(source.Disposition)}
	if source.Issue != nil {
		issue := toCapabilityIssue(*source.Issue)
		result.Issue = &issue
	}
	return result
}

func toCapabilityIssue(source controlplane.CapabilityIssue) generated.CapabilityIssue {
	return generated.CapabilityIssue{Code: source.Code, Param: source.Param, Message: source.Message}
}

func optionalString(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}
