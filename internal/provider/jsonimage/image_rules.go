package jsonimage

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// Preserve the native operation, references and unrelated fields. Only the
// fields selected by channel rules are taken from the normal core encoder.
// The same encoder provides both values and omission evidence, so this does
// not introduce a second implementation of size/seed/format conversion.
func (v Vendor) projectRuleFields(s provider.CapabilitySnapshot, native projection) (projection, error) {
	c := media.CloneImageRequest(s.Request.ImageContract)
	own := false
	c.Extensions = slices.DeleteFunc(c.Extensions, func(ext media.ImageExtension) bool {
		if ext.Namespace == v.Namespace() && ext.Version == Version {
			own = true
			return true
		}
		return false
	})
	if !own {
		return native, nil
	}
	s.Request.ImageContract = c
	if v == Stability {
		s.UpstreamModelID = strings.TrimPrefix(native.path, "/stable-image/")
	}
	core, err := v.projectCore(s)
	if err != nil {
		return native, err
	}
	for _, path := range s.Request.ImageRulePaths {
		for _, wire := range v.ruleWirePaths(path) {
			replaceRuleWire(native.body, core.body, strings.Split(wire, "."))
		}
		prefix := "Omitted " + path
		native.warnings = slices.DeleteFunc(native.warnings, func(w string) bool { return strings.HasPrefix(w, prefix) })
		for _, warning := range core.warnings {
			if strings.HasPrefix(warning, prefix) || path == "output.geometry" && strings.Contains(warning, "Approximated output.geometry") {
				native.warnings = append(native.warnings, warning)
			}
		}
		if path == "output.count" && native.target != nil {
			native.target.Output.Count = core.target.Output.Count
		}
		if path == "output.media_type" && native.target != nil {
			native.target.Output.MediaType = core.target.Output.MediaType
		}
	}
	// Firefly associates each seed with a variation. A single-image unit
	// must never repeat the entire native array or a previous unit's seed.
	if v == Firefly && s.Request.LocalImageIndex > 0 && !slices.Contains(s.Request.ImageRulePaths, "generation.seed") {
		if raw, ok := native.body["seeds"].(json.RawMessage); ok {
			var seeds []json.RawMessage
			if err := json.Unmarshal(raw, &seeds); err != nil {
				return native, err
			}
			index := s.Request.LocalImageIndex - 1
			if index < len(seeds) {
				native.body["seeds"] = seeds[index : index+1]
			} else {
				delete(native.body, "seeds")
			}
		}
	}
	return native, nil
}

func (v Vendor) ruleWirePaths(path string) []string {
	switch path {
	case "output.count":
		switch v {
		case Qwen, Grok, MiniMax, Recraft:
			return []string{"n"}
		case QwenNative, Wan:
			return []string{"parameters.n"}
		case Imagen:
			return []string{"parameters.sampleCount"}
		case Hunyuan:
			return []string{"Num"}
		case Firefly:
			return []string{"numVariations"}
		case Seedream:
			return []string{"sequential_image_generation", "sequential_image_generation_options"}
		case Jimeng:
			return []string{"force_single"}
		}
	case "output.geometry":
		switch v {
		case Wan, QwenNative:
			return []string{"parameters.size"}
		case Imagen:
			return []string{"parameters.aspectRatio", "parameters.sampleImageSize"}
		case Ideogram:
			return []string{"resolution", "aspect_ratio"}
		case Jimeng:
			return []string{"width", "height", "size"}
		case Flux, MiniMax:
			return []string{"width", "height", "aspect_ratio"}
		case Hunyuan:
			return []string{"Resolution"}
		case Firefly:
			return []string{"aspectRatio", "resolutionLevel", "size"}
		default:
			return []string{"size", "aspect_ratio", "resolution"}
		}
	case "generation.seed":
		switch v {
		case Wan, QwenNative, Imagen:
			return []string{"parameters.seed"}
		case Hunyuan:
			return []string{"Seed"}
		case Recraft:
			return []string{"random_seed"}
		case Firefly:
			return []string{"seeds"}
		default:
			return []string{"seed"}
		}
	case "generation.negative_prompt":
		switch v {
		case Wan, QwenNative:
			return []string{"parameters.negative_prompt"}
		case Imagen:
			return []string{"parameters.negativePrompt"}
		case Hunyuan:
			return []string{"NegativePrompt"}
		default:
			return []string{"negative_prompt"}
		}
	case "generation.quality":
		return []string{"quality"}
	case "output.background":
		return []string{"background"}
	case "output.media_type":
		switch v {
		case Imagen:
			return []string{"parameters.outputOptions.mimeType"}
		case Recraft:
			return []string{"image_format"}
		default:
			return []string{"output_format"}
		}
	}
	return nil
}

func ruleObject(value any) map[string]any {
	if obj, ok := value.(map[string]any); ok {
		return obj
	}
	if raw, ok := value.(json.RawMessage); ok {
		var obj map[string]any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		_ = decoder.Decode(&obj)
		return obj
	}
	return nil
}
func replaceRuleWire(target, source map[string]any, path []string) {
	if len(path) == 1 {
		delete(target, path[0])
		if value, ok := source[path[0]]; ok {
			target[path[0]] = value
		}
		return
	}
	dst, src := ruleObject(target[path[0]]), ruleObject(source[path[0]])
	if dst == nil {
		dst = map[string]any{}
	}
	replaceRuleWire(dst, src, path[1:])
	if len(dst) == 0 {
		delete(target, path[0])
	} else {
		target[path[0]] = dst
	}
}
