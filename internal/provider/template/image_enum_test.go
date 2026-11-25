package template

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func enumValue(t *testing.T, ref, cases string) Value {
	t.Helper()
	var v Value
	if err := json.Unmarshal([]byte(`{"$enum":{"ref":"`+ref+`","cases":`+cases+`}}`), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestImageEnumsMapKnownValuesAndOmitUnknownQuality(t *testing.T) {
	d := editTemplate(t).Definition()
	d.Submit.Body.object["quality"] = enumValue(t, "image.generation.quality", `[{"from":{"profile":"demo.quality","version":"1.0.0","value":"fine"},"to":"hd"}]`)
	d.Submit.Body.object["images"].forEach.item.object["role"] = enumValue(t, "image.input.role", `[{"from":"source","to":"input"},{"from":"reference","to":"ref"}]`)
	tpl, err := Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := tpl.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	tpl, err = CompileJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := editRequest(t)
	r.ImageContract.Generation = &ic.Generation{Quality: &ic.ProfileValue{Profile: "demo.quality", Version: "1.0.0", Value: "fine"}}
	var calls atomic.Int32
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		images := body["images"].([]any)
		if images[0].(map[string]any)["role"] != "input" || images[1].(map[string]any)["role"] != "ref" {
			t.Errorf("bad mapped body: %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"value":"b3V0","mime":"image/png"}]}`)
	}))
	defer server.Close()
	for _, bad := range []string{"profile", "version", "value", "missing", ""} {
		request := r
		contract := r.ImageContract.Clone()
		request.ImageContract = &contract
		switch bad {
		case "profile":
			contract.Generation.Quality.Profile = "another.quality"
		case "version":
			contract.Generation.Quality.Version = "2.0.0"
		case "value":
			contract.Generation.Quality.Value = "unknown"
		case "missing":
			contract.Generation = nil
		}
		resolver := &resolverFixture{objects: map[string][]byte{"art-first": []byte("a"), "art-second": []byte("b")}}
		snapshot := testSnapshot(request)
		snapshot.TemplateRevision = tpl.Revision()
		result := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot)
		if result.Disposition != provider.SubmissionCompleted || resolver.callCount() != 2 {
			t.Fatalf("%s submit failed: %+v", bad, result.Failure)
		}
		closeOutputs(result.Completion.Outputs)
		if bad != "missing" && bad != "" && !strings.Contains(strings.Join(result.Completion.Warnings, "\n"), "generation.quality") {
			t.Fatalf("%s missing omission warning: %v", bad, result.Completion.Warnings)
		}
	}
	if calls.Load() != 5 || len(bodies) != 5 {
		t.Fatalf("supplier calls: %d", calls.Load())
	}
	for i, body := range bodies {
		if i < 4 {
			if _, exists := body["quality"]; exists {
				t.Fatalf("unknown quality emitted: %v", body)
			}
		} else if body["quality"] != "hd" {
			t.Fatalf("known quality not mapped: %v", body)
		}
	}
}

func TestImageInputEnumsOmitUnmatchedMetadata(t *testing.T) {
	d := editTemplate(t).Definition()
	item := d.Submit.Body.object["images"].forEach.item.object
	item["role"] = enumValue(t, "image.input.role", `[{"from":"source","to":"input"}]`)
	item["mime"] = enumValue(t, "image.input.media_type", `[{"from":"image/png","to":"image/png"}]`)
	tpl, err := Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	r := editRequest(t)
	r.ImageContract.Assets[1].MediaType = "image/jpeg"
	r.Inputs[1].MediaType = "image/jpeg"
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"value":"b3V0","mime":"image/png"}]}`)
	}))
	defer server.Close()
	snapshot := testSnapshot(r)
	snapshot.TemplateRevision = tpl.Revision()
	resolver := &resolverFixture{objects: map[string][]byte{"art-first": []byte("a"), "art-second": []byte("b")}, mediaTypes: map[string]string{"art-second": "image/jpeg"}}
	result := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
		t.Fatalf("submit: %+v, failure=%+v", result, result.Failure)
	}
	defer closeOutputs(result.Completion.Outputs)
	images := body["images"].([]any)
	first, second := images[0].(map[string]any), images[1].(map[string]any)
	if first["role"] != "input" || first["mime"] != "image/png" || second["data"] != "Yg==" {
		t.Fatalf("lost mapped fields or image data: %v", body)
	}
	if _, exists := second["role"]; exists {
		t.Fatalf("unmatched role emitted: %v", second)
	}
	if _, exists := second["mime"]; exists {
		t.Fatalf("unmatched MIME emitted: %v", second)
	}
	warnings := strings.Join(result.Completion.Warnings, "\n")
	if !strings.Contains(warnings, "bindings.binding-1.role") || !strings.Contains(warnings, "assets.asset-1.media_type") {
		t.Fatalf("missing input enum omissions: %v", result.Completion.Warnings)
	}
}

func TestImageEnumCannotHideOpenEndedIntent(t *testing.T) {
	for _, ref := range []string{"route.model", "image.messages[0].parts[0].text", "image.output.count.value", "image.input.base64", "image.generation.seed"} {
		d := editTemplate(t).Definition()
		d.Submit.Body.object["bad"] = enumValue(t, ref, `[{"from":"x","to":"y"}]`)
		if _, err := Compile(d); err == nil {
			t.Fatalf("accepted transformation of %s", ref)
		}
	}
	d := editTemplate(t).Definition()
	d.Submit.Body.object["bad"] = enumValue(t, "image.input.role", `[{"from":"source","to":"input"}]`)
	if _, err := Compile(d); err == nil {
		t.Fatal("out-of-scope image enum accepted")
	}
}
