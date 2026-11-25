package media

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestImageRulesPresenceAndImmutableRequest(t *testing.T) {
	source := imageRequestForTest()
	source.Output.Width, source.Output.Height = 1536, 1024
	source.ProviderOptions = map[string]json.RawMessage{"background": json.RawMessage(`"transparent"`)}
	bindImageForTest(t, &source, "OPENAI")
	before, _ := json.Marshal(source)
	rules := []ImageRule{
		{Action: "default", Path: "output.geometry", Value: json.RawMessage(`{"mode":"auto"}`)},
		{Action: "set", Path: "generation.seed", Value: json.RawMessage(`{"mode":"fixed","value":"9007199254740993"}`)},
		{Action: "remove", Path: "output.background"},
		{Action: "default", Path: "generation.negative_prompt", Value: json.RawMessage(`""`)},
	}
	result, changes, err := ApplyImageRules(source, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 || result.ImageContract.Output.Background != nil || !reflect.DeepEqual(result.ImageContract.Output.Geometry, source.ImageContract.Output.Geometry) || result.ImageContract.Generation.Seed.Value != "9007199254740993" {
		t.Fatalf("unexpected rules result: %+v changes=%+v", result.ImageContract, changes)
	}
	rules[3].Value = json.RawMessage(`"must not replace explicit empty"`)
	repeated, _, err := ApplyImageRules(result, rules)
	if err != nil || *repeated.ImageContract.Generation.NegativePrompt != "" {
		t.Fatalf("presence default: %v", err)
	}
	result.ImageContract.Model = "changed"
	after, _ := json.Marshal(source)
	if string(before) != string(after) || result.Output.Count != source.Output.Count || result.PublicModelID != source.PublicModelID {
		t.Fatal("mutated caller or count/model")
	}
}

func TestImageRulesRejectUnsafeOrMalformedFields(t *testing.T) {
	for _, raw := range []string{
		`[{"action":"set","path":"output.count","value":2}]`,
		`[{"action":"set","path":"generation.seed","value":null}]`,
		`[{"action":"set","path":"generation.seed","value":42}]`,
		`[{"action":"set","path":"output.geometry","value":{"mode":"constrained","pixels":{"width":-1,"height":2}}}]`,
		`[{"action":"remove","path":"output.background","value":"auto"}]`,
		`[{"action":"remove","path":"output.background"},{"action":"set","path":"output.background","value":"auto"}]`,
	} {
		var rules []ImageRule
		if err := json.Unmarshal([]byte(raw), &rules); err != nil {
			t.Fatal(err)
		}
		if err := ValidateImageRules(rules); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestImageRulesPreserveAdmittedLargeMetadata(t *testing.T) {
	body, err := json.Marshal(map[string]any{"contents": []any{map[string]any{
		"role": "user", "parts": []any{map[string]any{"text": "draw", "thoughtSignature": strings.Repeat("s", 2<<20)}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	source := imageRequestForTest()
	source.NativeRequest = &ProtocolPayload{Protocol: "GEMINI", Body: body}
	bindImageForTest(t, &source, "GEMINI")
	result, changes, err := ApplyImageRules(source, []ImageRule{
		{Action: "set", Path: "generation.seed", Value: json.RawMessage(`{"mode":"fixed","value":"42"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || result.ImageContract.Generation.Seed.Value != "42" ||
		!reflect.DeepEqual(result.ImageContract.Extensions, source.ImageContract.Extensions) ||
		!reflect.DeepEqual(result.ImageContract.Messages, source.ImageContract.Messages) {
		t.Fatal("image rule changed unrelated admitted metadata")
	}
}
