package plugin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentationEmptyCollectionsMatchWireSchema(t *testing.T) {
	doc := &Documentation{SchemaVersion: "v1", Summary: "Guide", Audience: "Callers"}
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"overview", "models", "operations", "examples"} {
		if !strings.Contains(string(encoded), `"`+field+`":[]`) {
			t.Fatalf("required %s is not an array: %s", field, encoded)
		}
	}
	if strings.Contains(string(encoded), `"support"`) {
		t.Fatalf("redundant support collection was serialized: %s", encoded)
	}
	for _, body := range []DocBody{{Kind: "json", Payload: map[string]any{}}, {Kind: "multipart", Fields: map[string]any{}}} {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if body.Kind == "json" && (string(encoded) != `{"kind":"json","payload":{}}`) {
			t.Fatalf("empty JSON body = %s", encoded)
		}
		if body.Kind == "multipart" && (string(encoded) != `{"kind":"multipart","fields":{},"files":[]}`) {
			t.Fatalf("empty multipart body = %s", encoded)
		}
	}
}

func documentationFixture() *Documentation {
	return &Documentation{
		SchemaVersion: "v1", Summary: "Image API", Audience: "Media2API",
		Overview: []DocField{{Name: "Model", Value: "{{model}} supports {{format}}"}},
		Models: []DocModel{{ID: "image-one", Label: "Image One", Facts: map[string]string{"format": "PNG"}, Controls: []DocControl{
			{ID: "quality", Label: "Quality", Default: "auto", Options: []DocOption{{Value: "auto", Label: "Automatic"}, {Value: "high", Label: "High"}}},
			{ID: "size", Label: "Size", Default: "1024x1024", Options: []DocOption{{Value: "1024x1024", Label: "Square"}}, DependsOn: "quality", OptionLabels: map[string]map[string]string{"auto": {"1024x1024": "Standard"}}, SizeRules: &DocSizeRules{Multiple: 16, MaxEdge: 4096, MinPixels: 1024, MaxPixels: 16777216, MaxAspectRatio: 4}},
		}, Notes: []string{"Plain text note"}}},
		Operations: []DocOperation{{ID: "generate", Label: "Generate", Fields: []DocField{{Name: "model", Value: "{{model}}"}}}},
		Examples: []DocExample{{ID: "generate", Label: "Generate", Request: DocRequest{
			Endpoint: "https://your-media2api.example.com/v1/models/{{model}}:generate", Headers: map[string]string{"Authorization": "Bearer API_KEY"},
			Body: DocBody{Kind: "json", Payload: map[string]any{"model": "image-one", "quality": "auto", "inputs": []any{map[string]any{"data": "IMAGE_BASE64"}}}, InlineImages: []DocInlineImage{{File: "input.png", Path: []any{"inputs", 0, "data"}}}},
		}, Bindings: []DocBinding{{Source: "model", Target: "body", Path: []string{"model"}}, {Source: "quality", Target: "body", Path: []string{"quality"}, OmitValues: []string{"auto"}}}, Response: map[string]any{"data": []any{map[string]any{"b64_json": "BASE64"}}}, ResponseNote: "Decode the returned image.", ResponseImages: &DocResponseImages{Path: []string{"data", "*"}, DataField: "b64_json", MimeType: "image/png"}}},
		Links: []DocLink{{Label: "Reference", URL: "https://example.com/api"}},
	}
}

