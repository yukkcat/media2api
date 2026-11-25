package channelpolicy

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

func TestBodyRulesPreserveIntentAndNumbers(t *testing.T) {
	body := map[string]any{"model": "upstream", "n": 1, "config": map[string]any{"null": nil, "quality": "medium"}, "list": []any{1, 2}, "seed": json.Number("9007199254740993"), "a/b": map[string]any{"~key": true}}
	rules := Request{BodyEnabled: true,
		BodyDefaults:  map[string]json.RawMessage{"config": json.RawMessage(`{"null":"default","quality":"default","new":true}`)},
		BodyOverrides: map[string]json.RawMessage{"config": json.RawMessage(`{"quality":"high"}`), "list": json.RawMessage(`[3]`)},
		BodyRemove:    []string{"/a~1b/~0key"},
	}
	result, err := rules.ApplyBody(body)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a/b":{},"config":{"new":true,"null":null,"quality":"high"},"list":[3],"model":"upstream","n":1,"seed":9007199254740993}`
	raw, _ := json.Marshal(result)
	if string(raw) != want {
		t.Fatalf("got %s, want %s", raw, want)
	}
	if body["config"].(map[string]any)["quality"] != "medium" {
		t.Fatal("mutated frozen input")
	}
}

func TestBodyRulesCannotBypassExecutionFields(t *testing.T) {
	body := map[string]any{"parameters": map[string]any{"sampleCount": 1, "quality": "high"}}
	for _, rules := range []Request{
		{BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"parameters": json.RawMessage(`null`)}},
		{BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"parameters": json.RawMessage(`[]`)}},
		{BodyEnabled: true, BodyRemove: []string{"/parameters"}},
		{BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"parameters": json.RawMessage(`{"sampleCount":4}`)}},
		{BodyEnabled: true, BodyRemove: []string{"/parameters/sampleCount"}},
		{BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"force_single": json.RawMessage(`false`)}},
		{BodyEnabled: true, BodyDefaults: map[string]json.RawMessage{"sequential_image_generation": json.RawMessage(`"auto"`)}},
		{BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"sequential_image_generation_options": json.RawMessage(`{"max_images":4}`)}},
	} {
		if _, err := rules.ApplyBody(body); err == nil {
			t.Fatalf("accepted unsafe rules: %+v", rules)
		}
	}
}

func TestBodyRemoveArrayAndInvalidPointer(t *testing.T) {
	rules := Request{BodyEnabled: true, BodyRemove: []string{"/items/1", "/items/0/secret"}}
	result, err := rules.ApplyBody(map[string]any{"items": []any{map[string]any{"secret": "x", "keep": true}, "removed", "last"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{"keep": true}, "last"}
	if !reflect.DeepEqual(result["items"], want) {
		t.Fatalf("unexpected array: %#v", result)
	}
	for _, path := range []string{"quality", "/", "/a~2b", "/a~"} {
		if err := (Request{BodyRemove: []string{path}}).Validate(); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
}

func TestHeadersCannotReplaceAuthenticationSigningOrLifecycle(t *testing.T) {
	for _, name := range []string{"Authorization", "Content-Type", "Idempotency-Key", "X-Amz-Date", "X-Goog-User-Project", "X-Tc-Action", "X-Acs-Signature", "X-Dashscope-Async"} {
		if err := (Request{Headers: map[string]string{name: "value"}}).Validate(); err == nil {
			t.Fatalf("accepted managed header %q", name)
		}
	}
	rules := Request{HeadersEnabled: true, Headers: map[string]string{"X-Trace-Label": "images"}}
	if err := rules.Validate(); err != nil {
		t.Fatal(err)
	}
	header := http.Header{"Authorization": {"Bearer secret"}}
	rules.ApplyHeaders(header)
	if header.Get("X-Trace-Label") != "images" || header.Get("Authorization") != "Bearer secret" {
		t.Fatal("incorrect headers")
	}
}
