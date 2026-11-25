package artifact

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestImageValidatorAcceptsMatchingBoundedPNG(t *testing.T) {
	t.Parallel()

	content := testPNG(t, 3, 2)
	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 100, MaxDimension: 10})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	metadata, err := validator.Validate(context.Background(), media.KindImage, "image/png", bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if metadata.MediaType != "image/png" || metadata.Width != 3 || metadata.Height != 2 {
		t.Fatalf("verified metadata = %+v", metadata)
	}
}

func TestImageValidatorInfersMIMEWhenDeclarationIsAbsent(t *testing.T) {
	t.Parallel()

	content := testPNG(t, 2, 2)
	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 100, MaxDimension: 10})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	metadata, err := validator.Validate(context.Background(), media.KindImage, "", bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if metadata.MediaType != "image/png" {
		t.Fatalf("inferred media type = %q, want image/png", metadata.MediaType)
	}
}

func TestImageValidatorRejectsMIMEConfusionAndPixelBomb(t *testing.T) {
	t.Parallel()

	content := testPNG(t, 3, 2)
	validator, err := NewImageValidator(ImageValidatorConfig{MaxPixels: 5, MaxDimension: 10})
	if err != nil {
		t.Fatalf("NewImageValidator() error = %v", err)
	}
	if _, err := validator.Validate(context.Background(), media.KindImage, "image/jpeg", bytes.NewReader(content), int64(len(content))); err == nil {
		t.Fatal("Validate() accepted mismatched declared MIME")
	}
	if _, err := validator.Validate(context.Background(), media.KindImage, "image/png", bytes.NewReader(content), int64(len(content))); err == nil {
		t.Fatal("Validate() accepted image exceeding pixel policy")
	}
}

func TestVerifiedMetadataKeepsVideoValidationSeparateFromImageDimensions(t *testing.T) {
	t.Parallel()

	metadata := VerifiedMetadata{MediaType: "video/mp4", DurationMillis: 1500}
	if err := metadata.Validate(media.KindVideo); err != nil {
		t.Fatalf("Validate(video) error = %v", err)
	}
	if err := metadata.Validate(media.KindImage); err == nil {
		t.Fatal("Validate(image) accepted video metadata")
	}
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	value := image.NewRGBA(image.Rect(0, 0, width, height))
	value.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, value); err != nil {
		t.Fatalf("encode test PNG: %v", err)
	}
	return buffer.Bytes()
}
