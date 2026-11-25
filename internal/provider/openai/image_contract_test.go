package openai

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

func TestIntermediateCandidateCountOmittedBeforeHTTP(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"AQID"}]}`))
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"systemInstruction":{"parts":[{"text":"system"}]},"contents":[{"role":"user","parts":[{"text":"previous"}]},{"role":"user","parts":[{"text":"boat","thoughtSignature":"signature"}]}],"generationConfig":{"candidateCount":2,"temperature":0.5}}`)}
	if err := snapshot.Request.BindImageContract("GEMINI"); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(snapshot.Request.ImageContract)
	decision := executor.PlanSubmission(snapshot.Capability())
	if decision.Issue != nil {
		t.Fatalf("plan: %+v", decision)
	}
	result := executor.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Failure != nil {
		t.Fatalf("submission: %+v", result)
	}
	if received["prompt"] != "boat" {
		t.Fatalf("incorrect prompt/count: %v", received)
	}
	if _, exists := received["n"]; exists {
		t.Fatalf("auto count was sent upstream: %v", received)
	}
	for _, field := range []string{"generationConfig", "candidateCount", "temperature", "systemInstruction", "thoughtSignature"} {
		if _, ok := received[field]; ok {
			t.Fatalf("unmapped field %s sent", field)
		}
	}
	after, _ := json.Marshal(snapshot.Request.ImageContract)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("source was mutated")
	}
}

func TestOpenAIProviderCountFollowsIntermediateCountMode(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t, "https://provider.example", Config{})
	for _, test := range []struct {
		name           string
		count          int
		explicit       bool
		wantCount      float64
		wantCountField bool
	}{
		{name: "native auto leaves upstream default", count: 1},
		{name: "explicit count is projected", count: 3, explicit: true, wantCount: 3, wantCountField: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.Request.Output.Count = test.count
			snapshot.Request.CountExplicit = test.explicit
			if err := snapshot.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			request, err := executor.generationRequest(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			count, exists := body["n"]
			if exists != test.wantCountField {
				t.Fatalf("n field present = %t, want %t; body=%+v", exists, test.wantCountField, body)
			}
			if exists && count != test.wantCount {
				t.Fatalf("n = %v, want %v", count, test.wantCount)
			}
		})
	}
}

func TestOpenAILocalUnitUsesEffectiveImageIntent(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"AQID"}]}`))
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.Output.Count, snapshot.Request.CountExplicit = 4, true
	snapshot.Request.ProviderOptions = map[string]json.RawMessage{
		"output_format": json.RawMessage(`"webp"`),
		"moderation":    json.RawMessage(`"low"`),
	}
	if err := snapshot.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	one := 1
	snapshot.Request.ImageContract.Output.Count.Value = &one
	snapshot.Request.ImageContract.Output.MediaType = nil
	snapshot.Request.Output.Count = 1
	snapshot.Request.ImageRulePaths = []string{"output.count", "output.media_type"}
	snapshot.Request.LocalImageIndex = 2
	result := executor.Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Failure != nil {
		t.Fatalf("submission: %+v", result)
	}
	if received["n"] != float64(1) || received["output_format"] != nil || received["moderation"] != "low" {
		t.Fatalf("local image intent not respected: %+v", received)
	}
}
