package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// ImageRule edits a semantic field before supplier projection. No transport,
// asset, model or output-count paths are accepted by this revision.
type ImageRule struct {
	Action string          `json:"action"`
	Path   string          `json:"path"`
	Value  json.RawMessage `json:"value,omitempty"`
}
type ImageRuleChange struct {
	Path   string          `json:"path"`
	Action string          `json:"action"`
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
}
type ImageRuleSnapshot struct {
	Version      int64             `json:"version"`
	Rules        []ImageRule       `json:"rules"`
	ImageRequest *ic.Request       `json:"image_request"`
	Changes      []ImageRuleChange `json:"changes"`
}

func ValidateImageRules(rules []ImageRule) error {
	if len(rules) > 32 {
		return fmt.Errorf("最多配置 32 条图片参数规则")
	}
	raw, _ := json.Marshal(rules)
	if len(raw) > 16384 {
		return fmt.Errorf("参数规则不能超过 16 KiB")
	}
	seen := map[string]bool{}
	for _, rule := range rules {
		switch rule.Path {
		case "generation.negative_prompt", "generation.seed", "generation.quality", "output.geometry", "output.media_type", "output.background":
		default:
			return fmt.Errorf("不支持的图片参数路径 %q", rule.Path)
		}
		if seen[rule.Path] {
			return fmt.Errorf("同一参数只能配置一条规则：%s", rule.Path)
		}
		seen[rule.Path] = true
		switch rule.Action {
		case "remove":
			if len(rule.Value) != 0 {
				return fmt.Errorf("删除规则不能带值")
			}
		case "default", "set":
			if len(rule.Value) == 0 || bytes.Equal(bytes.TrimSpace(rule.Value), []byte("null")) {
				return fmt.Errorf("参数值不能为空或 null")
			}
			// Validate the full core schema, including geometry/profile/seed semantics.
			sample := ic.Request{SchemaVersion: ic.RequestVersion, Kind: "image", Operation: "generate", Model: "rule-validation", Messages: []ic.Message{{Role: "user", Parts: []ic.Part{{Type: "text", Text: ruleString("sample")}}}}, Output: ic.Output{Count: ic.Count{Mode: "auto"}}}
			if _, _, err := applyImageRules(sample, []ImageRule{rule}); err != nil {
				return fmt.Errorf("%s: %w", rule.Path, err)
			}
		default:
			return fmt.Errorf("规则操作必须为 default、set 或 remove")
		}
	}
	return nil
}
func ruleString(s string) *string { return &s }

func applyImageRules(source ic.Request, rules []ImageRule) (ic.Request, []ImageRuleChange, error) {
	raw, err := json.Marshal(source)
	if err != nil {
		return ic.Request{}, nil, err
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(raw, &doc); err != nil {
		return ic.Request{}, nil, err
	}
	changes := make([]ImageRuleChange, 0)
	origins := append([]ic.FieldOrigin(nil), source.Provenance...)
	for _, rule := range rules {
		parts := strings.Split(rule.Path, ".")
		if len(parts) != 2 {
			return ic.Request{}, nil, fmt.Errorf("invalid rule path")
		}
		object := map[string]json.RawMessage{}
		if len(doc[parts[0]]) != 0 {
			if err = json.Unmarshal(doc[parts[0]], &object); err != nil {
				return ic.Request{}, nil, err
			}
		}
		before, exists := object[parts[1]]
		if rule.Action == "default" && exists {
			continue
		}
		if rule.Action == "remove" {
			delete(object, parts[1])
		} else {
			object[parts[1]] = rule.Value
		}
		after := object[parts[1]]
		pointer := "/" + strings.ReplaceAll(rule.Path, ".", "/")
		kept := origins[:0]
		for _, origin := range origins {
			if origin.Path != pointer && !strings.HasPrefix(origin.Path, pointer+"/") {
				kept = append(kept, origin)
			}
		}
		origins = kept
		if rule.Action != "remove" {
			origins = append(origins, ic.FieldOrigin{Path: pointer, Origin: "channel_default", Rule: "channel.image-rules/1:" + rule.Action})
		}
		if !bytes.Equal(before, after) {
			changes = append(changes, ImageRuleChange{Path: rule.Path, Action: rule.Action, Before: before, After: after})
		}
		if len(object) == 0 && parts[0] == "generation" {
			delete(doc, parts[0])
		} else {
			doc[parts[0]], err = json.Marshal(object)
			if err != nil {
				return ic.Request{}, nil, err
			}
		}
	}
	delete(doc, "provenance")
	if len(origins) > 0 {
		doc["provenance"], _ = json.Marshal(origins)
	}
	raw, err = json.Marshal(doc)
	if err != nil {
		return ic.Request{}, nil, err
	}
	// Rules operate on an admitted contract and separately bounded rule values.
	result, err := DecodeImageRequestBounded(raw, len(raw))
	return result, changes, err
}

// ApplyImageRules retains the caller envelope for response rendering and all
// admitted assets. The changed admission projection is recalculated from IR.
// Current quotes are per image; rules cannot change count or model identity.
func ApplyImageRules(source Request, rules []ImageRule) (Request, []ImageRuleChange, error) {
	if err := ValidateImageRules(rules); err != nil {
		return Request{}, nil, err
	}
	if len(rules) == 0 {
		return source, []ImageRuleChange{}, nil
	}
	if source.ImageContract == nil {
		return Request{}, nil, fmt.Errorf("该请求没有图片中间态，不能应用图片参数规则")
	}
	contract, changes, err := applyImageRules(*source.ImageContract, rules)
	if err != nil {
		return Request{}, nil, err
	}
	result := source
	result.ImageContract = &contract
	result.Output = OutputOptions{Count: source.Output.Count}
	result.NegativePrompt = ""
	if err := projectImageIntent(&result, &contract); err != nil {
		return Request{}, nil, err
	}
	// Count admission can reserve more than the core auto default. Rules never
	// change this existing policy, including Gemini and async native callers.
	result.Output.Count = source.Output.Count
	result.RequestID = source.RequestID
	result.NativeRequest = source.NativeRequest.Clone()
	result.ProviderOptions = source.ProviderOptions
	result.ImageCodecRevision = source.ImageCodecRevision
	result.ImageRulePaths = append([]string(nil), source.ImageRulePaths...)
	result.Inputs = append([]ArtifactReference(nil), source.Inputs...)
	if source.Mask != nil {
		mask := *source.Mask
		result.Mask = &mask
	}
	// This mask is recreated from the immutable policy for each execution. It
	// is not caller input and never replaces the effective IR or native options.
	raw, _ := json.Marshal(source.ImageContract)
	// Decode only the two rule containers (other IR fields have other shapes).
	var root map[string]json.RawMessage
	_ = json.Unmarshal(raw, &root)
	for _, rule := range rules {
		parts := strings.Split(rule.Path, ".")
		var values map[string]json.RawMessage
		_ = json.Unmarshal(root[parts[0]], &values)
		if _, exists := values[parts[1]]; rule.Action != "default" || !exists {
			result.ImageRulePaths = append(result.ImageRulePaths, rule.Path)
		}
	}
	if err = result.ValidatePayload(); err != nil {
		return Request{}, nil, err
	}
	return result, changes, nil
}
