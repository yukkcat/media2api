package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

var responseMetadataKeyNormalizer = strings.NewReplacer("_", "", "-", "")

var responseURLPattern = regexp.MustCompile(`(?i)https?://[^\s"<>]+`)
var responseImageDataPattern = regexp.MustCompile(`(?i)data:image/[^,\s"'<>]*;base64,[a-z0-9+/_=\r\n-]+`)

// RedactResponseURLs removes URL values while preserving image bytes. This is
// used for the preview stream when saving every image is explicitly enabled.
func RedactResponseURLs(raw []byte) ([]byte, error) {
	return redactResponseJSON(raw, false)
}

// SanitizeResponseMetadata removes image sources before metadata enters a
// completion document or progress stream. Empty media fields keep native JSON
// image bindings resolvable; MIME types, numbers and unrelated extensions remain.
func SanitizeResponseMetadata(raw []byte) ([]byte, error) {
	return redactResponseJSON(raw, true)
}

// RedactResponseText sanitizes standalone metadata such as a revised prompt.
// Opaque signatures are retained unless they contain an identifiable image.
func RedactResponseText(value string) string {
	value = responseImageDataPattern.ReplaceAllString(value, "[image data omitted]")
	if encodedResponseImage(strings.TrimSpace(value)) {
		return "[image data omitted]"
	}
	return responseURLPattern.ReplaceAllString(value, "[redacted]")
}

func redactResponseJSON(raw []byte, omitMedia bool) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("invalid trailing response metadata")
	}
	var redact func(any, bool) any
	redact = func(value any, mediaContainer bool) any {
		switch value := value.(type) {
		case string:
			if omitMedia {
				return RedactResponseText(value)
			}
			return responseURLPattern.ReplaceAllString(value, "[redacted]")
		case []any:
			for i := range value {
				value[i] = redact(value[i], mediaContainer)
			}
		case map[string]any:
			mediaContainer = mediaContainer || responseImageObject(value)
			for key, child := range value {
				if !omitMedia {
					value[key] = redact(child, false)
					continue
				}
				if RedactResponseText(key) != key {
					delete(value, key)
					continue
				}
				normalized := strings.ToLower(responseMetadataKeyNormalizer.Replace(key))
				switch normalized {
				case "inlinedata", "binarydata":
					if _, ok := child.(map[string]any); ok {
						value[key] = redact(child, true)
					} else {
						value[key] = ""
					}
				case "b64json", "base64", "imagebase64", "imagebytes", "imagedata", "bytesbase64":
					switch child.(type) {
					case string, []any:
						value[key] = ""
					case map[string]any:
						value[key] = redact(child, true)
					default:
						value[key] = child
					}
				default:
					if mediaContainer && (normalized == "data" || normalized == "bytes") {
						value[key] = ""
					} else {
						value[key] = redact(child, false)
					}
				}
			}
		}
		return value
	}
	return json.Marshal(redact(value, false))
}

func responseImageObject(value map[string]any) bool {
	for key, raw := range value {
		switch strings.ToLower(key) {
		case "mimetype", "mime_type", "media_type", "content_type":
			mime, _ := raw.(string)
			if strings.HasPrefix(strings.ToLower(mime), "image/") {
				return true
			}
		}
	}
	return false
}

// Inspect only a small decoded prefix. Arbitrary long Base64 signatures and
// text remain unchanged; recognizable raster image payloads are omitted.
func encodedResponseImage(value string) bool {
	if len(value) < 16 {
		return false
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		prefix, _ := io.ReadAll(io.LimitReader(base64.NewDecoder(encoding, strings.NewReader(value)), 512))
		if strings.HasPrefix(http.DetectContentType(prefix), "image/") {
			return true
		}
	}
	return false
}
