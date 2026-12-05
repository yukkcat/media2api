package platformimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/artifact"
)

const (
	maxMultipartParts     = 64
	maxMultipartFieldSize = int64(128 << 10)
)

// decodeMultipart accepts the same file form used by OpenAI Images edits.
// Scalar fields are converted to the JSON request shape and then go through
// the exact same validation and extension handling as a JSON request.
func decodeMultipart(reader *multipart.Reader, maxArtifact, maxTotal int64) (requestFields, error) {
	if reader == nil {
		return requestFields{}, fmt.Errorf("multipart request is missing a boundary")
	}
	if maxArtifact < 1 {
		maxArtifact = 50 << 20
	}
	if maxTotal < maxArtifact {
		maxTotal = 128 << 20
	}

	values := make(map[string]any)
	refs := make([]reference, 0, 1)
	var preloadedMask *reference
	var total int64
	for partCount := 0; ; partCount++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return requestFields{}, fmt.Errorf("invalid multipart body: %w", err)
		}
		if partCount >= maxMultipartParts {
			return requestFields{}, fmt.Errorf("too many multipart parts")
		}
		name := part.FormName()
		if name == "" {
			return requestFields{}, fmt.Errorf("multipart field name is required")
		}
		if name == "mask" && part.FileName() != "" {
			if preloadedMask != nil || values["mask"] != nil {
				return requestFields{}, fmt.Errorf("duplicate multipart field %q", name)
			}
			limit := min(maxArtifact, int64(4<<20))
			if remaining := maxTotal - total; remaining < limit {
				limit = remaining
			}
			if limit < 1 {
				return requestFields{}, fmt.Errorf("reference images exceed byte limit")
			}
			data, err := readMultipartBytes(part, limit)
			if err != nil {
				return requestFields{}, err
			}
			if len(data) == 0 {
				return requestFields{}, fmt.Errorf("mask file must not be empty")
			}
			mediaType, err := multipartImageType(part.Header.Get("Content-Type"), data)
			if err != nil || mediaType != "image/png" {
				return requestFields{}, fmt.Errorf("mask must be a PNG image")
			}
			preloadedMask = &reference{Inline: data, MediaType: mediaType}
			total += int64(len(data))
			continue
		}
		if isMultipartReferenceFileField(name) && part.FileName() != "" {
			limit := maxArtifact
			if remaining := maxTotal - total; remaining < limit {
				limit = remaining
			}
			if limit < 1 {
				return requestFields{}, fmt.Errorf("reference images exceed byte limit")
			}
			data, err := readMultipartBytes(part, limit)
			if err != nil {
				return requestFields{}, err
			}
			if len(data) == 0 {
				return requestFields{}, fmt.Errorf("reference image files must not be empty")
			}
			mediaType, err := multipartImageType(part.Header.Get("Content-Type"), data)
			if err != nil {
				return requestFields{}, err
			}
			refs = append(refs, reference{Inline: data, MediaType: mediaType})
			total += int64(len(data))
			continue
		}
		if part.FileName() != "" {
			return requestFields{}, fmt.Errorf("unsupported multipart file field %q", name)
		}
		isReferenceAlias := isMultipartReferenceAliasField(name)
		if !isReferenceAlias {
			if _, exists := values[name]; exists || (name == "mask" && preloadedMask != nil) {
				return requestFields{}, fmt.Errorf("duplicate multipart field %q", name)
			}
		}
		fieldLimit := maxMultipartFieldSize
		if (isReferenceAlias || name == "mask") && maxArtifact > fieldLimit {
			fieldLimit = maxArtifact
		}
		data, err := readMultipartBytes(part, fieldLimit)
		if err != nil {
			return requestFields{}, err
		}
		if !utf8.Valid(data) {
			return requestFields{}, fmt.Errorf("multipart field %q must contain valid UTF-8", name)
		}
		value := string(data)
		switch {
		case name == "n" || name == "output_compression" || name == "partial_images":
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
			if parseErr != nil {
				return requestFields{}, fmt.Errorf("%s must be an integer", name)
			}
			values[name] = parsed
		case name == "stream":
			parsed, parseErr := strconv.ParseBool(strings.TrimSpace(value))
			if parseErr != nil {
				return requestFields{}, fmt.Errorf("stream must be a boolean")
			}
			values[name] = parsed
		case isReferenceAlias:
			var parsed any
			if err := json.Unmarshal(data, &parsed); err != nil {
				parsed = value
			}
			appendMultipartReferenceValue(values, name, parsed)
		case name == "mask":
			var parsed any
			if err := json.Unmarshal(data, &parsed); err != nil {
				parsed = value
			}
			values[name] = parsed
		default:
			values[name] = value
		}
	}

	encoded, err := json.Marshal(values)
	if err != nil {
		return requestFields{}, fmt.Errorf("encode multipart fields: %w", err)
	}
	return decodeValues(rawMessageMap(encoded), refs, preloadedMask)
}

func appendMultipartReferenceValue(values map[string]any, name string, item any) {
	existing, exists := values[name]
	if !exists {
		if slice, ok := item.([]any); ok {
			values[name] = slice
			return
		}
		values[name] = item
		return
	}
	var list []any
	if prevSlice, ok := existing.([]any); ok {
		list = append(list, prevSlice...)
	} else {
		list = append(list, existing)
	}
	if nextSlice, ok := item.([]any); ok {
		list = append(list, nextSlice...)
	} else {
		list = append(list, item)
	}
	values[name] = list
}

func isMultipartReferenceAliasField(name string) bool {
	switch name {
	case "image", "image[]", "images", "images[]", "reference_images", "reference_images[]", "input_image", "input_image[]", "input_images", "input_images[]", "image_url", "image_url[]":
		return true
	default:
		return false
	}
}

// isMultipartReferenceFileField mirrors the JSON reference aliases. OpenAI
// clients normally send image/image[], while platform clients may use the
// plural and input_image spellings used by other image SDKs. All of them are
// materialized through the same reference path before routing.
func isMultipartReferenceFileField(name string) bool {
	switch name {
	case "image", "image[]", "images", "images[]", "input_image", "input_image[]", "input_images", "input_images[]":
		return true
	default:
		return false
	}
}

func rawMessageMap(encoded []byte) map[string]json.RawMessage {
	values := make(map[string]json.RawMessage)
	_ = json.Unmarshal(encoded, &values)
	return values
}

func readMultipartBytes(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read multipart field: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("multipart field exceeds byte limit")
	}
	return data, nil
}

func multipartImageType(declared string, data []byte) (string, error) {
	mediaType := strings.TrimSpace(declared)
	if mediaType != "" {
		parsed, _, err := mime.ParseMediaType(mediaType)
		if err != nil {
			return "", fmt.Errorf("image Content-Type is invalid")
		}
		mediaType = strings.ToLower(parsed)
	}
	if mediaType != "" && mediaType != "application/octet-stream" && mediaType != "binary/octet-stream" {
		if _, err := artifact.CanonicalImageMediaType(mediaType); err != nil {
			return "", fmt.Errorf("reference images must be PNG, JPEG, GIF, or WebP")
		}
	}
	if detected, err := artifact.CanonicalImageMediaType(http.DetectContentType(data)); err == nil {
		return detected, nil
	}
	if mediaType == "" || mediaType == "application/octet-stream" || mediaType == "binary/octet-stream" {
		return "", fmt.Errorf("reference images must be PNG, JPEG, GIF, or WebP")
	}
	return artifact.CanonicalImageMediaType(mediaType)
}
