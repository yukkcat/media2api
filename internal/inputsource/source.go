// Package inputsource defines the source contract shared by request intake and
// remote input materialization. It contains no transport or persistence logic.
package inputsource

import (
	"fmt"
	"mime"
	"net/url"
	"strconv"
	"strings"
)

const MaxURLBytes = 8192

// URLImage is an HTTPS image source before it becomes a durable Artifact.
// The URL is preserved byte-for-byte so signed query strings remain valid.
type URLImage struct {
	URL       string
	MediaType string
}

func NormalizeURLImage(rawURL, declaredMediaType string) (URLImage, error) {
	if err := ValidateHTTPSURL(rawURL); err != nil {
		return URLImage{}, err
	}
	mediaType := ""
	if strings.TrimSpace(declaredMediaType) != "" {
		var err error
		mediaType, err = CanonicalImageMediaType(declaredMediaType)
		if err != nil {
			return URLImage{}, err
		}
	}
	return URLImage{URL: rawURL, MediaType: mediaType}, nil
}

func ValidateHTTPSURL(value string) error {
	_, err := ParseHTTPSURL(value, MaxURLBytes)
	return err
}

// ParseHTTPSURL validates source syntax without applying network destination
// policy. Callers that fetch a URL must also restrict its resolved addresses.
func ParseHTTPSURL(value string, maxBytes int) (*url.URL, error) {
	if value == "" || maxBytes < 1 || len(value) > maxBytes || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\t#") {
		return nil, fmt.Errorf("image source URL is invalid")
	}
	parsed, err := url.ParseRequestURI(value)
	if err != nil || parsed == nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return nil, fmt.Errorf("image source URL must be an HTTPS URL without credentials or fragments")
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return nil, fmt.Errorf("image source URL port is invalid")
		}
	} else if strings.HasSuffix(parsed.Host, ":") {
		return nil, fmt.Errorf("image source URL port is invalid")
	}
	return parsed, nil
}

func SupportedImageMediaTypes() []string {
	return []string{"image/png", "image/jpeg", "image/gif", "image/webp"}
}

// CanonicalImageMediaType is the supported image format set for intake,
// downloading and byte validation. MIME parameters and aliases are normalized
// before they enter the durable request contract.
func CanonicalImageMediaType(value string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("parse image media type: %w", err)
	}
	switch strings.ToLower(mediaType) {
	case "image/png", "image/gif", "image/webp":
		return strings.ToLower(mediaType), nil
	case "image/jpeg", "image/jpg":
		return "image/jpeg", nil
	default:
		return "", fmt.Errorf("image media type %q is not supported", mediaType)
	}
}
