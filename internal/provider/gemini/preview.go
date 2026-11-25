package gemini

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	"github.com/yukkcat/media2api/internal/provider"
)

func PreviewImageRequest(request media.Request, model string) (json.RawMessage, error) {
	projected, err := request.ProjectImageProtocol("GEMINI", model)
	if err != nil {
		return nil, err
	}
	if request.ImageContract == nil {
		return nil, fmt.Errorf("preview requires an intermediate image request")
	}
	snapshot := provider.ExecutionSnapshot{Protocol: "GEMINI", AdapterRevision: AdapterRevision, UpstreamModelID: model, Request: projected}
	if err := previewassets.Validate(request); err != nil {
		return nil, err
	}
	executor := &Executor{inputResolver: previewassets.Resolver{}, maxInputBytes: 1 << 20}
	if decision := executor.PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		return nil, fmt.Errorf("%s: %s", decision.Issue.Param, decision.Issue.Message)
	}
	body, err := executor.requestBody(context.Background(), snapshot)
	if err != nil {
		return nil, err
	}
	return json.Marshal(body)
}

// PreviewImageResponse shares the native production response parser. Inline
// images are returned for the caller to verify against its preview samples.
func PreviewImageResponse(raw []byte, maxBytes int64) (*provider.Completion, error) {
	return nativeCompletion(raw, maxBytes, "", false)
}
