package postgres

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/media"
)

func TestNativeCompletionDocumentRoundTripWithNoImages(t *testing.T) {
	native := &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"text":"No image"}]}}]}`)}
	handoff := artifactCompletionHandoffDocument{SchemaVersion: artifactCompletionHandoffSchemaVersion, Manifest: artifact.CompletionManifest{NativeResponse: native}}
	encoded, err := json.Marshal(handoff)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeArtifactCompletionHandoffDocument(encoded, media.KindImage)
	if err != nil {
		t.Fatal(err)
	}
	document, err := completionDocumentFromHandoff(decoded)
	if err != nil {
		t.Fatal(err)
	}
	result := resultFromManifest(document.Manifest, "", nil, "")
	document.Result = &result
	encoded, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := decodeArtifactCompletionDocument(encoded, media.KindImage)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Result == nil || !reflect.DeepEqual(recovered.Result.NativeResponse, native) {
		t.Fatalf("native response was lost: %+v", recovered)
	}
	result.NativeResponse.Body[0] = ' '
	if document.Manifest.NativeResponse.Body[0] != '{' {
		t.Fatal("final result aliases manifest metadata")
	}
}

func TestNativeRequestCodecPreservesBodyAndInputBindings(t *testing.T) {
	request := media.Request{
		RequestID: "req_" + testULID,
		Kind:      media.KindImage, Operation: media.OperationEdit,
		PublicModelID: "image", Prompt: "edit", Output: media.OutputOptions{Count: 1},
		Inputs: []media.ArtifactReference{{ArtifactID: "art_" + testULID}},
		NativeRequest: &media.ProtocolPayload{
			Protocol: "GEMINI", Stream: true,
			Body:   json.RawMessage(`{"contents":[{"parts":[{"inlineData":{"data":""}}]}],"generationConfig":{"seed":9007199254740993}}`),
			Images: []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/inlineData/data", Index: 0}},
		},
	}
	encoded, links, err := encodeCanonicalRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeCanonicalRequest(encoded, testULID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || !reflect.DeepEqual(decoded.NativeRequest, request.NativeRequest) {
		t.Fatalf("native request or input bindings lost during persistence: %+v", decoded)
	}
	decoded.NativeRequest.Body[0] = ' '
	decoded.NativeRequest.Images[0].Index = 1
	if request.NativeRequest.Body[0] != '{' || request.NativeRequest.Images[0].Index != 0 {
		t.Fatal("decoded native request aliases accepted request")
	}
}
