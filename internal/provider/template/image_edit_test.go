package template

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func editTemplate(t *testing.T) *Template {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/examples/image-ir-edit-provider.json")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Publication stores normalized JSON; both forms must have identical behavior.
	raw, err = tpl.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	tpl, err = CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

func editRequest(t *testing.T) media.Request {
	t.Helper()
	r := testRequest()
	r.CountExplicit = true
	r.Operation = media.OperationEdit
	r.Inputs = []media.ArtifactReference{{ArtifactID: "art-first", MediaType: "image/png"}, {ArtifactID: "art-second", MediaType: "image/png"}}
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	if r.ImageContract == nil {
		t.Fatal("missing IR")
	}
	r.ImageContract.Bindings[1].Role = "reference"
	return r
}

func TestImageEditTemplatePreservesOrderedInputsAndConstraints(t *testing.T) {
	r := editRequest(t)
	c := r.ImageContract
	c.Assets[0], c.Assets[1] = c.Assets[1], c.Assets[0]
	c.Messages[0].Parts = append(c.Messages[0].Parts, c.Messages[0].Parts[1])
	c.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1024, Height: 512}, AspectRatio: &ic.Ratio{Width: 2, Height: 1}}
	mime, background, textMode, negative := "image/png", "transparent", "forbid", ""
	c.Output.MediaType, c.Output.Background, c.Output.TextMode = &mime, &background, &textMode
	c.Generation = &ic.Generation{NegativePrompt: &negative, Seed: &ic.Seed{Mode: "fixed", Value: "0"}, Quality: &ic.ProfileValue{Profile: "example.quality", Version: "1.0.0", Value: "fine"}}
	r.Prompt, r.Output.Count = "stale", 9
	r.Inputs = []media.ArtifactReference{r.Inputs[1], r.Inputs[0], {ArtifactID: "art-foreign", MediaType: "image/png"}}
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"request_id":"provider-42","revised_prompt":"clear lake","data":[{"value":"b3V0","mime":"image/png"}]}`)
	}))
	defer server.Close()
	tpl := editTemplate(t)
	resolver := &resolverFixture{objects: map[string][]byte{"art-first": []byte("first"), "art-second": []byte("second")}}
	snapshot := testSnapshot(r)
	snapshot.TemplateRevision = tpl.Revision()
	result := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted {
		t.Fatalf("submit: %+v failure=%+v", result, result.Failure)
	}
	defer closeOutputs(result.Completion.Outputs)
	if !reflect.DeepEqual(resolver.calls, []string{"art-first", "art-second", "art-first"}) {
		t.Fatalf("input order: %v", resolver.calls)
	}
	images := got["images"].([]any)
	for i, want := range []string{"first", "second", "first"} {
		entry := images[i].(map[string]any)
		role := "source"
		if i == 1 {
			role = "reference"
		}
		if entry["data"] != base64.StdEncoding.EncodeToString([]byte(want)) || entry["mime"] != "image/png" || entry["role"] != role {
			t.Fatalf("image %d: %v", i, entry)
		}
	}
	if got["description"] != "draw a lake" || got["amount"] != float64(1) || got["model_name"] != "upstream-model" || got["geometry_pixels_width"] != float64(1024) || got["geometry_pixels_height"] != float64(512) || got["geometry_aspect_ratio_width"] != float64(2) || got["background"] != background || got["media_type"] != mime || got["text_mode"] != textMode || got["negative_prompt"] != "" {
		t.Fatalf("lost constraints: %v", got)
	}
	if !reflect.DeepEqual(got["seed"], map[string]any{"mode": "fixed", "value": "0"}) || !reflect.DeepEqual(got["quality"], map[string]any{"profile": "example.quality", "version": "1.0.0", "value": "fine"}) {
		t.Fatalf("profile values changed: %v", got)
	}
	if _, exists := got["geometry_resolution"]; exists {
		t.Fatal("absent optional field emitted")
	}
	if result.Completion.ProviderRequestID != "provider-42" || result.Completion.RevisedPrompt != "clear lake" {
		t.Fatalf("lost response fields: %+v", result.Completion)
	}
}

func TestImageEditTemplateOmitsOptionalIntentButRejectsMask(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if !strings.HasPrefix(body["description"].(string), "draw a lake") || len(body["images"].([]any)) != 2 {
			t.Errorf("lost required edit input: %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"value":"b3V0","mime":"image/png"}]}`)
	}))
	defer server.Close()
	for _, name := range []string{"history", "interleaved", "extension", "mask", "unused_asset", "unconsumed_geometry", "required_text", "count_mode", "mapped_at_most"} {
		t.Run(name, func(t *testing.T) {
			r := editRequest(t)
			tpl := editTemplate(t)
			d := tpl.Definition()
			switch name {
			case "history":
				r.ImageContract.Messages = append(r.ImageContract.Messages, r.ImageContract.Messages[0])
			case "interleaved":
				r.ImageContract.Messages[0].Parts = append(r.ImageContract.Messages[0].Parts, r.ImageContract.Messages[0].Parts[0])
			case "extension":
				r.ImageContract.Extensions = []ic.Extension{{Namespace: "media2api.openai.options", Version: "1.0.0", Value: json.RawMessage(`{"x":true}`)}}
			case "mask":
				r.ImageContract.Bindings[1].Role = "mask"
				r.ImageContract.Bindings[1].TargetBindingID = r.ImageContract.Bindings[0].ID
				r.ImageContract.Bindings[1].Mask = &ic.Mask{Channel: "alpha", Selected: "zero", Purpose: "editable_region", CoordinateSpace: "target_pixels"}
			case "unused_asset":
				a := r.ImageContract.Assets[0]
				a.ID = "unused"
				r.ImageContract.Assets = append(r.ImageContract.Assets, a)
			case "unconsumed_geometry":
				r.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1024, Height: 1024}}
				delete(d.Submit.Body.object, "geometry_pixels_height")
			case "required_text":
				mode := "require"
				r.ImageContract.Output.TextMode = &mode
			case "mapped_at_most":
				r.ImageContract.Output.Count.Mode = "at_most"
			case "count_mode":
				r.ImageContract.Output.Count.Mode = "at_most"
				delete(d.Submit.Body.object, "count_mode")
			}
			var err error
			tpl, err = Compile(d)
			if err != nil {
				t.Fatal(err)
			}
			resolver := &resolverFixture{objects: map[string][]byte{"art-first": []byte("a"), "art-second": []byte("b")}}
			snapshot := testSnapshot(r)
			snapshot.TemplateRevision = tpl.Revision()
			result := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot)
			if name == "mask" || name == "unused_asset" || name == "required_text" {
				if result.Disposition != provider.SubmissionNotSent || resolver.callCount() != 0 {
					t.Fatalf("invalid request reached I/O: %+v, reads=%d", result, resolver.callCount())
				}
				return
			}
			if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
				t.Fatalf("optional intent was rejected: %+v, failure=%+v", result, result.Failure)
			}
			defer closeOutputs(result.Completion.Outputs)
			if resolver.callCount() != 2 {
				t.Fatalf("image inputs not preserved: %v", resolver.calls)
			}
			if name != "mapped_at_most" && len(result.Completion.Warnings) == 0 {
				t.Fatal("missing omission warning")
			}
			if name == "count_mode" && !strings.Contains(strings.Join(result.Completion.Warnings, "\n"), "output.count") {
				t.Fatalf("missing count omission: %v", result.Completion.Warnings)
			}
		})
	}
	if calls.Load() != 6 {
		t.Fatalf("supplier calls: %d", calls.Load())
	}
}

