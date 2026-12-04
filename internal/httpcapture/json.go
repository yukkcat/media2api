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
	MaxRequestBytes   = 192 << 20
	MaxResponseBytes  = 64 << 20
	MaxTotalBodyBytes = 256 << 20
)

var (
	capturedBytes     = atomic.Int64{}
	sensitiveKey      = regexp.MustCompile("(?i)(^|[_-])(authorization|api[_-]?key|auth[_-]?token|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|secret|credential|signature|password)([_-]|$)|^(token|key)$")
	sensitiveQueryKey = regexp.MustCompile("(?i)(^|[_.-])(authorization|api[_-]?key|apikey|auth[_-]?token|access[_-]?token|refresh[_-]?token|id[_-]?token|security[_-]?token|client[_-]?secret|secret|credential|credentials|signature|sig|password|token|key|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature|x-goog-credential|ossaccesskeyid|q-signature|q-ak|sp|sv|se|st|sr)([_.-]|$)")
	mediaKey          = regexp.MustCompile("(?i)(b64_json|base64|inline.?data|binary.?data|image.?bytes|image.?data|bytes.?base64)")
	urlInText         = regexp.MustCompile("(?i)https?://[^\\s\\\"'<>]+")
	bearerInText      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]+=*`)
	skTokenInText     = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]+`)
	secretInText      = regexp.MustCompile("(?i)\\b(?:api[_-]?key|auth[_-]?token|access[_-]?token|refresh[_-]?token|authorization|secret|password)[\\\"']?\\s*[=:]\\s*(?:\\\"[^\\\"]*\\\"|'[^']*'|[^\\[\\s,;&}][^\\s,;&}]*)")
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
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(redact(value)); err != nil {
		return "", "too_large"
	}
	encoded := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	if len(encoded) > MaxJSONBytes {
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
	value = SanitizeURLsInText(value)
	value = bearerInText.ReplaceAllString(value, "Bearer [redacted]")
	value = secretInText.ReplaceAllString(value, "[redacted]")
	value = skTokenInText.ReplaceAllString(value, "[redacted]")
	return boundedText(value, 4096)
}

// SanitizeURLsInText preserves HTTP(S) origins and paths in text while
// stripping userinfo, fragments, embedded sk-* secrets, and sensitive query values.
func SanitizeURLsInText(value string) string {
	out := urlInText.ReplaceAllStringFunc(value, func(match string) string {
		trimmed := strings.TrimRight(match, "),;.]}")
		suffix := match[len(trimmed):]
		return SanitizeURL(trimmed) + suffix
	})
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(out)), "http://") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(out)), "https://") {
		if !strings.ContainsAny(out, " \t\r\n") {
			out = SanitizeURL(out)
		}
	}
	return out
}

// SanitizeURL keeps scheme, host, and path readable for operator diagnostics
// while redacting credentials, fragments, embedded tokens, and secret query parameters.
func SanitizeURL(value string) string {
	lower := strings.ToLower(value)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return value
	}
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return "[redacted]"
	}
	parsed.User = nil
	parsed.Fragment = ""
	parsed.RawFragment = ""
	unescapedPath, pathErr := url.PathUnescape(parsed.EscapedPath())
	if pathErr != nil {
		parsed.Path = "/[redacted]"
		parsed.RawPath = ""
	} else if skTokenInText.MatchString(unescapedPath) || skTokenInText.MatchString(parsed.Path) {
		parsed.Path = skTokenInText.ReplaceAllString(unescapedPath, "[redacted]")
		parsed.RawPath = ""
	}
	if parsed.RawQuery != "" {
		parts := strings.Split(parsed.RawQuery, "&")
		clean := make([]string, 0, len(parts))
		for _, part := range parts {
			if part == "" {
				continue
			}
			rawKey, rawVal, hasEq := strings.Cut(part, "=")
			if !hasEq {
				clean = append(clean, "[redacted]")
				continue
			}
			decodedKey, keyErr := url.QueryUnescape(rawKey)
			decodedVal, valErr := url.QueryUnescape(rawVal)
			if keyErr != nil {
				clean = append(clean, "param=[redacted]")
				continue
			}
			escapedKey := url.QueryEscape(decodedKey)
			if valErr != nil || sensitiveQueryKey.MatchString(decodedKey) || SensitiveJSONKey(decodedKey) ||
				skTokenInText.MatchString(decodedVal) || bearerInText.MatchString(decodedVal) {
				clean = append(clean, escapedKey+"=[redacted]")
				continue
			}
			clean = append(clean, escapedKey+"="+url.QueryEscape(decodedVal))
		}
		parsed.RawQuery = strings.Join(clean, "&")
	}
	parsed.ForceQuery = false
	sanitized := parsed.String()
	sanitized = strings.ReplaceAll(sanitized, "%5Bredacted%5D", "[redacted]")
	sanitized = strings.ReplaceAll(sanitized, "%5bredacted%5d", "[redacted]")
	return sanitized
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
