package jsonimage

import (
	"encoding/json"
	"fmt"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// ResultMetadata carries non-media response fields through durable IR storage.
// Data entries follow verified output order. URLs and bytes are always rebuilt
// from host-owned Artifacts when rendering a client response.
type ResultMetadata struct {
	Fields map[string]json.RawMessage   `json:"fields"`
	Data   []map[string]json.RawMessage `json:"data"`
}

func (v Vendor) decodeResultMetadata(raw []byte) ([]media.ImageExtension, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(fields["data"], &items); err != nil {
		return nil, err
	}
	delete(fields, "data")
	for _, item := range items {
		delete(item, "url")
		delete(item, "b64_json")
	}
	value, err := json.Marshal(ResultMetadata{Fields: fields, Data: items})
	if err != nil {
		return nil, err
	}
	value, err = provider.SanitizeResponseMetadata(value)
	if err != nil {
		return nil, err
	}
	result := []media.ImageExtension{{Namespace: v.ResultNamespace(), Version: Version, Value: value}}
	return result, media.ValidateImageExtensions(result)
}

func (v Vendor) ResultMetadata(extensions []media.ImageExtension, count int) (ResultMetadata, error) {
	for _, ext := range extensions {
		if ext.Namespace != v.ResultNamespace() || ext.Version != Version {
			continue
		}
		var result ResultMetadata
		if err := json.Unmarshal(ext.Value, &result); err != nil {
			return result, err
		}
		if len(result.Data) != count {
			return result, fmt.Errorf("image metadata does not match verified outputs")
		}
		delete(result.Fields, "data")
		for _, item := range result.Data {
			delete(item, "url")
			delete(item, "b64_json")
		}
		return result, nil
	}
	return ResultMetadata{Fields: map[string]json.RawMessage{}, Data: make([]map[string]json.RawMessage, count)}, nil
}

func optionString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if raw, ok := value.(json.RawMessage); ok {
		var text string
		_ = json.Unmarshal(raw, &text)
		return text
	}
	return ""
}
