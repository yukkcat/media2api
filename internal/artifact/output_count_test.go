package artifact

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestOutputCountUsesProjectedImageIntent(t *testing.T) {
	value := func(n int) *int { return &n }
	for _, test := range []struct {
		name   string
		wanted ic.Count
		actual int
		error  string
	}{
		{"exact matches", ic.Count{Mode: "exact", Value: value(2)}, 2, ""},
		{"exact fewer", ic.Count{Mode: "exact", Value: value(2)}, 1, "requires 2"},
		{"exact excess", ic.Count{Mode: "exact", Value: value(2)}, 3, "requires 2"},
		{"at most matches", ic.Count{Mode: "at_most", Value: value(2)}, 2, ""},
		{"at most fewer", ic.Count{Mode: "at_most", Value: value(2)}, 1, ""},
		{"at most excess", ic.Count{Mode: "at_most", Value: value(2)}, 3, "exceeded"},
		{"auto fewer", ic.Count{Mode: "auto"}, 1, ""},
		{"auto upper bound", ic.Count{Mode: "auto"}, 4, ""},
		{"auto exceeds frozen limit", ic.Count{Mode: "auto"}, 5, "exceeding expected count 4"},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := validCompletionPlan()
			plan.Job.ExpectedOutputs = 4
			plan.Job.Request.Output.Count = 4
			plan.Attempt.Route.Protocol = "CUSTOM"
			plan.Attempt.Route.TemplateRevision = "custom-images/rev-1"
			if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			target := &media.ImageTargetEvidence{
				CodecRevision:    plan.Job.Request.ImageCodecRevision,
				TemplateRevision: plan.Attempt.Route.TemplateRevision,
				Output:           ic.Output{Count: test.wanted},
			}
			err := plan.ValidateOutputCount(test.actual, nil, target)
			if test.error == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.error) {
				t.Fatalf("error = %v, want %q", err, test.error)
			}
		})
	}
}

func TestOutputCountPreservesLegacyPartialPolicy(t *testing.T) {
	for _, test := range []struct {
		name    string
		policy  media.PartialOutputPolicy
		actual  int
		wantErr bool
	}{
		{"require all matches", media.PartialRequireAll, 2, false},
		{"require all fewer", media.PartialRequireAll, 1, true},
		{"allow available fewer", media.PartialAllowAvailable, 1, false},
		{"allow available excess", media.PartialAllowAvailable, 3, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := validMultiOutputPlan()
			plan.Job.PartialOutputPolicy = test.policy
			err := plan.ValidateOutputCount(test.actual, nil, nil)
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v, want error %v", err, test.wantErr)
			}
		})
	}
}

func TestOutputCountExcludesAuxiliaryNativeImages(t *testing.T) {
	for _, test := range []struct {
		name    string
		thought bool
		wantErr bool
	}{
		{"one thought and one final", true, false},
		{"two final images", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := validCompletionPlan()
			plan.Attempt.Route.Protocol = "GEMINI"
			if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			// Frozen older jobs retain their exact count requirement for Gemini.
			plan.Job.Request.ImageCodecRevision = "image-codecs/0.2.0"
			body, err := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{
				map[string]any{"thought": test.thought, "inlineData": map[string]any{"data": ""}},
				map[string]any{"inlineData": map[string]any{"data": ""}},
			}}}}})
			if err != nil {
				t.Fatal(err)
			}
			native := &media.ProtocolPayload{
				Protocol: "GEMINI",
				Body:     body,
				Images: []media.ProtocolImageBinding{
					{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0},
					{Pointer: "/candidates/0/content/parts/1/inlineData/data", Index: 1},
				},
			}
			err = plan.ValidateOutputCount(2, native, nil)
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v, want error %v", err, test.wantErr)
			}
		})
	}
}
