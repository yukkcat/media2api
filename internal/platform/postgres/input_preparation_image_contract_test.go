package postgres

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestRebindPreparedImageRequestHydratesVerifiedURLMime(t *testing.T) {
	request := media.Request{
		Kind:          media.KindImage,
		Operation:     media.OperationEdit,
		PublicModelID: "image",
		Prompt:        "edit",
		Inputs:        []media.ArtifactReference{{ArtifactID: "artifact-input", MediaType: "image/unknown", SourceFormat: "URL"}},
		Mask:          &media.ArtifactReference{ArtifactID: "artifact-mask", MediaType: "image/unknown", SourceFormat: "URL"},
		Output:        media.OutputOptions{Count: 1},
	}
	if err := request.BindImageContract("UNIFIED_ASYNC"); err != nil {
		t.Fatal(err)
	}
	err := rebindPreparedImageRequest(&request, "CUSTOM", []preparedImageMetadata{
		{role: "INPUT", position: 0, artifactID: "artifact-input", mediaType: "image/jpeg"},
		{role: "MASK", position: 0, artifactID: "artifact-mask", mediaType: "image/png"},
	})
	if err != nil {
		t.Fatalf("rebindPreparedImageRequest() error = %v", err)
	}
	if request.ImageContract == nil || len(request.ImageContract.Assets) != 2 {
		t.Fatalf("ImageContract = %+v", request.ImageContract)
	}
	if request.Inputs[0].MediaType != "image/jpeg" || request.Mask.MediaType != "image/png" {
		t.Fatalf("references = %+v / %+v", request.Inputs[0], request.Mask)
	}
	if request.ImageContract.Assets[0].MediaType != "image/jpeg" || request.ImageContract.Assets[1].MediaType != "image/png" {
		t.Fatalf("contract assets = %+v", request.ImageContract.Assets)
	}
}

func TestRebindPreparedImageRequestRejectsMissingURLMetadata(t *testing.T) {
	request := media.Request{
		Kind:          media.KindImage,
		Operation:     media.OperationEdit,
		PublicModelID: "image",
		Prompt:        "edit",
		Inputs:        []media.ArtifactReference{{ArtifactID: "artifact-input", SourceFormat: "URL"}},
		Output:        media.OutputOptions{Count: 1},
	}
	if err := rebindPreparedImageRequest(&request, "UNIFIED_ASYNC", nil); err == nil {
		t.Fatal("missing verified URL metadata was accepted")
	}
}
