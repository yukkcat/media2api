package artifact

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestImageValidatorAcceptsSafeSVGAndExtractsDimensions(t *testing.T) {
	t.Parallel()

	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 16_777_216, MaxDimension: 4096})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}

	cases := []struct {
		name       string
		svg        string
		declared   string
		wantWidth  int
		wantHeight int
	}{
		{
			name:       "explicit width and height with defs and fragment url",
			declared:   "image/svg+xml",
			svg:        `<?xml version="1.0" encoding="UTF-8"?><!-- generated --><svg xmlns="http://www.w3.org/2000/svg" width="512px" height="256px" viewBox="0 0 512 256"><defs><linearGradient id="g"><stop offset="0%" stop-color="#0ea5e9"/></linearGradient></defs><rect width="512" height="256" style="fill:url(#g)"/></svg>`,
			wantWidth:  512,
			wantHeight: 256,
		},
		{
			name:       "viewBox fallback when width is percentage",
			declared:   "",
			svg:        `<svg xmlns="http://www.w3.org/2000/svg" width="100%" height="100%" viewBox="0 0 1536 1024"><circle cx="768" cy="512" r="320" fill="#10b981"/></svg>`,
			wantWidth:  1536,
			wantHeight: 1024,
		},
		{
			name:       "default 1024x1024 when omitted",
			declared:   "image/svg+xml; charset=utf-8",
			svg:        `<svg xmlns="http://www.w3.org/2000/svg"><path d="M10 10 H 90 V 90 H 10 Z"/></svg>`,
			wantWidth:  1024,
			wantHeight: 1024,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte(tc.svg)
			meta, err := validator.Validate(context.Background(), media.KindImage, tc.declared, bytes.NewReader(content), int64(len(content)))
			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if meta.MediaType != SVGMediaType || meta.Width != tc.wantWidth || meta.Height != tc.wantHeight {
				t.Fatalf("Validate() = %+v, want %s %dx%d", meta, SVGMediaType, tc.wantWidth, tc.wantHeight)
			}
		})
	}
}

func TestImageValidatorRejectsUnsafeOrMalformedSVG(t *testing.T) {
	t.Parallel()

	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 4_194_304, MaxDimension: 2048})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}

	cases := []struct {
		name string
		svg  string
	}{
		{name: "script element", svg: `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{name: "foreignObject element", svg: `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><div>x</div></foreignObject></svg>`},
		{name: "event handler attribute", svg: `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="10" height="10"/></svg>`},
		{name: "external href", svg: `<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.example/a.png"/></svg>`},
		{name: "external css url", svg: `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(https://evil.example/x)"/></svg>`},
		{name: "doctype directive", svg: `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg xmlns="http://www.w3.org/2000/svg"/>`},
		{name: "oversized dimensions", svg: `<svg xmlns="http://www.w3.org/2000/svg" width="8192" height="8192"><rect width="10" height="10"/></svg>`},
		{name: "unclosed xml", svg: `<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10">`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte(tc.svg)
			if _, err := validator.Validate(context.Background(), media.KindImage, SVGMediaType, bytes.NewReader(content), int64(len(content))); err == nil {
				t.Fatalf("Validate(%s) succeeded, want rejection", tc.name)
			}
		})
	}
}

func TestImageValidatorAcceptsAnimatedMultiFrameGIF(t *testing.T) {
	t.Parallel()

	palette := color.Palette{color.RGBA{R: 15, G: 23, B: 42, A: 255}, color.RGBA{R: 56, G: 189, B: 248, A: 255}}
	frame1 := image.NewPaletted(image.Rect(0, 0, 16, 12), palette)
	frame2 := image.NewPaletted(image.Rect(0, 0, 16, 12), palette)
	frame2.SetColorIndex(4, 4, 1)
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, &gif.GIF{
		Image: []*image.Paletted{frame1, frame2},
		Delay: []int{20, 20},
	}); err != nil {
		t.Fatalf("gif.EncodeAll() error = %v", err)
	}

	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 10000, MaxDimension: 256})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	meta, err := validator.Validate(context.Background(), media.KindImage, "image/gif", bytes.NewReader(encoded.Bytes()), int64(encoded.Len()))
	if err != nil {
		t.Fatalf("Validate(animated gif) error = %v", err)
	}
	if meta.MediaType != "image/gif" || meta.Width != 16 || meta.Height != 12 {
		t.Fatalf("Validate(animated gif) = %+v", meta)
	}
	if _, err := CanonicalImageMediaType(SVGMediaType); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("CanonicalImageMediaType(svg) = %v, want raster-only input rejection", err)
	}
}
