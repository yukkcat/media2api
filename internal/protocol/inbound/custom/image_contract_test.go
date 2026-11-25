package custom

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func editClientTemplate(t *testing.T) *Template {
	t.Helper()
	raw, err := os.ReadFile("../../../../docs/examples/image-ir-edit-client.json")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(tpl.Definition())
	if err != nil {
		t.Fatal(err)
	}
	tpl, err = CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

func editClientBody(t *testing.T, extra string) map[string]any {
	t.Helper()
	raw := `{"model":"public-image","description":"combine the images","amount":2,"images":[{"artifact_id":"art-first","media_type":"image/png","role":"source"},{"artifact_id":"art-second","media_type":"image/png","role":"reference"}]` + extra + `}`
	value, err := decodeJSONValue([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return value.(map[string]any)
}

func TestImageEditClientMapsOrderedImagesOptionalConstraintsAndResults(t *testing.T) {
	tpl := editClientTemplate(t)
	body := editClientBody(t, `,"output":{"geometry":{"mode":"constrained","pixels":{"width":1024,"height":512}},"media_type":"image/png","background":"transparent"},"generation":{"seed":{"mode":"fixed","value":"18446744073709551615"}}`)
	command, err := tpl.MapRequest(body, "edit-1")
	if err != nil {
		t.Fatal(err)
	}
	r := command.CanonicalRequest
	c := r.ImageContract
	if c == nil || r.Output.Count != 2 || r.Output.Width != 1024 || r.Prompt != "combine the images" || c.Generation.Seed.Value != "18446744073709551615" || c.Output.TextMode != nil {
		t.Fatalf("lost request fields: %+v", r)
	}
	for i, id := range []string{"art-first", "art-second"} {
		if c.Assets[i].Source.ArtifactID != id || c.Bindings[i].ID != id || c.Messages[0].Parts[i+1].BindingID != id || r.Inputs[i].ArtifactID != id {
			t.Fatalf("image order changed: %+v", c)
		}
	}
	result := &ic.Result{SchemaVersion: ic.ResultVersion, Kind: "image", Outcome: "complete", ProviderRequestID: "supplier-123", Groups: []ic.ResultGroup{{ID: "g0", Kind: "independent", Parts: []ic.ResultPart{{Type: "image", AssetID: "out-1", Role: "final"}}}}}
	rendered, err := tpl.Render(PhaseSucceeded, jobcontrol.Job{Result: &media.Result{ImageContract: result}}, []jobcontrol.Artifact{{ID: "out-1", MediaType: "image/png", Bytes: []byte("result")}}, "req-1")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(rendered, &got); err != nil {
		t.Fatal(err)
	}
	if got["outcome"] != "complete" || got["request_id"] != "supplier-123" || len(got["groups"].([]any)) != 1 || !strings.Contains(string(rendered), "cmVzdWx0") {
		t.Fatalf("lost result subfields: %s", rendered)
	}
}

func TestImageClientOptionalOnlyOmitsAbsence(t *testing.T) {
	tpl := editClientTemplate(t)
	if _, err := tpl.MapRequest(editClientBody(t, ""), ""); err != nil {
		t.Fatalf("absent optional: %v", err)
	}
	for _, value := range []string{"null", "false", "0", `""`} {
		if _, err := tpl.MapRequest(editClientBody(t, `,"output":{"media_type":`+value+`}`), ""); err == nil {
			t.Fatalf("invalid present %s was silently omitted", value)
		}
	}
	node, err := compileImageRequest(RequestMapping{ImageContract: json.RawMessage(`{"optional":{"$omit_if_missing":{"$ref":"input.value"}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{nil, false, json.Number("0"), ""} {
		got, _, err := node.eval(&renderContext{inbound: map[string]any{"value": value}})
		if err != nil {
			t.Fatal(err)
		}
		if actual, exists := got.(map[string]any)["optional"]; !exists || actual != value {
			t.Fatalf("present value lost: %v -> %v", value, got)
		}
	}
}

func TestImageClientMappingRejectsInvalidCollectionsAndScope(t *testing.T) {
	tpl := editClientTemplate(t)
	for _, name := range []string{"missing", "not_array", "missing_item", "too_many", "duplicate", "concat_limit"} {
		t.Run(name, func(t *testing.T) {
			body := editClientBody(t, "")
			switch name {
			case "missing":
				delete(body, "images")
			case "not_array":
				body["images"] = map[string]any{}
			case "missing_item":
				delete(body["images"].([]any)[0].(map[string]any), "artifact_id")
			case "duplicate":
				body["images"].([]any)[1] = body["images"].([]any)[0]
			case "too_many", "concat_limit":
				n := 65
				if name == "concat_limit" {
					n = 64
				}
				items := make([]any, n)
				for i := range items {
					items[i] = body["images"].([]any)[0]
				}
				body["images"] = items
			}
			if _, err := tpl.MapRequest(body, ""); err == nil {
				t.Fatal("accepted invalid image collection")
			}
		})
	}
	for _, raw := range []string{
		`{"$ref":"item.value"}`,
		`{"$for_each":{"path":"input.images","item":{"$for_each":{"path":"input.images","item":{"$ref":"item"}}}}}`,
		`{"$omit_if_missing":{"literal":true}}`,
		`{"$omit_if_empty":{"$ref":"input.value"}}`,
		`{"$concat":[]}`,
	} {
		if _, err := compileImageRequest(RequestMapping{ImageContract: json.RawMessage(raw)}); err == nil {
			t.Fatalf("accepted unsafe mapping %s", raw)
		}
	}
	node, err := compileImageRequest(RequestMapping{ImageContract: json.RawMessage(`{"$concat":[{"$ref":"input.images"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = node.eval(&renderContext{inbound: map[string]any{"images": "bad"}}); err == nil {
		t.Fatal("concat accepted scalar")
	}
}

func decodeImageContractGeometry(t *testing.T, geometry any) (ic.Request, error) {
	t.Helper()
	value := map[string]any{
		"schema_version": ic.RequestVersion,
		"kind":           "image",
		"operation":      "generate",
		"model":          "image-demo",
		"messages": []any{map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"type": "text", "text": "draw a lake"}},
		}},
		"output": map[string]any{
			"count":    map[string]any{"mode": "exact", "value": json.Number("1")},
			"geometry": geometry,
		},
	}
	normalized, err := normalizeImageContractValue(value)
	if err != nil {
		return ic.Request{}, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return ic.Request{}, err
	}
	return media.DecodeImageRequest(raw)
}

func TestImageClientGeometryShorthandEntersVersionedIntermediateState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		geometry   any
		ratio      string
		resolution string
		pixels     *ic.Pixels
	}{
		{name: "aspect and image size", geometry: map[string]any{"aspect_ratio": "16:9", "image_size": "2K"}, ratio: "16:9", resolution: "2K"},
		{name: "resolution alias", geometry: map[string]any{"aspect_ratio": "1:1", "resolution": "1K"}, ratio: "1:1", resolution: "1K"},
		{name: "size", geometry: "1536x1024", ratio: "3:2", resolution: "1K", pixels: &ic.Pixels{Width: 1536, Height: 1024}},
		{name: "size star separator", geometry: "3072*2048", ratio: "3:2", resolution: "2K", pixels: &ic.Pixels{Width: 3072, Height: 2048}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contract, err := decodeImageContractGeometry(t, tc.geometry)
			if err != nil {
				t.Fatal(err)
			}
			geometry := contract.Output.Geometry
			if geometry == nil || geometry.Mode != "constrained" || geometry.RatioLabel == nil || geometry.Resolution == nil {
				t.Fatalf("geometry was not normalized: %+v", geometry)
			}
			if geometry.RatioLabel.Value != tc.ratio || geometry.Resolution.Value != tc.resolution {
				t.Fatalf("unexpected profile values: %+v", geometry)
			}
			if tc.pixels != nil && (geometry.OriginalPixels == nil || *geometry.OriginalPixels != *tc.pixels) {
				t.Fatalf("original size was not preserved: %+v", geometry)
			}
		})
	}
}

func TestImageClientGeometryShorthandRejectsContradictions(t *testing.T) {
	for _, geometry := range []any{
		map[string]any{"size": "1536x1024", "pixels": map[string]any{"width": json.Number("1024"), "height": json.Number("1024")}},
		map[string]any{"aspect_ratio": "16:9", "ratio_label": map[string]any{"profile": "media2api.image.geometry", "version": "1.0.0", "value": "1:1"}},
		map[string]any{"image_size": "1K", "resolution": "2K"},
		map[string]any{"mode": "auto", "aspect_ratio": "16:9"},
		"not-a-size",
		map[string]any{"aspect_ratio": "0:16"},
	} {
		if _, err := decodeImageContractGeometry(t, geometry); err == nil {
			t.Fatalf("accepted contradictory or invalid geometry: %#v", geometry)
		}
	}
}
