package template

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/provider"
)

// Validate the frozen transport override against every input mapping before any
// Artifact read or supplier request. Unmarked historical Attempts keep the
// template's original mapping semantics.
func (contextValue *renderContext) validateImageReferenceTransport(body Value) error {
	policy := contextValue.snapshot.ProcessingPolicy.Media
	if policy.ReferenceTransport == "" || len(contextValue.snapshot.Request.Inputs) == 0 {
		return nil
	}
	if body.forEach != nil && body.forEach.path == "image.inputs" {
		refs := imageBodyReferences(body.forEach.item)
		for _, input := range contextValue.snapshot.Request.Inputs {
			if _, err := provider.ReferenceFormat(policy, input, refs["image.input.url"], refs["image.input.base64"]); err != nil {
				return fmt.Errorf("image input mapping: %w", err)
			}
		}
	}
	for _, child := range body.object {
		if err := contextValue.validateImageReferenceTransport(child); err != nil {
			return err
		}
	}
	for _, child := range body.array {
		if err := contextValue.validateImageReferenceTransport(child); err != nil {
			return err
		}
	}
	return nil
}

func (contextValue *renderContext) resolveImageInput(index int, item Value) (renderInput, error) {
	refs := imageBodyReferences(item)
	if !refs["image.input.url"] {
		return contextValue.resolveInput(fmt.Sprintf("input[%d]", index))
	}
	if index < 0 || index >= len(contextValue.snapshot.Request.Inputs) {
		return renderInput{}, fmt.Errorf("image input index is out of range")
	}
	if contextValue.executor == nil || contextValue.executor.inputResolver == nil {
		return renderInput{}, ErrInputResolverUnavailable
	}
	ref := contextValue.snapshot.Request.Inputs[index]
	value, exists := contextValue.inputURLs[index]
	if !exists {
		var err error
		value, err = provider.ResolveInputURL(contextValue.ctx, contextValue.executor.inputResolver, contextValue.snapshot, ref)
		if err != nil {
			return renderInput{}, fmt.Errorf("resolve template image URL: %w", err)
		}
		contextValue.inputURLs[index] = value
	}
	return renderInput{artifactID: ref.ArtifactID, mediaType: ref.MediaType, url: value}, nil
}
