package execution

import (
	"slices"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestLocalImageUnitUsesSingleCountWithoutMutatingCaller(t *testing.T) {
	plan := validSubmitPlan()
	count := 4
	plan.Job.Request.Output.Count = count
	plan.Job.Request.ImageContract = &ic.Request{Output: ic.Output{Count: ic.Count{Mode: "exact", Value: &count}}}
	plan.Attempt.Route.ProcessingPolicy.Media = channelpolicy.Media{CountMode: "LOCAL", LocalImageTotal: 4, LocalImageIndex: 2}
	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 1 || *effective.ImageContract.Output.Count.Value != 1 || effective.LocalImageIndex != 2 ||
		!slices.Contains(effective.ImageRulePaths, "output.count") {
		t.Fatalf("single image request = %+v", effective)
	}
	if plan.Job.Request.Output.Count != 4 || *plan.Job.Request.ImageContract.Output.Count.Value != 4 || len(plan.Job.Request.ImageRulePaths) != 0 {
		t.Fatal("caller request was mutated")
	}
}

func TestLocalImageRetryBudgetCreditsOnlyCompletedUnits(t *testing.T) {
	plan := validSubmitPlan()
	limit := 1
	plan.Job.RetryPolicyFrozen, plan.Job.RetryLimit = true, &limit
	plan.Attempt.Route.ProcessingPolicy.Media = channelpolicy.Media{CountMode: "LOCAL", LocalImageTotal: 4, LocalImageIndex: 1}
	plan.Job.SubmitCount = 2
	if !plan.SubmitBudgetExhausted() {
		t.Fatal("first unit can consume later units' calls")
	}
	plan.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex = 3
	if plan.SubmitBudgetExhausted() {
		t.Fatal("two successful units consumed the retry budget")
	}
	plan.Job.SubmitCount = 4
	if !plan.SubmitBudgetExhausted() {
		t.Fatal("retry budget was reset after unit completion")
	}
}

func TestLocalImageCompletionCanContinueWithoutFinalizingJob(t *testing.T) {
	result := validCompletionResult(validSubmitPlan())
	result.Plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "LOCAL"
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalCountLimit = 10
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalImageTotal = 4
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex = 1
	result.Plan.Action, result.Plan.Job.Status = PlanWait, job.StatusRunning
	result.Result.Artifacts = result.Result.Artifacts[:1]
	result.Result.NativeResponse = nil
	result.Plan.Job.Request.Kind = media.KindImage
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex = 4
	if err := result.Validate(); err == nil {
		t.Fatal("last unit must finalize")
	}
}

func TestLocalImageFinalCountExcludesAuxiliaryArtifacts(t *testing.T) {
	result := validCompletionResult(validSubmitPlan())
	result.Plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "LOCAL"
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalImageTotal = 2
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex = 2
	result.Plan.Attempt.Route.ProcessingPolicy.Media.LocalCountLimit = 10
	result.Result.NativeResponse = nil
	auxiliary := result.Result.Artifacts[0]
	auxiliary.ArtifactID = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	result.Result.Artifacts = append(result.Result.Artifacts, auxiliary)
	result.Result.ImageContract = &ic.Result{Groups: []ic.ResultGroup{{Parts: []ic.ResultPart{
		{Type: "image", Role: "final"}, {Type: "image", Role: "final"}, {Type: "image", Role: "auxiliary"},
	}}}}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	result.Plan.Job.CancelRequested = true
	if err := result.Validate(); err != nil {
		t.Fatalf("last unit completed before cancellation took effect: %v", err)
	}
	result.Result.ImageContract.Groups[0].Parts[1].Role = "auxiliary"
	if err := result.Validate(); err == nil {
		t.Fatal("auxiliary output was counted as a final image")
	}
}
