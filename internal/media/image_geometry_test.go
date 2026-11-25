package media

import (
	"encoding/json"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestGeometryConversionUsesFrozenIntentAndPreservesSourcePixels(t *testing.T) {
	r := imageRequestForTest()
	r.Output.Width, r.Output.Height = 1200, 800
	bindImageForTest(t, &r, "OPENAI")
	if r.ImageContract.Output.Geometry.RatioLabel.Value != "3:2" || r.ImageContract.Output.Geometry.Resolution.Value != "1K" {
		t.Fatal(r.ImageContract.Output.Geometry)
	}
	stored, _ := json.Marshal(r)
	var restored Request
	if err := json.Unmarshal(stored, &restored); err != nil {
		t.Fatal(err)
	}
	restored.Output.Width, restored.Output.Height = 999, 999
	for _, protocol := range []string{"OPENAI", "GEMINI"} {
		out, err := restored.ProjectImageProtocol(protocol, "any-upstream-alias")
		if err != nil {
			t.Fatal(err)
		}
		if protocol == "OPENAI" {
			if out.Output.Width != 1200 || out.Output.Height != 800 {
				t.Fatalf("source size lost: %+v", out.Output)
			}
		} else {
			var body struct {
				Config struct {
					Image struct {
						Ratio string `json:"aspectRatio"`
						Size  string `json:"imageSize"`
					} `json:"imageConfig"`
				} `json:"generationConfig"`
			}
			if err := json.Unmarshal(out.NativeRequest.Body, &body); err != nil {
				t.Fatal(err)
			}
			if body.Config.Image.Ratio != "3:2" || body.Config.Image.Size != "1K" {
				t.Fatal(string(out.NativeRequest.Body))
			}
		}
	}
	admission, err := RequestFromImageContract(*restored.ImageContract)
	if err != nil || admission.Output.Width != 1200 || admission.Output.Height != 800 {
		t.Fatalf("lost admission dimensions: %+v %v", admission.Output, err)
	}
	if SupportsImageCodec("image-codecs/0.1.0", r.ImageContract) {
		t.Fatal("new approximate intent executed by historical codec")
	}
}

func TestGeminiGeometryDefaultsOnlyWhenPixelsAreRequired(t *testing.T) {
	for _, tc := range []struct {
		cfg           string
		width, height int
	}{
		{`{"aspectRatio":"3:2","imageSize":"2K"}`, 3072, 2048},
		{`{"aspectRatio":"16:9"}`, 1536, 864},
		{`{"imageSize":"2K"}`, 2048, 2048},
		{`{}`, 0, 0},
	} {
		r := imageRequestForTest()
		r.NativeRequest = &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"imageConfig":` + tc.cfg + `}}`)}
		bindImageForTest(t, &r, "GEMINI")
		out, err := r.ProjectImageProtocol("OPENAI", "alias")
		if err != nil || out.Output.Width != tc.width || out.Output.Height != tc.height {
			t.Fatalf("%s: %+v %v", tc.cfg, out.Output, err)
		}
		out, err = r.ProjectImageProtocol("GEMINI", "alias")
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(out.NativeRequest.Body, &got); err != nil {
			t.Fatal(err)
		}
		cfg := got["generationConfig"].(map[string]any)["imageConfig"]
		if cfg == nil {
			cfg = map[string]any{}
		}
		b, _ := json.Marshal(cfg)
		if string(b) != tc.cfg {
			t.Fatalf("injected source defaults: %s -> %s", tc.cfg, b)
		}
	}
}

func TestHistoricalExactGeometryRemainsFrozen(t *testing.T) {
	r := imageRequestForTest()
	bindImageForTest(t, &r, "OPENAI")
	r.ImageCodecRevision = "image-codecs/0.1.0"
	r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1536, Height: 1024}}
	if err := r.ValidatePayload(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ProjectImageProtocol("GEMINI", "alias"); err == nil {
		t.Fatal("silently approximated historical exact job")
	}
	out, err := r.ProjectImageProtocol("OPENAI", "alias")
	if err != nil || out.Output.Width != 1536 || out.Output.Height != 1024 {
		t.Fatalf("historical OpenAI replay failed: %+v %v", out, err)
	}
}
