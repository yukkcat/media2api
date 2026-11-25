package artifact

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

// A complete 4x2 red lossless WebP generated with:
// ffmpeg -f lavfi -i color=c=red:s=4x2 -frames:v 1 -c:v libwebp -lossless 1 fixture.webp
const boundedWebPFixture = "UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ9Y/+ByKi/wEA"

func TestImageValidatorAcceptsBoundedWebP(t *testing.T) {
	t.Parallel()
	content, err := base64.StdEncoding.DecodeString(boundedWebPFixture)
	if err != nil {
		t.Fatal(err)
	}
	decoded, format, err := image.Decode(bytes.NewReader(content))
	if err != nil || format != "webp" {
		t.Fatalf("fixture must fully decode as WebP: format=%q err=%v", format, err)
	}
	if decoded.Bounds().Dx() != 4 || decoded.Bounds().Dy() != 2 {
		t.Fatalf("fixture dimensions = %v, want 4x2", decoded.Bounds())
	}
	for _, declared := range []string{"image/webp", "", "IMAGE/WEBP"} {
		t.Run(declared, func(t *testing.T) {
			t.Parallel()
			validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 8, MaxDimension: 4})
			if err != nil {
				t.Fatal(err)
			}
			metadata, err := validator.Validate(context.Background(), media.KindImage, declared, bytes.NewReader(content), int64(len(content)))
			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if metadata.MediaType != "image/webp" || metadata.Width != 4 || metadata.Height != 2 {
				t.Fatalf("WebP metadata = %+v, want image/webp 4x2", metadata)
			}
		})
	}
}

func TestImageValidatorRejectsInvalidOrExcessiveWebP(t *testing.T) {
	t.Parallel()
	content, err := base64.StdEncoding.DecodeString(boundedWebPFixture)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, declared string
		content        []byte
		config         ImageValidatorConfig
	}{
		{"mismatched declaration", "image/png", content, ImageValidatorConfig{MaxPixels: 8, MaxDimension: 4}},
		{"PNG declared WebP", "image/webp", testPNG(t, 4, 2), ImageValidatorConfig{MaxPixels: 8, MaxDimension: 4}},
		{"truncated RIFF header", "image/webp", content[:8], ImageValidatorConfig{MaxPixels: 8, MaxDimension: 4}},
		{"truncated image dimensions", "image/webp", content[:24], ImageValidatorConfig{MaxPixels: 8, MaxDimension: 4}},
		{"pixel limit", "image/webp", content, ImageValidatorConfig{MaxPixels: 7, MaxDimension: 4}},
		{"dimension limit", "image/webp", content, ImageValidatorConfig{MaxPixels: 8, MaxDimension: 3}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			validator, err := NewImageValidator(test.config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := validator.Validate(context.Background(), media.KindImage, test.declared, bytes.NewReader(test.content), int64(len(test.content))); err == nil {
				t.Fatal("Validate() accepted invalid or excessive WebP")
			}
		})
	}
}
