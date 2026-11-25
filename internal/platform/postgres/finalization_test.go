package postgres

import (
	"testing"
)

func TestDurableCompletionValidation(t *testing.T) {
	for _, test := range []struct {
		name, payload, protocol string
		valid                   bool
	}{
		{"missing", "", "OPENAI", false},
		{"malformed", "{", "OPENAI", false},
		{"missing result", `{}`, "OPENAI", false},
		{"no fixed outputs", `{"result":{"artifacts":[]}}`, "OPENAI", false},
		{"fixed output", `{"result":{"artifacts":[{}]}}`, "OPENAI", true},
		{"native text only", `{"result":{"artifacts":[],"native_response":{"protocol":"GEMINI","body":{"candidates":[{"content":{"parts":[{"text":"safety response"}]}}]}}}}`, "GEMINI", true},
		{"cross protocol", `{"result":{"artifacts":[],"native_response":{"protocol":"GEMINI","body":{"candidates":[]}}}}`, "OPENAI", false},
		{"invalid native binding", `{"result":{"artifacts":[],"native_response":{"protocol":"GEMINI","body":{"candidates":[]},"images":[{"pointer":"/candidates","index":0}]}}}`, "GEMINI", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateDurableCompletion([]byte(test.payload), test.protocol)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%t err=%v", test.valid, err)
			}
		})
	}
}
