package unifiedasync

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestNormalizeRequestProjectsUnifiedAsyncImageContract(t *testing.T) {
	request := media.Request{
		Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image", Prompt: "draw",
		CountExplicit: true,
		Output:        media.OutputOptions{Count: 2, Width: 1536, Height: 1024, AspectRatio: "3:2", Quality: "standard"},
	}
	if err := request.BindImageContract("UNIFIED_ASYNC"); err != nil {
		t.Fatal(err)
	}
	projected, err := normalizeRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if projected.Output.Count != 2 || projected.Output.Width != 1536 || projected.Output.Height != 1024 || projected.Output.AspectRatio != "3:2" || projected.Output.Quality != "standard" {
		t.Fatalf("normalized request lost image fields: %+v", projected.Output)
	}
	if projected.ImageContract == nil || projected.ImageContract.Generation.Quality.Profile != "media2api.unified_async.quality" {
		t.Fatalf("contract quality profile = %+v", projected.ImageContract)
	}
}
