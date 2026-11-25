package media

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRequestValidateAndClone(t *testing.T) {
	req := Request{
		Kind:          KindImage,
		Operation:     OperationEdit,
		PublicModelID: "image-pro",
		Prompt:        "remove the background",
		Inputs:        []ArtifactRef{{ArtifactID: "art_input"}},
		Mask:          &ArtifactRef{ArtifactID: "art_mask"},
		Output:        OutputOptions{Count: 2, Width: 1024, Height: 1024, Quality: "high"},
		ProviderOptions: map[string]json.RawMessage{
			"seed": json.RawMessage(`42`),
		},
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	clone := req.Clone()
	clone.Inputs[0].ArtifactID = "changed"
	clone.Mask.ArtifactID = "changed"
	clone.ProviderOptions["seed"][0] = '9'
	if reflect.DeepEqual(req, clone) {
		t.Fatal("clone should be independent")
	}
	if req.Inputs[0].ArtifactID != "art_input" || req.Mask.ArtifactID != "art_mask" || string(req.ProviderOptions["seed"]) != "42" {
		t.Fatalf("clone mutated source: %+v", req)
	}
}

func TestRequestValidateRejectsInvalidPayload(t *testing.T) {
	valid := Request{Kind: KindImage, Operation: OperationGenerate, PublicModelID: "image-pro", Prompt: "a house", Output: OutputOptions{Count: 1}}
	tests := []struct {
		name string
		edit func(*Request)
	}{
		{"kind", func(r *Request) { r.Kind = "video" }},
		{"operation", func(r *Request) { r.Operation = "unknown" }},
		{"model", func(r *Request) { r.PublicModelID = " " }},
		{"prompt or input", func(r *Request) { r.Prompt = "" }},
		{"count", func(r *Request) { r.Output.Count = 0 }},
		{"negative width", func(r *Request) { r.Output.Width = -1 }},
		{"one-sided dimensions", func(r *Request) { r.Output.Width = 1024 }},
		{"ratio", func(r *Request) { r.Output.AspectRatio = "1:0" }},
		{"input id", func(r *Request) { r.Inputs = []ArtifactRef{{}} }},
		{"mask id", func(r *Request) { r.Mask = &ArtifactRef{} }},
		{"option key", func(r *Request) { r.ProviderOptions = map[string]json.RawMessage{" ": json.RawMessage(`true`)} }},
		{"option value", func(r *Request) { r.ProviderOptions = map[string]json.RawMessage{"seed": json.RawMessage(`not-json`)} }},
		{"nil option value", func(r *Request) { r.ProviderOptions = map[string]json.RawMessage{"seed": nil} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := valid.Clone()
			test.edit(&request)
			if err := request.Validate(); err == nil {
				t.Fatal("invalid request was accepted")
			}
		})
	}

	withInput := valid.Clone()
	withInput.Prompt = ""
	withInput.Inputs = []ArtifactRef{{ArtifactID: "art_input"}}
	if err := withInput.Validate(); err != nil {
		t.Fatalf("input-only request rejected: %v", err)
	}
}

func TestResultCloneAndValidate(t *testing.T) {
	result := Result{
		Artifacts: []Artifact{{ArtifactID: "art_1", MediaType: "image/png", Width: 64, Height: 64, SizeBytes: 100}},
		Usage:     Usage{InputUnits: 1, OutputUnits: 1},
		Warnings:  []string{"provider normalized the prompt"},
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("valid result rejected: %v", err)
	}
	clone := result.Clone()
	clone.Artifacts[0].ArtifactID = "changed"
	clone.Warnings[0] = "changed"
	if result.Artifacts[0].ArtifactID != "art_1" || result.Warnings[0] != "provider normalized the prompt" {
		t.Fatal("result clone mutated source")
	}
}

func TestPublicSurfaceDoesNotExposeDeliveryOrTenantFields(t *testing.T) {
	for _, field := range []string{"RequestID", "TenantID", "ChannelID", "CredentialID", "URL", "Base64", "Path"} {
		if _, ok := reflect.TypeOf(Request{}).FieldByName(field); ok {
			t.Fatalf("Request exposes forbidden field %q", field)
		}
		if _, ok := reflect.TypeOf(Result{}).FieldByName(field); ok {
			t.Fatalf("Result exposes forbidden field %q", field)
		}
	}
}
