package provider

import (
	"bytes"
	"encoding/json"
	"strings"
)

// ApplyRequestBody runs after protocol projection and image binding, before
// encoding/signing Submit. It is never used for upload, poll or cancellation.
func ApplyRequestBody(snapshot ExecutionSnapshot, protocol string, body map[string]any) (map[string]any, error) {
	extras := snapshot.Request.ExtraParameters
	if snapshot.ProcessingPolicy.Request.Passthrough && extras != nil && extras.Protocol == protocol {
		if err := extras.Validate(); err != nil {
			return nil, err
		}
		for name, raw := range extras.Fields {
			if _, exists := body[name]; exists || coreRequestField(name) {
				continue
			}
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return nil, err
			}
			body[name] = value
		}
	}
	return snapshot.ProcessingPolicy.Request.ApplyBody(body)
}

func coreRequestField(name string) bool {
	if name == "input_image" || strings.HasPrefix(name, "input_image_") {
		return true
	}
	switch name {
	case "model", "modelId", "Model", "req_key", "prompt", "Prompt", "text_prompt", "json_prompt", "n", "Num", "numVariations", "sampleCount", "candidateCount", "num_images", "num_outputs", "batch_size", "force_single", "sequential_image_generation", "sequential_image_generation_options", "image", "images", "image[]", "images[]", "mask", "image_url", "image_urls", "image_url[]", "binary_data_base64", "subject_image", "init_image", "background_reference", "light_reference", "style_image", "style_reference_urls", "input", "contents", "generationConfig", "generation_config", "instances", "parameters", "inlineData", "fileData", "ContentImage", "referenceBlobs", "subject_reference", "reference_images", "reference_images[]", "input_images", "input_images[]", "stream", "partial_images", "async", "callback", "callback_url", "callback_secret", "webhook", "webhook_url", "webhook_secret", "return_url":
		return true
	default:
		return false
	}
}
