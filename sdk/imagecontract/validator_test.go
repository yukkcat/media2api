package imagecontract

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

type exampleCorpus struct {
	Extensions []ExtensionDefinition `json:"extensions"`
	Requests   []struct {
		Name    string          `json:"name"`
		Request json.RawMessage `json:"request"`
	} `json:"requests"`
	Results []struct {
		Name   string          `json:"name"`
		Result json.RawMessage `json:"result"`
	} `json:"results"`
}

func corpus(t *testing.T) exampleCorpus {
	t.Helper()
	raw, err := os.ReadFile("testdata/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples exampleCorpus
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	return examples
}

func validator(t *testing.T, definitions ...ExtensionDefinition) *Validator {
	t.Helper()
	v, err := NewValidator(definitions)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func pointer[T any](value T) *T { return &value }

func request() Request {
	return Request{
		SchemaVersion: RequestVersion, Kind: "image", Operation: "generate", Model: "image-demo",
		Messages: []Message{{Role: "user", Parts: []Part{{Type: "text", Text: pointer("一只橘猫")}}}},
		Output:   Output{Count: Count{Mode: "exact", Value: pointer(1)}},
	}
}

func result() Result {
	return Result{
		SchemaVersion: ResultVersion, Kind: "image", Outcome: "complete",
		Assets: []Asset{{ID: "output", Source: AssetSource{Kind: "artifact", ArtifactID: "art_output"}, MediaType: "image/png"}},
		Groups: []ResultGroup{{ID: "group", Kind: "independent", Parts: []ResultPart{{Type: "image", AssetID: "output", Role: "final"}}}},
	}
}

func requireError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("want error containing %q; got %v", part, err)
	}
}

// These are hand-normalized examples, not tests of upstream adapters. Each
// complete intermediate object must validate and survive a Go round trip.
func TestExamplesRoundTrip(t *testing.T) {
	examples := corpus(t)
	v := validator(t, examples.Extensions...)
	for _, example := range examples.Requests {
		t.Run("request/"+example.Name, func(t *testing.T) {
			t.Parallel()
			r, err := v.DecodeRequest(example.Request)
			if err != nil {
				t.Fatal(err)
			}
			assertRoundTrip(t, example.Request, r)
		})
	}
	for _, example := range examples.Results {
		t.Run("result/"+example.Name, func(t *testing.T) {
			t.Parallel()
			r, err := v.DecodeResult(example.Result)
			if err != nil {
				t.Fatal(err)
			}
			assertRoundTrip(t, example.Result, r)
		})
	}
}

func assertRoundTrip(t *testing.T, before []byte, value any) {
	t.Helper()
	after, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	want, err := decodeJSON(before)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeJSON(after)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("round trip changed semantics\nbefore: %s\nafter: %s", before, after)
	}
}

