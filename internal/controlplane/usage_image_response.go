package controlplane

import (
	"encoding/json"
	"strings"

	"github.com/yukkcat/media2api/internal/httpcapture"
)

func failedImageResponseBody(body, state string) (string, string) {
	if state != "complete" {
		return "", state
	}
	if len(body) > httpcapture.MaxJSONBytes {
		return "", "too_large"
	}
	if !json.Valid([]byte(body)) {
		return "", "invalid_json"
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return "", "invalid_json"
	}
	redacted := redactFailedImageBody(value)
	result, err := json.MarshalIndent(redacted, "", "  ")
	if err != nil || len(result) > httpcapture.MaxJSONBytes {
		result, err = json.Marshal(redacted)
	}
	if err != nil || len(result) > httpcapture.MaxJSONBytes {
		return "", "too_large"
	}
	return string(result), state
}

func redactFailedImageBody(value any) any {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			if safeUsageText(key, httpcapture.MaxJSONBytes) != key {
				delete(item, key)
			} else if httpcapture.SensitiveJSONKey(key) {
				item[key] = "[redacted]"
			} else {
				item[key] = redactFailedImageBody(child)
			}
		}
	case []any:
		for i, child := range item {
			item[i] = redactFailedImageBody(child)
		}
	case string:
		safe := safeUsageText(item, httpcapture.MaxJSONBytes)
		return usageEncodedBytes.ReplaceAllString(safe, "[redacted]")
	}
	return value
}