func TestImageEditTemplateRejectsMIMEMismatchAndStaleOutputLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"value":"YQ=="},{"value":"Yg=="}]}`)
	}))
	defer server.Close()
	tpl := editTemplate(t)
	r := editRequest(t)
	r.ImageContract.Assets[0].MediaType = "image/jpeg"
	resolver := &resolverFixture{objects: map[string][]byte{"art-first": []byte("a"), "art-second": []byte("b")}}
	snapshot := testSnapshot(r)
	snapshot.TemplateRevision = tpl.Revision()
	if got := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot); got.Disposition != provider.SubmissionNotSent || calls.Load() != 0 {
		t.Fatalf("MIME mismatch reached supplier: %+v", got)
	}
	r = editRequest(t)
	r.Output.Count = 9
	snapshot.Request = r
	got := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot)
	if got.Disposition == provider.SubmissionCompleted || calls.Load() != 1 {
		t.Fatalf("stale legacy count bypassed IR output limit: %+v", got)
	}
}

func TestImageEditTemplateRequiresUnconditionalIntentReferences(t *testing.T) {
	for _, name := range []string{"missing_role", "nested_loop", "hidden_prompt", "optional_count", "unscoped_input"} {
		t.Run(name, func(t *testing.T) {
			d := editTemplate(t).Definition()
			switch name {
			case "missing_role":
				delete(d.Submit.Body.object["images"].forEach.item.object, "role")
			case "nested_loop":
				d.Submit.Body.object["images"].forEach.item.object["nested"] = cloneValue(d.Submit.Body.object["images"])
			case "hidden_prompt":
				delete(d.Submit.Body.object, "description")
				d.Submit.Body.object["images"].forEach.item.object["prompt"] = jsonValue(t, `{"$ref":"image.messages[0].parts[0].text"}`)
			case "optional_count":
				d.Submit.Body.object["amount"] = jsonValue(t, `{"$omit_if_missing":{"$ref":"image.output.count.value"}}`)
			case "unscoped_input":
				d.Submit.Body.object["data"] = jsonValue(t, `{"$ref":"image.input.base64"}`)
			}
			_, err := Compile(d)
			if name == "missing_role" {
				if err != nil {
					t.Fatalf("optional role mapping rejected: %v", err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid mapping")
			}
		})
	}
}
