package postgres

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestCanonicalRequestPersistenceRetainsTransportIntentAndExtras(t *testing.T) {
	request := media.Request{
		RequestID: "req_" + testULID, Kind: media.KindImage, Operation: media.OperationEdit,
		PublicModelID: "image", Prompt: "boat", Output: media.OutputOptions{Count: 1},
		RequestedDelivery: "URL",
		SynchronousOutput: true,
		ImageSemantics:    &media.ImageSemantics{Count: true, CountDefaulted: true, Formats: media.FormatPNG | media.FormatJPEG, Delivery: true},
		Inputs:            []media.ArtifactReference{{ArtifactID: "art_" + testULID, MediaType: "image/webp", SourceFormat: "URL"}},
		Mask:              &media.ArtifactReference{ArtifactID: "art_" + testULID, MediaType: "image/png", SourceFormat: "BASE64"},
		ExtraParameters: &media.ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{
			"seed": json.RawMessage(`9007199254740993`),
			"hint": json.RawMessage(`{"strength":0.1234567890123456789}`),
		}},
	}
	encoded, _, err := encodeCanonicalRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeCanonicalRequest(encoded, testULID)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.SynchronousOutput != request.SynchronousOutput || !reflect.DeepEqual(decoded.ImageSemantics, request.ImageSemantics) || decoded.RequestedDelivery != request.RequestedDelivery || !reflect.DeepEqual(decoded.Inputs, request.Inputs) || !reflect.DeepEqual(decoded.Mask, request.Mask) || !reflect.DeepEqual(decoded.ExtraParameters, request.ExtraParameters) {
		t.Fatalf("persisted request lost metadata: %+v", decoded)
	}
	decoded.ExtraParameters.Fields["seed"][0] = '1'
	if string(request.ExtraParameters.Fields["seed"]) != "9007199254740993" {
		t.Fatal("decoded parameters alias the original request")
	}
}

func TestImageContractPersistenceRejectsUnknownFieldsAndRevision(t *testing.T) {
	r := media.Request{RequestID: "req_" + testULID, Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image", Prompt: "boat", Output: media.OutputOptions{Count: 1}}
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	encoded, _, err := encodeCanonicalRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeCanonicalRequest(encoded, testULID)
	if err != nil || decoded.ImageContract == nil {
		t.Fatalf("decode: %v", err)
	}
	for _, data := range [][]byte{
		bytes.Replace(encoded, []byte(`"messages":`), []byte(`"unknown_field":true,"messages":`), 1),
		bytes.Replace(encoded, []byte(media.ImageCodecRevision), []byte("image-codecs/unknown"), 1),
	} {
		if _, err = decodeCanonicalRequest(data, testULID); err == nil {
			t.Fatal("unsupported persisted contract was replayed")
		}
	}
}

func TestImageContractPersistencePreservesAdmittedLargeSignature(t *testing.T) {
	signature := strings.Repeat("s", 2<<20)
	body, err := json.Marshal(map[string]any{"contents": []any{map[string]any{
		"role": "user", "parts": []any{map[string]any{"text": "draw", "thoughtSignature": signature}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	request := media.Request{
		RequestID: "req_" + testULID, Kind: media.KindImage, Operation: media.OperationGenerate,
		PublicModelID: "image", Prompt: "draw", Output: media.OutputOptions{Count: 1},
		NativeRequest: &media.ProtocolPayload{Protocol: "GEMINI", Body: body},
	}
	if err := request.BindImageContract("GEMINI"); err != nil || request.ImageContract == nil {
		t.Fatalf("bind admitted request: %v", err)
	}
	encoded, _, err := encodeCanonicalRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeCanonicalRequest(encoded, testULID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.ImageContract, request.ImageContract) || !bytes.Equal(decoded.NativeRequest.Body, request.NativeRequest.Body) {
		t.Fatal("persisted request lost admitted native metadata")
	}
}

func TestResultFromManifestRetainsCustomImageTarget(t *testing.T) {
	target := &media.ImageTargetEvidence{
		CodecRevision:    media.ImageCodecRevision,
		TemplateRevision: "custom-image/rev-1",
		Output:           ic.Output{Count: ic.Count{Mode: "auto"}},
	}
	result := resultFromManifest(artifactapp.CompletionManifest{ImageTarget: target}, "", nil, "CUSTOM")
	if result.ImageTarget == nil || result.ImageTarget.Output.Count.Mode != "auto" || result.ImageTarget.TemplateRevision != target.TemplateRevision {
		t.Fatalf("rebuilt result lost image target: %+v", result.ImageTarget)
	}
	target.Output.Count.Mode = "exact"
	if result.ImageTarget.Output.Count.Mode != "auto" {
		t.Fatal("rebuilt result aliases persisted evidence")
	}
}
