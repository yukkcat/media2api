package gemini

import "testing"

func TestGeminiDocumentationRecipesAndDimensions(t *testing.T) {
	doc := ProtocolDocumentation(false)
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := doc.Models[0].Controls[1].OptionLabels["3:2"]["2K"]; got != "2K · 2528 × 1696" {
		t.Fatalf("dimension label: %s", got)
	}
	if got := doc.Models[0].Controls[1].OptionLabels["21:9"]["512"]; got != "0.5K" {
		t.Fatalf("uncertain 21:9 / 512 label: %s", got)
	}
	legacy := doc.Models[len(doc.Models)-1]
	if !legacy.Controls[1].Disabled || legacy.Controls[1].Default != "default" {
		t.Fatal("legacy model must omit imageSize")
	}
	for _, model := range doc.Models {
		if model.Controls[0].Default != "default" || model.Controls[1].Default != "default" {
			t.Fatalf("model %s should let Gemini choose default geometry", model.ID)
		}
		for _, control := range model.Controls {
			found := false
			for _, option := range control.Options {
				if option.Value == "default" && option.Label == "使用上游默认" {
					found = true
				}
			}
			if !found {
				t.Fatalf("model %s control %s is missing the upstream default option", model.ID, control.ID)
			}
		}
	}
	for _, example := range doc.Examples {
		if example.ResponseImages == nil || example.ResponseImages.SkipField != "thought" {
			t.Fatal("response recipes must skip thought images")
		}
		found := false
		for _, binding := range example.Bindings {
			if (binding.Source == "ratio" || binding.Source == "size") && len(binding.OmitValues) == 1 && binding.OmitValues[0] == "default" {
				found = true
			}
		}
		if !found {
			t.Fatal("legacy size omission missing")
		}
	}
	if len(doc.Examples[2].Request.Body.InlineImages) != 2 {
		t.Fatal("multi-reference image recipe lost images")
	}
	doc.Models[0].Controls[1].OptionLabels["3:2"]["2K"] = "changed"
	if ProtocolDocumentation(false).Models[0].Controls[1].OptionLabels["3:2"]["2K"] == "changed" {
		t.Fatal("documentation snapshots share dimensions")
	}
}
