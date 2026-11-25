package media

import (
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestImageAdmissionProjectsOutputAndCopiesContract(t *testing.T) {
	r := Request{Kind: KindImage, Operation: OperationGenerate, PublicModelID: "image", Prompt: "cat", CountExplicit: true, Output: OutputOptions{Count: 3, Width: 1024, Height: 1024}}
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	got, err := RequestFromImageContract(*r.ImageContract)
	if err != nil {
		t.Fatal(err)
	}
	if got.Output.Count != 3 || got.Output.Width != 1024 || got.Output.Height != 1024 || got.PublicModelID != "image" {
		t.Fatalf("projection: %+v", got)
	}
	*got.ImageContract.Output.Count.Value = 1
	if *r.ImageContract.Output.Count.Value != 3 {
		t.Fatal("shared count")
	}
	c := r.ImageContract.Clone()
	c.Output.Geometry.AspectRatio = &ic.Ratio{Width: 2, Height: 1}
	if _, err := RequestFromImageContract(c); err == nil {
		t.Fatal("contradictory geometry accepted")
	}
}

func TestImageAdmissionRetainsSourceAlsoUsedAsMask(t *testing.T) {
	r := Request{Kind: KindImage, Operation: OperationEdit, PublicModelID: "image", Prompt: "edit", Output: OutputOptions{Count: 1}, Inputs: []ArtifactReference{{ArtifactID: "a", MediaType: "image/png"}, {ArtifactID: "b", MediaType: "image/png"}}}
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	c := r.ImageContract.Clone()
	c.Assets[0], c.Assets[1] = c.Assets[1], c.Assets[0]
	c.Bindings = append(c.Bindings, ic.Binding{ID: "mask", AssetID: "asset-0", Role: "mask", TargetBindingID: "binding-0", Mask: &ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}})
	got, err := RequestFromImageContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Inputs) != 2 || got.Inputs[0].ArtifactID != "a" || got.Inputs[1].ArtifactID != "b" || got.Mask == nil || got.Mask.ArtifactID != "a" {
		t.Fatalf("wrong source order/mask: %+v", got)
	}
	c.Bindings = append(c.Bindings, ic.Binding{ID: "mask2", AssetID: "asset-1", Role: "mask", TargetBindingID: "binding-1", Mask: &ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}})
	if _, err := RequestFromImageContract(c); err == nil {
		t.Fatal("multiple masks admitted")
	}
}
