package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
)

func TestParseRouteSimulateConfig(t *testing.T) {
	t.Parallel()

	tenantRaw := ulid.Make().String()
	modelRevisionRaw := ulid.Make().String()
	config, err := parseRouteSimulateConfig([]string{
		"--tenant-id=ten_" + tenantRaw,
		"--model-revision-id=mr_" + modelRevisionRaw,
		"--seed=attempt-seed-1",
		"--request-file=request.json",
	})
	if err != nil {
		t.Fatalf("parseRouteSimulateConfig() error = %v", err)
	}
	if config.TenantID != "ten_"+tenantRaw || config.ModelRevisionID != "mr_"+modelRevisionRaw ||
		config.SelectionSeed != "attempt-seed-1" || config.RequestFile != "request.json" {
		t.Fatalf("parsed config = %+v", config)
	}
}

func TestParseRouteSimulateConfigRejectsIncompleteOrInvalidInput(t *testing.T) {
	t.Parallel()

	tenantID := "ten_" + ulid.Make().String()
	modelRevisionID := "mr_" + ulid.Make().String()
	tests := [][]string{
		nil,
		{"--tenant-id=" + tenantID, "--model-revision-id=" + modelRevisionID, "--seed=seed"},
		{"--tenant-id=" + tenantID, "--model-revision-id=" + modelRevisionID, "--seed= seed", "--request-file=request.json"},
		{"--tenant-id=mr_" + ulid.Make().String(), "--model-revision-id=" + modelRevisionID, "--seed=seed", "--request-file=request.json"},
		{"--tenant-id=" + tenantID, "--model-revision-id=pm_" + ulid.Make().String(), "--seed=seed", "--request-file=request.json"},
		{"--tenant-id=" + tenantID, "--model-revision-id=" + modelRevisionID, "--seed=seed", "--request-file=request.json", "extra"},
	}
	for _, args := range tests {
		if _, err := parseRouteSimulateConfig(args); err == nil {
			t.Fatalf("parseRouteSimulateConfig(%v) expected an error", args)
		}
	}
}

func TestDecodeRouteSimulationRequest(t *testing.T) {
	t.Parallel()

	request, err := decodeRouteSimulationRequest(strings.NewReader(`{
		"kind":"image",
		"operation":"edit",
		"public_model_id":"image-pro",
		"prompt":"paint it blue",
		"negative_prompt":"text",
		"input_artifact_ids":["art_input"],
		"mask_artifact_id":"art_mask",
		"output":{"count":2,"width":1024,"height":1024,"aspect_ratio":"1:1","quality":"high"},
		"provider_options":{"seed":7}
	}`))
	if err != nil {
		t.Fatalf("decodeRouteSimulationRequest() error = %v", err)
	}
	if request.RequestID != "route-simulation" || request.Kind != media.KindImage || request.Operation != media.OperationEdit ||
		request.PublicModelID != "image-pro" || request.Prompt != "paint it blue" || request.NegativePrompt != "text" ||
		len(request.Inputs) != 1 || request.Inputs[0].ArtifactID != "art_input" || request.Mask == nil ||
		request.Mask.ArtifactID != "art_mask" || request.Output.Count != 2 || request.Output.Width != 1024 ||
		request.Output.Height != 1024 || request.Output.AspectRatio != "1:1" || request.Output.Quality != "high" ||
		string(request.ProviderOptions["seed"]) != "7" {
		t.Fatalf("decoded request = %+v", request)
	}
}

func TestDecodeRouteSimulationRequestRejectsUnsafeDocuments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		payload string
	}{
		{name: "unknown field", payload: `{"kind":"image","operation":"generate","public_model_id":"image-pro","prompt":"draw","output":{"count":1},"extra":true}`},
		{name: "multiple values", payload: `{"kind":"image","operation":"generate","public_model_id":"image-pro","prompt":"draw","output":{"count":1}} {}`},
		{name: "invalid request", payload: `{"kind":"image","operation":"generate","public_model_id":"image-pro","output":{"count":1}}`},
		{name: "too large", payload: strings.Repeat(" ", maxRouteSimulationRequestBytes+1)},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := decodeRouteSimulationRequest(strings.NewReader(test.payload)); err == nil {
				t.Fatal("decodeRouteSimulationRequest() expected an error")
			}
		})
	}
}

func TestRouteSimulationOutputUsesStableJSONNames(t *testing.T) {
	t.Parallel()

	channelID := ulid.Make().String()
	credentialID := ulid.Make().String()
	document := controlplane.Simulation{
		TenantID:        "ten_" + ulid.Make().String(),
		ModelRevisionID: "mr_" + ulid.Make().String(),
		Route: &controlplane.RouteSnapshot{
			ChannelID:    "chn_" + channelID,
			CredentialID: "cred_" + credentialID,
		},
	}
	payload, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if !bytes.Contains(payload, []byte(`"channel_id":"chn_`+channelID+`"`)) ||
		!bytes.Contains(payload, []byte(`"credential_id":"cred_`+credentialID+`"`)) ||
		!bytes.Contains(payload, []byte(`"health_applied":false`)) ||
		bytes.Contains(payload, []byte(`"ChannelID"`)) || bytes.Contains(payload, []byte(`"CredentialID"`)) {
		t.Fatalf("output leaked Go field names: %s", payload)
	}
}

func TestRunCommandRouteSimulateValidatesDatabaseBeforeOpeningRequest(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	args := []string{
		"route",
		"simulate",
		"--tenant-id=ten_" + ulid.Make().String(),
		"--model-revision-id=mr_" + ulid.Make().String(),
		"--seed=attempt-seed-1",
		"--request-file=does-not-exist.json",
	}
	if code := runCommand(args, func(string) (string, bool) { return "", false }, &stdout, &stderr); code != 1 {
		t.Fatalf("runCommand() code = %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "DATABASE_URL is required") {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

func TestRunCommandRouteRequiresSimulateSubcommand(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := runCommand([]string{"route"}, func(string) (string, bool) { return "", false }, &stdout, &stderr); code != 2 {
		t.Fatalf("runCommand() code = %d, want 2", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "route simulate") {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}
