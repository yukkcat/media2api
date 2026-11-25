package imagecapability

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestEvaluateStrictImageProfile(t *testing.T) {
	t.Parallel()

	strict := Profile{Operations: map[media.Operation]OperationProfile{
		media.OperationGenerate: {
			MaximumInputs:       0,
			SupportsAspectRatio: true,
			ProviderOptions: map[string]OptionRule{
				"seed": {Kind: OptionInteger, Minimum: 0, Maximum: 10, HasMinimum: true, HasMaximum: true},
			},
		},
	}}
	base := media.Request{
		Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro", Prompt: "draw",
		Output: media.OutputOptions{Count: 1},
	}

	tests := []struct {
		name  string
		alter func(*media.Request)
		param string
	}{
		{name: "lossless", alter: func(*media.Request) {}},
		{name: "media kind", alter: func(request *media.Request) { request.Kind = media.KindVideo }, param: "media_kind"},
		{name: "operation", alter: func(request *media.Request) { request.Operation = media.OperationUpscale }, param: "operation"},
		{name: "input", alter: func(request *media.Request) { request.Inputs = []media.ArtifactReference{{ArtifactID: "art_1"}} }, param: "inputs"},
		{name: "mask", alter: func(request *media.Request) { request.Mask = &media.ArtifactReference{ArtifactID: "mask_1"} }, param: "mask"},
		{name: "negative prompt", alter: func(request *media.Request) { request.NegativePrompt = "rain" }, param: "negative_prompt"},
		{name: "one dimension", alter: func(request *media.Request) { request.Output.Width = 1024 }, param: "output.width"},
		{name: "exact dimensions", alter: func(request *media.Request) { request.Output.Width, request.Output.Height = 1024, 1024 }, param: "output.width"},
		{name: "invalid aspect", alter: func(request *media.Request) { request.Output.AspectRatio = "wide" }, param: "output.aspect_ratio"},
		{name: "quality", alter: func(request *media.Request) { request.Output.Quality = "high" }, param: "output.quality"},
		{name: "duration", alter: func(request *media.Request) { request.Output.DurationSeconds = 1 }, param: "output.duration_seconds"},
		{name: "unknown option sorted", alter: func(request *media.Request) {
			request.ProviderOptions = map[string]json.RawMessage{"zeta": json.RawMessage(`1`), "alpha": json.RawMessage(`1`)}
		}, param: "provider_options.alpha"},
		{name: "wrong option type", alter: func(request *media.Request) {
			request.ProviderOptions = map[string]json.RawMessage{"seed": json.RawMessage(`"1"`)}
		}, param: "provider_options.seed"},
		{name: "option out of range", alter: func(request *media.Request) {
			request.ProviderOptions = map[string]json.RawMessage{"seed": json.RawMessage(`11`)}
		}, param: "provider_options.seed"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := base
			test.alter(&request)
			decision := Evaluate(strict, request)
			if err := decision.Validate(); err != nil {
				t.Fatalf("decision is invalid: %v", err)
			}
			if test.param == "" {
				if !decision.IsLossless() {
					t.Fatalf("decision = %+v, want lossless", decision)
				}
				return
			}
			if decision.IsLossless() || decision.Issue == nil ||
				decision.Issue.Code != provider.UnsupportedProviderCapabilityCode || decision.Issue.Param != test.param {
				t.Fatalf("decision = %+v, want unsupported %s", decision, test.param)
			}
		})
	}
}

func TestEvaluateAcceptsOnlyRepresentableConfiguredFields(t *testing.T) {
	t.Parallel()

	profile := Profile{Operations: map[media.Operation]OperationProfile{
		media.OperationGenerate: {
			MaximumInputs:       0,
			SupportsDimensions:  true,
			SupportsAspectRatio: false,
			SupportsQuality:     true,
			ProviderOptions: map[string]OptionRule{
				"temperature": {Kind: OptionNumber},
				"format":      {Kind: OptionString},
			},
		},
	}}
	request := media.Request{
		Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro", Prompt: "draw",
		Output: media.OutputOptions{Count: 1, Width: 1536, Height: 1024, AspectRatio: "3:2", Quality: "high"},
		ProviderOptions: map[string]json.RawMessage{
			"temperature": json.RawMessage(`0.7`),
			"format":      json.RawMessage(`"png"`),
		},
	}
	if decision := Evaluate(profile, request); !decision.IsLossless() {
		t.Fatalf("decision = %+v, want lossless", decision)
	}
	request.Output.AspectRatio = "16:9"
	if decision := Evaluate(profile, request); decision.Issue == nil || decision.Issue.Param != "output.aspect_ratio" {
		t.Fatalf("mismatched dimension ratio decision = %+v", decision)
	}
}
