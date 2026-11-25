package geminiin

import (
	"fmt"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/jobcontrol"
)

func renderContent(source jobcontrol.Job, artifacts []jobcontrol.Artifact) (generated.GenerateContentResponse, error) {
	if source.Result != nil && source.Result.ImageContract != nil {
		return renderIntermediateContent(source, artifacts)
	}
	if len(artifacts) == 0 {
		return generated.GenerateContentResponse{}, fmt.Errorf("completed Job has no output Artifacts")
	}

	role := generated.ContentRoleModel
	response := generated.GenerateContentResponse{
		Candidates: make([]generated.Candidate, 0, len(artifacts)),
	}
	if source.Snapshot.ID != "" {
		responseID := source.Snapshot.ID
		response.ResponseId = &responseID
	}
	for index, artifact := range artifacts {
		if artifact.Bytes == nil {
			return generated.GenerateContentResponse{}, fmt.Errorf("Artifact %s has no Base64 bytes", artifact.ID)
		}
		if artifact.MediaType == "" {
			return generated.GenerateContentResponse{}, fmt.Errorf("Artifact %s has no media type", artifact.ID)
		}
		payload := append([]byte(nil), artifact.Bytes...)
		response.Candidates = append(response.Candidates, generated.Candidate{
			Content: generated.Content{
				Role: &role,
				Parts: []generated.Part{{InlineData: &generated.Blob{
					Data:     payload,
					MimeType: artifact.MediaType,
				}}},
			},
			FinishReason: generated.STOP,
			Index:        index,
		})
	}

	if source.Result != nil {
		if usage := source.Result.TokenUsage; usage != nil && (usage.InputTokens != nil || usage.OutputTokens != nil || usage.TotalTokens != nil) {
			response.UsageMetadata = &generated.UsageMetadata{
				PromptTokenCount:     cloneTokenCount(usage.InputTokens),
				CandidatesTokenCount: cloneTokenCount(usage.OutputTokens),
				TotalTokenCount:      cloneTokenCount(usage.TotalTokens),
			}
		}
	}
	return response, nil
}

func cloneTokenCount(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
