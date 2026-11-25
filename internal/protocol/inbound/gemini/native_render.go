package geminiin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func restoreNativeResponse(native *media.ProtocolPayload, artifacts []jobcontrol.Artifact) ([]byte, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(native.Body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	for _, binding := range native.Images {
		if binding.Index < 0 || binding.Index >= len(artifacts) || artifacts[binding.Index].Bytes == nil {
			return nil, fmt.Errorf("native response Artifact is unavailable")
		}
		if err := setNativeValue(document, binding.Pointer, base64.StdEncoding.EncodeToString(artifacts[binding.Index].Bytes)); err != nil {
			return nil, err
		}
		mimeKey := "/mimeType"
		if strings.HasSuffix(binding.Pointer, "/inline_data/data") {
			mimeKey = "/mime_type"
		}
		if err := setNativeValue(document, strings.TrimSuffix(binding.Pointer, "/data")+mimeKey, artifacts[binding.Index].MediaType); err != nil {
			return nil, err
		}
	}
	return json.Marshal(document)
}

func setNativeValue(document any, pointer string, value any) error {
	if !strings.HasPrefix(pointer, "/") {
		return fmt.Errorf("invalid native image pointer")
	}
	current := document
	segments := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for index, escaped := range segments {
		segment := strings.ReplaceAll(strings.ReplaceAll(escaped, "~1", "/"), "~0", "~")
		switch node := current.(type) {
		case map[string]any:
			if index == len(segments)-1 {
				node[segment] = value
				return nil
			}
			current = node[segment]
		case []any:
			position, err := strconv.Atoi(segment)
			if err != nil || position < 0 || position >= len(node) {
				return fmt.Errorf("native image pointer index is invalid")
			}
			if index == len(segments)-1 {
				node[position] = value
				return nil
			}
			current = node[position]
		default:
			return fmt.Errorf("native image pointer does not resolve")
		}
	}
	return fmt.Errorf("invalid native image pointer")
}

type nativeProjectedResponse struct {
	body    []byte
	jobID   string
	release func()
}

func (response nativeProjectedResponse) VisitGenerateContentResponse(writer http.ResponseWriter) error {
	if response.release != nil {
		defer response.release()
	}
	writer.Header().Set("X-Media2API-Job-ID", response.jobID)
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, err := writer.Write(response.body)
	return err
}
