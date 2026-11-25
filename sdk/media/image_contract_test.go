package media

import (
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestImageResultRequiresVerifiedArtifactMetadata(t *testing.T) {
	size := int64(12)
	result := Result{Artifacts: []Artifact{{ArtifactID: "art-1", MediaType: "image/png", SizeBytes: size, Width: 2, Height: 3}}, ImageContract: &ic.Result{SchemaVersion: ic.ResultVersion, Kind: "image", Outcome: "complete", Assets: []ic.Asset{{ID: "output", Source: ic.AssetSource{Kind: "artifact", ArtifactID: "art-1"}, MediaType: "image/png", SizeBytes: &size, Pixels: &ic.Pixels{Width: 2, Height: 3}}}, Groups: []ic.ResultGroup{{ID: "batch", Kind: "independent", Parts: []ic.ResultPart{{Type: "image", AssetID: "output", Role: "final"}}}}}}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"foreign", "mime", "size", "pixels"} {
		copy := result.Clone()
		switch name {
		case "foreign":
			copy.ImageContract.Assets[0].Source.ArtifactID = "foreign"
		case "mime":
			copy.ImageContract.Assets[0].MediaType = "image/jpeg"
		case "size":
			*copy.ImageContract.Assets[0].SizeBytes = 99
		case "pixels":
			copy.ImageContract.Assets[0].Pixels.Width = 99
		}
		if err := copy.Validate(); err == nil {
			t.Fatalf("accepted %s", name)
		}
		if err := result.Validate(); err != nil {
			t.Fatalf("clone mutated original: %v", err)
		}
	}
}
