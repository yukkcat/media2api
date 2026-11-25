package jsonimage

import (
	"slices"
	"testing"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestMiniMaxDocumentationOffersPixelDimensionsAndOptionalRatio(t *testing.T) {
	for direction, doc := range map[string]*publicplugin.Documentation{
		"client": MiniMax.ClientDocumentation(), "provider": MiniMax.ProtocolDocumentation(),
	} {
		t.Run(direction, func(t *testing.T) {
			if err := doc.Validate(); err != nil {
				t.Fatal(err)
			}
			for _, model := range doc.Models {
				controls := make(map[string]publicplugin.DocControl)
				for _, control := range model.Controls {
					controls[control.ID] = control
				}
				if !controls["size"].Dimensions || controls["size"].Default != "1024x1024" {
					t.Fatal("MiniMax must offer editable pixel dimensions")
				}
				if controls["ratio"].Default != "default" || !slices.ContainsFunc(controls["ratio"].Options, func(option publicplugin.DocOption) bool { return option.Value == "16:9" }) {
					t.Fatal("MiniMax must default to pixels while retaining explicit ratios")
				}
			}
			for _, example := range doc.Examples {
				bindings := make(map[string]publicplugin.DocBinding)
				for _, binding := range example.Bindings {
					if binding.Target == "body" && len(binding.Path) == 1 {
						bindings[binding.Path[0]] = binding
					}
				}
				for _, field := range []string{"width", "height"} {
					binding := bindings[field]
					if binding.Source != "size" || binding.Transform != field || example.Request.Body.Payload[field] != 1024 {
						t.Fatalf("%s must bind %s as integer pixels from the shared size control", example.ID, field)
					}
				}
				if binding := bindings["aspect_ratio"]; binding.Source != "ratio" || !slices.Contains(binding.OmitValues, "default") {
					t.Fatalf("%s must omit aspect_ratio in pixel mode so it cannot override width/height", example.ID)
				}
			}
		})
	}
}
