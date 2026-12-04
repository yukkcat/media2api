package media

import (
	"encoding/json"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func localResult(t *testing.T, id string) Result {
	t.Helper()
	inputTokens, outputTokens, totalTokens := int64(2), int64(1), int64(3)
	r := Result{Artifacts: []ArtifactResult{{ArtifactID: id, MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1}},
		Usage: Usage{InputUnits: 2, OutputUnits: 1}, TokenUsage: &TokenUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens, TotalTokens: &totalTokens}, ProviderRequestID: id,
		UsageMeasurements: []UsageMeasurement{{Unit: "image", Quantity: 1}}}
	c, err := r.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	r.ImageContract = c
	r.ImageContract.Usage = []ic.Measurement{{Unit: "token", Quantity: "1.25", Direction: "input", Source: "provider"}}
	return r
}

func TestCombineLocalImageResultsKeepsImagesAndAggregatesUsage(t *testing.T) {
	first, second := localResult(t, "art-first"), localResult(t, "art-second")
	first.ImageContract.Extensions = []ic.Extension{{Namespace: "media2api.grok-images.result", Version: "1.0.0",
		Value: json.RawMessage(`{"fields":{"id":"one"},"data":[{"revised_prompt":"first"}]}`)}}
	second.ImageContract.Extensions = []ic.Extension{{Namespace: "media2api.grok-images.result", Version: "1.0.0",
		Value: json.RawMessage(`{"fields":{"id":"two"},"data":[{"revised_prompt":"second"}]}`)}}
	combined, err := CombineLocalImageResults([]Result{first, second})
	if err != nil {
		t.Fatal(err)
	}
	if len(combined.Artifacts) != 2 || len(combined.ImageContract.Groups) != 2 ||
		combined.Artifacts[0].ArtifactID != "art-first" || combined.Artifacts[1].ArtifactID != "art-second" {
		t.Fatalf("invalid combined artifacts: %+v", combined)
	}
	if combined.Usage.InputUnits != 4 || combined.Usage.OutputUnits != 2 ||
		combined.UsageMeasurements[0].Quantity != 2 || combined.ImageContract.Usage[0].Quantity != "2.50" {
		t.Fatalf("invalid aggregate usage: %+v", combined)
	}
	if combined.TokenUsage == nil || combined.TokenUsage.InputTokens == nil || *combined.TokenUsage.InputTokens != 4 || combined.TokenUsage.OutputTokens == nil || *combined.TokenUsage.OutputTokens != 2 || combined.TokenUsage.TotalTokens == nil || *combined.TokenUsage.TotalTokens != 6 {
		t.Fatalf("invalid aggregate token usage: %+v", combined.TokenUsage)
	}
	if combined.NativeResponse != nil || combined.ProviderRequestID != "" || combined.ImageTarget != nil {
		t.Fatal("single-call evidence leaked into aggregate")
	}
	var metadata struct {
		Fields map[string]any   `json:"fields"`
		Data   []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(combined.ImageContract.Extensions[0].Value, &metadata); err != nil {
		t.Fatal(err)
	}
	if len(metadata.Fields) != 0 || len(metadata.Data) != 2 || metadata.Data[1]["revised_prompt"] != "second" {
		t.Fatalf("incorrect aggregate metadata: %+v", metadata)
	}
	if first.ImageContract.Groups[0].ID != "image-0" || first.ImageContract.Usage[0].Quantity != "1.25" {
		t.Fatal("aggregation mutated the stored unit")
	}
}

func TestCombineLocalImageResultsRejectsMissingOrDuplicateUnits(t *testing.T) {
	valid := localResult(t, "art-first")
	if _, err := CombineLocalImageResults([]Result{valid, {}}); err == nil {
		t.Fatal("accepted an unverified unit")
	}
	if _, err := CombineLocalImageResults([]Result{valid, valid}); err == nil {
		t.Fatal("accepted duplicate artifact identities")
	}
}

func TestCombineLocalImageResultsSupportsMultiImageUnits(t *testing.T) {
	first := Result{
		Artifacts: []ArtifactResult{
			{ArtifactID: "art-1", MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1},
			{ArtifactID: "art-2", MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1},
			{ArtifactID: "art-3", MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1},
		},
		UsageMeasurements: []UsageMeasurement{{Unit: "image", Quantity: 3}},
	}
	var err error
	first.ImageContract, err = first.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	second := Result{
		Artifacts: []ArtifactResult{
			{ArtifactID: "art-4", MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1},
			{ArtifactID: "art-5", MediaType: "image/png", SizeBytes: 12, Width: 1, Height: 1},
		},
		UsageMeasurements: []UsageMeasurement{{Unit: "image", Quantity: 2}},
	}
	second.ImageContract, err = second.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	combined, err := CombineLocalImageResults([]Result{first, second})
	if err != nil {
		t.Fatalf("CombineLocalImageResults() = %v", err)
	}
	if len(combined.Artifacts) != 5 || len(combined.ImageContract.Groups) != 5 {
		t.Fatalf("combined count = %d/%d, want 5/5", len(combined.Artifacts), len(combined.ImageContract.Groups))
	}
}
