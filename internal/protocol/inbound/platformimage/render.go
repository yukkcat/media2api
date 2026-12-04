package platformimage

import (
	"github.com/yukkcat/media2api/internal/jobcontrol"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
)

// RenderImageResult is the shared production serializer for the Media2API image
// response, using normalized results and verified host artifacts.
func RenderImageResult(current jobcontrol.Job, artifacts []jobcontrol.Artifact, projection jobcontrol.Projection) (map[string]any, error) {
	response, err := openaiin.RenderImageResult(current, artifacts, projection)
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"created": response.Created,
		"model":   current.Snapshot.CanonicalRequest.PublicModelID,
		"data":    response.Data,
	}
	if response.Background != nil {
		result["background"] = *response.Background
	}
	if response.OutputFormat != nil {
		result["output_format"] = *response.OutputFormat
	}
	if response.Quality != nil {
		result["quality"] = *response.Quality
	}
	if response.Size != nil {
		result["size"] = *response.Size
	}
	if response.Usage != nil {
		result["usage"] = *response.Usage
	}
	return result, nil
}
