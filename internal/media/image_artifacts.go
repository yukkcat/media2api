package media

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/inputsource"
)

// VerifiedImageArtifact carries byte-verified metadata across admission and
// asynchronous preparation. Protocol binding belongs here, not in storage.
type VerifiedImageArtifact struct {
	ArtifactID string
	MediaType  string
}

// BindVerifiedImageArtifacts hydrates references and frozen contract assets
// together. Missing entries may still be awaiting asynchronous preparation.
func (r *Request) BindVerifiedImageArtifacts(protocol string, artifacts []VerifiedImageArtifact) error {
	if r == nil || r.Kind != KindImage {
		return nil
	}
	normalizeMIME := inputsource.CanonicalImageMediaType
	if protocol == "GEMINI" {
		normalizeMIME = inputsource.CanonicalMultimodalInputMediaType
	}
	verified := make(map[string]string, len(artifacts))
	for _, artifact := range artifacts {
		canonical, err := normalizeMIME(artifact.MediaType)
		if artifact.ArtifactID == "" || err != nil || canonical != artifact.MediaType {
			return fmt.Errorf("verified image Artifact identity or media type is invalid")
		}
		if previous := verified[artifact.ArtifactID]; previous != "" && previous != canonical {
			return fmt.Errorf("verified image Artifact has conflicting metadata")
		}
		verified[artifact.ArtifactID] = canonical
	}
	fill := func(id string, declared *string) error {
		resolved := verified[id]
		if resolved == "" {
			return nil
		}
		if *declared != "" && *declared != "image/unknown" {
			canonical, err := normalizeMIME(*declared)
			if err != nil || canonical != resolved {
				return fmt.Errorf("image Artifact media type differs from verified metadata")
			}
		}
		*declared = resolved
		return nil
	}
	for index := range r.Inputs {
		if err := fill(r.Inputs[index].ArtifactID, &r.Inputs[index].MediaType); err != nil {
			return fmt.Errorf("input.artifacts.%d: %w", index, err)
		}
	}
	if r.Mask != nil {
		if err := fill(r.Mask.ArtifactID, &r.Mask.MediaType); err != nil {
			return fmt.Errorf("input.mask: %w", err)
		}
	}
	if r.ImageContract != nil {
		for index := range r.ImageContract.Assets {
			asset := &r.ImageContract.Assets[index]
			if asset.Source.Kind == "artifact" {
				if err := fill(asset.Source.ArtifactID, &asset.MediaType); err != nil {
					return fmt.Errorf("image asset %d: %w", index, err)
				}
			}
		}
	}
	if err := r.BindImageContract(protocol); err != nil {
		return err
	}
	return r.ValidatePayload()
}

// BindPreparedImageArtifacts additionally requires every URL reference to have
// a resolved MIME before the Job becomes executable. Provider file IDs retain
// their own native contract and are never interpreted as caller media URLs.
func (r *Request) BindPreparedImageArtifacts(protocol string, artifacts []VerifiedImageArtifact) error {
	if r == nil || r.Kind != KindImage {
		return nil
	}
	if len(artifacts) == 0 {
		return fmt.Errorf("completed Input preparations have no verified Artifact metadata")
	}
	if err := r.BindVerifiedImageArtifacts(protocol, artifacts); err != nil {
		return err
	}
	verifiedIDs := make(map[string]struct{}, len(artifacts))
	for _, artifact := range artifacts {
		verifiedIDs[artifact.ArtifactID] = struct{}{}
	}
	check := func(reference ArtifactReference) error {
		if reference.SourceFormat == "URL" {
			if _, verified := verifiedIDs[reference.ArtifactID]; !verified {
				return fmt.Errorf("prepared URL input lacks verified Artifact evidence")
			}
			if _, err := inputsource.CanonicalImageMediaType(reference.MediaType); err != nil {
				return fmt.Errorf("prepared URL input lacks verified image metadata")
			}
		}
		return nil
	}
	for _, reference := range r.Inputs {
		if err := check(reference); err != nil {
			return err
		}
	}
	if r.Mask != nil {
		if err := check(*r.Mask); err != nil {
			return err
		}
	}
	if protocol == "UNIFIED_ASYNC" && r.ImageContract == nil && (r.NativeRequest == nil || !r.NativeRequest.Stream) {
		return fmt.Errorf("Unified Async image request could not be bound after input preparation")
	}
	return nil
}
