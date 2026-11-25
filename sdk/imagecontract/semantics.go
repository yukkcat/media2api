package imagecontract

import (
	"fmt"
	"strconv"
	"strings"
)

func assetIndex(assets []Asset) (map[string]Asset, error) {
	index := make(map[string]Asset, len(assets))
	for i, asset := range assets {
		if _, exists := index[asset.ID]; exists {
			return nil, invalid(fmt.Sprintf("/assets/%d/id", i), "duplicate asset ID")
		}
		index[asset.ID] = asset
	}
	return index, nil
}

func (v *Validator) checkRequest(r Request, doc any) error {
	assets, err := assetIndex(r.Assets)
	if err != nil {
		return err
	}
	bindings := make(map[string]Binding, len(r.Bindings))
	usedAssets := make(map[string]bool)
	sources := 0
	for i, b := range r.Bindings {
		path := fmt.Sprintf("/bindings/%d", i)
		if _, exists := bindings[b.ID]; exists {
			return invalid(path+"/id", "duplicate binding ID")
		}
		if _, exists := assets[b.AssetID]; !exists {
			return invalid(path+"/asset_id", "unknown asset ID")
		}
		bindings[b.ID] = b
		usedAssets[b.AssetID] = true
		if b.Role == "source" {
			sources++
		}
		if err := v.checkExtensions(b.Extensions, path+"/extensions"); err != nil {
			return err
		}
	}
	for i, b := range r.Bindings {
		if b.Role != "mask" {
			continue
		}
		path := fmt.Sprintf("/bindings/%d", i)
		target, exists := bindings[b.TargetBindingID]
		if !exists || target.Role == "mask" {
			return invalid(path+"/target_binding_id", "mask must target a non-mask binding")
		}
		if b.Mask.Purpose == "editable_region" && (r.Operation != "edit" || target.Role != "source") {
			return invalid(path+"/mask/purpose", "editable_region requires an edit operation and source target")
		}
		if b.Mask.Purpose == "reference_region" && target.Role == "source" {
			return invalid(path+"/mask/purpose", "reference_region requires a reference target")
		}
		maskSize, sourceSize := assets[b.AssetID].Pixels, assets[target.AssetID].Pixels
		if maskSize != nil && sourceSize != nil && *maskSize != *sourceSize {
			return invalid(path+"/mask", "target_pixels mask dimensions must match the source")
		}
	}
	if r.Operation != "generate" && sources == 0 {
		return invalid("/bindings", "edit, variation and upscale require a source binding")
	}
	for i, asset := range r.Assets {
		if !usedAssets[asset.ID] {
			return invalid(fmt.Sprintf("/assets/%d", i), "asset is not used by a binding")
		}
	}
	hasUserIntent := false
	usedBindings := make(map[string]bool)
	for i, message := range r.Messages {
		for j, part := range message.Parts {
			path := fmt.Sprintf("/messages/%d/parts/%d", i, j)
			if part.Type == "image" {
				b, exists := bindings[part.BindingID]
				if !exists {
					return invalid(path+"/binding_id", "unknown binding ID")
				}
				if b.Role == "mask" {
					return invalid(path+"/binding_id", "mask is attached through its target, not an image content part")
				}
				usedBindings[b.ID] = true
				if message.Role == "user" {
					hasUserIntent = true
				}
			} else if message.Role == "user" && (part.Type == "extension" || (part.Text != nil && strings.TrimSpace(*part.Text) != "")) {
				hasUserIntent = true
			}
			if part.Extension != nil {
				if err := v.checkExtension(*part.Extension, path+"/extension"); err != nil {
					return err
				}
			}
			if err := v.checkExtensions(part.Extensions, path+"/extensions"); err != nil {
				return err
			}
		}
	}
	if !hasUserIntent {
		return invalid("/messages", "at least one user text, image or extension part is required")
	}
	for i, binding := range r.Bindings {
		if binding.Role != "mask" && !usedBindings[binding.ID] {
			return invalid(fmt.Sprintf("/bindings/%d", i), "non-mask binding must occur in ordered message parts")
		}
	}
	if err := validatePlatformGeometry(r.Output.Geometry); err != nil {
		return err
	}
	if g := r.Output.Geometry; g != nil && g.Pixels != nil && g.AspectRatio != nil {
		// Schema bounds each integer to 2^31-1 so both products fit int64.
		if g.Pixels.Width*g.AspectRatio.Height != g.Pixels.Height*g.AspectRatio.Width {
			return invalid("/output/geometry", "pixel dimensions conflict with aspect ratio")
		}
	}
	if r.Output.Background != nil && *r.Output.Background == "transparent" && r.Output.MediaType != nil && *r.Output.MediaType == "image/jpeg" {
		return invalid("/output/background", "JPEG cannot encode transparency")
	}
	if err := v.checkExtensions(r.Extensions, "/extensions"); err != nil {
		return err
	}
	seenPaths := make(map[string]bool)
	for i, origin := range r.Provenance {
		path := fmt.Sprintf("/provenance/%d/path", i)
		if origin.Path == "" || origin.Path == "/provenance" || strings.HasPrefix(origin.Path, "/provenance/") {
			return invalid(path, "provenance must refer to a request field outside provenance")
		}
		if seenPaths[origin.Path] {
			return invalid(path, "duplicate provenance path")
		}
		seenPaths[origin.Path] = true
		if !pointerExists(doc, origin.Path) {
			return invalid(path, "provenance points to a missing field")
		}
	}
	return nil
}