func TestRequestRejectsSemanticLoss(t *testing.T) {
	v := validator(t)
	tests := []struct {
		name string
		edit func(*Request)
		want string
	}{
		{"video kind", func(r *Request) { r.Kind = "video" }, "schema"},
		{"other version", func(r *Request) { r.SchemaVersion = "image.request/latest" }, "schema"},
		{"video operation", func(r *Request) { r.Operation = "extend_video" }, "schema"},
		{"empty model", func(r *Request) { r.Model = " " }, "schema"},
		{"zero count", func(r *Request) { r.Output.Count.Value = pointer(0) }, "schema"},
		{"negative count", func(r *Request) { r.Output.Count.Value = pointer(-1) }, "schema"},
		{"missing exact count", func(r *Request) { r.Output.Count.Value = nil }, "schema"},
		{"auto with count", func(r *Request) { r.Output.Count.Mode = "auto" }, "schema"},
		{"candidates as images", func(r *Request) { r.Output.Count.Mode = "candidate" }, "schema"},
		{"one dimension", func(r *Request) { r.Output.Geometry = &Geometry{Mode: "constrained", Pixels: &Pixels{Width: 1024}} }, "schema"},
		{"auto with dimensions", func(r *Request) {
			r.Output.Geometry = &Geometry{Mode: "auto", Pixels: &Pixels{Width: 1024, Height: 1024}}
		}, "schema"},
		{"empty constraint", func(r *Request) { r.Output.Geometry = &Geometry{Mode: "constrained"} }, "schema"},
		{"conflicting ratio", func(r *Request) {
			r.Output.Geometry = &Geometry{Mode: "constrained", Pixels: &Pixels{Width: 1024, Height: 1024}, AspectRatio: &Ratio{Width: 16, Height: 9}}
		}, "conflict"},
		{"unscoped quality", func(r *Request) { r.Generation = &Generation{Quality: &ProfileValue{Value: "high"}} }, "schema"},
		{"random sentinel is not a seed", func(r *Request) { r.Generation = &Generation{Seed: &Seed{Mode: "fixed", Value: "-1"}} }, "schema"},
		{"seed auto with value", func(r *Request) { r.Generation = &Generation{Seed: &Seed{Mode: "auto", Value: "0"}} }, "schema"},
		{"base64 is not a media type", func(r *Request) { r.Output.MediaType = pointer("base64") }, "schema"},
		{"transparent JPEG", func(r *Request) {
			r.Output.MediaType = pointer("image/jpeg")
			r.Output.Background = pointer("transparent")
		}, "transparency"},
		{"empty prompt", func(r *Request) { r.Messages[0].Parts[0].Text = pointer(" ") }, "user"},
		{"assistant only", func(r *Request) { r.Messages[0].Role = "assistant" }, "user"},
		{"dangling content", func(r *Request) { r.Messages[0].Parts = []Part{{Type: "image", BindingID: "missing"}} }, "unknown binding"},
		{"edit without source", func(r *Request) { r.Operation = "edit" }, "source binding"},
		{"upscale without source", func(r *Request) { r.Operation = "upscale" }, "source binding"},
		{"variation without source", func(r *Request) { r.Operation = "variation" }, "source binding"},
		{"orphan asset", func(r *Request) { r.Assets = result().Assets }, "not used"},
		{"missing provenance target", func(r *Request) {
			r.Provenance = []FieldOrigin{{Path: "/output/quality", Origin: "explicit", SourcePath: pointer("/q")}}
		}, "missing field"},
		{"self provenance", func(r *Request) {
			r.Provenance = []FieldOrigin{{Path: "/provenance", Origin: "derived", Rule: "test@1"}}
		}, "outside provenance"},
		{"default needs rule", func(r *Request) { r.Provenance = []FieldOrigin{{Path: "/output/count", Origin: "client_default"}} }, "schema"},
		{"duplicate provenance", func(r *Request) {
			r.Provenance = []FieldOrigin{{Path: "/output/count", Origin: "explicit", SourcePath: pointer("/n")}, {Path: "/output/count", Origin: "derived", Rule: "rule@1"}}
		}, "duplicate provenance"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := request()
			test.edit(&r)
			requireError(t, v.ValidateRequest(r), test.want)
		})
	}
}

