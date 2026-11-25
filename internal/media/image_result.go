package media

import (
	"bytes"
	"encoding/json"
	"fmt"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func maskTargetsFirstSource(c ic.Request, mask ic.Binding, artifactID string) bool {
	_, a, err := boundAsset(c, mask.TargetBindingID)
	return err == nil && a.Source.ArtifactID == artifactID
}

// Managed images carry verified metadata. A link records the provider's
// declared media type and identity without asserting its size or pixels.
func (r Result) NormalizeImageResult(extensions ...ImageExtension) (*ic.Result, error) {
	c := ic.Result{SchemaVersion: ic.ResultVersion, Kind: "image", Outcome: "complete", ProviderRequestID: r.ProviderRequestID, ProviderTaskID: r.ProviderTaskID}
	for _, a := range r.Artifacts {
		asset := ic.Asset{ID: a.ArtifactID, Source: ic.AssetSource{Kind: "artifact", ArtifactID: a.ArtifactID}, MediaType: a.MediaType, SizeBytes: &a.SizeBytes}
		if a.External {
			asset.Source = ic.AssetSource{Kind: "provider_ref", Provider: "upstream", ScopeID: a.ArtifactID, Reference: a.ArtifactID}
			asset.SizeBytes = nil
		} else if a.Width > 0 && a.Height > 0 {
			asset.Pixels = &ic.Pixels{Width: int64(a.Width), Height: int64(a.Height)}
		}
		c.Assets = append(c.Assets, asset)
	}
	if extensions == nil && r.ImageContract != nil {
		extensions = r.ImageContract.Extensions
	}
	c.Extensions = CloneImageExtensions(extensions)
	if r.TokenUsage != nil {
		for _, field := range []struct {
			value     *int64
			direction string
		}{{r.TokenUsage.InputTokens, "input"}, {r.TokenUsage.OutputTokens, "output"}, {r.TokenUsage.TotalTokens, "total"}} {
			if field.value != nil {
				c.Usage = append(c.Usage, ic.Measurement{Unit: "token", Quantity: fmt.Sprint(*field.value), Direction: field.direction, Source: "provider"})
			}
		}
	}
	finals := 0
	if r.NativeResponse != nil && r.NativeResponse.Protocol == "GEMINI" && !r.NativeResponse.Stream {
		var body map[string]any
		decoder := json.NewDecoder(bytes.NewReader(r.NativeResponse.Body))
		if err := decoder.Decode(&body); err != nil {
			return nil, err
		}
		bindings := map[string]int{}
		for _, b := range r.NativeResponse.Images {
			bindings[b.Pointer] = b.Index
		}
		candidates, _ := body["candidates"].([]any)
		for i, v := range candidates {
			candidate, _ := v.(map[string]any)
			if finish, ok := candidate["finishReason"].(string); ok && finish != "" && finish != "STOP" {
				c.Issues = append(c.Issues, ic.Issue{Code: "provider_finish_" + finish, Message: "Provider candidate ended with " + finish})
			}
			content, _ := candidate["content"].(map[string]any)
			parts, _ := content["parts"].([]any)
			group := ic.ResultGroup{ID: fmt.Sprintf("candidate-%d", i), Kind: "candidate"}
			for j, v := range parts {
				part, _ := v.(map[string]any)
				thought, _ := part["thought"].(bool)
				if text, ok := part["text"].(string); ok && !thought {
					group.Parts = append(group.Parts, ic.ResultPart{Type: "text", Role: "message", Text: &text})
				}
				for _, key := range []string{"inlineData", "inline_data"} {
					if _, ok := part[key]; ok {
						index, ok := bindings[fmt.Sprintf("/candidates/%d/content/parts/%d/%s/data", i, j, key)]
						if !ok || index < 0 || index >= len(c.Assets) {
							return nil, fmt.Errorf("result image has no verified artifact")
						}
						role := "final"
						if thought {
							role = "auxiliary"
						} else {
							finals++
						}
						group.Parts = append(group.Parts, ic.ResultPart{Type: "image", Role: role, AssetID: c.Assets[index].ID})
					}
				}
			}
			if len(group.Parts) > 0 {
				c.Groups = append(c.Groups, group)
			}
		}
		if finals == 0 {
			c.Outcome = "no_output"
			code := "no_image_output"
			if feedback, ok := body["promptFeedback"].(map[string]any); ok && feedback["blockReason"] != nil {
				c.Outcome = "refused"
				code = "provider_refused"
			}
			for _, issue := range c.Issues {
				if issue.Code == "provider_finish_SAFETY" || issue.Code == "provider_finish_IMAGE_SAFETY" || issue.Code == "provider_finish_PROHIBITED_CONTENT" {
					c.Outcome = "refused"
					code = "provider_refused"
				}
			}
			c.Issues = append(c.Issues, ic.Issue{Code: code, Message: "Provider returned no final image"})
		} else if len(c.Issues) > 0 {
			c.Outcome = "partial"
		}
	} else {
		var prompts []any
		if r.NativeResponse != nil && (r.NativeResponse.Protocol == "OPENAI" || r.NativeResponse.Protocol == "MEDIA2API") {
			decoder := json.NewDecoder(bytes.NewReader(r.NativeResponse.Body))
			if r.NativeResponse.Stream {
				// The adapter stores completed SSE events in image order.
				var events []map[string]any
				if err := decoder.Decode(&events); err != nil {
					return nil, err
				}
				for _, event := range events {
					prompts = append(prompts, event["revised_prompt"])
				}
			} else {
				var metadata map[string]any
				if err := decoder.Decode(&metadata); err != nil {
					return nil, err
				}
				data, _ := metadata["data"].([]any)
				for _, value := range data {
					item, _ := value.(map[string]any)
					prompts = append(prompts, item["revised_prompt"])
				}
			}
		}
		for i, a := range c.Assets {
			group := ic.ResultGroup{ID: fmt.Sprintf("image-%d", i), Kind: "independent", Parts: []ic.ResultPart{{Type: "image", Role: "final", AssetID: a.ID}}}
			var prompt *string
			if i < len(prompts) {
				if text, ok := prompts[i].(string); ok {
					prompt = &text
				}
			} else if r.RevisedPrompt != "" {
				prompt = &r.RevisedPrompt
			}
			if prompt != nil {
				group.Parts = append(group.Parts, ic.ResultPart{Type: "text", Role: "revised_prompt", Text: prompt})
			}
			c.Groups = append(c.Groups, group)
			finals++
		}
		if finals == 0 {
			c.Outcome = "no_output"
			c.Issues = []ic.Issue{{Code: "no_image_output", Message: "Provider returned no final image"}}
		}
	}
	if err := ValidateImageResult(c); err != nil {
		return nil, err
	}
	return &c, nil
}

// ValidateImageCompletion checks caller intent against verified final images.
// Native candidates and thought images never satisfy the requested image count.
func (r Request) ValidateImageCompletion(result Result) error {
	if r.ImageContract == nil {
		return nil
	}
	c := result.ImageContract
	if c == nil {
		return fmt.Errorf("missing intermediate image result")
	}
	if err := ValidateImageResult(*c); err != nil {
		return err
	}
	assets := map[string]ic.Asset{}
	external := map[string]bool{}
	for _, a := range result.Artifacts {
		if a.External {
			external[a.ArtifactID] = true
		}
	}
	for _, a := range c.Assets {
		assets[a.ID] = a
	}
	count := 0
	for _, g := range c.Groups {
		for _, p := range g.Parts {
			if p.Type != "image" || p.Role != "final" {
				continue
			}
			count++
			// A link counts as an output, but the platform never inspected it.
			if external[p.AssetID] {
				continue
			}
			a := assets[p.AssetID]
			if mime := r.ImageContract.Output.MediaType; mime != nil && *mime != a.MediaType {
				return fmt.Errorf("provider image MIME does not match requested output format")
			}
		}
	}
	return ValidateImageCount(r.ImageContract.Output.Count, count)
}
