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
	if doc.GuideMarkdown == "" {
		t.Fatal("Gemini documentation must include a Markdown model capability guide")
	}
	if len(doc.Models) != 5 || doc.Models[1].ID != "gemini-nano-banana-2.1" {
		t.Fatalf("unexpected Gemini model catalog: %+v", doc.Models)
	}
	if len(doc.Examples[2].Request.Body.InlineImages) != 2 {
		t.Fatal("multi-reference image recipe lost images")
	}
	for _, excluded := range doc.Examples[2].Models {
		if excluded == "gemini-3.1-flash-lite-image" {
			t.Fatal("lite image model should not advertise multi-reference recipe")
		}
	}
	for _, idx := range []int{3, 4, 5} {
		want := []string{"gemini-3.1-flash-image", "gemini-nano-banana-2.1", "gemini-3.1-flash-lite-image"}
		if len(doc.Examples[idx].Models) != len(want) {
			t.Fatalf("example %s models = %v, want %v", doc.Examples[idx].ID, doc.Examples[idx].Models, want)
		}
		for i := range want {
			if doc.Examples[idx].Models[i] != want[i] {
				t.Fatalf("example %s models = %v, want %v", doc.Examples[idx].ID, doc.Examples[idx].Models, want)
			}
		}
	}
	if doc.Examples[3].ID != "pdf" || len(doc.Examples[3].Request.Body.InlineImages) != 1 || doc.Examples[3].Request.Body.InlineImages[0].File != "document.pdf" {
		t.Fatalf("pdf multimodal recipe missing or malformed: %+v", doc.Examples[3])
	}
	if doc.Examples[4].ID != "video" || len(doc.Examples[4].Request.Body.InlineImages) != 1 || doc.Examples[4].Request.Body.InlineImages[0].File != "clip.mp4" {
		t.Fatalf("video multimodal recipe missing or malformed: %+v", doc.Examples[4])
	}
	if doc.Examples[5].ID != "video-uri" || len(doc.Examples[5].Request.Body.InlineImages) != 0 {
		t.Fatalf("video-uri fileData recipe missing or malformed: %+v", doc.Examples[5])
	}
	doc.Models[0].Controls[1].OptionLabels["3:2"]["2K"] = "changed"
	if ProtocolDocumentation(false).Models[0].Controls[1].OptionLabels["3:2"]["2K"] == "changed" {
		t.Fatal("documentation snapshots share dimensions")
	}
}
