package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func (executor *Executor) nativeRequestBody(ctx context.Context, snapshot provider.ExecutionSnapshot) (map[string]any, error) {
	native := snapshot.Request.NativeRequest
	if native.Protocol != "GEMINI" {
		return nil, fmt.Errorf("native request protocol is not GEMINI")
	}
	var body map[string]any
	decoder := json.NewDecoder(bytes.NewReader(native.Body))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return nil, fmt.Errorf("invalid Gemini native request: %w", err)
	}
	var consumed int64
	for _, binding := range native.Images {
		if binding.Index < 0 || binding.Index >= len(snapshot.Request.Inputs) {
			return nil, fmt.Errorf("native input image index is invalid")
		}
		if _, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, snapshot.Request.Inputs[binding.Index], false, true); err != nil {
			return nil, err
		}
		if executor.inputResolver == nil {
			return nil, ErrInputResolverUnavailable
		}
		input, err := executor.inputResolver.Open(ctx, snapshot, snapshot.Request.Inputs[binding.Index])
		if err != nil {
			return nil, err
		}
		if input.Reader == nil {
			return nil, fmt.Errorf("input image has no reader")
		}
		remaining := executor.maxInputBytes - consumed
		data, readErr := io.ReadAll(io.LimitReader(input.Reader, max(remaining, 0)+1))
		closeErr := input.Reader.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if int64(len(data)) > remaining {
			return nil, httpx.ErrRequestTooLarge
		}
		consumed += int64(len(data))
		if err := nativeSet(body, binding.Pointer, base64.StdEncoding.EncodeToString(data)); err != nil {
			return nil, err
		}
		// fileData is materialized through Input Preparation; use the verified
		// media type when reconstructing its inlineData equivalent.
		mimeKey := "/mimeType"
		if strings.HasSuffix(binding.Pointer, "/inline_data/data") {
			mimeKey = "/mime_type"
		}
		if err := nativeSet(body, strings.TrimSuffix(binding.Pointer, "/data")+mimeKey, imageMediaType(input.MediaType)); err != nil {
			return nil, err
		}
	}
	return body, nil
}

func nativeSet(document any, pointer string, value any) error {
	if !strings.HasPrefix(pointer, "/") {
		return fmt.Errorf("invalid native image pointer")
	}
	segments := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	current := document
	for i, escaped := range segments {
		segment := strings.ReplaceAll(strings.ReplaceAll(escaped, "~1", "/"), "~0", "~")
		switch node := current.(type) {
		case map[string]any:
			if i == len(segments)-1 {
				node[segment] = value
				return nil
			}
			current = node[segment]
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return fmt.Errorf("native image pointer index is invalid")
			}
			if i == len(segments)-1 {
				node[index] = value
				return nil
			}
			current = node[index]
		default:
			return fmt.Errorf("native image pointer does not resolve")
		}
	}
	return fmt.Errorf("native image pointer is empty")
}

// These errors contain fixed diagnostics, never upstream text or media bytes.
type nativeResponseError string

func (err nativeResponseError) Error() string { return string(err) }

