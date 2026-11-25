package postgres

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

const testULID = "01J6FH8K9M7N2Q4R6S8T0V1W3X"

func TestDatabaseIDRoundTrip(t *testing.T) {
	t.Parallel()

	public := "job_" + testULID
	raw, err := databaseID(public, idPrefixJob)
	if err != nil {
		t.Fatalf("databaseID() error = %v", err)
	}
	if raw != testULID {
		t.Fatalf("database ID = %q, want %q", raw, testULID)
	}
	roundTrip, err := publicID(raw, idPrefixJob)
	if err != nil {
		t.Fatalf("publicID() error = %v", err)
	}
	if roundTrip != public {
		t.Fatalf("public ID = %q, want %q", roundTrip, public)
	}
}

func TestDatabaseIDRejectsWrongPrefixAndNonCanonicalULID(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"art_" + testULID, "job_" + "01j6fh8k9m7n2q4r6s8t0v1w3x", "job_short"} {
		if _, err := databaseID(value, idPrefixJob); err == nil {
			t.Fatalf("databaseID(%q) expected error", value)
		}
	}
}

func TestOperatorIDDecodersRequirePublicPrefixes(t *testing.T) {
	t.Parallel()

	tenant, err := DecodeTenantID("ten_" + testULID)
	if err != nil || tenant != testULID {
		t.Fatalf("DecodeTenantID() = %q, %v", tenant, err)
	}
	job, err := DecodeJobID("job_" + testULID)
	if err != nil || job != testULID {
		t.Fatalf("DecodeJobID() = %q, %v", job, err)
	}
	modelRevision, err := DecodeModelRevisionID("mr_" + testULID)
	if err != nil || modelRevision != testULID {
		t.Fatalf("DecodeModelRevisionID() = %q, %v", modelRevision, err)
	}
	if _, err := DecodeTenantID("job_" + testULID); err == nil {
		t.Fatal("DecodeTenantID() accepted a Job ID")
	}
	if _, err := DecodeJobID(testULID); err == nil {
		t.Fatal("DecodeJobID() accepted an unprefixed database ID")
	}
	if _, err := DecodeModelRevisionID("pm_" + testULID); err == nil {
		t.Fatal("DecodeModelRevisionID() accepted a Public Model ID")
	}
}

func TestOperatorIDEncodersAddPublicPrefixes(t *testing.T) {
	t.Parallel()

	channel, err := EncodeChannelID(testULID)
	if err != nil || channel != "chn_"+testULID {
		t.Fatalf("EncodeChannelID() = %q, %v", channel, err)
	}
	credential, err := EncodeCredentialID(testULID)
	if err != nil || credential != "cred_"+testULID {
		t.Fatalf("EncodeCredentialID() = %q, %v", credential, err)
	}
	if _, err := EncodeChannelID("not-a-ulid"); err == nil {
		t.Fatal("EncodeChannelID() accepted an invalid database ID")
	}
	if _, err := EncodeCredentialID("cred_" + testULID); err == nil {
		t.Fatal("EncodeCredentialID() accepted an already-prefixed ID")
	}
}

func TestCanonicalRequestCodecPreservesProviderJSONAndArtifactIDs(t *testing.T) {
	t.Parallel()

	request := media.Request{
		RequestID:     "req_" + testULID,
		Kind:          media.KindImage,
		Operation:     media.OperationEdit,
		PublicModelID: "image-pro",
		Prompt:        "keep precision",
		Inputs:        []media.ArtifactReference{{ArtifactID: "art_" + testULID}},
		Output:        media.OutputOptions{Count: 1},
		ProviderOptions: map[string]json.RawMessage{
			"seed": json.RawMessage("9007199254740993"),
		},
	}
	payload, links, err := encodeCanonicalRequest(request)
	if err != nil {
		t.Fatalf("encodeCanonicalRequest() error = %v", err)
	}
	if len(links) != 1 || links[0].artifactID != testULID {
		t.Fatalf("input links = %+v", links)
	}
	decoded, err := decodeCanonicalRequest(payload, testULID)
	if err != nil {
		t.Fatalf("decodeCanonicalRequest() error = %v", err)
	}
	if string(decoded.ProviderOptions["seed"]) != "9007199254740993" {
		t.Fatalf("provider seed = %s", decoded.ProviderOptions["seed"])
	}
	if decoded.RequestID != request.RequestID || decoded.Inputs[0].ArtifactID != request.Inputs[0].ArtifactID {
		t.Fatalf("decoded request = %+v", decoded)
	}
}
