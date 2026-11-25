package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// NativeRequestCompatibleWith keeps the original envelope for matching
// providers. A Gemini request may use OpenAI only when every native field has
// an exact representation in the already-admitted canonical image request.
// Provider capability checks still decide whether that model supports it.
func (r Request) NativeRequestCompatibleWith(protocol string) bool {
	if r.ImageContract != nil {
		// CUSTOM is only a candidate here. Its exact plugin/template must opt
		// in and consume the IR in PlanSubmission and again before Submit.
		return protocol == "OPENAI" || protocol == "GEMINI" || protocol == "MEDIA2API" || protocol == "CUSTOM"
	}
	native := r.NativeRequest
	if native == nil || native.Protocol == protocol {
		return true
	}
	if native.Protocol != "GEMINI" || protocol != "OPENAI" || native.Stream {
		return false
	}
	if r.Kind != KindImage || r.Mask != nil || r.NegativePrompt != "" || len(r.ProviderOptions) != 0 || r.Output.Width != 0 || r.Output.Height != 0 || r.Output.Quality != "" || r.Output.DurationSeconds != 0 {
		return false
	}
	if native.Validate(len(r.Inputs)) != nil {
		return false
	}
	var body map[string]any
	decoder := json.NewDecoder(bytes.NewReader(native.Body))
	decoder.UseNumber()
	if decoder.Decode(&body) != nil || !onlyNativeKeys(body, "contents", "generationConfig") {
		return false
	}
	contents, ok := body["contents"].([]any)
	if !ok || len(contents) != 1 {
		return false
	}
	content, ok := contents[0].(map[string]any)
	if !ok || !onlyNativeKeys(content, "role", "parts") {
		return false
	}
	if role, exists := content["role"]; exists && role != "user" {
		return false
	}
	parts, ok := content["parts"].([]any)
	if !ok || len(parts) == 0 {
		return false
	}
	first, ok := parts[0].(map[string]any)
	if !ok || len(first) != 1 {
		return false
	}
	prompt, ok := first["text"].(string)
	if !ok || strings.TrimSpace(prompt) == "" || prompt != r.Prompt {
		return false
	}
	if len(parts)-1 != len(r.Inputs) || len(native.Images) != len(r.Inputs) {
		return false
	}
	bindings := make(map[string]int, len(native.Images))
	for _, binding := range native.Images {
		bindings[binding.Pointer] = binding.Index
	}
	for position, value := range parts[1:] {
		part, ok := value.(map[string]any)
		if !ok || len(part) != 1 {
			return false
		}
		inline, ok := part["inlineData"].(map[string]any)
		if !ok || !onlyNativeKeys(inline, "data", "mimeType") || inline["data"] != "" {
			return false
		}
		mimeType, ok := inline["mimeType"].(string)
		if !ok || !strings.HasPrefix(mimeType, "image/") {
			return false
		}
		index, bound := bindings[fmt.Sprintf("/contents/0/parts/%d/inlineData/data", position+1)]
		if !bound || index != position {
			return false
		}
	}
	operation := OperationGenerate
	if len(r.Inputs) != 0 {
		operation = OperationEdit
	}
	if r.Operation != operation {
		return false
	}
	count, ratio := 1, ""
	if value, exists := body["generationConfig"]; exists {
		config, ok := value.(map[string]any)
		if !ok || !onlyNativeKeys(config, "candidateCount", "responseModalities", "imageConfig") {
			return false
		}
		if value, exists := config["candidateCount"]; exists {
			number, ok := value.(json.Number)
			if !ok {
				return false
			}
			parsed, err := strconv.Atoi(number.String())
			if err != nil || parsed < 1 || parsed > 10 {
				return false
			}
			count = parsed
		}
		if value, exists := config["responseModalities"]; exists {
			modalities, ok := value.([]any)
			if !ok || len(modalities) == 0 || len(modalities) > 2 {
				return false
			}
			seen := map[string]bool{}
			for _, value := range modalities {
				modality, ok := value.(string)
				if !ok || (modality != "IMAGE" && modality != "TEXT") || seen[modality] {
					return false
				}
				seen[modality] = true
			}
			if !seen["IMAGE"] {
				return false
			}
		}
		if value, exists := config["imageConfig"]; exists {
			image, ok := value.(map[string]any)
			if !ok || !onlyNativeKeys(image, "aspectRatio") {
				return false
			}
			if value, exists := image["aspectRatio"]; exists {
				var ok bool
				ratio, ok = value.(string)
				if !ok || ratio == "" {
					return false
				}
			}
		}
	}
	return count == r.Output.Count && ratio == r.Output.AspectRatio
}

func onlyNativeKeys(object map[string]any, allowed ...string) bool {
	for key := range object {
		found := false
		for _, name := range allowed {
			found = found || key == name
		}
		if !found {
			return false
		}
	}
	return true
}
