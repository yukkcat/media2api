package geminiin

import (
	"fmt"
	"strconv"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func renderIntermediateContent(source jobcontrol.Job, artifacts []jobcontrol.Artifact) (generated.GenerateContentResponse, error) {
	c := source.Result.ImageContract
	response := generated.GenerateContentResponse{}
	if err := media.ValidateImageResult(*c); err != nil {
		return response, err
	}
	available := map[string]jobcontrol.Artifact{}
	for _, a := range artifacts {
		available[a.ID] = a
	}
	role := generated.ContentRoleModel
	var parts []generated.Part
	for _, g := range c.Groups {
		for _, p := range g.Parts {
			if p.Type == "text" {
				if request := source.Snapshot.CanonicalRequest.ImageContract; request != nil && request.Output.TextMode != nil && *request.Output.TextMode == "forbid" {
					continue
				}
				parts = append(parts, generated.Part{Text: p.Text})
				continue
			}
			if p.Type != "image" || p.Role != "final" {
				continue
			}
			a, ok := available[p.AssetID]
			if !ok || a.Bytes == nil || a.MediaType == "" {
				return response, fmt.Errorf("intermediate result artifact is unavailable")
			}
			parts = append(parts, generated.Part{InlineData: &generated.Blob{Data: append([]byte(nil), a.Bytes...), MimeType: a.MediaType}})
		}
	}
	if len(parts) > 0 {
		response.Candidates = []generated.Candidate{{Content: generated.Content{Role: &role, Parts: parts}, FinishReason: generated.STOP, Index: 0}}
	}
	if source.Snapshot.ID != "" {
		id := source.Snapshot.ID
		response.ResponseId = &id
	}
	// Only verified token measurements may become Gemini token counters.
	for _, m := range c.Usage {
		if m.Unit != "token" || m.Source != "provider" {
			continue
		}
		n, err := strconv.ParseInt(m.Quantity, 10, 64)
		if err != nil {
			continue
		}
		if response.UsageMetadata == nil {
			response.UsageMetadata = &generated.UsageMetadata{}
		}
		switch m.Direction {
		case "input":
			response.UsageMetadata.PromptTokenCount = &n
		case "output":
			response.UsageMetadata.CandidatesTokenCount = &n
		case "total":
			response.UsageMetadata.TotalTokenCount = &n
		}
	}
	return response, nil
}