func TestDocumentationValidation(t *testing.T) {
	manifest := validManifest("docs", PluginKindClient)
	if err := manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	manifest.Documentation = documentationFixture()
	if err := manifest.Validate(); err != nil {
		t.Fatalf("valid documentation: %v", err)
	}
	cases := map[string]func(*Documentation){
		"unsupported version":   func(d *Documentation) { d.SchemaVersion = "v2" },
		"unknown template fact": func(d *Documentation) { d.Summary = "{{missing}}" },
		"missing version":       func(d *Documentation) { d.SchemaVersion = "" },
		"oversized document": func(d *Documentation) {
			for i := 0; i < 10; i++ {
				d.Overview = append(d.Overview, DocField{Name: "field", Value: strings.Repeat("x", 16000)})
			}
		},
		"oversized string":          func(d *Documentation) { d.Summary = strings.Repeat("a", 16385) },
		"invalid UTF8":              func(d *Documentation) { d.Summary = string([]byte{0xff}) },
		"opaque example pointer":    func(d *Documentation) { value := "mutable"; d.Examples[0].Response["hidden"] = &value },
		"control character":         func(d *Documentation) { d.Summary = "a\x00b" },
		"too many models":           func(d *Documentation) { d.Models = make([]DocModel, 65) },
		"too many examples":         func(d *Documentation) { d.Examples = make([]DocExample, 33) },
		"duplicate model":           func(d *Documentation) { d.Models = append(d.Models, d.Models[0]) },
		"duplicate control":         func(d *Documentation) { d.Models[0].Controls = append(d.Models[0].Controls, d.Models[0].Controls[0]) },
		"unknown default":           func(d *Documentation) { d.Models[0].Controls[0].Default = "missing" },
		"unknown dependency":        func(d *Documentation) { d.Models[0].Controls[1].DependsOn = "missing" },
		"invalid size rules":        func(d *Documentation) { d.Models[0].Controls[1].SizeRules.Multiple = 0 },
		"unsupported body kind":     func(d *Documentation) { d.Examples[0].Request.Body.Kind = "script" },
		"script link":               func(d *Documentation) { d.Links[0].URL = "javascript:alert(1)" },
		"non-HTTPS endpoint":        func(d *Documentation) { d.Examples[0].Request.Endpoint = "http://example.com/api" },
		"templated endpoint host":   func(d *Documentation) { d.Examples[0].Request.Endpoint = "https://{{model}}/api" },
		"executable template":       func(d *Documentation) { d.Summary = "{{ process.exit() }}" },
		"unknown binding source":    func(d *Documentation) { d.Examples[0].Bindings[0].Source = "missing" },
		"unknown binding target":    func(d *Documentation) { d.Examples[0].Bindings[0].Target = "endpoint" },
		"empty binding path":        func(d *Documentation) { d.Examples[0].Bindings[0].Path = nil },
		"nonexistent binding path":  func(d *Documentation) { d.Examples[0].Bindings[0].Path = []string{"missing", "model"} },
		"prototype binding path":    func(d *Documentation) { d.Examples[0].Bindings[0].Path = []string{"__proto__"} },
		"invalid image path":        func(d *Documentation) { d.Examples[0].ResponseImages.DataField = "x.__proto__.y" },
		"invalid inline image path": func(d *Documentation) { d.Examples[0].Request.Body.InlineImages[0].Path[1] = -1 },
		"header injection":          func(d *Documentation) { d.Examples[0].Request.Headers["Authorization"] = "Bearer KEY\nInjected: value" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			invalid := CloneManifest(manifest)
			mutate(invalid.Documentation)
			if err := invalid.Validate(); err == nil {
				t.Fatal("invalid documentation was accepted")
			}
		})
	}
}

