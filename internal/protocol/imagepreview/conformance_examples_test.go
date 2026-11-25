package imagepreview

import (
	"encoding/json"
	"os"
	"testing"
)

// The console displays these exact fixtures, so support claims must pass the
// production request decoder and provider planner on every test run.
func TestConsoleConversionExamples(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/examples/image-conversion-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Input
		Name       string `json:"name"`
		Compatible bool   `json:"compatible"`
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 15 {
		t.Fatal("missing console conformance cases")
	}
	for _, c := range cases {
		t.Run(c.ClientProtocol+"_"+c.Name, func(t *testing.T) {
			c.PublicModel = "image-demo"
			result := Convert(c.Input)
			if result.Compatible != c.Compatible {
				t.Fatalf("compatible=%v wanted=%v issue=%+v", result.Compatible, c.Compatible, result.Issue)
			}
			if !c.Compatible && result.Issue == nil {
				t.Fatal("missing incompatibility reason")
			}
		})
	}
}