func TestMaskAndAssetRelationships(t *testing.T) {
	examples := corpus(t)
	v := validator(t)
	var raw json.RawMessage
	for _, example := range examples.Requests {
		if example.Name == "openai-mask-edit" {
			raw = example.Request
		}
	}
	if len(raw) == 0 {
		t.Fatal("missing mask example")
	}
	tests := []struct {
		name string
		edit func(*Request)
		want string
	}{
		{"duplicate asset", func(r *Request) { r.Assets = append(r.Assets, r.Assets[0]) }, "duplicate asset"},
		{"duplicate binding", func(r *Request) { r.Bindings = append(r.Bindings, r.Bindings[0]) }, "duplicate binding"},
		{"missing asset", func(r *Request) { r.Bindings[0].AssetID = "missing" }, "unknown asset"},
		{"unused source", func(r *Request) { r.Messages[0].Parts = r.Messages[0].Parts[:1] }, "ordered message parts"},
		{"mask as ordinary input", func(r *Request) {
			r.Messages[0].Parts = append(r.Messages[0].Parts, Part{Type: "image", BindingID: r.Bindings[1].ID})
		}, "not an image content part"},
		{"missing target", func(r *Request) { r.Bindings[1].TargetBindingID = "missing" }, "non-mask binding"},
		{"self target", func(r *Request) { r.Bindings[1].TargetBindingID = r.Bindings[1].ID }, "non-mask binding"},
		{"wrong target pixels", func(r *Request) { r.Assets[1].Pixels.Width = 512 }, "dimensions"},
		{"editable mask during generate", func(r *Request) { r.Operation = "generate" }, "edit operation"},
		{"reference region on source", func(r *Request) { r.Bindings[1].Mask.Purpose = "reference_region" }, "reference target"},
		{"missing mask interpretation", func(r *Request) { r.Bindings[1].Mask = nil }, "schema"},
		{"video asset", func(r *Request) { r.Assets[0].MediaType = "video/mp4" }, "schema"},
		{"video role", func(r *Request) { r.Bindings[0].Role = "first_frame" }, "schema"},
		{"unscoped provider reference", func(r *Request) {
			r.Assets[0].Source = AssetSource{Kind: "provider_ref", Provider: "google", Reference: "files/example"}
		}, "schema"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r, err := v.DecodeRequest(raw)
			if err != nil {
				t.Fatal(err)
			}
			test.edit(&r)
			requireError(t, v.ValidateRequest(r), test.want)
		})
	}
	t.Run("reference mask may select a generation reference", func(t *testing.T) {
		r, err := v.DecodeRequest(raw)
		if err != nil {
			t.Fatal(err)
		}
		r.Operation = "generate"
		r.Bindings[0].Role = "subject_reference"
		r.Bindings[1].Mask.Purpose = "reference_region"
		if err := v.ValidateRequest(r); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOptionalityAndGeometry(t *testing.T) {
	v := validator(t)
	r := request()
	if r.Generation != nil {
		t.Fatal("unexpected default")
	}
	r.Generation = &Generation{NegativePrompt: pointer(""), Seed: &Seed{Mode: "fixed", Value: "0"}}
	r.Output.Geometry = &Geometry{Mode: "constrained", Pixels: &Pixels{Width: 2752, Height: 1536}, RatioLabel: &ProfileValue{Profile: "example.image", Version: "1", Value: "16:9"}}
	if err := v.ValidateRequest(r); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := v.DecodeRequest(raw)
	if err != nil || decoded.Generation.Seed.Value != "0" || decoded.Generation.NegativePrompt == nil || *decoded.Generation.NegativePrompt != "" {
		t.Fatalf("zero/empty must survive: %+v, %v", decoded, err)
	}
	r.Generation.Seed.Value = "18446744073709551615"
	r.Output.Geometry = &Geometry{Mode: "constrained", Pixels: &Pixels{Width: 1300, Height: 600}, AspectRatio: &Ratio{Width: 13, Height: 6}}
	if err := v.ValidateRequest(r); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"auto", "at_most", "exact"} {
		r.Output.Count = Count{Mode: mode}
		if mode != "auto" {
			r.Output.Count.Value = pointer(4)
		}
		if err := v.ValidateRequest(r); err != nil {
			t.Fatal(err)
		}
	}
	// A present JSON Pointer to the root is the empty string; omitempty on a
	// plain string would lose it. Empty history text must also retain its slot.
	r.Provenance = []FieldOrigin{{Path: "/output/count", Origin: "explicit", SourcePath: pointer("")}}
	r.Messages = append([]Message{{Role: "assistant", Parts: []Part{{Type: "text", Text: pointer("")}}}}, r.Messages...)
	raw, err = json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err = v.DecodeRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertRoundTrip(t, raw, decoded)
	out := result()
	out.Issues = []Issue{{Code: "warning", Message: "Root-level observation.", Path: pointer("")}}
	raw, err = json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	decodedResult, err := v.DecodeResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertRoundTrip(t, raw, decodedResult)
}

func TestResultOutcomesAndEvidence(t *testing.T) {
	v := validator(t)
	tests := []struct {
		name string
		edit func(*Result)
		want string
	}{
		{"empty success", func(r *Result) { r.Assets = nil; r.Groups = nil }, "at least one"},
		{"text-only success", func(r *Result) {
			r.Assets = nil
			r.Groups[0].Parts = []ResultPart{{Type: "text", Text: pointer("hello"), Role: "message"}}
		}, "at least one"},
		{"preview is not final", func(r *Result) { r.Groups[0].Parts[0].Role = "preview" }, "schema"},
		{"auxiliary only", func(r *Result) { r.Groups[0].Parts[0].Role = "auxiliary" }, "at least one"},
		{"task running", func(r *Result) { r.Outcome = "running" }, "schema"},
		{"partial without reason", func(r *Result) { r.Outcome = "partial" }, "explanation"},
		{"refusal with final image", func(r *Result) { r.Outcome = "refused" }, "cannot contain"},
		{"no output with final image", func(r *Result) { r.Outcome = "no_output" }, "cannot contain"},
		{"dangling output", func(r *Result) { r.Groups[0].Parts[0].AssetID = "missing" }, "unknown result asset"},
		{"duplicate group", func(r *Result) { r.Groups = append(r.Groups, r.Groups[0]) }, "duplicate group"},
		{"unmaterialized output", func(r *Result) {
			r.Assets[0].Source = AssetSource{Kind: "provider_ref", Provider: "example", ScopeID: "scope", Reference: "image-1"}
		}, "materialized"},
		{"unreferenced output", func(r *Result) { r.Groups = nil }, "must occur"},
		{"layer loses grouping", func(r *Result) { r.Groups[0].Parts[0].Role = "layer" }, "layers group"},
		{"negative usage", func(r *Result) {
			r.Usage = []Measurement{{Unit: "images", Quantity: "-1", Direction: "output", Source: "provider"}}
		}, "schema"},
		{"duplicate usage", func(r *Result) {
			m := Measurement{Unit: "images", Quantity: "1", Direction: "output", Source: "provider"}
			r.Usage = []Measurement{m, m}
		}, "duplicate unit"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := result()
			test.edit(&r)
			requireError(t, v.ValidateResult(r), test.want)
		})
	}
	r := result()
	r.Outcome = "cancelled"
	r.Issues = []Issue{{Code: "cancelled", Message: "One image completed before cancellation.", Retryable: pointer(false)}}
	if err := v.ValidateResult(r); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionsRequireKnownVersionAndValidValue(t *testing.T) {
	definition := ExtensionDefinition{Namespace: "custom.test", Version: "1.0.0", Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"enabled":{"type":"boolean"},"seed":{"type":"integer"},"nullable":{"type":["string","null"]}},"required":["enabled","seed","nullable"]}`)}
	v := validator(t, definition)
	extension := Extension{Namespace: definition.Namespace, Version: definition.Version, Value: json.RawMessage(`{"enabled":false,"seed":9007199254740993,"nullable":null}`)}
	r := request()
	r.Extensions = []Extension{extension}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := v.DecodeRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decoded.Extensions[0].Value), "9007199254740993") || !strings.Contains(string(decoded.Extensions[0].Value), "false") {
		t.Fatal("extension precision or explicit false was lost")
	}
	assertRoundTrip(t, raw, decoded)
	r.Extensions[0].Version = "2.0.0"
	requireError(t, v.ValidateRequest(r), "unregistered")
	r.Extensions[0] = extension
	r.Extensions[0].Value = json.RawMessage(`{"enabled":0,"seed":1,"nullable":null}`)
	requireError(t, v.ValidateRequest(r), "/extensions/0/value")
	r.Extensions = []Extension{extension, extension}
	requireError(t, v.ValidateRequest(r), "duplicate extension namespace")
	r.Extensions = nil
	r.Messages[0].Parts[0].Extensions = []Extension{extension}
	requireError(t, validator(t).ValidateRequest(r), "/messages/0/parts/0/extensions/0")
	r.Messages[0].Parts = []Part{{Type: "extension", Extension: &extension}}
	if err := v.ValidateRequest(r); err != nil {
		t.Fatal(err)
	}
	out := result()
	out.Groups[0].Parts[0].Extensions = []Extension{extension}
	requireError(t, validator(t).ValidateResult(out), "/groups/0/parts/0/extensions/0")
	if err := v.ValidateResult(out); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionSchemaIsolation(t *testing.T) {
	for name, schema := range map[string]string{
		"http":       `{"$ref":"https://example.invalid/remote-schema"}`,
		"file":       `{"$ref":"file:///nonexistent/private.json"}`,
		"bad schema": `{"type":"not-a-json-type"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewValidator([]ExtensionDefinition{{Namespace: "custom.test", Version: "1.0.0", Schema: json.RawMessage(schema)}})
			if err == nil {
				t.Fatal("unsafe or invalid schema accepted")
			}
		})
	}
	definition := ExtensionDefinition{Namespace: "custom.test", Version: "1.0.0", Schema: json.RawMessage(`{"$defs":{"flag":{"type":"boolean"}},"$ref":"#/$defs/flag"}`)}
	v := validator(t, definition)
	r := request()
	r.Extensions = []Extension{{Namespace: "custom.test", Version: "1.0.0", Value: json.RawMessage(`false`)}}
	if err := v.ValidateRequest(r); err != nil {
		t.Fatal(err)
	}
	_, err := NewValidator([]ExtensionDefinition{definition, definition})
	requireError(t, err, "duplicate extension")
	definition.Namespace = "unnamespaced"
	_, err = NewValidator([]ExtensionDefinition{definition})
	requireError(t, err, "identity")
}

