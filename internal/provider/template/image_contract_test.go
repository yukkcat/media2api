package template

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func imageTemplate(t *testing.T) *Template {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/examples/image-ir-provider.json")
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func imageTemplateRequest(t *testing.T) media.Request {
	t.Helper()
	r := testRequest()
	r.CountExplicit = true
	r.Output.Count = 2
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	if r.ImageContract == nil {
		t.Fatal("missing contract")
	}
	return r
}

func TestImageTemplateExecutesAuthoritativeIR(t *testing.T) {
	compiled := imageTemplate(t)
	r := imageTemplateRequest(t)
	r.Prompt = "stale prompt"
	r.Output.Count = 9
	want, err := compiled.PreviewImageRequest(r, "upstream-model")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"value":"YQ=="}]}`))
	}))
	defer server.Close()
	snapshot := testSnapshot(r)
	snapshot.TemplateRevision = compiled.Revision()
	submission := newTestExecutor(t, server.URL, compiled, nil).Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submit: %+v", submission)
	}
	if got["description"] != "draw a lake" || got["amount"] != float64(2) || got["model_name"] != "upstream-model" {
		t.Fatalf("wrong supplier JSON: %v", got)
	}
	encoded, _ := json.Marshal(got)
	if string(encoded) != string(want) {
		t.Fatalf("preview differs from Submit: %s != %s", encoded, want)
	}
}

func TestImageTemplateOmitsUnmappedIntentButRejectsMissingStructure(t *testing.T) {
	var calls atomic.Int32
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"value":"YQ=="},{"value":"Yg=="}]}`))
	}))
	defer server.Close()
	compiled := imageTemplate(t)
	legacy := compileTestTemplate(t, Operation{Method: "POST", Path: "/images", Body: jsonValue(t, `{"prompt":{"$ref":"request.prompt"}}`), Response: outputMapping("base64")}, nil, nil)
	for _, name := range []string{"legacy", "geometry", "generation", "text_mode", "missing_ir"} {
		t.Run(name, func(t *testing.T) {
			r := imageTemplateRequest(t)
			tpl := compiled
			switch name {
			case "legacy":
				tpl = legacy
			case "geometry":
				r.Output.Width, r.Output.Height = 1024, 1024
				r.ImageContract = nil
				_ = r.BindImageContract("OPENAI")
			case "generation":
				negative := "noise"
				r.ImageContract.Generation = &ic.Generation{NegativePrompt: &negative}
			case "text_mode":
				mode := "forbid"
				r.ImageContract.Output.TextMode = &mode
			case "missing_ir":
				r.ImageContract = nil
			}
			snapshot := testSnapshot(r)
			snapshot.TemplateRevision = tpl.Revision()
			outcome := newTestExecutor(t, server.URL, tpl, nil).Submit(context.Background(), snapshot)
			if name == "legacy" || name == "missing_ir" {
				if outcome.Disposition != provider.SubmissionNotSent {
					t.Fatalf("missing structure was accepted: %+v", outcome)
				}
				return
			}
			if outcome.Disposition != provider.SubmissionCompleted || outcome.Completion == nil {
				t.Fatalf("representable request failed: %+v, failure=%+v", outcome, outcome.Failure)
			}
			defer closeOutputs(outcome.Completion.Outputs)
			if len(outcome.Completion.Warnings) == 0 || !strings.Contains(strings.Join(outcome.Completion.Warnings, "\n"), map[string]string{"geometry": "output.geometry", "generation": "generation.negative_prompt", "text_mode": "output.text_mode"}[name]) {
				t.Fatalf("missing omission warning: %v", outcome.Completion.Warnings)
			}
		})
	}
	if calls.Load() != 3 || len(bodies) != 3 {
		t.Fatalf("expected three supplier calls, got %d", calls.Load())
	}
	for _, body := range bodies {
		if body["description"] != "draw a lake" || body["model_name"] != "upstream-model" || body["amount"] != float64(2) {
			t.Fatalf("required intent changed: %v", body)
		}
	}
}

