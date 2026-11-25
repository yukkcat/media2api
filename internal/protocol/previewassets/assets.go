// Package previewassets provides only built-in image samples. It has no storage,
// network, credentials or caller-provided content authority.
package previewassets

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

//go:embed fixtures.json
var fixturesJSON []byte

type Sample struct {
	ArtifactID string `json:"artifact_id"`
	MediaType  string `json:"media_type"`
	Base64     string `json:"base64"`
}

func Samples() []Sample {
	var result []Sample
	if err := json.Unmarshal(fixturesJSON, &result); err != nil {
		panic(err)
	}
	return result
}

func Match(data []byte, mime string) (media.ArtifactReference, error) {
	for _, s := range Samples() {
		if s.MediaType == mime && s.Base64 == base64.StdEncoding.EncodeToString(data) {
			return media.ArtifactReference{ArtifactID: s.ArtifactID, MediaType: s.MediaType}, nil
		}
	}
	return media.ArtifactReference{}, fmt.Errorf("preview accepts only the built-in sample images; load the image-edit example")
}

func Validate(request media.Request) error {
	for _, a := range request.ImageContract.Assets {
		if a.Source.Kind != "artifact" {
			return fmt.Errorf("preview cannot read external URLs or provider files")
		}
		data, err := sampleBytes(media.ArtifactReference{ArtifactID: a.Source.ArtifactID, MediaType: a.MediaType})
		if err != nil {
			return err
		}
		if a.Pixels != nil && (a.Pixels.Width != 1 || a.Pixels.Height != 1) || a.SizeBytes != nil && *a.SizeBytes != int64(len(data)) {
			return fmt.Errorf("sample image metadata differs from its built-in content")
		}
	}
	return nil
}

func sampleBytes(ref media.ArtifactReference) ([]byte, error) {
	for _, s := range Samples() {
		if s.ArtifactID == ref.ArtifactID && s.MediaType == ref.MediaType {
			return base64.StdEncoding.DecodeString(s.Base64)
		}
	}
	return nil, fmt.Errorf("preview can resolve only preview-image-1 and preview-image-2 with image/png; real artifacts are unavailable")
}

type Resolver struct{}

func (Resolver) Open(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (provider.Input, error) {
	data, err := sampleBytes(ref)
	if err != nil {
		return provider.Input{}, err
	}
	return provider.Input{Reader: io.NopCloser(bytes.NewReader(data)), MediaType: ref.MediaType, Filename: ref.ArtifactID + ".png", SizeBytes: int64(len(data))}, nil
}

// URL supplies a visibly illustrative URL for an allow-listed built-in sample.
// It never signs storage, fetches input, or makes the sample publicly reachable.
func (Resolver) URL(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (string, error) {
	if _, err := sampleBytes(ref); err != nil {
		return "", err
	}
	return "https://preview.invalid/artifacts/" + ref.ArtifactID + ".png", nil
}
