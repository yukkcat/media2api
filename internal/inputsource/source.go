// Package inputsource defines the source contract shared by request intake and
// remote input materialization. It contains no transport or persistence logic.
package inputsource

import (
	"bytes"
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

// SupportedMultimodalMediaTypes lists non-image input MIME types accepted by
// multimodal protocols such as Google Gemini generateContent.
func SupportedMultimodalMediaTypes() []string {
	return []string{
		"application/pdf",
		"video/mp4",
		"video/mpeg",
		"video/mpg",
		"video/mov",
		"video/quicktime",
		"video/avi",
		"video/x-msvideo",
		"video/x-flv",
		"video/webm",
		"video/wmv",
		"video/x-ms-wmv",
		"video/3gpp",
	}
}

// CanonicalMultimodalInputMediaType normalizes raster image, PDF document, and
// video MIME types accepted by Gemini multimodal generation/editing endpoints.
func CanonicalMultimodalInputMediaType(value string) (string, error) {
	if imageType, err := CanonicalImageMediaType(value); err == nil {
		return imageType, nil
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("parse media type: %w", err)
	}
	switch lower := strings.ToLower(mediaType); lower {
	case "application/pdf",
		"video/mp4",
		"video/mpeg",
		"video/mpg",
		"video/mov",
		"video/quicktime",
		"video/avi",
		"video/x-msvideo",
		"video/x-flv",
		"video/webm",
		"video/wmv",
		"video/x-ms-wmv",
		"video/3gpp":
		return lower, nil
	case "video/flv":
		return "video/x-flv", nil
	case "video/3gp":
		return "video/3gpp", nil
	default:
		return "", fmt.Errorf("multimodal media type %q is not supported", mediaType)
	}
}

// DetectMultimodalInputMediaType verifies that non-image PDF or video bytes
// carry a valid container magic header matching their declared category.
func DetectMultimodalInputMediaType(prefix []byte, declared string) (string, error) {
	canonical, err := CanonicalMultimodalInputMediaType(declared)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(canonical, "image/") {
		return canonical, nil
	}
	if len(prefix) < 4 {
		return "", fmt.Errorf("multimodal input is truncated or missing container header")
	}
	if canonical == "application/pdf" {
		trimmed := bytes.TrimLeft(prefix, "\xef\xbb\xbf \t\r\n")
		if !bytes.HasPrefix(trimmed, []byte("%PDF-")) {
			return "", fmt.Errorf("declared media type %q does not match detected bytes (missing %%PDF- header)", canonical)
		}
		return canonical, nil
	}
	if !looksLikeSupportedVideoHeader(prefix) {
		return "", fmt.Errorf("declared media type %q does not match detected video container header", canonical)
	}
	return canonical, nil
}

func looksLikeSupportedVideoHeader(prefix []byte) bool {
	// ISO BMFF: MP4, MOV, QuickTime, 3GPP (bytes 4..8 == "ftyp" or "moov" or "wide" or "mdat")
	if len(prefix) >= 8 {
		switch string(prefix[4:8]) {
		case "ftyp", "moov", "mdat", "wide", "free", "skip":
			return true
		}
	}
	// EBML / Matroska / WebM
	if len(prefix) >= 4 && bytes.Equal(prefix[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return true
	}
	// RIFF AVI
	if len(prefix) >= 12 && string(prefix[:4]) == "RIFF" && string(prefix[8:12]) == "AVI " {
		return true
	}
	// FLV
	if len(prefix) >= 3 && string(prefix[:3]) == "FLV" {
		return true
	}
	// ASF / WMV
	if len(prefix) >= 16 && bytes.Equal(prefix[:16], []byte{0x30, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11, 0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C}) {
		return true
	}
	// MPEG-PS / MPEG-1/2 / MPEG-TS
	if len(prefix) >= 4 && (bytes.Equal(prefix[:4], []byte{0x00, 0x00, 0x01, 0xBA}) || bytes.Equal(prefix[:4], []byte{0x00, 0x00, 0x01, 0xB3}) || prefix[0] == 0x47) {
		return true
	}
	return false
}
