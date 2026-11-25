package execution

import (
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestCompletionProcessingResultProjectedCountRequiresFrozenEvidence(t *testing.T) {
	base := validSubmitPlan()
	base.Job.ExpectedOutputs = 2

	base.Job.Request.Output.Count = 2
	base.Job.Request.CountExplicit = true
	base.Attempt.Route.Protocol = "CUSTOM"
	base.Attempt.Route.TemplateRevision = "custom-image/rev-1"
	if err := base.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	projected := validCompletionResult(base)
	projected.Result.ImageTarget = &media.ImageTargetEvidence{
		CodecRevision:    media.ImageCodecRevision,
		TemplateRevision: base.Attempt.Route.TemplateRevision,
		Output:           ic.Output{Count: ic.Count{Mode: "auto"}},
	}
	if err := projected.Validate(); err != nil {
		t.Fatalf("valid projected count rejected: %v", err)
	}

	for _, test := range []struct {
		name   string
		change func(*CompletionProcessingResult)
	}{
		{"missing evidence", func(result *CompletionProcessingResult) { result.Result.ImageTarget = nil }},
		{"wrong template", func(result *CompletionProcessingResult) {
			result.Result.ImageTarget.TemplateRevision = "custom-image/rev-2"
		}},
		{"wrong codec", func(result *CompletionProcessingResult) {
			result.Result.ImageTarget.CodecRevision = "image-codecs/0.2.0"
		}},
		{"wrong route", func(result *CompletionProcessingResult) { result.Plan.Attempt.Route.Protocol = "OPENAI" }},
		{"old frozen codec", func(result *CompletionProcessingResult) {
			result.Plan.Job.Request.ImageCodecRevision = "image-codecs/0.2.0"
			result.Result.ImageTarget.CodecRevision = "image-codecs/0.2.0"
		}},
		{"exceeds expected", func(result *CompletionProcessingResult) {
			artifact := result.Result.Artifacts[0]
			artifact.ArtifactID = testIDs[0]
			result.Result.Artifacts = append(result.Result.Artifacts, artifact)
			artifact.ArtifactID = testIDs[1]
			result.Result.Artifacts = append(result.Result.Artifacts, artifact)
		}},
		{"no images", func(result *CompletionProcessingResult) { result.Result.Artifacts = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := projected
			result.Plan = clonePlan(projected.Plan)
			result.Result.ImageTarget = media.CloneImageTargetEvidence(projected.Result.ImageTarget)
			test.change(&result)
			if err := result.Validate(); err == nil {
				t.Fatal("accepted invalid projected image count or evidence")
			}
		})
	}
}

func TestCodePluginTargetRequiresExactAdapter(t *testing.T) {
	base := validSubmitPlan()
	base.Job.ExpectedOutputs, base.Job.Request.Output.Count = 2, 2
	base.Job.Request.CountExplicit = true

	base.Attempt.Route.Protocol = "CUSTOM"
	base.Attempt.Route.AdapterRevision = "plugin/seedream-images/1.0.0"
	base.Attempt.Route.TemplateRevision = ""
	if err := base.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	result := validCompletionResult(base)
	result.Result.ImageTarget = &media.ImageTargetEvidence{
		CodecRevision: media.ImageCodecRevision, AdapterRevision: base.Attempt.Route.AdapterRevision,
		Output: ic.Output{Count: ic.Count{Mode: "auto"}},
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []string{"", "plugin/qwen-images/1.0.0", "plugin/seedream-images/2.0.0"} {
		result.Result.ImageTarget.AdapterRevision = revision
		if err := result.Validate(); err == nil {
			t.Fatalf("accepted mismatched evidence %q", revision)
		}
	}
}

func TestCompletionProjectedExactCountSurvivesDurableValidation(t *testing.T) {
	base := validSubmitPlan()
	base.Job.ExpectedOutputs, base.Job.Request.Output.Count = 4, 4
	base.Job.Request.CountExplicit = true
	base.Attempt.Route.Protocol = "CUSTOM"
	base.Attempt.Route.TemplateRevision = "custom-image/rev-1"
	if err := base.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	wanted := 1
	result := validCompletionResult(base)
	result.Result.ImageTarget = &media.ImageTargetEvidence{
		CodecRevision:    media.ImageCodecRevision,
		TemplateRevision: base.Attempt.Route.TemplateRevision,
		Output:           ic.Output{Count: ic.Count{Mode: "exact", Value: &wanted}},
	}
	if err := base.ValidateOutputCount(len(result.Result.Artifacts), nil, result.Result.ImageTarget); err != nil {
		t.Fatalf("provider projection rejected: %v", err)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("same projection rejected after persistence: %v", err)
	}
	wanted = 2
	if err := result.Validate(); err == nil {
		t.Fatal("accepted fewer images than the frozen exact projection")
	}
}

func TestCompletionGroupCountUsesFrozenTargetWithinAdmissionCeiling(t *testing.T) {
	for _, protocol := range []string{"OPENAI", "CUSTOM"} {
		t.Run(protocol, func(t *testing.T) {
			base := validSubmitPlan()
			base.Job.ExpectedOutputs, base.Job.Request.Output.Count = 3, 3

			base.Attempt.Route.Protocol = protocol
			base.Attempt.Route.AdapterRevision = "plugin/jimeng-images/1.0.0"
			if err := base.Job.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			maximum := 3
			base.Job.Request.ImageContract.Output.Count = ic.Count{Mode: "at_most", Value: &maximum}
			result := validCompletionResult(base)
			if protocol == "CUSTOM" {
				result.Result.ImageTarget = &media.ImageTargetEvidence{
					CodecRevision: media.ImageCodecRevision, AdapterRevision: base.Attempt.Route.AdapterRevision,
					Output: ic.Output{Count: base.Job.Request.ImageContract.Output.Count},
				}
			}
			if err := result.Validate(); err != nil {
				t.Fatalf("one image within group maximum rejected: %v", err)
			}
			for _, id := range testIDs[:3] {
				artifact := result.Result.Artifacts[0]
				artifact.ArtifactID = id
				result.Result.Artifacts = append(result.Result.Artifacts, artifact)
			}
			if err := result.Validate(); err == nil {
				t.Fatal("accepted outputs above admission ceiling")
			}
			result.Result.Artifacts = result.Result.Artifacts[:2]
			if protocol == "CUSTOM" {
				lowerMaximum := 1
				result.Result.ImageTarget.Output.Count.Value = &lowerMaximum
				if err := result.Validate(); err == nil {
					t.Fatal("accepted outputs above projected maximum")
				}
			} else {
				result.Plan.Job.Request.ImageContract.Output.Count.Mode = "exact"
				if err := result.Validate(); err == nil {
					t.Fatal("accepted partial output when exact count remained representable")
				}
			}
		})
	}
}
