package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

type Grant struct {
	TenantID      string
	ClientKeyID   string
	PublicModelID string
}

type InputArtifact struct {
	TenantID          string
	ArtifactID        string
	MediaType         string
	Ready             bool
	JobID             string
	SourceURL         string
	DeclaredMediaType string
	Role              string
	Position          int
}

// GetInputArtifact returns a copy of one input Artifact seed or preparation.
// It is intentionally a small test/embedding hook; production persistence is
// owned by the PostgreSQL repository.
func (a *Adapter) GetInputArtifact(tenantID, artifactID string) (InputArtifact, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	artifact, found := a.inputArtifacts[artifactKey(tenantID, artifactID)]
	return artifact, found
}

// MarkInputArtifactReady is used by preparation-worker tests to complete a
// memory-backed URL preparation without bypassing the normal readiness check.
func (a *Adapter) MarkInputArtifactReady(tenantID, artifactID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := artifactKey(tenantID, artifactID)
	input, found := a.inputArtifacts[key]
	if !found {
		return fmt.Errorf("Input Artifact %q was not found", artifactID)
	}
	input.Ready = true
	a.inputArtifacts[key] = input
	return nil
}

type Config struct {
	ModelRevisions []intake.ModelRevision
	Grants         []Grant
	InputArtifacts []InputArtifact
}

type Adapter struct {
	mu sync.RWMutex

	revisions      map[string]intake.ModelRevision
	grants         map[string]struct{}
	inputArtifacts map[string]InputArtifact
	jobs           map[string]intake.JobSnapshot
	events         map[string]intake.JobEvent
	outbox         map[string]intake.OutboxRecord
}

func NewAdapter(config Config) (*Adapter, error) {
	adapter := &Adapter{
		revisions:      make(map[string]intake.ModelRevision, len(config.ModelRevisions)),
		grants:         make(map[string]struct{}, len(config.Grants)),
		inputArtifacts: make(map[string]InputArtifact, len(config.InputArtifacts)),
		jobs:           make(map[string]intake.JobSnapshot),
		events:         make(map[string]intake.JobEvent),
		outbox:         make(map[string]intake.OutboxRecord),
	}
	for _, revision := range config.ModelRevisions {
		if revision.TenantID == "" || revision.PublicModelID == "" || revision.ID == "" {
			return nil, fmt.Errorf("invalid Model Revision seed")
		}
		key := modelKey(revision.TenantID, revision.PublicModelID)
		if _, exists := adapter.revisions[key]; exists {
			return nil, fmt.Errorf("duplicate active Public Model %q", revision.PublicModelID)
		}
		adapter.revisions[key] = cloneRevision(revision)
	}
	for _, grant := range config.Grants {
		if grant.TenantID == "" || grant.ClientKeyID == "" || grant.PublicModelID == "" {
			return nil, fmt.Errorf("invalid Public Model grant seed")
		}
		adapter.grants[grantKey(grant.TenantID, grant.ClientKeyID, grant.PublicModelID)] = struct{}{}
	}
	for _, artifact := range config.InputArtifacts {
		if artifact.TenantID == "" || artifact.ArtifactID == "" {
			return nil, fmt.Errorf("invalid Input Artifact seed")
		}
		key := artifactKey(artifact.TenantID, artifact.ArtifactID)
		if _, exists := adapter.inputArtifacts[key]; exists {
			return nil, fmt.Errorf("duplicate Input Artifact %q", artifact.ArtifactID)
		}
		adapter.inputArtifacts[key] = artifact
	}
	return adapter, nil
}

func (a *Adapter) ResolveModelRevision(ctx context.Context, client intake.AuthenticatedClient, publicModelID string) (intake.ModelRevision, error) {
	if err := ctx.Err(); err != nil {
		return intake.ModelRevision{}, err
	}
	a.mu.RLock()
	revision, found := a.revisions[modelKey(client.TenantID, publicModelID)]
	_, granted := a.grants[grantKey(client.TenantID, client.ClientKeyID, publicModelID)]
	a.mu.RUnlock()
	if !found || !granted {
		return intake.ModelRevision{}, intake.NewFault(
			intake.FaultUnprocessable,
			"public_model_unavailable",
			"Public Model is unavailable or this Client Key is not authorized to use it",
			"model",
		)
	}
	return cloneRevision(revision), nil
}

