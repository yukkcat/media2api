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
	return map[string]any{"created": response.Created, "model": current.Snapshot.CanonicalRequest.PublicModelID, "data": response.Data}, nil
}
