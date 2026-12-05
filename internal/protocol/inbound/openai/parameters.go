package openaiin

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

// Retain known fields even on endpoints where they are invalid: the official
// schema must reject them instead of treating them as optional extensions.
func officialRequestField(name string) bool {
	switch name {
	case "model", "prompt", "n", "quality", "size", "response_format", "background", "output_format", "output_compression", "frame_count", "frame_duration_ms", "user", "input_fidelity", "moderation", "stream", "partial_images", "style", "image", "image[]", "images", "mask":
		return true
	default:
		return false
	}
}

func captureParameters(next http.Handler) http.Handler {
	capture := clienthttp.CaptureJSONParameters(clientProtocol, officialRequestField, func(w http.ResponseWriter, r *http.Request, err error) {
		if errors.Is(err, clienthttp.ErrBodyAdmissionCapacity) {
			writeEditBodyCapacity(w, r)
			return
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, openAIError("request_too_large", "Request exceeds the configured byte limit", "invalid_request_error", ""))
			return
		}
		writeError(w, r, http.StatusBadRequest, openAIError("invalid_request", "Request body or extra parameters are invalid", "invalid_request_error", ""))
	})(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.Method == http.MethodPost && err == nil && mediaType == "application/json" {
			capture.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func splitEditParameters(fields map[string]any) (map[string]any, *media.ProtocolExtras, error) {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		return nil, nil, err
	}
	_, extras, err := media.SplitProtocolParameters(clientProtocol, raw, officialRequestField)
	if err != nil {
		return nil, nil, editBadRequest("Extra edit parameters are invalid or exceed their byte limit", "")
	}
	known := make(map[string]any, len(fields))
	for name, value := range fields {
		if officialRequestField(name) {
			known[name] = value
		}
	}
	return known, extras, nil
}