func TestJSONBoundaryRejectsAmbiguousAndUnknownData(t *testing.T) {
	v := validator(t)
	raw, err := json.Marshal(request())
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{`,"duration_seconds":5}`, `,"output":null}`, `,"generation":null}`, `,"stream":true}`, `,"video":{"fps":24}}`} {
		_, err := v.DecodeRequest(append(append([]byte{}, raw[:len(raw)-1]...), []byte(extra)...))
		if err == nil {
			t.Fatalf("unexpected core data accepted: %s", extra)
		}
	}
	for name, bad := range map[string][]byte{
		"duplicate key":     []byte(`{"x":1,"x":2}`),
		"escaped duplicate": []byte(`{"x":1,"\u0078":2}`),
		"trailing document": append(append([]byte{}, raw...), []byte(` {}`)...),
		"large":             []byte(strings.Repeat(" ", MaxDocumentBytes+1)),
		"deep":              []byte(strings.Repeat("[", 66) + "0" + strings.Repeat("]", 66)),
		"utf8":              {0xff},
		"null":              []byte(`null`),
		"truncated":         []byte(`{"schema_version":`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := v.DecodeRequest(bad); err == nil {
				t.Fatal("invalid JSON accepted")
			}
		})
	}
	var zero Validator
	_, err = zero.DecodeRequest(raw)
	requireError(t, err, "NewValidator")
	_, err = (*Validator)(nil).DecodeResult(raw)
	requireError(t, err, "NewValidator")
	snapshot := SchemaJSON()
	snapshot[0] = '!'
	if SchemaJSON()[0] != '{' {
		t.Fatal("caller mutated embedded schema")
	}
}