func (v *Validator) checkResult(r Result) error {
	assets, err := assetIndex(r.Assets)
	if err != nil {
		return err
	}
	for i, asset := range r.Assets {
		if asset.Source.Kind != "artifact" && !asset.IsPublicImageReference() {
			return invalid(fmt.Sprintf("/assets/%d/source", i), "terminal output requires a materialized artifact or scoped public image identifier")
		}
	}
	groupIDs, usedAssets, deliverable := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	for i, group := range r.Groups {
		path := fmt.Sprintf("/groups/%d", i)
		if groupIDs[group.ID] {
			return invalid(path+"/id", "duplicate group ID")
		}
		groupIDs[group.ID] = true
		for j, part := range group.Parts {
			partPath := fmt.Sprintf("%s/parts/%d", path, j)
			if part.Type == "image" {
				if _, exists := assets[part.AssetID]; !exists {
					return invalid(partPath+"/asset_id", "unknown result asset ID")
				}
				if part.Role == "layer" && group.Kind != "layers" {
					return invalid(partPath+"/role", "layer output requires a layers group")
				}
				usedAssets[part.AssetID] = true
				if part.Role == "final" || part.Role == "layer" {
					deliverable[part.AssetID] = true
				}
			}
			if err := v.checkExtensions(part.Extensions, partPath+"/extensions"); err != nil {
				return err
			}
		}
		if err := v.checkExtensions(group.Extensions, path+"/extensions"); err != nil {
			return err
		}
	}
	for i, asset := range r.Assets {
		if !usedAssets[asset.ID] {
			return invalid(fmt.Sprintf("/assets/%d", i), "output asset must occur in a result group")
		}
	}
	switch r.Outcome {
	case "complete", "partial":
		if len(deliverable) == 0 {
			return invalid("/outcome", "complete and partial require at least one final image or layer")
		}
	case "refused", "failed", "no_output":
		if len(deliverable) != 0 {
			return invalid("/outcome", "this outcome cannot contain final images or layers; use partial when appropriate")
		}
	}
	if r.Outcome != "complete" && len(r.Issues) == 0 {
		return invalid("/issues", "non-complete outcomes require an explanation")
	}
	seenUsage := make(map[string]bool)
	for i, measurement := range r.Usage {
		key := measurement.Unit + "\x00" + measurement.Direction + "\x00" + measurement.Source
		if seenUsage[key] {
			return invalid(fmt.Sprintf("/usage/%d", i), "duplicate unit/direction/source measurement")
		}
		seenUsage[key] = true
	}
	return v.checkExtensions(r.Extensions, "/extensions")
}

func pointerExists(value any, pointer string) bool {
	if pointer == "" {
		return true
	}
	for _, raw := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		key := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		switch node := value.(type) {
		case map[string]any:
			var ok bool
			value, ok = node[key]
			if !ok {
				return false
			}
		case []any:
			index, err := strconv.Atoi(key)
			if err != nil || index < 0 || index >= len(node) || strconv.Itoa(index) != key {
				return false
			}
			value = node[index]
		default:
			return false
		}
	}
	return true
}