func (a *Adapter) ResolveInputArtifacts(ctx context.Context, client intake.AuthenticatedClient, inputs []media.ArtifactReference, mask *media.ArtifactReference) (intake.InputResolution, error) {
	if err := ctx.Err(); err != nil {
		return intake.InputResolution{}, err
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.resolveInputArtifactsLocked(client, inputs, mask)
}

func (a *Adapter) CommitAcceptance(ctx context.Context, acceptance intake.Acceptance) (intake.CommitResult, error) {
	if err := ctx.Err(); err != nil {
		return intake.CommitResult{}, err
	}
	if err := acceptance.Validate(); err != nil {
		return intake.CommitResult{}, fmt.Errorf("invalid Intake acceptance: %w", err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return intake.CommitResult{}, err
	}

	resolvableInputs, resolvableMask := excludePreparationArtifacts(
		acceptance.Job.CanonicalRequest.Inputs,
		acceptance.Job.CanonicalRequest.Mask,
		acceptance.InputPreparations,
	)
	inputs, err := a.resolveInputArtifactsLocked(acceptance.Client, resolvableInputs, resolvableMask)
	if err != nil {
		return intake.CommitResult{}, err
	}
	if len(acceptance.InputPreparations) != 0 {
		inputs.PreparationNeeded = true
	}
	if inputs.PreparationNeeded != (acceptance.Job.Status == job.StatusPreparingInputs) {
		return intake.CommitResult{}, fmt.Errorf("Input Artifact readiness changed before acceptance")
	}
	if _, exists := a.jobs[acceptance.Job.ID]; exists {
		return intake.CommitResult{}, fmt.Errorf("duplicate Job ID %q", acceptance.Job.ID)
	}
	if _, exists := a.events[acceptance.Event.ID]; exists {
		return intake.CommitResult{}, fmt.Errorf("duplicate Job event ID %q", acceptance.Event.ID)
	}
	if _, exists := a.outbox[acceptance.Outbox.ID]; exists {
		return intake.CommitResult{}, fmt.Errorf("duplicate Outbox ID %q", acceptance.Outbox.ID)
	}
	for _, preparation := range acceptance.InputPreparations {
		key := artifactKey(acceptance.Client.TenantID, preparation.ArtifactID)
		if _, exists := a.inputArtifacts[key]; exists {
			return intake.CommitResult{}, fmt.Errorf("duplicate Input Artifact ID %q", preparation.ArtifactID)
		}
	}

	job := cloneJob(acceptance.Job)
	a.jobs[job.ID] = job
	for _, preparation := range acceptance.InputPreparations {
		a.inputArtifacts[artifactKey(acceptance.Client.TenantID, preparation.ArtifactID)] = InputArtifact{
			TenantID:          acceptance.Client.TenantID,
			ArtifactID:        preparation.ArtifactID,
			MediaType:         preparation.DeclaredMediaType,
			Ready:             false,
			JobID:             job.ID,
			SourceURL:         preparation.SourceURL,
			DeclaredMediaType: preparation.DeclaredMediaType,
			Role:              preparation.Role,
			Position:          preparation.Position,
		}
	}
	a.events[acceptance.Event.ID] = acceptance.Event
	a.outbox[acceptance.Outbox.ID] = acceptance.Outbox
	return intake.CommitResult{Job: cloneJob(job)}, nil
}

type Stats struct{ Jobs, Events, Outbox int }

func (a *Adapter) Stats() Stats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return Stats{Jobs: len(a.jobs), Events: len(a.events), Outbox: len(a.outbox)}
}

func modelKey(tenantID, publicModelID string) string {
	return tenantID + "\x00" + publicModelID
}

func grantKey(tenantID, clientKeyID, publicModelID string) string {
	return tenantID + "\x00" + clientKeyID + "\x00" + publicModelID
}

func artifactKey(tenantID, artifactID string) string {
	return tenantID + "\x00" + artifactID
}

func (a *Adapter) resolveInputArtifactsLocked(client intake.AuthenticatedClient, inputs []media.ArtifactReference, mask *media.ArtifactReference) (intake.InputResolution, error) {
	resolution := intake.InputResolution{}
	resolve := func(reference media.ArtifactReference) error {
		artifact, found := a.inputArtifacts[artifactKey(client.TenantID, reference.ArtifactID)]
		if !found {
			return intake.NewFault(
				intake.FaultUnprocessable,
				"input_artifact_unavailable",
				"Input Artifact is absent or not visible to this Client Key",
				"input.artifacts",
			)
		}
		if !artifact.Ready {
			resolution.PreparationNeeded = true
		}
		mediaType := artifact.MediaType
		if mediaType == "" {
			mediaType = reference.MediaType
		}
		resolution.Artifacts = append(resolution.Artifacts, intake.ResolvedInputArtifact{ArtifactID: reference.ArtifactID, MediaType: mediaType})
		return nil
	}
	for _, input := range inputs {
		if err := resolve(input); err != nil {
			return intake.InputResolution{}, err
		}
	}
	if mask != nil {
		if err := resolve(*mask); err != nil {
			return intake.InputResolution{}, err
		}
	}
	return resolution, nil
}

func excludePreparationArtifacts(inputs []media.ArtifactReference, mask *media.ArtifactReference, preparations []intake.InputPreparation) ([]media.ArtifactReference, *media.ArtifactReference) {
	if len(preparations) == 0 {
		return inputs, mask
	}
	prepared := make(map[string]struct{}, len(preparations))
	for _, preparation := range preparations {
		prepared[preparation.ArtifactID] = struct{}{}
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

func cloneRevision(source intake.ModelRevision) intake.ModelRevision {
	clone := source
	clone.Capabilities.Operations = append(clone.Capabilities.Operations[:0:0], source.Capabilities.Operations...)
	clone.Capabilities.AllowedAspectRatios = append(clone.Capabilities.AllowedAspectRatios[:0:0], source.Capabilities.AllowedAspectRatios...)
	clone.Capabilities.AllowedQualities = append(clone.Capabilities.AllowedQualities[:0:0], source.Capabilities.AllowedQualities...)
	clone.Capabilities.AllowedProviderOptions = append(clone.Capabilities.AllowedProviderOptions[:0:0], source.Capabilities.AllowedProviderOptions...)
	return clone
}

func cloneJob(source intake.JobSnapshot) intake.JobSnapshot {
	clone := source
	clone.CanonicalRequest.NativeRequest = source.CanonicalRequest.NativeRequest.Clone()
	clone.CanonicalRequest.ImageContract = media.CloneImageRequest(source.CanonicalRequest.ImageContract)
	clone.CanonicalRequest.Inputs = append(clone.CanonicalRequest.Inputs[:0:0], source.CanonicalRequest.Inputs...)
	if source.CanonicalRequest.Mask != nil {
		mask := *source.CanonicalRequest.Mask
		clone.CanonicalRequest.Mask = &mask
	}
	if source.CanonicalRequest.ProviderOptions != nil {
		clone.CanonicalRequest.ProviderOptions = make(map[string]json.RawMessage, len(source.CanonicalRequest.ProviderOptions))
		for key, value := range source.CanonicalRequest.ProviderOptions {
			clone.CanonicalRequest.ProviderOptions[key] = append(json.RawMessage(nil), value...)
		}
	}
	if source.Metadata != nil {
		clone.Metadata = make(map[string]string, len(source.Metadata))
		for key, value := range source.Metadata {
			clone.Metadata[key] = value
		}
	}
	if source.Webhook != nil {
		webhook := *source.Webhook
		clone.Webhook = &webhook
	}
	return clone
}

var _ intake.Repository = (*Adapter)(nil)
