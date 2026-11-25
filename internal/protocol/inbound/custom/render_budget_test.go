package custom

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestRenderBoundedPreservesProductionOutputAtByteLimit(t *testing.T) {
	t.Parallel()
	template := mustTemplate(t, ModeSync, ProjectionBase64, json.RawMessage(`{"images":{"$for_each":{"path":"job.artifacts","item":{"id":{"$ref":"artifact.id"},"base64":{"$ref":"artifact.base64"}}}}}`))
	current := jobcontrol.Job{Result: &media.Result{}}
	artifacts := []jobcontrol.Artifact{{ID: "one", Bytes: []byte("image-one")}, {ID: "two", Bytes: []byte("image-two")}}
	want, err := template.Render(PhaseSucceeded, current, artifacts, "preview")
	if err != nil {
		t.Fatal(err)
	}
	got, err := template.RenderBounded(PhaseSucceeded, current, artifacts, "preview", len(want))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("bounded output differs: %s, %v; want %s", got, err, want)
	}
	if got, err = template.RenderBounded(PhaseSucceeded, current, artifacts, "preview", len(want)-1); !errors.Is(err, errRenderBytes) || got != nil {
		t.Fatalf("oversized output returned: %s, %v", got, err)
	}
}

func TestRenderBoundedStopsRepeatedEscapedReferencesBeforeSerialization(t *testing.T) {
	t.Parallel()
	template := mustTemplate(t, ModeSync, ProjectionMetadata, json.RawMessage(`{"images":{"$for_each":{"path":"job.artifacts","item":{"prompt":{"$ref":"job.result.revised_prompt"}}}}}`))
	current := jobcontrol.Job{Result: &media.Result{RevisedPrompt: strings.Repeat("<", 2048)}}
	artifacts := make([]jobcontrol.Artifact, 32)
	got, err := template.RenderBounded(PhaseSucceeded, current, artifacts, "preview", 64<<10)
	if !errors.Is(err, errRenderBytes) || got != nil {
		t.Fatalf("repeated reference did not exhaust byte budget: %s, %v", got, err)
	}
	// Budgets belong to one evaluation; a failed preview cannot poison another.
	current.Result.RevisedPrompt = "short"
	if _, err = template.RenderBounded(PhaseSucceeded, current, artifacts, "preview", 64<<10); err != nil {
		t.Fatal(err)
	}
}

func TestRenderBoundedStopsNestedOutputLoopExpansion(t *testing.T) {
	t.Parallel()
	var item any = "leaf"
	for range 3 {
		item = map[string]any{"$for_each": map[string]any{"path": "job.artifacts", "item": item}}
	}
	raw, err := json.Marshal(map[string]any{"images": item})
	if err != nil {
		t.Fatal(err)
	}
	template := mustTemplate(t, ModeSync, ProjectionMetadata, raw)
	current := jobcontrol.Job{Result: &media.Result{}}
	got, err := template.RenderBounded(PhaseSucceeded, current, make([]jobcontrol.Artifact, 32), "preview", 1<<20)
	if !errors.Is(err, errRenderWork) || got != nil {
		t.Fatalf("nested loop did not exhaust work budget: %s, %v", got, err)
	}
}

func TestMapRequestBoundedSharesProductionMappingAndByteBudget(t *testing.T) {
	t.Parallel()
	template := editClientTemplate(t)
	body := editClientBody(t, "")
	want, err := template.MapRequest(body, "preview")
	if err != nil {
		t.Fatal(err)
	}
	got, err := template.MapRequestBounded(body, "preview", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("bounded request differs: %s; want %s", gotJSON, wantJSON)
	}
	body["description"] = strings.Repeat("<", 2048)
	if _, err = template.MapRequestBounded(body, "preview", 1024); err == nil || !strings.Contains(err.Error(), "byte budget") {
		t.Fatalf("request expansion was accepted: %v", err)
	}
}

func TestImageMappingUsesItsExplicitBudgetThroughContractValidation(t *testing.T) {
	template := editClientTemplate(t)
	body := editClientBody(t, "")
	prompt := strings.Repeat("p", 2<<20)
	body["description"] = prompt
	command, err := template.MapRequestBounded(body, "", len(prompt)+4096)
	if err != nil {
		t.Fatalf("mapped request was rejected within its explicit budget: %v", err)
	}
	if command.CanonicalRequest.Prompt != prompt {
		t.Fatal("large mapped prompt was changed")
	}
	if _, err := template.MapRequestBounded(body, "", len(prompt)-1); err == nil || !strings.Contains(err.Error(), "byte budget") {
		t.Fatalf("mapping did not enforce its budget: %v", err)
	}
	if _, err := template.MapRequest(body, ""); err == nil {
		t.Fatal("default mapping accepted a request above its admission budget")
	}
}

func TestBoundedTemplateEvaluationRejectsInvalidBudget(t *testing.T) {
	t.Parallel()
	template := mustTemplate(t, ModeSync, ProjectionMetadata, json.RawMessage(`{"ok":true}`))
	if _, err := template.RenderBounded(PhaseSucceeded, jobcontrol.Job{}, nil, "", 0); err == nil {
		t.Fatal("RenderBounded accepted a zero budget")
	}
	if _, err := template.MapRequestBounded(map[string]any{}, "", -1); err == nil {
		t.Fatal("MapRequestBounded accepted a negative budget")
	}
}
