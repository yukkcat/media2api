package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ProtocolPayload retains protocol fields while materialized image bytes live
// in Artifacts. Native input URL/file references may remain in the request;
// provider output URLs are replaced by verified Artifact bindings. Images bind
// JSON pointers to the corresponding input or output Artifact position.
type ProtocolPayload struct {
	Protocol   string                 `json:"protocol"`
	APIVersion string                 `json:"api_version,omitempty"`
	Body       json.RawMessage        `json:"body"`
	Stream     bool                   `json:"stream,omitempty"`
	Images     []ProtocolImageBinding `json:"images,omitempty"`
}

type ProtocolImageBinding struct {
	Pointer string `json:"pointer"`
	Index   int    `json:"index"`
}

func (payload *ProtocolPayload) Clone() *ProtocolPayload {
	if payload == nil {
		return nil
	}
	clone := *payload
	clone.Body = append(json.RawMessage(nil), payload.Body...)
	clone.Images = append([]ProtocolImageBinding(nil), payload.Images...)
	return &clone
}

// Validate checks an already admitted envelope. Ingress and provider HTTP
// readers own byte budgets; retained metadata must not impose a second limit.
func (payload *ProtocolPayload) Validate(imageCount int) error {
	if payload == nil {
		return nil
	}
	if payload.Protocol != "OPENAI" && payload.Protocol != "GEMINI" && payload.Protocol != "MEDIA2API" {
		return fmt.Errorf("unsupported native protocol %q", payload.Protocol)
	}
	if payload.APIVersion != "" && (payload.Protocol != "GEMINI" || payload.APIVersion != "v1" && payload.APIVersion != "v1beta") {
		return fmt.Errorf("unsupported native API version %q", payload.APIVersion)
	}
	if imageCount < 0 {
		return fmt.Errorf("native protocol image count is negative")
	}
	if len(payload.Body) == 0 {
		return fmt.Errorf("native protocol metadata is empty")
	}
	decoder := json.NewDecoder(bytes.NewReader(payload.Body))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return fmt.Errorf("invalid native protocol JSON: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("invalid data after native protocol JSON")
	}
	switch root := document.(type) {
	case map[string]any:
		if len(root) == 0 {
			return fmt.Errorf("native protocol metadata object is empty")
		}
	case []any:
		if !payload.Stream || len(root) == 0 {
			return fmt.Errorf("native protocol array requires a nonempty stream")
		}
		for _, chunk := range root {
			if object, ok := chunk.(map[string]any); !ok || len(object) == 0 {
				return fmt.Errorf("native stream chunk must be a nonempty object")
			}
		}
	default:
		return fmt.Errorf("native protocol metadata must be an object or stream array")
	}
	seen := make(map[string]struct{}, len(payload.Images))
	for _, binding := range payload.Images {
		if binding.Index < 0 || binding.Index >= imageCount {
			return fmt.Errorf("native image index is outside Artifact bounds")
		}
		if _, exists := seen[binding.Pointer]; exists {
			return fmt.Errorf("native image pointer is duplicated")
		}
		seen[binding.Pointer] = struct{}{}
		if !protocolPointerExists(document, binding.Pointer) {
			return fmt.Errorf("native image pointer does not resolve")
		}
	}
	return nil
}

// Gemini can return text, safety metadata, or a provider-selected image count.
// Request-side admission and its frozen financial ceiling remain unchanged.
func (payload *ProtocolPayload) VariableImageOutputs() bool {
	return payload != nil && payload.Protocol == "GEMINI"
}

func protocolPointerExists(document any, pointer string) bool {
	if !strings.HasPrefix(pointer, "/") {
		return false
	}
	current := document
	for _, escaped := range strings.Split(pointer[1:], "/") {
		for i := 0; i < len(escaped); i++ {
			if escaped[i] == '~' {
				if i+1 == len(escaped) || escaped[i+1] != '0' && escaped[i+1] != '1' {
					return false
				}
				i++
			}
		}
		segment := strings.ReplaceAll(strings.ReplaceAll(escaped, "~1", "/"), "~0", "~")
		switch node := current.(type) {
		case map[string]any:
			var exists bool
			current, exists = node[segment]
			if !exists {
				return false
			}
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) || strconv.Itoa(index) != segment {
				return false
			}
			current = node[index]
		default:
			return false
		}
	}
	return true
}
