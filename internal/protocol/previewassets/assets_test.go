package previewassets

import (
	"context"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestPreviewURLResolvesOnlyBuiltInSamples(t *testing.T) {
	for _, sample := range Samples() {
		got, err := (Resolver{}).URL(context.Background(), provider.ExecutionSnapshot{}, media.ArtifactReference{ArtifactID: sample.ArtifactID, MediaType: sample.MediaType})
		if err != nil || !strings.HasPrefix(got, "https://preview.invalid/artifacts/") {
			t.Fatalf("sample URL=%q err=%v", got, err)
		}
	}
	for _, ref := range []media.ArtifactReference{
		{ArtifactID: "real-user-artifact", MediaType: "image/png"},
		{ArtifactID: Samples()[0].ArtifactID, MediaType: "image/jpeg"},
	} {
		if _, err := (Resolver{}).URL(context.Background(), provider.ExecutionSnapshot{}, ref); err == nil {
			t.Fatalf("preview exposed non-sample artifact: %+v", ref)
		}
	}
}
