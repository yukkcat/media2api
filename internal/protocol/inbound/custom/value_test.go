package custom

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestCompileAndRenderForEachWithOptionalFields(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionURL, json.RawMessage(`{
		"id":{"$ref":"job.id"},
		"status":{"$ref":"job.status"},
		"images":{"$for_each":{"path":"job.result.artifacts","item":{
			"id":{"$ref":"artifact.id"},
			"url":{"$omit_if_empty":{"$ref":"artifact.url"}},
			"width":{"$ref":"artifact.width"}
		}}}
	}`))

	created := time.Date(2026, 9, 3, 1, 2, 3, 0, time.UTC)
	jobValue := jobcontrol.Job{
		Snapshot: intake.JobSnapshot{
			ID:               "job_01JTEST",
			Status:           job.StatusSucceeded,
			CreatedAt:        created,
			CanonicalRequest: media.Request{Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "image-pro"},
		},
		Result: &media.Result{},
	}
	artifacts := []jobcontrol.Artifact{
		{ID: "art_one", Width: 1024, URL: "https://cdn.example.test/one.png"},
		{ID: "art_two", Width: 512},
	}
	rendered, err := template.Render(PhaseSucceeded, jobValue, artifacts, "req_test")
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(rendered, &body); err != nil {
		t.Fatalf("decode rendered response: %v", err)
	}
	images, ok := body["images"].([]any)
	if !ok || len(images) != 2 {
		t.Fatalf("images = %#v", body["images"])
	}
	first := images[0].(map[string]any)
	if first["id"] != "art_one" || first["url"] != "https://cdn.example.test/one.png" || first["width"] != float64(1024) {
		t.Fatalf("first image = %#v", first)
	}
	second := images[1].(map[string]any)
	if _, exists := second["url"]; exists {
		t.Fatalf("empty optional URL was not omitted: %#v", second)
	}
}

func TestCompileRejectsUnsafeOrUnknownReferences(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
	}{
		{name: "tenant", body: `{"tenant":{"$ref":"job.tenant_id"}}`},
		{name: "artifact outside loop", body: `{"url":{"$ref":"artifact.url"}}`},
		{name: "unknown control", body: `{"value":{"$eval":"network"}}`},
		{name: "mixed controls", body: `{"$ref":"job.id","extra":true}`},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			definition := baseDefinition(ModeAsync, ProjectionAuto)
			definition.Response.Succeeded = json.RawMessage(test.body)
			if _, err := Compile(definition); err == nil || !strings.Contains(err.Error(), "custom Client Template definition is invalid") {
				t.Fatalf("Compile() error = %v, want invalid definition", err)
			}
		})
	}
}

func TestCompileRejectsProjectionMismatch(t *testing.T) {
	t.Parallel()

	definition := baseDefinition(ModeAsync, ProjectionMetadata)
	definition.Response.Succeeded = json.RawMessage(`{"image":{"$for_each":{"path":"job.result.artifacts","item":{"data":{"$ref":"artifact.base64"}}}}}`)
	if _, err := Compile(definition); err == nil || !strings.Contains(err.Error(), "metadata projection cannot satisfy") {
		t.Fatalf("Compile() error = %v, want projection mismatch", err)
	}
}

func TestForEachRejectsMoreThanMaximumProjectedArtifacts(t *testing.T) {
	t.Parallel()

	template := mustTemplate(t, ModeAsync, ProjectionMetadata, json.RawMessage(`{
		"images":{"$for_each":{"path":"job.result.artifacts","item":{"id":{"$ref":"artifact.id"}}}}
	}`))
	artifacts := make([]jobcontrol.Artifact, maxArrayItems+1)
	for index := range artifacts {
		artifacts[index] = jobcontrol.Artifact{ID: fmt.Sprintf("art_%d", index)}
	}
	_, err := template.Render(PhaseSucceeded, jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: "job_test", Status: job.StatusSucceeded}, Result: &media.Result{},
	}, artifacts, "req_test")
	if err == nil || !strings.Contains(err.Error(), "exceeds 64 items") {
		t.Fatalf("Render() error = %v, want array limit", err)
	}
}

func TestCompileJSONRejectsTrailingDataAndUnknownFields(t *testing.T) {
	t.Parallel()

	definition := baseDefinition(ModeAsync, ProjectionMetadata)
	raw, err := json.Marshal(definition)
	if err != nil {
		t.Fatalf("marshal definition: %v", err)
	}
	if _, err := CompileJSON(append(raw, []byte(` {}`)...)); err == nil {
		t.Fatal("CompileJSON() accepted trailing JSON")
	}
	unknown := append([]byte(`{"unknown":true,`), raw[1:]...)
	if _, err := CompileJSON(unknown); err == nil {
		t.Fatal("CompileJSON() accepted an unknown field")
	}
}

func TestPathSupportsDottedAndJSONPointerForms(t *testing.T) {
	t.Parallel()

	root := map[string]any{
		"input": map[string]any{
			"images": []any{map[string]any{"artifact_id": "art_dotted"}},
			"a/b":    "pointer-value",
		},
	}
	value, found, err := lookupPath(root, "input.images[0].artifact_id")
	if err != nil || !found || value != "art_dotted" {
		t.Fatalf("dotted lookup = %#v, %v, %v", value, found, err)
	}
	value, found, err = lookupPath(root, "/input/a~1b")
	if err != nil || !found || value != "pointer-value" {
		t.Fatalf("pointer lookup = %#v, %v, %v", value, found, err)
	}
	if _, err := parsePath("input..prompt"); err == nil {
		t.Fatal("parsePath() accepted an empty segment")
	}
}

func baseDefinition(mode Mode, projection Projection) Definition {
	return Definition{
		Revision: "test-client-v1",
		Mode:     mode,
		Request: RequestMapping{
			Kind:       media.KindImage,
			Operation:  media.OperationGenerate,
			ModelPath:  "model",
			PromptPath: "prompt",
		},
		Response: ResponseMapping{
			Projection: projection,
			Accepted:   json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},"request_id":{"$ref":"request_id"}}`),
			Pending:    json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},"request_id":{"$ref":"request_id"}}`),
			Succeeded:  json.RawMessage(`{"status":{"$ref":"job.status"}}`),
			Failed:     json.RawMessage(`{"code":{"$ref":"error.code"}}`),
			Canceled:   json.RawMessage(`{"status":{"$ref":"job.status"}}`),
		},
	}
}

func mustTemplate(t *testing.T, mode Mode, projection Projection, succeeded json.RawMessage) *Template {
	t.Helper()
	definition := baseDefinition(mode, projection)
	definition.Response.Succeeded = succeeded
	template, err := Compile(definition)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	return template
}
