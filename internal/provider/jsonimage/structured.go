package jsonimage

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// These APIs share the durable image lifecycle, but keep their own wire
// envelopes. No source protocol is encoded directly into another protocol.
func (v Vendor) structured() bool { return v.DashScope() || v == Imagen || v == Ideogram }

// DashScope shares message and task envelopes; defaults and extension namespaces
// remain specific to each protocol. Model support is decided by the supplier.
func (v Vendor) DashScope() bool { return v == Wan || v == QwenNative }

const DashScopeSyncPath = "/services/aigc/multimodal-generation/generation"
const DashScopeAsyncPath = "/services/aigc/image-generation/generation"

type structuredOptions struct {
	Fields     map[string]json.RawMessage   `json:"fields"`
	Parameters map[string]json.RawMessage   `json:"parameters,omitempty"`
	Input      map[string]json.RawMessage   `json:"input,omitempty"`
	Instance   map[string]json.RawMessage   `json:"instance,omitempty"`
	Message    map[string]json.RawMessage   `json:"message,omitempty"`
	Content    []map[string]json.RawMessage `json:"content,omitempty"`
}

func object(raw json.RawMessage, name string) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, fmt.Errorf("%s must be an object", name)
	}
	return m, nil
}
func rawValue(value any) json.RawMessage { b, _ := json.Marshal(value); return b }
func copyFields(m map[string]json.RawMessage, excluded ...string) map[string]json.RawMessage {
	n := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		n[k] = append(json.RawMessage(nil), v...)
	}
	for _, k := range excluded {
		delete(n, k)
	}
	return n
}

type dashScopeInput struct {
	Messages []struct {
		Role    string                       `json:"role"`
		Content []map[string]json.RawMessage `json:"content"`
	} `json:"messages"`
}

func parseDashScope(body map[string]json.RawMessage) (dashScopeInput, error) {
	var input dashScopeInput
	if json.Unmarshal(body["input"], &input) != nil || len(input.Messages) != 1 || input.Messages[0].Role != "user" {
		return input, fmt.Errorf("DashScope images require one input.messages user message")
	}
	return input, nil
}

