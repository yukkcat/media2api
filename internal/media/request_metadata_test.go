package media

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestProtocolExtrasRejectInvalidAndOversizedParameters(t *testing.T) {
	fields := make(map[string]json.RawMessage)
	for i := range 32 {
		fields[fmt.Sprintf("field_%d", i)] = json.RawMessage(`null`)
	}
	if err := (&ProtocolExtras{Protocol: "OPENAI", Fields: fields}).Validate(); err != nil {
		t.Fatalf("32 valid fields rejected: %v", err)
	}
	tooMany := (&ProtocolExtras{Protocol: "OPENAI", Fields: fields}).Clone()
	tooMany.Fields["extra"] = json.RawMessage(`true`)
	for _, test := range []struct {
		name   string
		extras *ProtocolExtras
	}{
		{"missing protocol", &ProtocolExtras{Fields: fields}},
		{"too many fields", tooMany},
		{"empty name", &ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{"": json.RawMessage(`true`)}}},
		{"long name", &ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{strings.Repeat("a", 129): json.RawMessage(`true`)}}},
		{"invalid JSON", &ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{"hint": json.RawMessage(`{"unfinished":`)}}},
		{"oversized payload", &ProtocolExtras{Protocol: "OPENAI", Fields: map[string]json.RawMessage{"hint": json.RawMessage(`"` + strings.Repeat("a", 64<<10) + `"`)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.extras.Validate(); err == nil {
				t.Fatal("invalid extras were accepted")
			}
		})
	}
}

func TestSplitProtocolParametersOwnsCopiesAndRetainsExactNumbers(t *testing.T) {
	fields := map[string]json.RawMessage{
		"model": json.RawMessage(`"gpt-image-2"`),
		"seed":  json.RawMessage(`9007199254740993`),
		"hint":  json.RawMessage(`{"strength":0.1234567890123456789}`),
	}
	known, extras, err := SplitProtocolParameters("OPENAI", fields, func(name string) bool { return name == "model" })
	if err != nil {
		t.Fatal(err)
	}
	clone := extras.Clone()
	fields["model"][1] = 'X'
	fields["seed"][0] = '1'
	clone.Fields["seed"][0] = '2'
	delete(clone.Fields, "hint")
	if string(known["model"]) != `"gpt-image-2"` || string(extras.Fields["seed"]) != `9007199254740993` || string(extras.Fields["hint"]) != `{"strength":0.1234567890123456789}` {
		t.Fatalf("split or clone mutated request parameters: known=%s extras=%s", known, extras.Fields)
	}
}
