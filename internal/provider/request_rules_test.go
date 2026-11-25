package provider

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
)

func TestRequestPassthroughRespectsProtocolAndExecutionFields(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		enabled      bool
		wantExtra    bool
	}{{"enabled", "OPENAI", true, true}, {"disabled", "OPENAI", false, false}, {"cross protocol", "GEMINI", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]json.RawMessage{"future_seed": json.RawMessage(`9007199254740993`), "quality": json.RawMessage(`"low"`)}
			for _, name := range []string{"model", "prompt", "n", "num_images", "num_outputs", "batch_size", "force_single", "sequential_image_generation", "sequential_image_generation_options", "image_url", "inlineData", "fileData", "callback", "stream"} {
				fields[name] = json.RawMessage(`4`)
			}
			snapshot := ExecutionSnapshot{Request: media.Request{ExtraParameters: &media.ProtocolExtras{Protocol: tc.source, Fields: fields}}, ProcessingPolicy: channelpolicy.Policy{Request: channelpolicy.Request{Passthrough: tc.enabled}}}
			body, err := ApplyRequestBody(snapshot, "OPENAI", map[string]any{"model": "routed-model", "prompt": "draw", "n": 1, "quality": "high"})
			if err != nil {
				t.Fatal(err)
			}
			if body["model"] != "routed-model" || body["prompt"] != "draw" || body["n"] != 1 || body["quality"] != "high" {
				t.Fatalf("projected fields changed: %v", body)
			}
			for name := range fields {
				if name == "future_seed" || name == "quality" || name == "model" || name == "prompt" || name == "n" {
					continue
				}
				if _, ok := body[name]; ok {
					t.Fatalf("execution field %s bypassed projection", name)
				}
			}
			value, exists := body["future_seed"]
			if exists != tc.wantExtra {
				t.Fatalf("extra presence = %v, want %v", exists, tc.wantExtra)
			}
			if exists && value != json.Number("9007199254740993") {
				t.Fatalf("extra integer rounded: %v", value)
			}
		})
	}
}

func TestRequestRulesApplyAfterPassthrough(t *testing.T) {
	snapshot := ExecutionSnapshot{Request: media.Request{ExtraParameters: &media.ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{"future_option": json.RawMessage(`"client"`), "remove_me": json.RawMessage(`true`)}}}, ProcessingPolicy: channelpolicy.Policy{Request: channelpolicy.Request{Passthrough: true, BodyEnabled: true, BodyDefaults: map[string]json.RawMessage{"future_option": json.RawMessage(`"default"`), "missing_option": json.RawMessage(`false`)}, BodyOverrides: map[string]json.RawMessage{"future_option": json.RawMessage(`"channel"`)}, BodyRemove: []string{"/remove_me"}}}}
	body, err := ApplyRequestBody(snapshot, "OPENAI", map[string]any{"model": "routed"})
	if err != nil {
		t.Fatal(err)
	}
	if body["future_option"] != "channel" || body["missing_option"] != false || body["remove_me"] != nil {
		t.Fatalf("rules did not apply after extras: %v", body)
	}
}