func (v Vendor) structuredReferences(body map[string]json.RawMessage) ([]string, error) {
	var refs []string
	switch v {
	case Wan, QwenNative:
		input, err := parseDashScope(body)
		if err != nil {
			return nil, err
		}
		for _, part := range input.Messages[0].Content {
			if raw, ok := part["image"]; ok {
				var ref string
				if json.Unmarshal(raw, &ref) != nil || ref == "" {
					return nil, fmt.Errorf("input image must be a URL or data URI")
				}
				refs = append(refs, ref)
			}
		}
	case Ideogram:
		if raw, ok := body["image"]; ok {
			var ref string
			if json.Unmarshal(raw, &ref) != nil || ref == "" {
				return nil, fmt.Errorf("image file is required for remix")
			}
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func (v Vendor) decodeStructured(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	flat := map[string]json.RawMessage{"model": body["model"]}
	opts := structuredOptions{Fields: copyFields(body, "model", "stream", "response_format")}
	var dashscope dashScopeInput
	switch v {
	case Wan, QwenNative:
		var err error
		dashscope, err = parseDashScope(body)
		if err != nil {
			return media.Request{}, err
		}
		texts := 0
		for _, part := range dashscope.Messages[0].Content {
			if t, ok := part["text"]; ok {
				flat["prompt"] = t
				texts++
			}
		}
		if texts != 1 {
			return media.Request{}, fmt.Errorf("DashScope input requires exactly one text part")
		}
		opts.Parameters, err = object(body["parameters"], "parameters")
		if err != nil {
			return media.Request{}, err
		}
		for _, key := range []string{"n", "negative_prompt", "seed", "stream"} {
			if raw, ok := opts.Parameters[key]; ok {
				flat[key] = raw
			}
		}
		if _, ok := flat["n"]; !ok {
			count := 1
			if v == Wan {
				count = 4
			}
			flat["n"] = rawValue(count)
		} // Documented default; freeze admission before execution.
		if optionString(opts.Parameters["size"]) != "" {
			flat["size"] = rawValue(strings.ReplaceAll(optionString(opts.Parameters["size"]), "*", "x"))
		}
		if string(opts.Parameters["enable_interleave"]) == "true" {
			return media.Request{}, fmt.Errorf("DashScope interleaved output requires streaming; use non-interleaved image output")
		}
		opts.Input, err = object(body["input"], "input")
		if err != nil {
			return media.Request{}, err
		}
		delete(opts.Input, "messages")
		var messages []map[string]json.RawMessage
		var rawInput map[string]json.RawMessage
		_ = json.Unmarshal(body["input"], &rawInput)
		_ = json.Unmarshal(rawInput["messages"], &messages)
		opts.Message = copyFields(messages[0], "role", "content")
		for _, part := range dashscope.Messages[0].Content {
			metadata := copyFields(part)
			// Preserve part layout and options; actual prompt/media live in IR.
			for _, field := range []string{"text", "image"} {
				if _, ok := metadata[field]; ok {
					metadata[field] = rawValue("")
				}
			}
			opts.Content = append(opts.Content, metadata)
		}
		delete(opts.Fields, "input")
		delete(opts.Fields, "parameters")
	case Imagen:
		var instances []map[string]json.RawMessage
		if json.Unmarshal(body["instances"], &instances) != nil || len(instances) != 1 {
			return media.Request{}, fmt.Errorf("Imagen generation requires one instances item")
		}
		flat["prompt"] = instances[0]["prompt"]
		if _, ok := instances[0]["referenceImages"]; ok {
			return media.Request{}, fmt.Errorf("Imagen reference-image editing is a separate contract and is not implemented")
		}
		var err error
		opts.Parameters, err = object(body["parameters"], "parameters")
		if err != nil {
			return media.Request{}, err
		}
		for source, target := range map[string]string{"sampleCount": "n", "negativePrompt": "negative_prompt", "seed": "seed", "aspectRatio": "aspect_ratio", "sampleImageSize": "resolution"} {
			if raw, ok := opts.Parameters[source]; ok {
				flat[target] = raw
			}
		}
		// The wire default may differ between deployed models. Require the count
		// in this basic contract so admission cannot reserve fewer images than sent.
		if _, ok := flat["n"]; !ok {
			return media.Request{}, fmt.Errorf("parameters.sampleCount is required for bounded image admission")
		}
		if raw, ok := opts.Parameters["storageUri"]; ok && string(raw) != "null" && optionString(raw) != "" {
			return media.Request{}, fmt.Errorf("storageUri output requires a Cloud Storage resolver; use inline image output")
		}
		output, err := object(opts.Parameters["outputOptions"], "outputOptions")
		if err != nil {
			return media.Request{}, err
		}
		if mt := optionString(output["mimeType"]); mt == "image/png" || mt == "image/jpeg" {
			flat["output_format"] = rawValue(strings.TrimPrefix(mt, "image/"))
		}
		opts.Instance = copyFields(instances[0], "prompt")
		delete(opts.Fields, "instances")
		delete(opts.Fields, "parameters")
	case Ideogram:
		flat["prompt"] = body["text_prompt"]
		if _, ok := flat["prompt"]; !ok {
			// Structured V4 prompts remain protocol-specific data in the IR.
			if _, ok := body["json_prompt"]; !ok {
				return media.Request{}, fmt.Errorf("text_prompt or json_prompt is required")
			}
			flat["prompt"] = rawValue("")
		}
		if raw, ok := body["resolution"]; ok {
			flat["size"] = raw
		}
		if _, structuredPrompt := body["json_prompt"]; !structuredPrompt {
			delete(opts.Fields, "text_prompt")
		}
		delete(opts.Fields, "image")
	}
	if raw, ok := body["stream"]; ok {
		flat["stream"] = raw
	}
	r, err := v.decodeFlatRequest(flat, inputs)
	if err != nil {
		return r, err
	}
	if v.DashScope() {
		// Rebuild part order from the source, with all media held by IR assets.
		parts := []ic.Part{}
		imageIndex := 0
		for _, part := range dashscope.Messages[0].Content {
			if raw, ok := part["text"]; ok {
				var text string
				_ = json.Unmarshal(raw, &text)
				parts = append(parts, ic.Part{Type: "text", Text: &text})
			}
			if _, ok := part["image"]; ok {
				if imageIndex >= len(inputs) {
					return r, fmt.Errorf("missing input image binding")
				}
				parts = append(parts, ic.Part{Type: "image", BindingID: fmt.Sprintf("image-%d", imageIndex)})
				imageIndex++
			}
		}
		if imageIndex != len(inputs) {
			return r, fmt.Errorf("input image binding mismatch")
		}
		r.ImageContract.Messages[0].Parts = parts
	}
	r.ImageContract.Extensions = []ic.Extension{{Namespace: v.Namespace(), Version: Version, Value: rawValue(opts)}}
	return media.RequestFromImageContract(*r.ImageContract)
}

func (v Vendor) encodeStructured(c *ic.Request, p *projection, note func(string)) error {
	flat := p.body
	model := optionString(flat["model"])
	if (v == Imagen || v == Ideogram) && (strings.TrimSpace(model) == "" || model == "." || model == ".." || strings.ContainsAny(model, "/\\")) {
		return fmt.Errorf("upstream model must be one URL path segment")
	}
	var original *structuredOptions
	for _, ext := range c.Extensions {
		if ext.Namespace == v.Namespace() && ext.Version == Version {
			var opts structuredOptions
			if err := json.Unmarshal(ext.Value, &opts); err != nil {
				return err
			}
			original = &opts
		}
	}
	root := map[string]any{}
	params := map[string]any{}
	if original != nil {
		for k, value := range original.Fields {
			root[k] = value
		}
	}
	switch v {
	case Wan, QwenNative:
		p.path = DashScopeSyncPath
		for _, k := range []string{"n", "negative_prompt", "seed"} {
			if value, ok := flat[k]; ok {
				params[k] = value
			}
		}
		if size, ok := flat["size"]; ok {
			params["size"] = strings.ReplaceAll(optionString(size), "x", "*")
		}
		if original == nil {
			if _, ok := params["n"]; !ok {
				params["n"] = 1
			}
		}
		input := map[string]any{}
		if original != nil {
			for k, value := range original.Input {
				input[k] = value
			}
		}
		content := []map[string]any{{"text": flat["prompt"]}}
		if original != nil && len(original.Content) > 0 {
			content = nil
			for _, fields := range original.Content {
				part := map[string]any{}
				for k, value := range fields {
					part[k] = value
				}
				if _, ok := part["text"]; ok {
					part["text"] = flat["prompt"]
				}
				content = append(content, part)
			}
		} else if original != nil {
			content = nil
			for _, part := range c.Messages[len(c.Messages)-1].Parts {
				if part.Type == "text" {
					content = append(content, map[string]any{"text": *part.Text})
				}
				if part.Type == "image" {
					content = append(content, map[string]any{"image": ""})
				}
			}
		} else {
			for range p.inputs {
				content = append(content, map[string]any{"image": ""})
			}
		}
		message := map[string]any{}
		if original != nil {
			for k, value := range original.Message {
				message[k] = value
			}
		}
		message["role"], message["content"] = "user", content
		input["messages"] = []any{message}
		root["model"], root["input"] = flat["model"], input
	case Imagen:
		p.path = "/models/" + model + ":predict"
		if len(p.inputs) > 0 {
			note("input.images")
			p.inputs = nil
		}
		for from, to := range map[string]string{"n": "sampleCount", "negative_prompt": "negativePrompt", "seed": "seed", "aspect_ratio": "aspectRatio", "resolution": "sampleImageSize"} {
			if value, ok := flat[from]; ok {
				if from == "resolution" {
					value = strings.ToUpper(optionString(value))
				}
				params[to] = value
			}
		}
		if _, ok := params["sampleCount"]; !ok {
			params["sampleCount"] = 1
		}
		if value, ok := flat["output_format"]; ok {
			params["outputOptions"] = map[string]any{"mimeType": "image/" + optionString(value)}
		}
		instance := map[string]any{}
		if original != nil {
			for k, value := range original.Instance {
				instance[k] = value
			}
		}
		instance["prompt"] = flat["prompt"]
		root["instances"] = []any{instance}
	case Ideogram:
		p.path = "/" + model + "/generate"
		if len(p.inputs) > 0 {
			p.path = "/" + model + "/remix"
		}
		if len(p.inputs) > 1 {
			note("input.images[1:]")
			p.inputs = p.inputs[:1]
		}
		if _, ok := root["json_prompt"]; !ok {
			root["text_prompt"] = flat["prompt"]
		}
		if original == nil {
			if size, ok := flat["size"]; ok {
				root["resolution"] = size
			}
		}
		p.body = root
		return nil
	}
	if original != nil {
		params = map[string]any{}
		for k, value := range original.Parameters {
			params[k] = value
		}
	}
	root["parameters"] = params
	p.body = root
	return nil
}

func (v Vendor) bindStructuredImages(p *projection, images []string) {
	if v == Ideogram {
		if len(images) > 0 {
			p.body["image"] = images[0]
		}
		return
	}
	if !v.DashScope() {
		return
	}
	input := p.body["input"].(map[string]any)
	content := input["messages"].([]any)[0].(map[string]any)["content"].([]map[string]any)
	i := 0
	for _, part := range content {
		if _, ok := part["image"]; ok && i < len(images) {
			part["image"] = images[i]
			i++
		}
	}
}
