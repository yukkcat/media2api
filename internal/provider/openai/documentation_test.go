package openai

import (
	"reflect"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestDocumentationControlsShareExecutionProfiles(t *testing.T) {
	doc := ProtocolDocumentation(false)
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if doc.GuideMarkdown == "" {
		t.Fatal("OpenAI documentation must include a Markdown model capability guide")
	}
	wantIDs := []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2"}
	if len(doc.Models) != len(wantIDs) {
		t.Fatal("documentation must show the five current reference models")
	}
	for index, model := range doc.Models {
		if model.ID != wantIDs[index] {
			t.Fatal("model IDs diverged")
		}
		profile, ok := documentedImageModel(model.ID)
		if !ok {
			t.Fatal("reference model lost its execution profile")
		}
		var qualities, sizes []string
		for _, option := range model.Controls[1].Options {
			qualities = append(qualities, option.Value)
		}
		for _, option := range model.Controls[0].Options {
			if option.Value != "auto" && option.Value != "custom" {
				sizes = append(sizes, option.Value)
			}
		}
		if !reflect.DeepEqual(qualities, profile.Qualities) || !reflect.DeepEqual(sizes, profile.ExampleSizes) {
			t.Fatalf("model controls diverged for %s", profile.ID)
		}
		rules := model.Controls[0].SizeRules
		if profile.Sizing.Kind == "custom" && (rules == nil || rules.MaxPixels != int(profile.Sizing.MaxPixels) || rules.Multiple != profile.Sizing.Multiple || rules.ExperimentalAbovePixels != int(profile.Sizing.ExperimentalAbovePixels)) {
			t.Fatal("size rules diverged")
		}
		if profile.Sizing.Kind == "fixed" && rules != nil {
			t.Fatal("fixed model has custom sizes")
		}
	}
	doc.Models[0].Controls[0].Options[0].Label = "changed"
	if ProtocolDocumentation(false).Models[0].Controls[0].Options[0].Label == "changed" {
		t.Fatal("documentation snapshots share controls")
	}
}

func TestMedia2APIDocumentationExposesCustomPixelDimensions(t *testing.T) {
	assertDimensions := func(name string, doc *publicplugin.Documentation) {
		t.Helper()
		if err := doc.Validate(); err != nil {
			t.Fatalf("%s documentation is invalid: %v", name, err)
		}
		for _, model := range doc.Models {
			found := false
			for _, control := range model.Controls {
				if control.ID == "size" && control.Dimensions {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s model %s does not expose editable pixel dimensions", name, model.ID)
			}
		}
	}
	assertDimensions("client", Media2APIProtocolDocumentation())
	assertDimensions("provider", Media2APIProviderDocumentation())
}
