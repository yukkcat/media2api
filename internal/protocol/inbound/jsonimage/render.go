package jsonimagein

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

// Render serializes only the normalized result and verified host artifacts.
// Provider media locations cannot override the selected client delivery mode.
func Render(v codec.Vendor, current jobcontrol.Job, artifacts []jobcontrol.Artifact, projection jobcontrol.Projection) (map[string]json.RawMessage, error) {
	if current.Result == nil || current.Result.ImageContract == nil {
		return nil, fmt.Errorf("missing intermediate image result")
	}
	c := current.Result.ImageContract
	byID := map[string]jobcontrol.Artifact{}
	for _, a := range artifacts {
		byID[a.ID] = a
	}
	assetIDs := map[string]string{}
	for _, a := range c.Assets {
		assetIDs[a.ID] = a.Source.ArtifactID
		if a.IsPublicImageReference() {
			assetIDs[a.ID] = a.Source.Reference
		}
	}
	var data []map[string]json.RawMessage
	for _, g := range c.Groups {
		var prompt *string
		for _, part := range g.Parts {
			if part.Type == "text" && part.Role == "revised_prompt" {
				prompt = part.Text
			}
		}
		for _, part := range g.Parts {
			if part.Type != "image" || part.Role != "final" {
				continue
			}
			a, ok := byID[assetIDs[part.AssetID]]
			if !ok {
				return nil, fmt.Errorf("verified artifact unavailable")
			}
			item := map[string]json.RawMessage{}
			if v.DashScope() || v == codec.Imagen || v == codec.Ideogram {
				item["mime_type"], _ = json.Marshal(a.MediaType)
			}
			if projection == jobcontrol.ProjectionBase64 {
				if len(a.Bytes) == 0 {
					return nil, fmt.Errorf("missing image bytes")
				}
				item["b64_json"], _ = json.Marshal(base64.StdEncoding.EncodeToString(a.Bytes))
			} else {
				if a.URL == "" {
					return nil, fmt.Errorf("missing artifact URL")
				}
				item["url"], _ = json.Marshal(a.URL)
			}
			if prompt != nil {
				item["revised_prompt"], _ = json.Marshal(*prompt)
			}
			data = append(data, item)
		}
	}
	metadata, err := v.ResultMetadata(c.Extensions, len(data))
	if err != nil {
		return nil, err
	}
	for i, fields := range metadata.Data {
		for key, value := range fields {
			if key == "mime_type" && (v.DashScope() || v == codec.Imagen || v == codec.Ideogram) {
				continue
			}
			data[i][key] = value
		}
	}
	response := metadata.Fields
	if response == nil {
		response = map[string]json.RawMessage{}
	}
	if _, ok := response["created"]; !ok {
		response["created"], _ = json.Marshal(current.Snapshot.CreatedAt.Unix())
		if v == codec.Ideogram {
			response["created"], _ = json.Marshal(current.Snapshot.CreatedAt.UTC().Format(time.RFC3339))
		}
	}
	// The public model belongs to the caller; never leak a routed model alias.
	if _, hasModel := response["model"]; v == codec.Seedream || hasModel {
		response["model"], _ = json.Marshal(current.Snapshot.CanonicalRequest.PublicModelID)
	}
	response["data"], _ = json.Marshal(data)
	return v.NativeResponse(response, data), nil
}
