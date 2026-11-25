package gemini

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestIntermediatePlanningAndSubmitOmitUnmappedFields(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"AQID"}}]}}]}`))
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.Output.Count = 2
	snapshot.Request.Output.Quality = "high"
	// These are valid OpenAI source controls. Gemini cannot express either one,
	// so both must be omitted after the request enters the intermediate state.
	snapshot.Request.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"png"`), "background": json.RawMessage(`"transparent"`)}
	if err := snapshot.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	if decision := executor.PlanSubmission(snapshot.Capability()); decision.Issue != nil {
		t.Fatalf("plan: %+v", decision)
	}
	projected, err := snapshot.Request.ProjectImageProtocol("GEMINI", snapshot.UpstreamModelID)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]any
	if err := json.Unmarshal(projected.NativeRequest.Body, &expected); err != nil {
		t.Fatal(err)
	}
	result := executor.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Failure != nil {
		t.Fatalf("submission: %+v", result)
	}
	if !reflect.DeepEqual(received, expected) {
		t.Fatalf("planner/HTTP divergence: received=%v expected=%v", received, expected)
	}
	config := received["generationConfig"].(map[string]any)
	for _, field := range []string{"candidateCount", "n", "quality", "output_format", "background"} {
		if _, ok := config[field]; ok {
			t.Fatalf("unmapped field %s sent", field)
		}
		if _, ok := received[field]; ok {
			t.Fatalf("unmapped field %s sent", field)
		}
	}
	if snapshot.Request.ImageContract.Output.Count.Mode != "auto" {
		t.Fatal("source was mutated")
	}
}
