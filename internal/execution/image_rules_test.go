package execution

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestProviderExecutionUsesFrozenImageRules(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.Protocol = "OPENAI"
	plan.Attempt.Route.AdapterRevision = "openai-images/v1"
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	rules := []media.ImageRule{{Action: "set", Path: "generation.negative_prompt", Value: json.RawMessage(`"blurry"`)}}
	effective, changes, err := media.ApplyImageRules(plan.Job.Request, rules)
	if err != nil {
		t.Fatal(err)
	}
	plan.Attempt.Route.ImageRules = &media.ImageRuleSnapshot{Version: 1, Rules: rules, ImageRequest: effective.ImageContract, Changes: changes}
	got, err := plan.ProviderExecution()
	if err != nil {
		t.Fatal(err)
	}
	if got.Request.NegativePrompt != "blurry" || plan.Job.Request.NegativePrompt != "" {
		t.Fatal("effective request not isolated")
	}
	plan.Attempt.Route.ImageRules.ImageRequest.Generation.NegativePrompt = new(string)
	if _, err = plan.ProviderExecution(); err == nil {
		t.Fatal("accepted contradictory frozen effective IR")
	}
}

func TestAllowsDirectImageURLUsesProtocolDeliveryCapability(t *testing.T) {
	for _, test := range []struct {
		name      string
		protocol  string
		semantics *media.ImageSemantics
		want      bool
	}{
		{name: "unified async persists links", protocol: "UNIFIED_ASYNC", want: false},
		{name: "gemini is inline only", protocol: "GEMINI", want: false},
		{name: "fixed custom URL template", protocol: "CUSTOM_CLIENT", semantics: &media.ImageSemantics{URLResult: true}, want: true},
		{name: "undeclared protocol", protocol: "vendor", want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := validSubmitPlan()
			plan.Job.ClientProtocol = test.protocol
			plan.Job.Request.SynchronousOutput = test.protocol != "UNIFIED_ASYNC"
			plan.Job.Request.ImageSemantics = test.semantics
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = "ON_DEMAND"
			plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_URL"
			if got := plan.AllowsDirectImageURL(); got != test.want {
				t.Fatalf("AllowsDirectImageURL() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestEffectiveRequestAppliesLocalImagePolicies(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.Protocol = "OPENAI"
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "LOCAL"
	plan.Attempt.Route.ProcessingPolicy.Media.LocalCountLimit = 10
	plan.Attempt.Route.ProcessingPolicy.Media.DefaultCount = 1
	plan.Attempt.Route.ProcessingPolicy.Media.MaxCount = 100
	plan.Attempt.Route.ProcessingPolicy.Media.OutputFormatMode = "LOCAL"
	plan.Attempt.Route.ProcessingPolicy.Media.ResponseFormatMode = "LOCAL"
	plan.Job.Request.Output.Count = 20
	plan.Job.Request.CountExplicit = true
	plan.Job.Request.RequestedDelivery = "BASE64"
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	mime := "image/png"
	plan.Job.Request.ImageContract.Output.MediaType = &mime

	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 10 {
		t.Fatalf("effective count = %d, want 10", effective.Output.Count)
	}
	if effective.ImageContract == nil || effective.ImageContract.Output.Count.Value == nil || *effective.ImageContract.Output.Count.Value != 10 {
		t.Fatalf("effective image contract count = %+v, want 10", effective.ImageContract)
	}
	if effective.ImageContract.Output.MediaType != nil {
		t.Fatalf("local output format leaked to provider request: %+v", effective.ImageContract.Output.MediaType)
	}
	if effective.RequestedDelivery != "" {
		t.Fatalf("local response format leaked to provider request: %q", effective.RequestedDelivery)
	}
}

func TestEffectiveRequestPreservesExplicitNativeImageCount(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "NATIVE"
	plan.Attempt.Route.ProcessingPolicy.Media.DefaultCount = 1
	plan.Attempt.Route.ProcessingPolicy.Media.MaxCount = 4
	plan.Job.Request.Output.Count = 9
	plan.Job.Request.CountExplicit = true
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}

	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 9 {
		t.Fatalf("effective native count = %d, want 9", effective.Output.Count)
	}
	if effective.ImageContract.Output.Count.Mode != "exact" || effective.ImageContract.Output.Count.Value == nil || *effective.ImageContract.Output.Count.Value != 9 {
		t.Fatalf("effective native contract count = %+v, want exact 9", effective.ImageContract.Output.Count)
	}
}

func TestEffectiveRequestUsesSystemDefaultForOmittedLocalCount(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "LOCAL"
	plan.Attempt.Route.ProcessingPolicy.Media.DefaultCount = 3
	plan.Attempt.Route.ProcessingPolicy.Media.MaxCount = 8
	plan.Attempt.Route.ProcessingPolicy.Media.LocalCountLimit = 5
	plan.Job.Request.Output.Count = 1
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	if plan.Job.Request.ImageContract.Output.Count.Mode != "auto" {
		t.Fatalf("stored omitted count mode = %q, want auto", plan.Job.Request.ImageContract.Output.Count.Mode)
	}

	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 3 || effective.ImageContract.Output.Count.Mode != "exact" || effective.ImageContract.Output.Count.Value == nil || *effective.ImageContract.Output.Count.Value != 3 {
		t.Fatalf("effective count = legacy %d, contract %+v; want exact 3", effective.Output.Count, effective.ImageContract.Output.Count)
	}
}

func TestEffectiveRequestPreservesAutoCountInNativeMode(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "NATIVE"
	plan.Attempt.Route.ProcessingPolicy.Media.DefaultCount = 4
	plan.Attempt.Route.ProcessingPolicy.Media.MaxCount = 8
	plan.Job.Request.Output.Count = 1
	if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}

	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 1 || effective.ImageContract.Output.Count.Mode != "auto" {
		t.Fatalf("effective native omitted count = %d / %q; want default hint 1 / auto", effective.Output.Count, effective.ImageContract.Output.Count.Mode)
	}
}

func TestEffectiveRequestPreservesGeminiCandidateCount(t *testing.T) {
	plan := validSubmitPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.CountMode = "LOCAL"
	plan.Attempt.Route.ProcessingPolicy.Media.DefaultCount = 1
	plan.Attempt.Route.ProcessingPolicy.Media.MaxCount = 8
	plan.Attempt.Route.ProcessingPolicy.Media.LocalCountLimit = 1
	plan.Job.Request.Output.Count = 2
	plan.Job.Request.NativeRequest = &media.ProtocolPayload{
		Protocol: "GEMINI",
		Body:     json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}],"generationConfig":{"candidateCount":2,"responseModalities":["IMAGE"]}}`),
	}
	if err := plan.Job.Request.BindImageContract("GEMINI"); err != nil {
		t.Fatal(err)
	}

	effective, err := plan.EffectiveRequest()
	if err != nil {
		t.Fatal(err)
	}
	if effective.Output.Count != 2 || effective.ImageContract.Output.Count.Mode != "auto" || effective.NativeRequest == nil {
		t.Fatalf("effective Gemini candidate count = %d / %+v / native=%t; want 2 / auto / true", effective.Output.Count, effective.ImageContract.Output.Count, effective.NativeRequest != nil)
	}
}
