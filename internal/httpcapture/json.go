package httpcapture

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
)

const (
	MaxBodyBytes      = 1 << 20
	MaxJSONBytes      = 16 << 10
	MaxRequestBytes   = 16 << 20
	MaxResponseBytes  = 16 << 20
	MaxTotalBodyBytes = 32 << 20
)

var (
	capturedBytes = atomic.Int64{}
	sensitiveKey  = regexp.MustCompile("(?i)(^|[_-])(authorization|api[_-]?key|auth[_-]?token|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|secret|credential|signature|password)([_-]|$)|^(token|key)$")
	mediaKey      = regexp.MustCompile("(?i)(b64_json|base64|inline.?data|binary.?data|image.?bytes|image.?data|bytes.?base64)")
	urlInText     = regexp.MustCompile("(?i)https?://[^\\s\\\"'<>]+")
	bearerInText  = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]+=*`)
	secretInText  = regexp.MustCompile("(?i)\\b(?:api[_-]?key|auth[_-]?token|access[_-]?token|refresh[_-]?token|authorization|secret|password)[\\\"']?\\s*[=:]\\s*(?:\\\"[^\\\"]*\\\"|'[^']*'|[^\\s,;}]+)")
)

func Reserve(amount int64) bool {
	for {
		current := capturedBytes.Load()
		if amount <= 0 || current+amount > MaxTotalBodyBytes {
			return false
		}
		if capturedBytes.CompareAndSwap(current, current+amount) {
			return true
		}
	}
}

func Release(amount int64) {
	if amount > 0 {
		capturedBytes.Add(-amount)
	}
}

func IsJSONContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}

func SafeHeaders(headers http.Header, names ...string) map[string]string {
	result := make(map[string]string)
	for _, name := range names {
		if value := headers.Get(name); value != "" {
			result[http.CanonicalHeaderKey(name)] = boundedText(value, 512)
		}
	}
	return result
}

func SafeHeaderValue(value string) string {
	return boundedText(redactString(value), 512)
}

func JSONBody(raw []byte, tooLarge bool, contentType string) (string, string) {
	return JSONBodyWithLimit(raw, tooLarge, contentType, MaxBodyBytes)
}

// Provider responses already reside in a bounded transport buffer. Reserve
// extra parsing space before removing large inline images from the log copy.
func ResponseJSONBody(raw []byte, tooLarge bool, contentType string) (string, string) {
	if len(raw) <= MaxBodyBytes {
		return JSONBody(raw, tooLarge, contentType)
	}
	if tooLarge || len(raw) > MaxResponseBytes || !Reserve(int64(len(raw))) {
		return JSONBody(raw, true, contentType)
	}
	defer Release(int64(len(raw)))
	return JSONBodyWithLimit(raw, false, contentType, MaxResponseBytes)
}

func JSONBodyWithLimit(raw []byte, tooLarge bool, contentType string, maxBodyBytes int64) (string, string) {
	if !IsJSONContentType(contentType) {
		return "", "non_json"
	}
	if maxBodyBytes < 0 || tooLarge || int64(len(raw)) > maxBodyBytes {
		return "", "too_large"
	}
	if len(raw) == 0 {
		return "", "empty"
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return "", "invalid_json"
	}
	var trailing any
	if !errors.Is(decoder.Decode(&trailing), io.EOF) {
		return "", "invalid_json"
	}
	encoded, err := json.MarshalIndent(redact(value), "", "  ")
	if err != nil || len(encoded) > MaxJSONBytes {
		return "", "too_large"
	}
	return string(encoded), "complete"
}

// SensitiveJSONKey identifies fields whose entire value is omitted from HTTP logs.
func SensitiveJSONKey(key string) bool {
	return sensitiveKey.MatchString(key)
}

func redact(value any) any {
	switch item := value.(type) {
	case []any:
		for index := range item {
			item[index] = redact(item[index])
		}
	case map[string]any:
		for key, child := range item {
			if SensitiveJSONKey(key) {
				item[key] = "[redacted]"
			} else if strings.EqualFold(key, "inlineData") || strings.EqualFold(key, "inline_data") {
				if inline, ok := child.(map[string]any); ok {
					if _, exists := inline["data"]; exists {
						inline["data"] = "[image data omitted]"
					}
					item[key] = redact(inline)
				} else {
					item[key] = "[image data omitted]"
				}
			} else if mediaKey.MatchString(key) {
				item[key] = "[image data omitted]"
			} else if key == "data" && isMediaObject(item) {
				item[key] = "[image data omitted]"
			} else {
				item[key] = redact(child)
			}
		}
	case string:
		return redactString(item)
	}
	return value
}

func isMediaObject(value map[string]any) bool {
	for key := range value {
		switch strings.ToLower(key) {
		case "mimetype", "mime_type", "media_type", "content_type":
			return true
		}
	}
	return false
}

func redactString(value string) string {
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "data:") && strings.Contains(lower, ";base64,") {
		return "[encoded data omitted]"
	}
	if looksEncodedMedia(value) {
		return "[encoded data omitted]"
	}
	value = bearerInText.ReplaceAllString(value, "Bearer [redacted]")
	value = secretInText.ReplaceAllString(value, "[redacted]")
	value = urlInText.ReplaceAllStringFunc(value, redactURL)
	if redacted := redactURL(value); redacted != value {
		value = redacted
	}
	return boundedText(value, 4096)
}

func redactURL(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return value
	}
	return "[redacted]"
}

func looksEncodedMedia(value string) bool {
	if len(value) < 64 {
		return false
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if _, err := encoding.DecodeString(value); err == nil {
			return true
		}
	}
	return false
}

func boundedText(value string, limit int) string {
	if len(value) > limit {
		return value[:limit]
	}
	return value
}
