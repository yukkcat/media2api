package media

import (
	"encoding/json"
	"reflect"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestBindVerifiedImageArtifactsHydratesReferencesAndExistingContract(t *testing.T) {
	t.Parallel()
	request := verifiedImageBindingRequest(t)
	request.Inputs[0].MediaType, request.Mask.MediaType = "image/unknown", ""
	request.ImageContract.Assets[0].MediaType, request.ImageContract.Assets[1].MediaType = "image/unknown", "image/unknown"
	messages := append([]ic.Message(nil), request.ImageContract.Messages...)
	bindings := append([]ic.Binding(nil), request.ImageContract.Bindings...)
	if err := request.BindVerifiedImageArtifacts("UNIFIED_ASYNC", []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/jpeg"}, {ArtifactID: "mask", MediaType: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if request.Inputs[0].MediaType != "image/jpeg" || request.Mask.MediaType != "image/png" || request.ImageContract.Assets[0].MediaType != "image/jpeg" || request.ImageContract.Assets[1].MediaType != "image/png" {
		t.Fatalf("references and contract differ: %+v %+v", request.Inputs, request.ImageContract.Assets)
	}
	if !reflect.DeepEqual(messages, request.ImageContract.Messages) || !reflect.DeepEqual(bindings, request.ImageContract.Bindings) || request.ImageCodecRevision != ImageCodecRevision {
		t.Fatal("metadata hydration changed the frozen message/binding contract")
	}
}

func TestBindVerifiedImageArtifactsRejectsConflictingEvidence(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		mutate    func(*Request)
		artifacts []VerifiedImageArtifact
	}{
		{name: "reference conflicts", artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/jpeg"}}},
		{name: "contract asset conflicts", mutate: func(r *Request) { r.Inputs[0].MediaType = "" }, artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/jpeg"}}},
		{name: "mask conflicts", artifacts: []VerifiedImageArtifact{{ArtifactID: "mask", MediaType: "image/jpeg"}}},
		{name: "duplicate contradictory evidence", artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/png"}, {ArtifactID: "source", MediaType: "image/jpeg"}}},
		{name: "noncanonical verified alias", artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/jpg"}}},
		{name: "unsupported verified type", artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/avif"}}},
		{name: "missing verified identity", artifacts: []VerifiedImageArtifact{{MediaType: "image/png"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := verifiedImageBindingRequest(t)
			if test.mutate != nil {
				test.mutate(&request)
			}
			if err := request.BindVerifiedImageArtifacts("UNIFIED_ASYNC", test.artifacts); err == nil {
				t.Fatal("conflicting or invalid image metadata was accepted")
			}
		})
	}
}

func TestBindVerifiedImageArtifactsAllowsPendingIntakeMetadata(t *testing.T) {
	t.Parallel()
	request := verifiedImageBindingRequest(t)
	request.Inputs[0].MediaType = "image/unknown"
	request.ImageContract.Assets[0].MediaType = "image/unknown"
	request.Mask.MediaType = "image/unknown"
	request.ImageContract.Assets[1].MediaType = "image/unknown"
	if err := request.BindVerifiedImageArtifacts("UNIFIED_ASYNC", []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/png"}}); err != nil {
		t.Fatalf("partial admission metadata rejected pending URL mask: %v", err)
	}
	if request.Inputs[0].MediaType != "image/png" || request.Mask.MediaType != "image/unknown" || request.ImageContract.Assets[1].MediaType != "image/unknown" {
		t.Fatalf("partial hydration fabricated or lost metadata: %+v", request)
	}
}

func TestBindPreparedImageArtifactsRequiresVerifiedMembershipForEveryURL(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		artifacts []VerifiedImageArtifact
	}{
		{name: "no verified metadata"},
		{name: "declared MIME is not proof", artifacts: []VerifiedImageArtifact{{ArtifactID: "unrelated", MediaType: "image/png"}}},
		{name: "URL mask missing evidence", artifacts: []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/png"}}},
		{name: "URL source missing evidence", artifacts: []VerifiedImageArtifact{{ArtifactID: "mask", MediaType: "image/png"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := verifiedImageBindingRequest(t)
			if err := request.BindPreparedImageArtifacts("UNIFIED_ASYNC", test.artifacts); err == nil {
				t.Fatal("prepared URL input was accepted without byte-verified identity")
			}
		})
	}
	request := verifiedImageBindingRequest(t)
	if err := request.BindPreparedImageArtifacts("UNIFIED_ASYNC", []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/png"}, {ArtifactID: "mask", MediaType: "image/png"}}); err != nil {
		t.Fatalf("fully verified URL input/mask rejected: %v", err)
	}
}

func TestBindImageArtifactsPreservesNativeProviderFiles(t *testing.T) {
	t.Parallel()
	request := imageRequestForTest()
	request.Operation = OperationEdit
	request.NativeRequest = &ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"images":[{"file_id":"file-provider-owned"}]}`)}
	before := request.NativeRequest.Clone()
	if err := request.BindPreparedImageArtifacts("OPENAI", []VerifiedImageArtifact{{ArtifactID: "unrelated-host-artifact", MediaType: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, request.NativeRequest) || request.ImageContract != nil || len(request.Inputs) != 0 {
		t.Fatalf("provider-owned file reference was rewritten: %+v", request)
	}
}

func TestBindImageArtifactsPreservesScopedProviderContractAssets(t *testing.T) {
	t.Parallel()
	request := verifiedImageBindingRequest(t)
	request.ImageContract.Assets[0].Source = ic.AssetSource{Kind: "provider_ref", Provider: "openai", ScopeID: "provider-credential-scope", Reference: "file-provider-owned"}
	request.ImageContract.Assets[0].MediaType = "image/jpeg"
	before := request.ImageContract.Assets[0]
	if err := request.BindPreparedImageArtifacts("UNIFIED_ASYNC", []VerifiedImageArtifact{{ArtifactID: "source", MediaType: "image/png"}, {ArtifactID: "mask", MediaType: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, request.ImageContract.Assets[0]) {
		t.Fatalf("scoped provider asset changed: before=%+v after=%+v", before, request.ImageContract.Assets[0])
	}
}

func verifiedImageBindingRequest(t *testing.T) Request {
	t.Helper()
	request := Request{Kind: KindImage, Operation: OperationEdit, PublicModelID: "image", Prompt: "edit image",
		Output: OutputOptions{Count: 1}, Inputs: []ArtifactReference{{ArtifactID: "source", MediaType: "image/png", SourceFormat: "URL"}},
		Mask: &ArtifactReference{ArtifactID: "mask", MediaType: "image/png", SourceFormat: "URL"}}
	bindImageForTest(t, &request, "UNIFIED_ASYNC")
	return request
}
