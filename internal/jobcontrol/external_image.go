package jobcontrol

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/media"
)

// Read external bytes only for an authorized Base64 projection. The URL
// and response headers alone do not establish the image format.
func (module *Module) readExternalImage(ctx context.Context, a *Artifact, limit int64) error {
	if limit < 1 {
		return ErrProjectionTooLarge
	}
	ctx, cancel := context.WithTimeout(ctx, artifactReadTimeout)
	defer cancel()
	remote, err := module.config.ExternalImages.Open(ctx, a.URL)
	if errors.Is(err, artifactfetch.ErrResponseTooLarge) {
		return ErrProjectionTooLarge
	}
	if err != nil || remote.Body == nil {
		return ErrProjectionUnavailable
	}
	defer func() { _ = remote.Body.Close() }()
	if remote.ContentLength > limit {
		return ErrProjectionTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(remote.Body, limit))
	if errors.Is(err, artifactfetch.ErrResponseTooLarge) {
		return ErrProjectionTooLarge
	}
	if err != nil || len(body) == 0 {
		return ErrProjectionUnavailable
	}
	if int64(len(body)) == limit {
		var extra [1]byte
		if n, err := io.ReadFull(remote.Body, extra[:]); n != 0 || errors.Is(err, artifactfetch.ErrResponseTooLarge) {
			return ErrProjectionTooLarge
		} else if !errors.Is(err, io.EOF) {
			return ErrProjectionUnavailable
		}
	}
	metadata, err := module.config.ImageValidator.Validate(ctx, media.KindImage, remote.MediaType, bytes.NewReader(body), int64(len(body)))
	if err != nil || ctx.Err() != nil || (remote.ContentLength >= 0 && int64(len(body)) != remote.ContentLength) {
		return ErrProjectionUnavailable
	}
	a.URL = ""
	a.Bytes, a.SizeBytes = body, int64(len(body))
	a.MediaType, a.Width, a.Height = metadata.MediaType, metadata.Width, metadata.Height
	return nil
}