func TestTypedValidationPreservesAdmittedLargeExtensions(t *testing.T) {
	v := validator(t, ExtensionDefinition{Namespace: "custom.signature", Version: "1.0.0", Schema: json.RawMessage(`{"type":"string"}`)})
	signature := strings.Repeat("s", 2<<20)
	encoded, err := json.Marshal(signature)
	if err != nil {
		t.Fatal(err)
	}
	extension := Extension{Namespace: "custom.signature", Version: "1.0.0", Value: encoded}
	r := request()
	r.Extensions = []Extension{extension}
	if err := v.ValidateRequest(r); err != nil {
		t.Fatalf("admitted request: %v", err)
	}
	out := result()
	out.Extensions = []Extension{extension}
	if err := v.ValidateResult(out); err != nil {
		t.Fatalf("admitted result: %v", err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.DecodeRequest(raw)
	requireError(t, err, "exceeds")
	decoded, err := v.DecodeRequestBounded(raw, len(raw))
	if err != nil || string(decoded.Extensions[0].Value) != string(encoded) {
		t.Fatalf("host-bounded request lost extension: %v", err)
	}
	for _, limit := range []int{-1, 0, len(raw) - 1} {
		if _, err := v.DecodeRequestBounded(raw, limit); err == nil {
			t.Fatalf("request accepted invalid budget %d", limit)
		}
	}
	raw, err = json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.DecodeResult(raw)
	requireError(t, err, "exceeds")
	decodedResult, err := v.DecodeResultBounded(raw, len(raw))
	if err != nil || string(decodedResult.Extensions[0].Value) != string(encoded) {
		t.Fatalf("host-bounded result lost extension: %v", err)
	}
	for _, limit := range []int{-1, 0, len(raw) - 1} {
		if _, err := v.DecodeResultBounded(raw, limit); err == nil {
			t.Fatalf("result accepted invalid budget %d", limit)
		}
	}
}

func TestTypedValidationRetainsExtensionStructureChecks(t *testing.T) {
	v := validator(t, ExtensionDefinition{Namespace: "custom.payload", Version: "1.0.0", Schema: json.RawMessage(`{}`)})
	for name, raw := range map[string]string{
		"duplicate": `{"value":1,"value":2}`,
		"trailing":  `{} {}`,
		"deep":      strings.Repeat("[", 66) + "0" + strings.Repeat("]", 66),
	} {
		t.Run(name, func(t *testing.T) {
			extension := Extension{Namespace: "custom.payload", Version: "1.0.0", Value: json.RawMessage(raw)}
			r := request()
			r.Extensions = []Extension{extension}
			if err := v.ValidateRequest(r); err == nil {
				t.Fatal("invalid extension request accepted")
			}
			out := result()
			out.Extensions = []Extension{extension}
			if err := v.ValidateResult(out); err == nil {
				t.Fatal("invalid extension result accepted")
			}
		})
	}
}