func TestDocumentationMultipart(t *testing.T) {
	doc := documentationFixture()
	doc.Examples[0].Request.Body = DocBody{Kind: "multipart", Fields: map[string]any{"model": "image-one", "quality": "auto", "n": 1}, Files: []DocFile{{Field: "image[]", File: "input.png", MimeType: "image/png"}}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	doc.Examples[0].Request.Body.Fields["n"] = []any{1}
	if err := doc.Validate(); err == nil {
		t.Fatal("multipart accepted nested fields")
	}
}

func TestDocumentationHTTPMethodsAndBodylessLifecycle(t *testing.T) {
	for _, method := range []string{"", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "GET", "HEAD"} {
		t.Run("valid "+method, func(t *testing.T) {
			doc := documentationFixture()
			doc.Examples[0].Request.Method = method
			doc.Examples[0].Request.Body = DocBody{Kind: "none"}
			doc.Examples[0].Bindings = nil
			if err := doc.Validate(); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(doc.Examples[0].Request.Body)
			if err != nil || string(encoded) != `{"kind":"none"}` {
				t.Fatalf("bodyless wire representation = %s, error = %v", encoded, err)
			}
		})
	}
	for name, mutate := range map[string]func(*DocExample){
		"unsupported method": func(e *DocExample) { e.Request.Method = "TRACE" },
		"lowercase method":   func(e *DocExample) { e.Request.Method = "get" },
		"GET body":           func(e *DocExample) { e.Request.Method = "GET" },
		"HEAD body":          func(e *DocExample) { e.Request.Method = "HEAD" },
		"bodyless payload": func(e *DocExample) {
			e.Request.Body = DocBody{Kind: "none", Payload: map[string]any{}}
			e.Bindings = nil
		},
		"bodyless fields": func(e *DocExample) {
			e.Request.Body = DocBody{Kind: "none", Fields: map[string]any{}}
			e.Bindings = nil
		},
		"bodyless files": func(e *DocExample) {
			e.Request.Body = DocBody{Kind: "none", Files: []DocFile{{Field: "image", File: "image.png", MimeType: "image/png"}}}
			e.Bindings = nil
		},
		"bodyless inline images": func(e *DocExample) {
			e.Request.Body = DocBody{Kind: "none", InlineImages: []DocInlineImage{{File: "image.png", Path: []any{"image"}}}}
			e.Bindings = nil
		},
		"bodyless body binding": func(e *DocExample) { e.Request.Body = DocBody{Kind: "none"} },
	} {
		t.Run(name, func(t *testing.T) {
			doc := documentationFixture()
			mutate(&doc.Examples[0])
			if err := doc.Validate(); err == nil {
				t.Fatal("invalid lifecycle example was accepted")
			}
		})
	}
}

func TestDocumentationBindingsAreRenderable(t *testing.T) {
	fixture := func() *Documentation {
		doc := documentationFixture()
		doc.Models[0].Controls = []DocControl{{ID: "count", Label: "Count", Default: "1", Options: []DocOption{{Value: "1", Label: "One"}, {Value: "2", Label: "Two"}}}}
		doc.Examples[0].Request.Body.Payload["count"] = 1
		doc.Examples[0].Bindings = []DocBinding{{Source: "count", Target: "body", Path: []string{"count"}}}
		return doc
	}
	if err := fixture().Validate(); err != nil {
		t.Fatalf("valid numeric binding: %v", err)
	}
	cases := map[string]struct {
		mutate func(*Documentation)
		want   string
	}{
		"model source without models": {func(d *Documentation) {
			d.Models = nil
			d.Overview = nil
			d.Examples[0].Bindings = []DocBinding{{Source: "model", Target: "body", Path: []string{"model"}}}
		}, "requires a model"},
		"object target":  {func(d *Documentation) { d.Examples[0].Request.Body.Payload["count"] = map[string]any{"model": "demo"} }, "target must be a string or number"},
		"array target":   {func(d *Documentation) { d.Examples[0].Request.Body.Payload["count"] = []any{1} }, "target must be a string or number"},
		"boolean target": {func(d *Documentation) { d.Examples[0].Request.Body.Payload["count"] = true }, "target must be a string or number"},
		"null target":    {func(d *Documentation) { d.Examples[0].Request.Body.Payload["count"] = nil }, "target must be a string or number"},
		"nonnumeric alternative": {func(d *Documentation) {
			d.Models[0].Controls[0].Options[1].Value = "auto"
		}, "must be a finite number"},
		"empty alternative": {func(d *Documentation) {
			d.Models[0].Controls[0].Options[1].Value = " "
		}, "must be a finite number"},
		"infinite alternative": {func(d *Documentation) {
			d.Models[0].Controls[0].Options[1].Value = "Infinity"
		}, "must be a finite number"},
		"NaN alternative": {func(d *Documentation) {
			d.Models[0].Controls[0].Options[1].Value = "NaN"
		}, "must be a finite number"},
		"overflow alternative": {func(d *Documentation) {
			d.Models[0].Controls[0].Options[1].Value = "1e999"
		}, "must be a finite number"},
		"alternate model id": {func(d *Documentation) {
			d.Models[0].ID = "1"
			d.Models = append(d.Models, DocModel{ID: "demo", Label: "Demo", Facts: d.Models[0].Facts})
			d.Examples[0].Bindings[0].Source = "model"
		}, "must be a finite number"},
		"custom dimensions": {func(d *Documentation) {
			d.Models[0].Controls[0].SizeRules = &DocSizeRules{Multiple: 16, MaxEdge: 4096, MinPixels: 1024, MaxPixels: 16777216, MaxAspectRatio: 4}
		}, "custom size control cannot bind a numeric target"},
		"duplicate binding": {func(d *Documentation) {
			d.Examples[0].Bindings = append(d.Examples[0].Bindings, d.Examples[0].Bindings[0])
		}, "duplicate binding path"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			doc := fixture()
			test.mutate(doc)
			if err := doc.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v; want %q", err, test.want)
			}
		})
	}
	t.Run("omit nonnumeric option", func(t *testing.T) {
		doc := fixture()
		doc.Models[0].Controls[0].Options[1].Value = "auto"
		doc.Examples[0].Bindings[0].OmitValues = []string{"auto"}
		if err := doc.Validate(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("same path in separate targets", func(t *testing.T) {
		doc := fixture()
		doc.Examples[0].Response["count"] = 1
		doc.Examples[0].Bindings = append(doc.Examples[0].Bindings, DocBinding{Source: "count", Target: "response", Path: []string{"count"}})
		if err := doc.Validate(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDocumentationSnapshotsDeepCopyAllNestedData(t *testing.T) {
	manifest := validManifest("docs", PluginKindClient)
	manifest.Capabilities = []string{"image.generate"}
	manifest.Documentation = documentationFixture()
	want := CloneManifest(manifest)
	snapshot, err := NewCatalogSnapshot([]Manifest{manifest})
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(m Manifest) {
		m.Capabilities[0] = "mutated"
		d := m.Documentation
		d.Overview[0].Value = "mutated"
		d.Models[0].Facts["format"] = "mutated"
		d.Models[0].Notes[0] = "mutated"
		d.Models[0].Controls[0].Options[0].Label = "mutated"
		d.Models[0].Controls[1].OptionLabels["auto"]["1024x1024"] = "mutated"
		d.Models[0].Controls[1].SizeRules.Multiple = 1
		d.Operations[0].Fields[0].Value = "mutated"
		d.Examples[0].Request.Headers["Authorization"] = "mutated"
		d.Examples[0].Request.Body.Payload["inputs"].([]any)[0].(map[string]any)["data"] = "mutated"
		d.Examples[0].Request.Body.InlineImages[0].Path[0] = "mutated"
		d.Examples[0].Bindings[0].Path[0] = "mutated"
		d.Examples[0].Bindings[1].OmitValues[0] = "mutated"
		d.Examples[0].Response["data"].([]any)[0].(map[string]any)["b64_json"] = "mutated"
		d.Examples[0].ResponseImages.Path[0] = "mutated"
		d.Links[0].URL = "mutated"
	}
	mutate(manifest)
	got, ok := snapshot.Lookup(want.Key)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatal("snapshot retained caller documentation storage")
	}
	mutate(got)
	mutate(snapshot.Manifests()[0])
	got, _ = snapshot.Lookup(want.Key)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("snapshot exposed documentation storage")
	}
}