func TestImageTemplateRequiresConsumedIntent(t *testing.T) {
	for _, body := range []string{
		`{"n":{"$ref":"image.output.count.value"},"model":{"$ref":"route.model"}}`,
		`{"prompt":{"$ref":"image.messages[0].parts[0].text"},"n":{"$ref":"image.output.count.value"}}`,
		`{"prompt":{"$ref":"request.prompt"},"n":{"$ref":"image.output.count.value"},"model":{"$ref":"route.model"}}`,
	} {
		d := imageTemplate(t).Definition()
		d.Submit.Body = jsonValue(t, body)
		if _, err := Compile(d); err == nil {
			t.Fatalf("accepted incomplete mapping %s", body)
		}
	}
	d := imageTemplate(t).Definition()
	d.Submit.Body = jsonValue(t, `{"prompt":{"$ref":"image.messages[0].parts[0].text"},"model":{"$ref":"route.model"}}`)
	if _, err := Compile(d); err != nil {
		t.Fatalf("optional count mapping should not be required: %v", err)
	}
	legacy := compileTestTemplate(t, Operation{Method: "POST", Path: "/images", Body: jsonValue(t, `{"prompt":{"$ref":"request.prompt"}}`), Response: outputMapping("base64")}, nil, nil)
	raw, _ := json.Marshal(legacy.Definition())
	if strings.Contains(string(raw), "image_contract") {
		t.Fatal("legacy normalized definition changed")
	}
}

func TestImageTemplateUnmappedCountRecordsAutoTarget(t *testing.T) {
	d := imageTemplate(t).Definition()
	delete(d.Submit.Body.object, "amount")
	tpl, err := Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"value":"YQ=="}]}`))
	}))
	defer server.Close()
	snapshot := testSnapshot(imageTemplateRequest(t))
	snapshot.TemplateRevision = tpl.Revision()
	submission := newTestExecutor(t, server.URL, tpl, nil).Submit(context.Background(), snapshot)
	if submission.Disposition != provider.SubmissionCompleted || submission.Completion == nil {
		t.Fatalf("submit: %+v", submission)
	}
	defer closeOutputs(submission.Completion.Outputs)
	if _, mapped := body["amount"]; mapped {
		t.Fatalf("unmapped count was sent: %v", body)
	}
	target := submission.Completion.ImageTarget
	if target == nil || target.Output.Count.Mode != "auto" || target.TemplateRevision != tpl.Revision() || target.CodecRevision != media.ImageCodecRevision {
		t.Fatalf("incorrect image target evidence: %+v", target)
	}
	if !strings.Contains(strings.Join(submission.Completion.Warnings, "\n"), "output.count") {
		t.Fatalf("missing count omission: %v", submission.Completion.Warnings)
	}
}

func TestImageTemplateCanConsumeOriginalPixelsWhenMapped(t *testing.T) {
	r := imageTemplateRequest(t)
	r.Output.Width, r.Output.Height = 1536, 1024
	r.ImageContract = nil
	if err := r.BindImageContract("OPENAI"); err != nil || r.ImageContract == nil {
		t.Fatalf("bind image contract: %v", err)
	}
	d := imageTemplate(t).Definition()
	d.Submit.Body = jsonValue(t, `{"model":{"$ref":"route.model"},"prompt":{"$ref":"image.messages[0].parts[0].text"},"amount":{"$ref":"image.output.count.value"},"width":{"$ref":"image.output.geometry.original_pixels.width"},"height":{"$ref":"image.output.geometry.original_pixels.height"}}`)
	compiled, err := Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	projected, omissions, err := compiled.imageRequestWithOmissions(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, omission := range omissions {
		if omission.Path == "output.geometry.original_pixels" {
			t.Fatalf("mapped original pixels were omitted: %+v", omissions)
		}
	}
	if projected.ImageContract == nil || projected.ImageContract.Output.Geometry == nil || projected.ImageContract.Output.Geometry.OriginalPixels == nil {
		t.Fatalf("original pixels were not retained: %+v", projected.ImageContract)
	}
	if got := projected.ImageContract.Output.Geometry.OriginalPixels; got.Width != 1536 || got.Height != 1024 {
		t.Fatalf("wrong original pixels: %+v", got)
	}
}

func TestImageTemplateRecordsUnmappedOriginalPixels(t *testing.T) {
	r := imageTemplateRequest(t)
	r.Output.Width, r.Output.Height = 1536, 1024
	r.ImageContract = nil
	if err := r.BindImageContract("OPENAI"); err != nil || r.ImageContract == nil {
		t.Fatalf("bind image contract: %v", err)
	}
	projected, omissions, err := imageTemplate(t).imageRequestWithOmissions(r)
	if err != nil {
		t.Fatal(err)
	}
	if projected.ImageContract == nil || projected.ImageContract.Output.Geometry != nil && projected.ImageContract.Output.Geometry.OriginalPixels != nil {
		t.Fatalf("unmapped original pixels were retained: %+v", projected.ImageContract)
	}
	found := false
	for _, omission := range omissions {
		if omission.Path == "output.geometry.original_pixels" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing original pixel omission: %+v", omissions)
	}
}
