package jsonimage

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

const JimengVersion = "2022-08-31"
const JimengSubmitAction = "CVSync2AsyncSubmitTask"
const JimengPollAction = "CVSync2AsyncGetResult"

func decodeJimeng(body map[string]json.RawMessage, inputs []media.ArtifactReference) (media.Request, error) {
	flat := map[string]json.RawMessage{"model": body["req_key"], "prompt": body["prompt"]}
	if len(flat["model"]) == 0 {
		return media.Request{}, fmt.Errorf("req_key must name the public model")
	}
	if seed, ok := body["seed"]; ok {
		flat["seed"] = seed
	}
	if stream, ok := body["stream"]; ok {
		flat["stream"] = stream
	}
	var width, height int64
	_ = json.Unmarshal(body["width"], &width)
	_ = json.Unmarshal(body["height"], &height)
	if width > 0 && height > 0 {
		flat["size"] = rawValue(fmt.Sprintf("%dx%d", width, height))
	}
	var single bool
	if raw, ok := body["force_single"]; ok && json.Unmarshal(raw, &single) != nil {
		return media.Request{}, fmt.Errorf("force_single must be a boolean")
	}
	// Native group generation has a documented maximum of 15 outputs. Freeze
	// that admission bound without imposing any model-specific parameter ranges.
	count := 15
	if single {
		count = 1
		flat["n"] = rawValue(1)
	}
	r, err := Jimeng.decodeFlatRequest(flat, inputs)
	if err != nil {
		return r, err
	}
	if !single {
		r.ImageContract.Output.Count = ic.Count{Mode: "at_most", Value: &count}
	}
	if width <= 0 || height <= 0 {
		var area int64
		if json.Unmarshal(body["size"], &area) == nil && area > 0 {
			side := int64(math.Round(math.Sqrt(float64(area))))
			g, err := ic.ApproximateGeometry(ic.Pixels{Width: side, Height: side})
			if err == nil {
				r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Resolution: g.Resolution}
			}
		}
	}
	opts := copyFields(body, "req_key", "model", "prompt", "image_urls", "stream", "response_format")
	// Callback delivery is not interchangeable with polling. Keep caller values
	// as evidence, but never forward a caller callback to a routed supplier.
	r.ImageContract.Extensions = []ic.Extension{{Namespace: Jimeng.Namespace(), Version: Version, Value: rawValue(opts)}}
	return media.RequestFromImageContract(*r.ImageContract)
}

func encodeJimeng(c *ic.Request, p *projection, note func(string)) error {
	flat := p.body
	root := map[string]any{"req_key": flat["model"], "prompt": flat["prompt"], "force_single": true}
	if seed, ok := flat["seed"]; ok {
		root["seed"] = seed
	}
	if size := optionString(flat["size"]); size != "" {
		var width, height int64
		if _, err := fmt.Sscanf(size, "%dx%d", &width, &height); err == nil {
			root["width"], root["height"] = width, height
		}
	}
	native := false
	for _, ext := range c.Extensions {
		if ext.Namespace != Jimeng.Namespace() || ext.Version != Version {
			continue
		}
		native = true
		opts, err := object(ext.Value, "Jimeng options")
		if err != nil {
			return err
		}
		for _, k := range []string{"force_single", "width", "height", "seed"} {
			delete(root, k)
		}
		for k, value := range opts {
			switch k {
			case "req_key", "model", "prompt", "image_urls", "binary_data_base64":
				note("extensions." + Jimeng.Namespace() + "." + k)
			case "callback_url", "return_url", "logo_info", "aigc_meta":
				note("extensions." + Jimeng.Namespace() + "." + k)
			default:
				root[k] = value
			}
		}
	}
	p.target.Output.Count = ic.Count{Mode: "auto"}
	if native || (c.Output.Count.Mode == "exact" && c.Output.Count.Value != nil && *c.Output.Count.Value == 1) {
		p.target.Output.Count = c.Output.Count
		p.warnings = slices.DeleteFunc(p.warnings, func(w string) bool { return strings.HasPrefix(w, "Omitted output.count:") })
	}
	p.path, p.body = "/", root
	return nil
}

func normalizeJimengResponse(raw []byte) ([]byte, error) {
	root, err := object(raw, "Jimeng response")
	if err != nil {
		return nil, err
	}
	data, err := object(root["data"], "Jimeng data")
	if err != nil {
		return nil, err
	}
	var urls, encoded []string
	if value, ok := data["image_urls"]; ok && json.Unmarshal(value, &urls) != nil {
		return nil, fmt.Errorf("invalid Jimeng URLs")
	}
	if value, ok := data["binary_data_base64"]; ok && json.Unmarshal(value, &encoded) != nil {
		return nil, fmt.Errorf("invalid Jimeng image data")
	}
	var items []map[string]any
	if len(encoded) > 0 {
		for _, value := range encoded {
			items = append(items, map[string]any{"b64_json": value, "mime_type": "image/png"})
		}
	} else {
		for _, value := range urls {
			items = append(items, map[string]any{"url": value, "mime_type": "image/png"})
		}
	}
	delete(data, "image_urls")
	delete(data, "binary_data_base64")
	delete(data, "task_id")
	delete(root, "task_id")
	root["jimeng_data"] = rawValue(data)
	root["data"] = rawValue(items)
	return json.Marshal(root)
}

func nativeJimengResponse(fields map[string]json.RawMessage, items []map[string]json.RawMessage) map[string]json.RawMessage {
	data, _ := object(fields["jimeng_data"], "Jimeng data")
	if data == nil {
		data = map[string]json.RawMessage{}
	}
	// Delivery always comes from verified platform Artifacts, including when
	// a result extension was supplied by another adapter or an older revision.
	delete(data, "task_id")
	delete(data, "image_urls")
	delete(data, "binary_data_base64")
	delete(fields, "jimeng_data")
	delete(fields, "created")
	delete(fields, "model")
	delete(fields, "task_id")
	urls, encoded := []string{}, []string{}
	for _, item := range items {
		if value := optionString(item["url"]); value != "" {
			urls = append(urls, value)
		}
		if value := optionString(item["b64_json"]); value != "" {
			encoded = append(encoded, value)
		}
	}
	data["status"] = rawValue("done")
	if len(urls) > 0 {
		data["image_urls"] = rawValue(urls)
	} else {
		data["binary_data_base64"] = rawValue(encoded)
	}
	fields["code"], fields["message"], fields["data"] = rawValue(10000), rawValue("Success"), rawValue(data)
	return fields
}
