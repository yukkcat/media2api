package openaiin

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func intermediateImages(result *media.Result, artifacts []jobcontrol.Artifact) ([]jobcontrol.Artifact, map[string]string, error) {
	prompts := map[string]string{}
	if result == nil || result.ImageContract == nil {
		return artifacts, prompts, nil
	}
	if err := media.ValidateImageResult(*result.ImageContract); err != nil {
		return nil, nil, err
	}
	available := map[string]jobcontrol.Artifact{}
	for _, a := range artifacts {
		available[a.ID] = a
	}
	var ordered []jobcontrol.Artifact
	for _, g := range result.ImageContract.Groups {
		prompt := ""
		for _, p := range g.Parts {
			if p.Type == "text" && p.Role == "revised_prompt" {
				prompt = *p.Text
			}
		}
		for _, p := range g.Parts {
			if p.Type == "image" && p.Role == "final" {
				a, ok := available[p.AssetID]
				if !ok {
					return nil, nil, fmt.Errorf("intermediate result artifact is unavailable")
				}
				ordered = append(ordered, a)
				if prompt != "" {
					prompts[a.ID] = prompt
				}
			}
		}
	}
	return ordered, prompts, nil
}
