package custom

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestImageTemplateSemanticsRespectMappingAndFixedProjection(t *testing.T) {
	tpl := editClientTemplate(t)
	definition := tpl.Definition()
	var root map[string]any
	if err := json.Unmarshal(definition.Request.ImageContract, &root); err != nil {
		t.Fatal(err)
	}
	output := root["output"].(map[string]any)
	output["media_type"] = map[string]any{"$omit_if_missing": map[string]any{"$enum": map[string]any{"ref": "input.format", "cases": []any{map[string]any{"from": "png", "to": "image/png"}, map[string]any{"from": "jpeg", "to": "image/jpeg"}}}}}
	definition.Request.ImageContract, _ = json.Marshal(root)
	tpl, err := Compile(definition)
	if err != nil {
		t.Fatal(err)
	}
	command, err := tpl.MapRequest(editClientBody(t, ""), "semantics")
	if err != nil {
		t.Fatal(err)
	}
	s := command.CanonicalRequest.ImageSemantics
	if s == nil || !s.Count || s.Formats != media.FormatPNG|media.FormatJPEG || s.Delivery {
		t.Fatalf("template did not capture optional mapped formats and fixed response: %+v", s)
	}
	output["count"] = map[string]any{"mode": "auto"}
	delete(output, "media_type")
	definition.Request.ImageContract, _ = json.Marshal(root)
	tpl, err = Compile(definition)
	if err != nil {
		t.Fatal(err)
	}
	command, err = tpl.MapRequest(editClientBody(t, ""), "semantics")
	if err != nil {
		t.Fatal(err)
	}
	if s = command.CanonicalRequest.ImageSemantics; s == nil || *s != (media.ImageSemantics{Base64Result: true}) {
		t.Fatalf("constant auto count invented a client quantity control: %+v", s)
	}
}

func TestImageTemplateSemanticsMarksFixedURLProjection(t *testing.T) {
	tpl := mustTemplate(t, ModeSync, ProjectionURL, json.RawMessage(`{
		"images":{"$for_each":{"path":"job.result.artifacts","item":{"url":{"$ref":"artifact.url"}}}}
	}`))
	command, err := tpl.MapRequest(map[string]any{"model": "image-pro", "prompt": "draw"}, "semantics-url")
	if err != nil {
		t.Fatal(err)
	}
	if command.CanonicalRequest.ImageSemantics == nil || !command.CanonicalRequest.ImageSemantics.URLResult || command.CanonicalRequest.ImageSemantics.Delivery {
		t.Fatalf("fixed URL response did not mark URLResult: %+v", command.CanonicalRequest.ImageSemantics)
	}
}
