package template

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// PreviewImageResponse decodes a final response using the template's submit or
// poll mapping. Only the shared output mapper runs; no body, credentials, or
// network operations are evaluated.
func (template *Template) PreviewImageResponse(raw []byte, maxBytes int64) (*provider.Completion, error) {
	if template == nil || template.definition.ImageContract == "" {
		return nil, fmt.Errorf("preview requires an image template")
	}
	root, err := decodeResponseDocument(raw)
	if err != nil {
		return nil, err
	}
	mappings := []ResponseMapping{template.definition.Submit.Response}
	if template.definition.Poll != nil {
		mappings = append([]ResponseMapping{template.definition.Poll.Response}, mappings...)
	}
	executor := &Executor{template: template, maxOutputBytes: maxBytes}
	for _, mapping := range mappings {
		status, _ := responseString(root, mapping.StatusPath)
		if mapping.StatusPath != "" && status == "" {
			continue
		}
		if containsStatus(mapping.FailedStatuses, status) || responseHasError(root, dereferenceError(mapping.Error)) {
			return nil, fmt.Errorf("custom provider response is failed")
		}
		if containsStatus(mapping.PendingStatuses, status) {
			return nil, fmt.Errorf("preview requires a completed custom provider response")
		}
		if len(mapping.CompletedStatuses) != 0 && !containsStatus(mapping.CompletedStatuses, status) {
			return nil, fmt.Errorf("custom provider response status is not completed")
		}
		completion, completed, err := executor.outputCompletion(root, provider.ExecutionSnapshot{Request: media.Request{Kind: media.KindImage}}, mapping, nil, nil)
		if completed {
			return completion, err
		}
	}
	return nil, fmt.Errorf("custom provider response has no completed image outputs in submit or poll mapping")
}
