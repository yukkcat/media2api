package openaiin

import (
	"encoding/json"
	"fmt"
	"time"

	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/jobcontrol"
)

func renderImages(source jobcontrol.Job, artifacts []jobcontrol.Artifact, projection jobcontrol.Projection) (generated.ImagesResponse, error) {
	var err error
	var intermediatePrompts map[string]string
	artifacts, intermediatePrompts, err = intermediateImages(source.Result, artifacts)
	if err != nil {
		return generated.ImagesResponse{}, err
	}
	if len(artifacts) == 0 {
		return generated.ImagesResponse{}, fmt.Errorf("completed Job has no output Artifacts")
	}
	createdAt := source.Snapshot.CompletedAt
	if createdAt.IsZero() {
		createdAt = source.Snapshot.UpdatedAt
	}
	if createdAt.IsZero() {
		createdAt = source.Snapshot.CreatedAt
	}
	if createdAt.IsZero() {
		createdAt = time.Unix(0, 0).UTC()
	}
	response := generated.ImagesResponse{Created: createdAt.Unix(), Data: make([]generated.ImageData, 0, len(artifacts))}
	var native generated.ImagesResponse
	hasNative := source.Result != nil && source.Result.NativeResponse != nil && source.Result.NativeResponse.Protocol == "OPENAI"
	if hasNative && !source.Result.NativeResponse.Stream {
		if err := json.Unmarshal(source.Result.NativeResponse.Body, &native); err != nil {
			return generated.ImagesResponse{}, fmt.Errorf("invalid OpenAI response metadata: %w", err)
		}
		if native.Created != 0 {
			response.Created = native.Created
		}
		response.Background, response.OutputFormat, response.Quality, response.Size, response.Usage = native.Background, native.OutputFormat, native.Quality, native.Size, native.Usage
		response.AdditionalProperties = native.AdditionalProperties
	}
	if source.Result != nil && response.Usage == nil && source.Result.TokenUsage != nil {
		usage := make(map[string]interface{}, 3)
		if count := source.Result.TokenUsage.InputTokens; count != nil {
			usage["input_tokens"] = *count
		}
		if count := source.Result.TokenUsage.OutputTokens; count != nil {
			usage["output_tokens"] = *count
		}
		if count := source.Result.TokenUsage.TotalTokens; count != nil {
			usage["total_tokens"] = *count
		}
		if len(usage) > 0 {
			response.Usage = &usage
		}
	}
	for index, artifact := range artifacts {
		item := generated.ImageData{}
		switch projection {
		case jobcontrol.ProjectionBase64:
			if artifact.Bytes == nil {
				return generated.ImagesResponse{}, fmt.Errorf("Artifact %s has no Base64 bytes", artifact.ID)
			}
			payload := append([]byte(nil), artifact.Bytes...)
			item.B64Json = &payload
		case jobcontrol.ProjectionURL:
			if artifact.URL == "" {
				return generated.ImagesResponse{}, fmt.Errorf("Artifact %s has no signed URL", artifact.ID)
			}
			url := artifact.URL
			item.Url = &url
		default:
			return generated.ImagesResponse{}, fmt.Errorf("unsupported OpenAI image projection %q", projection)
		}
		if hasNative && index < len(native.Data) {
			item.RevisedPrompt = native.Data[index].RevisedPrompt
			item.AdditionalProperties = native.Data[index].AdditionalProperties
		} else if source.Result != nil && source.Result.RevisedPrompt != "" {
			revised := source.Result.RevisedPrompt
			item.RevisedPrompt = &revised
		}
		if prompt, ok := intermediatePrompts[artifact.ID]; ok {
			item.RevisedPrompt = &prompt
		}
		response.Data = append(response.Data, item)
	}
	return response, nil
}
