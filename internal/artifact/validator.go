package artifact

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/yukkcat/media2api/internal/media"
)

type VerifiedMetadata struct {
	MediaType      string `json:"media_type"`
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height,omitempty"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
}

func (metadata VerifiedMetadata) Validate(kind media.Kind) error {
	if metadata.MediaType == "" || metadata.Width < 0 || metadata.Height < 0 || metadata.DurationMillis < 0 {
		return fmt.Errorf("verified media metadata is invalid")
	}
	switch kind {
	case media.KindImage:
		if !strings.HasPrefix(metadata.MediaType, "image/") {
			return fmt.Errorf("verified media type %q is not an image", metadata.MediaType)
		}
		if metadata.Width < 1 || metadata.Height < 1 {
			return fmt.Errorf("verified image dimensions must be positive")
		}
	case media.KindVideo:
		if !strings.HasPrefix(metadata.MediaType, "video/") {
			return fmt.Errorf("verified media type %q is not a video", metadata.MediaType)
		}
	default:
		return fmt.Errorf("verified media kind %q is invalid", kind)
	}
	return nil
}

type Validator interface {
	Validate(context.Context, media.Kind, string, io.Reader, int64) (VerifiedMetadata, error)
}

type ImageValidatorConfig struct {
	MaxPixels    int64
	MaxDimension int
}

type ImageValidator struct {
	maxPixels    int64
	maxDimension int
}

func NewImageValidator(config ImageValidatorConfig) (*ImageValidator, error) {
	if config.MaxPixels < 1 || config.MaxDimension < 1 {
		return nil, fmt.Errorf("image pixel and dimension limits must be positive")
	}
	return &ImageValidator{maxPixels: config.MaxPixels, maxDimension: config.MaxDimension}, nil
}

func (validator *ImageValidator) Validate(
	ctx context.Context,
	kind media.Kind,
	declaredMediaType string,
	reader io.Reader,
	sizeBytes int64,
) (VerifiedMetadata, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedMetadata{}, err
	}
	if kind != media.KindImage {
		return VerifiedMetadata{}, fmt.Errorf("image Validator cannot validate media kind %q", kind)
	}
	if reader == nil || sizeBytes < 1 {
		return VerifiedMetadata{}, fmt.Errorf("image bytes and positive size are required")
	}
	declared := ""
	if strings.TrimSpace(declaredMediaType) != "" {
		var err error
		declared, err = CanonicalImageMediaType(declaredMediaType)
		if err != nil {
			return VerifiedMetadata{}, err
		}
	}
	buffered := bufio.NewReader(reader)
	header, peekErr := buffered.Peek(512)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, bufio.ErrBufferFull) {
		return VerifiedMetadata{}, fmt.Errorf("read image header: %w", peekErr)
	}
	detected, err := CanonicalImageMediaType(http.DetectContentType(header))
	if err != nil {
		return VerifiedMetadata{}, fmt.Errorf("detect image media type: %w", err)
	}
	if declared != "" && detected != declared {
		return VerifiedMetadata{}, fmt.Errorf("declared media type %q does not match detected %q", declared, detected)
	}
	config, format, err := image.DecodeConfig(buffered)
	if err != nil {
		return VerifiedMetadata{}, fmt.Errorf("decode image metadata: %w", err)
	}
	formatMediaType, err := CanonicalImageMediaType("image/" + format)
	if err != nil || formatMediaType != detected {
		return VerifiedMetadata{}, fmt.Errorf("decoded image format %q does not match detected media type %q", format, detected)
	}
	if config.Width < 1 || config.Height < 1 || config.Width > validator.maxDimension || config.Height > validator.maxDimension ||
		int64(config.Width)*int64(config.Height) > validator.maxPixels {
		return VerifiedMetadata{}, fmt.Errorf("image dimensions %dx%d exceed policy", config.Width, config.Height)
	}
	return VerifiedMetadata{MediaType: detected, Width: config.Width, Height: config.Height}, nil
}

func CanonicalImageMediaType(value string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "", fmt.Errorf("parse image media type: %w", err)
	}
	switch strings.ToLower(mediaType) {
	case "image/png":
		return "image/png", nil
	case "image/jpeg", "image/jpg":
		return "image/jpeg", nil
	case "image/gif":
		return "image/gif", nil
	case "image/webp":
		return "image/webp", nil
	default:
		return "", fmt.Errorf("image media type %q is not supported", mediaType)
	}
}