// A completion retains Google's complete candidate/text/safety/grounding/usage
// envelope. Only media bytes leave that envelope, through durable Artifacts.
func nativeCompletion(body []byte, maxBytes int64, requestID string, stream bool) (*provider.Completion, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, nativeResponseError("Gemini response is not valid JSON")
	}
	if err := validateNativeCompletion(document, stream); err != nil {
		return nil, err
	}
	native := &media.ProtocolPayload{Protocol: "GEMINI", Stream: stream}
	completion := &provider.Completion{ProviderRequestID: requestID, NativeResponse: native}
	var consumed int64
	var visit func(any, string) error
	visit = func(value any, pointer string) error {
		switch node := value.(type) {
		case []any:
			for index, child := range node {
				if err := visit(child, pointer+"/"+strconv.Itoa(index)); err != nil {
					return err
				}
			}
		case map[string]any:
			if usage, ok := node["usageMetadata"].(map[string]any); ok {
				if input, ok := usage["promptTokenCount"].(json.Number); ok {
					units, err := input.Int64()
					if err != nil || units < 0 {
						return nativeResponseError("Gemini response has an invalid promptTokenCount")
					}
					if completion.TokenUsage == nil {
						completion.TokenUsage = &media.TokenUsage{}
					}
					completion.TokenUsage.InputTokens = maxTokenPointer(completion.TokenUsage.InputTokens, units)
				}
				if output, ok := usage["candidatesTokenCount"].(json.Number); ok {
					units, err := output.Int64()
					if err != nil || units < 0 {
						return nativeResponseError("Gemini response has an invalid candidatesTokenCount")
					}
					if completion.TokenUsage == nil {
						completion.TokenUsage = &media.TokenUsage{}
					}
					completion.TokenUsage.OutputTokens = maxTokenPointer(completion.TokenUsage.OutputTokens, units)
				}
				if total, ok := usage["totalTokenCount"].(json.Number); ok {
					units, err := total.Int64()
					if err != nil || units < 0 {
						return nativeResponseError("Gemini response has an invalid totalTokenCount")
					}
					if completion.TokenUsage == nil {
						completion.TokenUsage = &media.TokenUsage{}
					}
					completion.TokenUsage.TotalTokens = maxTokenPointer(completion.TokenUsage.TotalTokens, units)
				}
			}
			if id, ok := node["responseId"].(string); ok && completion.ProviderRequestID == "" {
				completion.ProviderRequestID = id
			}
			keys := make([]string, 0, len(node))
			for key := range node {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				child := node[key]
				path := pointer + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
				if key == "fileData" || key == "file_data" {
					file, ok := child.(map[string]any)
					if !ok {
						return nativeResponseError("Gemini response fileData must be an object")
					}
					mimeKey, uriKey, inlineKey := "mimeType", "fileUri", "inlineData"
					if key == "file_data" {
						mimeKey, uriKey, inlineKey = "mime_type", "file_uri", "inline_data"
					}
					mimeType, _ := file[mimeKey].(string)
					if strings.HasPrefix(mimeType, "image/") {
						uri, _ := file[uriKey].(string)
						if !media.ValidDirectImageURL(uri) {
							return nativeResponseError("Gemini response fileData has an invalid image URL")
						}
						if _, exists := node[inlineKey]; exists {
							return nativeResponseError("Gemini response image part has conflicting data")
						}
						index := len(completion.Outputs)
						completion.Outputs = append(completion.Outputs, provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: imageMediaType(mimeType), URL: uri})
						delete(node, key)
						node[inlineKey] = map[string]any{mimeKey: imageMediaType(mimeType), "data": ""}
						native.Images = append(native.Images, media.ProtocolImageBinding{Pointer: pointer + "/" + inlineKey + "/data", Index: index})
						continue
					}
				}
				if key == "inlineData" || key == "inline_data" {
					inline, ok := child.(map[string]any)
					if !ok {
						return nativeResponseError("Gemini response inlineData must be an object")
					}
					encoded, _ := inline["data"].(string)
					mimeType, _ := inline["mimeType"].(string)
					if mimeType == "" {
						mimeType, _ = inline["mime_type"].(string)
					}
					if !strings.HasPrefix(mimeType, "image/") {
						return nativeResponseError("Gemini response inlineData has a missing or non-image MIME type")
					}
					decoded, err := decodeBase64(encoded, maxBytes-consumed)
					if err != nil || len(decoded) == 0 {
						return nativeResponseError("Gemini response contains invalid or oversized Base64 image data")
					}
					consumed += int64(len(decoded))
					if consumed > maxBytes {
						return httpx.ErrResponseTooLarge
					}
					index := len(completion.Outputs)
					completion.Outputs = append(completion.Outputs, provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: imageMediaType(mimeType), Inline: io.NopCloser(bytes.NewReader(decoded))})
					inline["data"] = ""
					native.Images = append(native.Images, media.ProtocolImageBinding{Pointer: path + "/data", Index: index})
					continue
				}
				if err := visit(child, path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(document, ""); err != nil {
		for _, output := range completion.Outputs {
			if output.Inline != nil {
				_ = output.Inline.Close()
			}
		}
		return nil, err
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	native.Body, err = provider.SanitizeResponseMetadata(encoded)
	if err != nil {
		return nil, nativeResponseError("Gemini response metadata could not be sanitized")
	}
	finalImages, err := native.FinalImageCount(len(completion.Outputs))
	if err != nil {
		for _, output := range completion.Outputs {
			if output.Inline != nil {
				_ = output.Inline.Close()
			}
		}
		return nil, nativeResponseError("Gemini response image references or metadata are invalid")
	}
	completion.UsageMeasurements = []media.UsageMeasurement{{Unit: "image", Quantity: int64(finalImages)}}
	return completion, nil
}

func maxTokenPointer(current *int64, value int64) *int64 {
	if current != nil && *current >= value {
		return current
	}
	copy := value
	return &copy
}

func validateNativeCompletion(document any, stream bool) error {
	frames := []any{document}
	if stream {
		var ok bool
		frames, ok = document.([]any)
		if !ok || len(frames) == 0 {
			return nativeResponseError("Gemini stream contains no response frames")
		}
	}
	finished := false
	candidateFinished := map[int]bool{}
	for _, frame := range frames {
		envelope, ok := frame.(map[string]any)
		if !ok || envelope["error"] != nil {
			return nativeResponseError("Gemini response is not a successful content envelope")
		}
		candidates, hasCandidates := envelope["candidates"].([]any)
		feedback, hasFeedback := envelope["promptFeedback"].(map[string]any)
		if hasFeedback {
			if reason, ok := feedback["blockReason"].(string); ok && reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
				finished = true
			}
		}
		if !hasCandidates && !hasFeedback && (!stream || envelope["usageMetadata"] == nil) {
			return nativeResponseError("Gemini response has no candidates or prompt feedback")
		}
		for position, value := range candidates {
			candidate, ok := value.(map[string]any)
			if !ok {
				return nativeResponseError("Gemini candidate is not an object")
			}
			index := position
			if number, ok := candidate["index"].(json.Number); ok {
				parsed, err := number.Int64()
				if err != nil || parsed < 0 {
					return nativeResponseError("Gemini candidate index is invalid")
				}
				index = int(parsed)
			}
			if _, exists := candidateFinished[index]; !exists {
				candidateFinished[index] = false
			}
			if reason, ok := candidate["finishReason"].(string); ok && reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
				finished = true
				candidateFinished[index] = true
			}
			if content, ok := candidate["content"].(map[string]any); ok {
				if parts, ok := content["parts"].([]any); ok && len(parts) > 0 && !stream {
					finished = true
				}
			}
		}
	}
	if !finished {
		return nativeResponseError("Gemini response ended without completion evidence")
	}
	if stream {
		for _, complete := range candidateFinished {
			if !complete {
				return nativeResponseError("Gemini stream ended before all candidates completed")
			}
		}
	}
	return nil
}

