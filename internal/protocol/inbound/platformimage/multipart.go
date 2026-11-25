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
		if isMultipartReferenceFileField(name) {
			if part.FileName() == "" {
				return requestFields{}, fmt.Errorf("%s must be a file upload", name)
			}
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
		if _, exists := values[name]; exists {
			return requestFields{}, fmt.Errorf("duplicate multipart field %q", name)
		}
		data, err := readMultipartBytes(part, maxMultipartFieldSize)
		if err != nil {
			return requestFields{}, err
		}
		if !utf8.Valid(data) {
			return requestFields{}, fmt.Errorf("multipart field %q must contain valid UTF-8", name)
		}
		value := string(data)
		switch name {
		case "n", "output_compression":
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
			if parseErr != nil {
				return requestFields{}, fmt.Errorf("%s must be an integer", name)
			}
			values[name] = parsed
		case "stream":
			parsed, parseErr := strconv.ParseBool(strings.TrimSpace(value))
			if parseErr != nil {
				return requestFields{}, fmt.Errorf("stream must be a boolean")
			}
			values[name] = parsed
		case "image_url", "image_url[]", "images", "images[]", "reference_images", "reference_images[]", "input_image", "input_image[]", "input_images", "input_images[]":
			var parsed any
			if err := json.Unmarshal(data, &parsed); err != nil {
				// A scalar URL is a valid convenience form for image_url.
				values[name] = value
			} else {
				values[name] = parsed
			}
		default:
			values[name] = value
		}
	}

	encoded, err := json.Marshal(values)
	if err != nil {
		return requestFields{}, fmt.Errorf("encode multipart fields: %w", err)
	}
	return decodeValues(rawMessageMap(encoded), refs)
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
		mediaType = parsed
	}
	if mediaType == "" || mediaType == "application/octet-stream" {
		mediaType = http.DetectContentType(data)
	}
	canonical, err := artifact.CanonicalImageMediaType(mediaType)
	if err != nil {
		return "", fmt.Errorf("reference images must be PNG, JPEG, or WebP")
	}
	return canonical, nil
}
