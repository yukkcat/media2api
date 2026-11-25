package platformimage

import (
	"encoding/json"
	"fmt"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
)

// DecodeImagePreview uses the production mapper with built-in sample bytes.
// It cannot fetch URLs, ingest caller content or resolve real artifacts.
func DecodeImagePreview(raw []byte, model string) (media.Request, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return media.Request{}, fmt.Errorf("request body must be a JSON object")
	}
	if value, exists := values["model"]; !exists || string(value) == `""` {
		values["model"], _ = json.Marshal(model)
	}
	fields, err := decodeValues(values, nil)
	if err != nil {
		return media.Request{}, err
	}
	refs := make([]media.ArtifactReference, 0, len(fields.References))
	for _, ref := range fields.References {
		if ref.Source != "" {
			return media.Request{}, fmt.Errorf("preview accepts only built-in sample bytes, not remote URLs")
		}
		matched, err := previewassets.Match(ref.Inline, ref.MediaType)
		if err != nil {
			return media.Request{}, err
		}
		matched.SourceFormat = "BASE64"
		refs = append(refs, matched)
	}
	request, err := buildCanonical(fields, refs)
	if err != nil {
		return media.Request{}, err
	}
	return request, request.ValidatePayload()
}
