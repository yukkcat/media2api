package media

import (
	"encoding/json"
	"errors"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestGeminiImageContractRejectsMalformedExtensionObjects(t *testing.T) {
	for _, geometry := range []bool{false, true} {
		for _, test := range []struct {
			body, path string
		}{
			{`{"generationConfig":null}`, "extensions.gemini.generationConfig"},
			{`{"generationConfig":"oops"}`, "extensions.gemini.generationConfig"},
			{`{"generationConfig":[]}`, "extensions.gemini.generationConfig"},
			{`{"generationConfig":{"imageConfig":null}}`, "extensions.gemini.generationConfig.imageConfig"},
			{`{"generationConfig":{"imageConfig":123}}`, "extensions.gemini.generationConfig.imageConfig"},
			{`{"generationConfig":{"imageConfig":[]}}`, "extensions.gemini.generationConfig.imageConfig"},
		} {
			r := imageRequestForTest()
			bindImageForTest(t, &r, "OPENAI")
			r.ImageCodecRevision = "image-codecs/0.2.0"
			if geometry {
				r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1024, Height: 1024}}
			}
			r.ImageContract.Extensions = []ic.Extension{{Namespace: geminiOptions, Version: imageCodecVersion, Value: json.RawMessage(test.body)}}
			_, err := r.ProjectImageProtocol("GEMINI", "gemini-2.5-flash-image")
			var conversion *ImageConversionError
			if !errors.As(err, &conversion) || conversion.Path != test.path {
				t.Fatalf("geometry=%t body=%s: expected %s, got %v", geometry, test.body, test.path, err)
			}
		}
	}
}

func TestImageContractRejectsCombinedGeometryWithoutVerifiedMapping(t *testing.T) {
	for _, protocol := range []string{"OPENAI", "GEMINI"} {
		for _, preset := range []struct {
			name       string
			ratio      *ic.ProfileValue
			resolution *ic.ProfileValue
		}{
			{"conflicting ratio", &ic.ProfileValue{Profile: geminiProfile, Version: imageCodecVersion, Value: "16:9"}, nil},
			{"conflicting resolution", nil, &ic.ProfileValue{Profile: geminiProfile, Version: imageCodecVersion, Value: "2K"}},
			{"unverified combined presets", &ic.ProfileValue{Profile: geminiProfile, Version: imageCodecVersion, Value: "1:1"}, &ic.ProfileValue{Profile: geminiProfile, Version: imageCodecVersion, Value: "1K"}},
		} {
			t.Run(protocol+"/"+preset.name, func(t *testing.T) {
				r := imageRequestForTest()
				bindImageForTest(t, &r, "OPENAI")
				r.ImageCodecRevision = "image-codecs/0.2.0"
				r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1024, Height: 1024}, RatioLabel: preset.ratio, Resolution: preset.resolution}
				before, _ := json.Marshal(r.ImageContract)
				_, err := r.ProjectImageProtocol(protocol, "gemini-3-pro-image-preview")
				var conversion *ImageConversionError
				if !errors.As(err, &conversion) || conversion.Path != "output.geometry" {
					t.Fatalf("combined geometry replaced: %v", err)
				}
				after, _ := json.Marshal(r.ImageContract)
				if string(before) != string(after) {
					t.Fatal("projection modified the frozen contract")
				}
			})
		}
	}
}

func TestImageContractDoesNotDropExactRatioAlongsideNominalPreset(t *testing.T) {
	for _, protocol := range []string{"OPENAI", "GEMINI"} {
		r := imageRequestForTest()
		bindImageForTest(t, &r, "OPENAI")
		r.ImageCodecRevision = "image-codecs/0.2.0"
		r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", AspectRatio: &ic.Ratio{Width: 16, Height: 9}, RatioLabel: &ic.ProfileValue{Profile: geminiProfile, Version: imageCodecVersion, Value: "1:1"}}
		_, err := r.ProjectImageProtocol(protocol, "gemini-3-pro-image-preview")
		var conversion *ImageConversionError
		if !errors.As(err, &conversion) || conversion.Path != "output.aspect_ratio" {
			t.Fatalf("%s dropped exact aspect ratio: %v", protocol, err)
		}
	}
}
