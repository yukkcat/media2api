package artifact

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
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

func TestNativeCountAndFormatAcceptUpstreamVariance(t *testing.T) {
	plan := validCompletionPlan()
	plan.Job.Request.Output.Count = 1
	plan.Job.Request.CountExplicit = true
	plan.Job.Request.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"png"`)}
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "NATIVE"
	plan.Attempt.Route.ProcessingPolicy.Media.OutputFormatMode = "NATIVE"
	if err := plan.ValidateOutputCount(3, nil, nil); err != nil {
		t.Fatalf("ValidateOutputCount(3) under NATIVE failed: %v", err)
	}
	if err := plan.ValidateOutputCount(0, nil, nil); err == nil {
		t.Fatal("ValidateOutputCount(0) under NATIVE should fail")
	}
	res := media.Result{
		Artifacts: []media.ArtifactResult{
			{ArtifactID: "art-1", MediaType: "image/jpeg", Width: 1, Height: 1, SizeBytes: 10},
			{ArtifactID: "art-2", MediaType: "image/jpeg", Width: 1, Height: 1, SizeBytes: 10},
			{ArtifactID: "art-3", MediaType: "image/jpeg", Width: 1, Height: 1, SizeBytes: 10},
		},
	}
	var err error
	res.ImageContract, err = res.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if err := effective.ValidateProcessedImageCompletionWithPolicy(res, plan.Attempt.Route.Protocol, imageCompletionPolicyForPlan(plan)); err != nil {
		t.Fatalf("ValidateProcessedImageCompletionWithPolicy under NATIVE count+format failed: %v", err)
	}
}

func TestTruncateCompletionOutputsTrimsExcessOutputsAndNativeMetadata(t *testing.T) {
	completion := provider.Completion{
		Outputs: []provider.OutputSource{
			{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/1.png"},
			{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/2.png"},
			{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/3.png"},
		},
		NativeResponse: &media.ProtocolPayload{
			Protocol: "OPENAI",
			Body:     json.RawMessage(`{"created":1,"data":[{"revised_prompt":"p1"},{"revised_prompt":"p2"},{"revised_prompt":"p3"}]}`),
		},
	}
	truncateCompletionOutputs(&completion, 2)
	if len(completion.Outputs) != 2 {
		t.Fatalf("len(Outputs) = %d, want 2", len(completion.Outputs))
	}
	if err := completion.Validate(); err != nil {
		t.Fatalf("truncated completion failed Validate(): %v", err)
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(completion.NativeResponse.Body, &body); err != nil || len(body.Data) != 2 {
		t.Fatalf("truncated NativeResponse data = %+v, err=%v", body.Data, err)
	}
}
