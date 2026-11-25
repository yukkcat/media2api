package jsonimagein

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func (a *adapter) endpoint(path string) (model string, edit, valid bool) {
	prefix := a.vendor.ClientPrefix()
	switch a.vendor {
	case codec.Firefly:
		return "", false, path == prefix+codec.FireflyGeneratePath
	case codec.Recraft:
		edit = path == prefix+"/images/imageToImage"
		return "", edit, path == prefix+"/images/generations" || path == prefix+"/images/generations/raster" || edit
	case codec.Flux:
		model = strings.TrimPrefix(path, prefix+"/")
		if path == prefix+"/get_result" || !strings.HasPrefix(path, prefix+"/") {
			return "", false, false
		}
	case codec.Stability:
		start := prefix + "/stable-image/"
		if !strings.HasPrefix(path, start) {
			return "", false, false
		}
		operation := strings.TrimPrefix(path, start)
		if _, ok := codec.StabilityOperation(operation); !ok && !strings.HasPrefix(operation, "generate/") {
			return "", false, false
		}
		_, model, _ = strings.Cut(operation, "/")
		edit = !strings.HasPrefix(operation, "generate/")
	case codec.Hunyuan:
		start := prefix + "/models/"
		if !strings.HasPrefix(path, start) {
			return "", false, false
		}
		model = strings.TrimPrefix(path, start)
	case codec.MiniMax:
		return "", false, path == prefix+"/image_generation"
	case codec.Zhipu:
		return "", false, path == prefix+"/images/generations" || path == prefix+codec.ZhipuAsyncPath
	case codec.Jimeng:
		return "", false, path == prefix+"/"
	case codec.Wan, codec.QwenNative:
		return "", false, path == prefix+codec.DashScopeSyncPath || path == prefix+codec.DashScopeAsyncPath
	case codec.Imagen:
		if !strings.HasPrefix(path, prefix+"/models/") || !strings.HasSuffix(path, ":predict") {
			return
		}
		model = strings.TrimSuffix(strings.TrimPrefix(path, prefix+"/models/"), ":predict")
	case codec.Ideogram:
		if !strings.HasPrefix(path, prefix+"/") {
			return
		}
		var operation string
		model, operation, valid = strings.Cut(strings.TrimPrefix(path, prefix+"/"), "/")
		if !valid || (operation != "generate" && operation != "remix") {
			return "", false, false
		}
		edit = operation == "remix"
	default:
		edit = a.vendor == codec.Grok && path == prefix+"/images/edits"
		return "", edit, path == prefix+"/images/generations" || edit
	}
	return model, edit, model != "" && model != "." && model != ".." && !strings.ContainsAny(model, "/\\")
}

func (a *adapter) readBody(r *http.Request, contentType string) (map[string]json.RawMessage, error) {
	if contentType == "application/json" {
		var body map[string]json.RawMessage
		d := json.NewDecoder(r.Body)
		if err := d.Decode(&body); err != nil {
			return nil, err
		}
		if body == nil || d.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("expected one JSON object")
		}
		return body, nil
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	body := map[string]json.RawMessage{}
	var styleFiles []string
	remaining := a.options.MaxBodyBytes
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := part.FormName()
		if name == "" || len(body) >= 128 {
			return nil, fmt.Errorf("invalid multipart field")
		}
		if _, exists := body[name]; exists && (a.vendor != codec.Recraft || name != "style_references") {
			return nil, fmt.Errorf("duplicate multipart field")
		}
		limit := min(remaining, int64(1<<20))
		if name == "image" || a.vendor == codec.Recraft && name == "style_references" || a.vendor == codec.Stability && codec.StabilityImageField(name) {
			limit = min(remaining, a.options.MaxArtifactBytes)
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, &http.MaxBytesError{Limit: limit}
		}
		remaining -= int64(len(data))
		if name == "image" || a.vendor == codec.Recraft && name == "style_references" || a.vendor == codec.Stability && codec.StabilityImageField(name) {
			if part.FileName() == "" || len(data) == 0 {
				return nil, fmt.Errorf("image must be a file")
			}
			mt, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if err != nil {
				return nil, err
			}
			mt, err = artifact.CanonicalImageMediaType(mt)
			if err != nil {
				return nil, err
			}
			value := "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(data)
			if a.vendor == codec.Recraft {
				if name == "style_references" {
					styleFiles = append(styleFiles, value)
				} else {
					if _, exists := body["image_url"]; exists {
						return nil, fmt.Errorf("duplicate image")
					}
					body["image_url"], _ = json.Marshal(value)
				}
			} else {
				body[name], _ = json.Marshal(value)
			}
		} else if part.FileName() != "" {
			return nil, fmt.Errorf("unexpected file field")
		} else {
			switch name {
			case "style_reference_urls", "n", "random_seed", "controls", "text_layout", "seed", "json_prompt", "image_weight", "enable_copyright_detection", "strength", "cfg_scale", "grow_mask", "left", "right", "up", "down", "creativity", "control_strength", "fidelity", "style_strength", "composition_fidelity", "change_strength", "preserve_original_subject", "original_background_depth", "keep_original_background", "light_source_strength":
				if !json.Valid(data) {
					return nil, fmt.Errorf("invalid typed multipart field")
				}
				body[name] = data
			default:
				body[name], _ = json.Marshal(string(data))
			}
		}
		if err := part.Close(); err != nil {
			return nil, err
		}
	}
	if len(styleFiles) > 0 {
		var values []string
		if raw, ok := body["style_reference_urls"]; ok && json.Unmarshal(raw, &values) != nil {
			return nil, fmt.Errorf("style_reference_urls must be an array")
		}
		body["style_reference_urls"], _ = json.Marshal(append(values, styleFiles...))
	}
	return body, nil
}
