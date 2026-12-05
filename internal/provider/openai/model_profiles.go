package openai

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
)

// model_profiles.json supplies reference documentation and multipart naming.
// Its vendor ranges do not gate requests; the upstream decides model support.
//
//go:embed model_profiles.json
var modelProfilesJSON []byte

type imageModelDefaults struct {
	Operations          []string `json:"operations"`
	MaxPromptCharacters int      `json:"max_prompt_characters"`
	MaxOutputs          int      `json:"max_outputs"`
	MaxEditImages       int      `json:"max_edit_images"`
	OutputFormats       []string `json:"output_formats"`
	Backgrounds         []string `json:"backgrounds"`
	Moderation          []string `json:"moderation"`
}

type imageModelSizing struct {
	Kind                    string `json:"kind"`
	Multiple                int    `json:"multiple"`
	MaxEdge                 int    `json:"max_edge"`
	MinPixels               int64  `json:"min_pixels"`
	MaxPixels               int64  `json:"max_pixels"`
	MaxAspectRatio          int    `json:"max_aspect_ratio"`
	ExperimentalAbovePixels int64  `json:"experimental_above_pixels"`
}

type imageModelProfile struct {
	ID                 string           `json:"id"`
	ModelIDs           []string         `json:"model_ids"`
	Qualities          []string         `json:"qualities"`
	OutputFormats      []string         `json:"output_formats,omitempty"`
	Sizing             imageModelSizing `json:"sizing"`
	ExampleSizes       []string         `json:"example_sizes"`
	TransparentPreview bool             `json:"transparent_preview"`
}

func (p imageModelProfile) supportedFormats(defaults imageModelDefaults) []string {
	if len(p.OutputFormats) > 0 {
		return p.OutputFormats
	}
	return defaults.OutputFormats
}

type imageModelCatalog struct {
	CheckedAt string `json:"checked_at"`
	Sources   struct {
		Generation string `json:"generation"`
		Edit       string `json:"edit"`
		Sizes      string `json:"sizes"`
	} `json:"sources"`
	Defaults imageModelDefaults  `json:"defaults"`
	Profiles []imageModelProfile `json:"profiles"`
}

var documentedImageModels = loadImageModels()

func loadImageModels() imageModelCatalog {
	var catalog imageModelCatalog
	if err := json.Unmarshal(modelProfilesJSON, &catalog); err != nil {
		panic(fmt.Sprintf("invalid embedded OpenAI model profiles: %v", err))
	}
	// A malformed documentation table is a build/configuration error.
	if catalog.Defaults.MaxPromptCharacters < 1 || catalog.Defaults.MaxOutputs < 1 || catalog.Defaults.MaxEditImages < 1 || len(catalog.Profiles) == 0 {
		panic("invalid embedded OpenAI model defaults")
	}
	ids := make(map[string]bool)
	for _, profile := range catalog.Profiles {
		if profile.ID == "" || !slices.Contains(profile.ModelIDs, profile.ID) || len(profile.Qualities) == 0 {
			panic("invalid embedded OpenAI model identity")
		}
		for _, id := range profile.ModelIDs {
			if id == "" || ids[id] {
				panic("duplicate or empty embedded OpenAI model ID")
			}
			ids[id] = true
		}
		size := profile.Sizing
		switch size.Kind {
		case "fixed":
			if len(profile.ExampleSizes) == 0 {
				panic("empty embedded OpenAI fixed image sizes")
			}
		case "custom":
			if size.Multiple < 1 || size.MaxEdge < 1 || size.MinPixels < 1 || size.MaxPixels < size.MinPixels || size.MaxAspectRatio < 1 {
				panic("invalid embedded OpenAI custom image sizes")
			}
		default:
			panic("unknown embedded OpenAI image sizing kind")
		}
	}
	return catalog
}

func documentedImageModel(upstreamModelID string) (imageModelProfile, bool) {
	for _, profile := range documentedImageModels.Profiles {
		if slices.Contains(profile.ModelIDs, upstreamModelID) {
			return profile, true
		}
	}
	return imageModelProfile{}, false
}
