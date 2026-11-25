package jsonimage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"sort"
	"strings"
)

func (v Vendor) encodeWireBody(body map[string]any) ([]byte, string, error) {
	if v != Ideogram && v != Stability {
		raw, err := json.Marshal(body)
		return raw, "application/json", err
	}
	var buffer bytes.Buffer
	w := multipart.NewWriter(&buffer)
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		value := body[k]
		if k == "image" || v == Stability && StabilityImageField(k) {
			header, encoded, ok := strings.Cut(optionString(value), ",")
			if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
				return nil, "", fmt.Errorf("invalid materialized remix image")
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, "", err
			}
			mt := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
			part, err := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {fmt.Sprintf(`form-data; name="%s"; filename="input"`, k)}, "Content-Type": {mt}})
			if err != nil {
				return nil, "", err
			}
			if _, err = part.Write(data); err != nil {
				return nil, "", err
			}
			continue
		}
		var text string
		if s, ok := value.(string); ok {
			text = s
		} else {
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, "", err
			}
			if json.Unmarshal(raw, &text) != nil {
				text = string(raw)
			}
		}
		if err := w.WriteField(k, text); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buffer.Bytes(), w.FormDataContentType(), nil
}

// Normalize only the transport envelope. The shared decoder validates media,
// records output usage, and stores non-media metadata in this vendor's namespace.
func (v Vendor) normalizeResponse(raw []byte) ([]byte, error) {
	root, err := object(raw, "response")
	if err != nil {
		return nil, err
	}
	if hasError(root["error"]) {
		return nil, fmt.Errorf("supplier returned an error")
	}
	var data []map[string]json.RawMessage
	switch v {
	case Wan, QwenNative:
		if code := optionString(root["code"]); code != "" {
			return nil, fmt.Errorf("supplier returned a business error")
		}
		out, err := object(root["output"], "output")
		if err != nil {
			return nil, err
		}
		if (v == Wan && optionString(out["task_status"]) != "SUCCEEDED" && string(out["finished"]) != "true") || (len(out["finished"]) > 0 && string(out["finished"]) != "true") {
			return nil, fmt.Errorf("supplier response is not finished")
		}
		var choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content []map[string]json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(out["choices"], &choices) != nil {
			return nil, fmt.Errorf("invalid output choices")
		}
		for _, choice := range choices {
			if choice.FinishReason != "stop" {
				return nil, fmt.Errorf("supplier choice is incomplete")
			}
			for _, content := range choice.Message.Content {
				if image, ok := content["image"]; ok {
					item := copyFields(content, "image", "type")
					item["url"], item["mime_type"] = image, rawValue("image/png")
					data = append(data, item)
				}
			}
		}
		delete(out, "choices")
		// Remote task identity is operational evidence, never the caller's ID.
		delete(out, "task_id")
		delete(out, "task_status")
		root["output"] = rawValue(out)
	case Imagen:
		if json.Unmarshal(root["predictions"], &data) != nil {
			return nil, fmt.Errorf("invalid predictions")
		}
		for _, item := range data {
			if _, ok := item["bytesBase64Encoded"]; !ok {
				return nil, fmt.Errorf("prediction has no image bytes")
			}
			item["b64_json"], item["mime_type"] = item["bytesBase64Encoded"], item["mimeType"]
			delete(item, "bytesBase64Encoded")
			delete(item, "mimeType")
			delete(item, "gcsUri")
		}
		delete(root, "predictions")
	case Ideogram:
		if json.Unmarshal(root["data"], &data) != nil {
			return nil, fmt.Errorf("invalid image data")
		}
		for _, item := range data {
			if string(item["is_image_safe"]) == "false" {
				return nil, fmt.Errorf("supplier returned a filtered image")
			}
			if prompt, ok := item["prompt"]; ok {
				item["revised_prompt"] = prompt
			}
			// Supplier URLs do not reliably imply MIME. The current API returns PNG.
			item["mime_type"] = rawValue("image/png")
		}
	}
	root["data"] = rawValue(data)
	return json.Marshal(root)
}

// NativeResponse restores each official envelope using only verified media.
func (v Vendor) NativeResponse(fields map[string]json.RawMessage, data []map[string]json.RawMessage) map[string]json.RawMessage {
	if v == Firefly {
		return nativeFireflyResponse(fields, data)
	}
	if v.imageAPI() {
		return v.nativeImageAPIResponse(fields, data)
	}
	if v == Jimeng {
		return nativeJimengResponse(fields, data)
	}
	switch v {
	case Wan, QwenNative:
		content := make([]map[string]json.RawMessage, 0, len(data))
		for _, item := range data {
			image := item["url"]
			if encoded := optionString(item["b64_json"]); encoded != "" {
				image = rawValue("data:" + optionString(item["mime_type"]) + ";base64," + encoded)
			}
			part := copyFields(item, "url", "b64_json", "mime_type", "revised_prompt")
			part["image"] = image
			if v == Wan {
				part["type"] = rawValue("image")
			}
			content = append(content, part)
		}
		out, _ := object(fields["output"], "output")
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		if v == Wan {
			out["finished"] = rawValue(true)
		}
		delete(out, "task_id")
		delete(out, "task_status")
		out["choices"] = rawValue([]any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}})
		fields["output"] = rawValue(out)
		delete(fields, "created")
		delete(fields, "data")
	case Imagen:
		for _, item := range data {
			item["bytesBase64Encoded"], item["mimeType"] = item["b64_json"], item["mime_type"]
			delete(item, "b64_json")
			delete(item, "mime_type")
			delete(item, "url")
			delete(item, "revised_prompt")
		}
		fields["predictions"] = rawValue(data)
		delete(fields, "created")
		delete(fields, "data")
	case Ideogram:
		for _, item := range data {
			if prompt, ok := item["revised_prompt"]; ok {
				item["prompt"] = prompt
			}
			delete(item, "revised_prompt")
			delete(item, "mime_type")
			delete(item, "b64_json")
		}
		fields["response_type"] = rawValue("url")
		fields["data"] = rawValue(data)
	}
	return fields
}
