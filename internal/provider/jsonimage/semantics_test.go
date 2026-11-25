package jsonimage

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestDecodedImageSemanticsFollowWireMappings(t *testing.T) {
	for _, test := range []struct {
		name      string
		v         Vendor
		body      string
		count     bool
		defaulted bool
		formats   media.ImageFormats
		delivery  bool
		value     int
	}{
		{"nested explicit count", QwenNative, `{"model":"qwen","input":{"messages":[{"role":"user","content":[{"text":"draw"}]}]},"parameters":{"n":4}}`, true, false, 0, false, 4},
		{"nested native default", QwenNative, `{"model":"qwen","input":{"messages":[{"role":"user","content":[{"text":"draw"}]}]}}`, true, true, 0, false, 1},
		{"mixed-case count", Hunyuan, `{"model":"hunyuan","Prompt":"draw","Num":3}`, true, false, 0, false, 3},
		{"count and selectable delivery", Grok, `{"model":"grok","prompt":"draw","n":2,"response_format":"url"}`, true, false, 0, true, 2},
		{"no count but output encoding", Flux, `{"model":"flux","prompt":"draw","output_format":"webp","n":4}`, false, false, media.RasterFormats, false, 1},
		{"structured format subset", Imagen, `{"model":"imagen","instances":[{"prompt":"draw"}],"parameters":{"sampleCount":2,"outputOptions":{"mimeType":"image/png"}}}`, true, false, media.FormatPNG | media.FormatJPEG, false, 2},
		{"group bound is not exact count", Seedream, `{"model":"seedream","prompt":"draw","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":3}}`, false, false, media.FormatPNG | media.FormatJPEG, true, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(test.body), &body); err != nil {
				t.Fatal(err)
			}
			r, err := test.v.DecodeRequest(body, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := media.ImageSemantics{Count: test.count, CountDefaulted: test.defaulted, Formats: test.formats, Delivery: test.delivery}
			if r.ImageSemantics == nil || *r.ImageSemantics != want || r.Output.Count != test.value {
				t.Fatalf("mapped semantics = %+v, count = %d; want %+v, %d", r.ImageSemantics, r.Output.Count, want, test.value)
			}
		})
	}
}