func nativeFrameNeedsDurability(value any) bool {
	switch node := value.(type) {
	case []any:
		for _, child := range node {
			if nativeFrameNeedsDurability(child) {
				return true
			}
		}
	case map[string]any:
		for key, child := range node {
			switch key {
			case "inlineData", "inline_data", "fileData", "finishReason", "promptFeedback", "error":
				return true
			}
			if nativeFrameNeedsDurability(child) {
				return true
			}
		}
	}
	return false
}

func hasNativeContentResponse(body []byte) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil {
		return false
	}
	return envelope["candidates"] != nil || envelope["promptFeedback"] != nil
}

// decodeNativeStream retains Google's SSE/JSON-array chunks. A successful JSON
// fallback becomes one final chunk, without inventing intermediate progress.
func decodeNativeStream(body []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if !json.Valid(trimmed) {
			return nil, nativeResponseError("Gemini response is not valid JSON")
		}
		return json.Marshal([]json.RawMessage{trimmed})
	}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var chunks []json.RawMessage
		if err := json.Unmarshal(trimmed, &chunks); err != nil {
			return nil, err
		}
		if len(chunks) == 0 {
			return nil, fmt.Errorf("empty Gemini stream")
		}
		return trimmed, nil
	}
	chunks := make([]json.RawMessage, 0)
	var data []string
	flush := func() error {
		if len(data) == 0 {
			return nil
		}
		payload := strings.Join(data, "\n")
		data = nil
		if payload == "[DONE]" {
			return nil
		}
		if !json.Valid([]byte(payload)) {
			return fmt.Errorf("invalid Gemini stream event")
		}
		chunks = append(chunks, json.RawMessage(payload))
		return nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("empty Gemini stream")
	}
	return json.Marshal(chunks)
}
