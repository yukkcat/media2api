package media

import (
	"encoding/json"
	"fmt"
)

// FinalImageCount separates customer image deliveries from media retained for
// native response fidelity. Gemini thought images remain Artifacts but do not
// constitute final images. Validation always uses the full Artifact count.
func (payload *ProtocolPayload) FinalImageCount(artifactCount int) (int, error) {
	if artifactCount < 0 {
		return 0, fmt.Errorf("native Artifact count is negative")
	}
	if err := payload.Validate(artifactCount); err != nil {
		return 0, err
	}
	if payload == nil || payload.Protocol != "GEMINI" {
		return artifactCount, nil
	}
	var document any
	if err := json.Unmarshal(payload.Body, &document); err != nil {
		return 0, err
	}
	parts := map[string]map[string]any{}
	collect := func(frame any, prefix string) {
		envelope, _ := frame.(map[string]any)
		candidates, _ := envelope["candidates"].([]any)
		for candidateIndex, candidate := range candidates {
			object, _ := candidate.(map[string]any)
			content, _ := object["content"].(map[string]any)
			values, _ := content["parts"].([]any)
			for partIndex, value := range values {
				part, _ := value.(map[string]any)
				for _, key := range []string{"inlineData", "inline_data"} {
					if _, exists := part[key]; exists {
						pointer := fmt.Sprintf("%s/candidates/%d/content/parts/%d/%s/data", prefix, candidateIndex, partIndex, key)
						parts[pointer] = part
					}
				}
			}
		}
	}
	if frames, ok := document.([]any); ok {
		for index, frame := range frames {
			collect(frame, fmt.Sprintf("/%d", index))
		}
	} else {
		collect(document, "")
	}
	// Legacy metadata-only envelopes did not bind image fields. Preserve their
	// canonical output count, but never guess when an inline image is present.
	if len(payload.Images) == 0 && len(parts) == 0 {
		if containsNativeInlineData(document) {
			return 0, fmt.Errorf("native final image count has unrecognized inline media")
		}
		return artifactCount, nil
	}
	if len(parts) != len(payload.Images) {
		return 0, fmt.Errorf("native final image count has incomplete image bindings")
	}
	finalByArtifact := make(map[int]bool, artifactCount)
	for _, binding := range payload.Images {
		part, known := parts[binding.Pointer]
		if !known {
			return 0, fmt.Errorf("native final image count has an unrecognized image binding")
		}
		thought := false
		if value, exists := part["thought"]; exists {
			var valid bool
			thought, valid = value.(bool)
			if !valid {
				return 0, fmt.Errorf("native image thought flag must be boolean")
			}
		}
		finalByArtifact[binding.Index] = finalByArtifact[binding.Index] || !thought
	}
	if len(finalByArtifact) != artifactCount {
		return 0, fmt.Errorf("native final image count has unbound Artifacts")
	}
	count := 0
	for _, final := range finalByArtifact {
		if final {
			count++
		}
	}
	return count, nil
}

func containsNativeInlineData(value any) bool {
	switch node := value.(type) {
	case []any:
		for _, child := range node {
			if containsNativeInlineData(child) {
				return true
			}
		}
	case map[string]any:
		for key, child := range node {
			if key == "inlineData" || key == "inline_data" || containsNativeInlineData(child) {
				return true
			}
		}
	}
	return false
}
