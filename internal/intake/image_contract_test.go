package intake

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestImageContractRemapsPreparedArtifactIdentity(t *testing.T) {
	command := CreateCommand{CanonicalRequest: media.Request{Kind: media.KindImage, Operation: media.OperationEdit, PublicModelID: "image", Prompt: "boat", Inputs: []media.ArtifactReference{{ArtifactID: "source", MediaType: "image/png"}}, Output: media.OutputOptions{Count: 1}}}
	if err := command.CanonicalRequest.BindImageContract("UNIFIED_ASYNC"); err != nil || command.CanonicalRequest.ImageContract == nil {
		t.Fatalf("bind: %v", err)
	}
	preparation := InputPreparation{ArtifactID: "source", Role: InputPreparationRoleInput, Position: 0}
	if err := replacePreparationReference(&command.CanonicalRequest, preparation, "durable"); err != nil {
		t.Fatal(err)
	}
	if command.CanonicalRequest.ImageContract.Assets[0].Source.ArtifactID != "durable" {
		t.Fatal("contract kept provisional artifact ID")
	}
}

func TestNormalizeCommandBindsUnifiedAsyncImagesButNotVideo(t *testing.T) {
	command := CreateCommand{
		ClientProtocol:   ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"},
		CanonicalRequest: media.Request{Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image", Prompt: "draw a lighthouse"},
	}
	normalized, err := normalizeCommand(command)
	if err != nil || normalized.CanonicalRequest.ImageContract == nil {
		t.Fatalf("Unified Async image contract = %+v, error = %v", normalized.CanonicalRequest.ImageContract, err)
	}
	video := command
	video.CanonicalRequest.Kind = media.KindVideo
	if err := video.CanonicalRequest.BindImageContract(video.ClientProtocol.Protocol); err != nil {
		t.Fatal(err)
	}
	if video.CanonicalRequest.ImageContract != nil {
		t.Fatal("video request entered the image contract")
	}
}

func TestNormalizeCommandRejectsInvalidUnifiedAsyncImageContract(t *testing.T) {
	command := CreateCommand{
		ClientProtocol: ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"},
		CanonicalRequest: media.Request{
			Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image", Prompt: "draw",
			Output: media.OutputOptions{Width: 1024, Height: 1024, AspectRatio: "16:9"},
		},
	}
	if _, err := normalizeCommand(command); err == nil {
		t.Fatal("conflicting dimensions and aspect ratio bypassed ImageRequest validation")
	}
}

func TestBindResolvedImageArtifactsHydratesVerifiedMime(t *testing.T) {
	request := media.Request{
		Kind: media.KindImage, Operation: media.OperationEdit, PublicModelID: "image", Prompt: "edit",
		Inputs: []media.ArtifactReference{{ArtifactID: "source"}},
		Output: media.OutputOptions{Count: 1},
	}
	if err := bindResolvedImageArtifacts(&request, []ResolvedInputArtifact{{ArtifactID: "source", MediaType: "image/png"}}, "UNIFIED_ASYNC"); err != nil {
		t.Fatal(err)
	}
	if request.Inputs[0].MediaType != "image/png" || request.ImageContract == nil {
		t.Fatalf("verified MIME was not applied: request=%+v", request)
	}
}
