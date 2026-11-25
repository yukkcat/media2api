package jsonimage

import (
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// Parameter metadata is shared by both documentation directions and all host
// forms. It describes the native wire format; it is not a provider allowlist.
func (v Vendor) parameterDocumentation(d *publicplugin.Documentation) *publicplugin.Documentation {
	if d == nil {
		return nil
	}
	d.GenerateExample = "generate"
	if v == Jimeng {
		d.GenerateExample = "submit"
	}
	type parameter struct {
		control    publicplugin.DocControl
		paths      [][]string
		transforms []string
	}
	dimensions := func(selected string) publicplugin.DocControl {
		c := docChoice("size", "输出尺寸", selected, selected)
		c.Dimensions = true
		c.Help = "可自定义像素宽高；实际支持范围由所选模型决定。"
		return c
	}
	ratio := func() publicplugin.DocControl {
		return docChoice("ratio", "宽高比", "1:1", "1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3")
	}
	var params []parameter
	switch v {
	case Jimeng:
		params = []parameter{{dimensions("2048x2048"), [][]string{{"width"}, {"height"}}, []string{"width", "height"}}}
	case Flux:
		params = []parameter{{dimensions("1024x1024"), [][]string{{"width"}, {"height"}}, []string{"width", "height"}}}
	case Hunyuan:
		params = []parameter{{dimensions("1024x1024"), [][]string{{"Resolution"}}, []string{"size_colon"}}}
	case QwenNative, Wan:
		params = []parameter{{dimensions("1280x1280"), [][]string{{"parameters", "size"}}, []string{"size_star"}}}
	case Ideogram:
		params = []parameter{{dimensions("1024x1024"), [][]string{{"resolution"}}, nil}}
	case Zhipu:
		params = []parameter{{dimensions("1280x1280"), [][]string{{"size"}}, nil}}
	case Recraft:
		params = []parameter{{dimensions("1536x1024"), [][]string{{"size"}}, nil}}
	case Imagen:
		params = []parameter{{ratio(), [][]string{{"parameters", "aspectRatio"}}, nil}, {docChoice("resolution", "分辨率", "1K", "1K", "2K"), [][]string{{"parameters", "sampleImageSize"}}, nil}}
	case MiniMax:
		pixels := dimensions("1024x1024")
		pixels.Help = "宽高比选择“使用像素宽高”时生效；选择具体比例时，上游以比例为准。"
		aspect := ratio()
		aspect.Default = "default"
		aspect.Options = append([]publicplugin.DocOption{{Value: "default", Label: "使用像素宽高"}}, aspect.Options...)
		aspect.Help = "使用像素宽高时省略 aspect_ratio；选择具体比例时，比例优先于宽高。"
		params = []parameter{
			{pixels, [][]string{{"width"}, {"height"}}, []string{"width", "height"}},
			{aspect, [][]string{{"aspect_ratio"}}, nil},
		}
	case Stability:
		params = []parameter{{ratio(), [][]string{{"aspect_ratio"}}, nil}}
	}
	for i := range d.Models {
		m := &d.Models[i]
		for _, p := range params {
			m.Controls = append(m.Controls, p.control)
		}
		for j := range m.Controls {
			c := &m.Controls[j]
			if c.ID == "size" && (v == Qwen || v == Seedream) {
				c.Dimensions = true
			}
		}
	}
	for i := range d.Examples {
		e := &d.Examples[i]
		body := e.Request.Body.Payload
		if e.Request.Body.Kind == "multipart" {
			body = e.Request.Body.Fields
		}
		if e.ID == "poll" || body == nil {
			continue
		}
		// Both generation and reference-image examples accept pixel dimensions.
		switch v {
		case Jimeng:
			body["width"], body["height"] = 2048, 2048
		case MiniMax:
			body["width"], body["height"] = 1024, 1024
		}
		for _, p := range params {
			for index, path := range p.paths {
				if !documentationPathExists(body, path) {
					continue
				}
				transform := ""
				if len(p.transforms) > index {
					transform = p.transforms[index]
				}
				binding := publicplugin.DocBinding{Source: p.control.ID, Target: "body", Path: path, Transform: transform}
				if v == MiniMax && p.control.ID == "ratio" {
					binding.OmitValues = []string{"default"}
				}
				e.Bindings = append(e.Bindings, binding)
			}
		}
	}
	return d
}

func documentationPathExists(body map[string]any, path []string) bool {
	var current any = body
	for _, part := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return false
		}
		current, ok = object[part]
		if !ok {
			return false
		}
	}
	return true
}

// Keep native endpoint operations separate from the public routing model.
func normalizeClientGenerationPath(d *publicplugin.Documentation, v Vendor) {
	if v != Stability {
		return
	}
	for i := range d.Examples {
		d.Examples[i].Request.Endpoint = strings.ReplaceAll(d.Examples[i].Request.Endpoint, "/generate/image-pro", "/generate/core")
	}
	for i := range d.Operations {
		for j := range d.Operations[i].Fields {
			d.Operations[i].Fields[j].Value = strings.ReplaceAll(d.Operations[i].Fields[j].Value, "/generate/image-pro", "/generate/core")
		}
	}
}
