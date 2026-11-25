package openai

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// imageStreamDecoder consumes upstream SSE events without inventing partial
// frames. Completed images enter the ordinary verified Artifact pipeline.
type imageStreamDecoder struct {
	response  imageResponse
	completed int
}

func (decoder *imageStreamDecoder) consume(event string, data []byte) error {
	if string(bytes.TrimSpace(data)) == "[DONE]" {
		return nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(data, &body); err != nil || len(body) == 0 {
		return errors.New("invalid image SSE event")
	}
	var kind string
	if raw, exists := body["type"]; exists && json.Unmarshal(raw, &kind) != nil {
		return errors.New("invalid image SSE event type")
	}
	if kind == "" {
		kind = event
	}
	if kind == "error" || strings.HasSuffix(kind, ".failed") || strings.HasSuffix(kind, ".error") ||
		strings.HasSuffix(kind, ".canceled") || strings.HasSuffix(kind, ".cancelled") ||
		len(body["error"]) > 0 && !bytes.Equal(bytes.TrimSpace(body["error"]), []byte("null")) {
		return errors.New("provider image stream returned an error")
	}
	switch kind {
	case "image_generation.partial_image", "image_edit.partial_image":
		return nil
	case "image_generation.completed", "image_edit.completed":
		var item imageData
		if err := json.Unmarshal(data, &item); err != nil || item.B64JSON == "" {
			return errors.New("completed image event is missing image bytes")
		}
		decoder.response.Data = append(decoder.response.Data, item)
		metadata := make(map[string]json.RawMessage, len(body))
		for key, value := range body {
			if key != "b64_json" && key != "url" {
				metadata[key] = value
			}
		}
		metadata["type"], _ = json.Marshal(kind)
		decoder.response.streamEvents = append(decoder.response.streamEvents, metadata)
		_ = json.Unmarshal(body["output_format"], &decoder.response.OutputFormat)
		decoder.completed++
		if decoder.response.raw == nil {
			decoder.response.raw = make(map[string]json.RawMessage)
		}
		for _, key := range []string{"background", "output_format", "quality", "size", "usage"} {
			if value, ok := body[key]; ok {
				decoder.response.raw[key] = value
			}
		}
		if value, ok := body["created_at"]; ok {
			decoder.response.raw["created"] = value
			_ = json.Unmarshal(value, &decoder.response.Created)
		}
		if value, ok := body["usage"]; ok {
			_ = json.Unmarshal(value, &decoder.response.Usage)
		}
	default:
		// Compatible providers may add progress events. They do not certify
		// completion, which still requires a recognized event with image bytes.
		if kind == "" || strings.HasSuffix(kind, ".completed") {
			return errors.New("unknown image SSE completion event")
		}
	}
	return nil
}

func decodeImageStream(body []byte) (imageResponse, error) {
	decoder := &imageStreamDecoder{}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 4096), len(body)+1)
	event := ""
	var data bytes.Buffer
	dispatch := func() error {
		if data.Len() == 0 {
			event = ""
			return nil
		}
		err := decoder.consume(event, bytes.TrimSuffix(data.Bytes(), []byte{'\n'}))
		event = ""
		data.Reset()
		return err
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := dispatch(); err != nil {
				return imageResponse{}, err
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			data.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return imageResponse{}, err
	}
	if err := dispatch(); err != nil {
		return imageResponse{}, err
	}
	if decoder.completed == 0 {
		return imageResponse{}, errors.New("image stream ended before completion")
	}
	return decoder.response, nil
}
