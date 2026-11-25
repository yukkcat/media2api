package template

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	"github.com/yukkcat/media2api/internal/provider"
)

type templateURLResolver struct {
	resolverFixture
	urlCalls []string
	invalid  bool
	fail     bool
}

func (r *templateURLResolver) URL(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (string, error) {
	if r.fail {
		return "", errors.New("public input URL unavailable")
	}
	if _, ok := r.objects[ref.ArtifactID]; !ok {
		return "", errors.New("unauthorized artifact")
	}
	r.urlCalls = append(r.urlCalls, ref.ArtifactID)
	if r.invalid {
		return "file:///untrusted-image", nil
	}
	return "https://stored.example/" + ref.ArtifactID + "?signed=sample", nil
}

func urlEditTemplate(t *testing.T) *Template {
	t.Helper()
	d := editTemplate(t).Definition()
	delete(d.Submit.Body.object["images"].forEach.item.object, "data")
	d.Submit.Body.object["images"].forEach.item.object["url"] = jsonValue(t, `{"$ref":"image.input.url"}`)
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
	return tpl
}

func TestImageTemplateAutomaticTransportFollowsMapping(t *testing.T) {
	for _, target := range []string{"BASE64", "URL"} {
		t.Run(target, func(t *testing.T) {
			r := editRequest(t)
			r.Inputs[0].SourceFormat, r.Inputs[1].SourceFormat = "URL", "BASE64"
			// The catalog order and caller encoding must not change message order.
			r.ImageContract.Assets[0], r.ImageContract.Assets[1] = r.ImageContract.Assets[1], r.ImageContract.Assets[0]
			r.ImageContract.Messages[0].Parts = append(r.ImageContract.Messages[0].Parts, r.ImageContract.Messages[0].Parts[1])
			tpl := editTemplate(t)
			if target == "URL" {
				tpl = urlEditTemplate(t)
			}
			var got map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":[{"value":"b3V0","mime":"image/png"}]}`)
			}))
			defer server.Close()
			resolver := &templateURLResolver{resolverFixture: resolverFixture{objects: map[string][]byte{"art-first": []byte("first"), "art-second": []byte("second")}}}
			s := testSnapshot(r)
			s.TemplateRevision = tpl.Revision()
			s.ProcessingPolicy.Media.ReferenceTransport = "AUTO"
			result := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), s)
			if result.Disposition != provider.SubmissionCompleted {
				t.Fatalf("submit=%+v failure=%+v", result, result.Failure)
			}
			defer closeOutputs(result.Completion.Outputs)
			images := got["images"].([]any)
			for i, id := range []string{"art-first", "art-second", "art-first"} {
				image := images[i].(map[string]any)
				role := "source"
				if i == 1 {
					role = "reference"
				}
				if image["role"] != role || image["mime"] != "image/png" {
					t.Fatalf("image metadata lost: %v", image)
				}
				if target == "URL" {
					if image["url"] != "https://stored.example/"+id+"?signed=sample" || image["data"] != nil {
						t.Fatalf("URL was not host resolved: %v", image)
					}
				} else if image["data"] != base64.StdEncoding.EncodeToString(resolver.objects[id]) || image["url"] != nil {
					t.Fatalf("bytes were not read from Artifact: %v", image)
				}
			}
			if target == "URL" {
				if resolver.callCount() != 0 || !reflect.DeepEqual(resolver.urlCalls, []string{"art-first", "art-second", "art-first"}) {
					t.Fatalf("unexpected resolver calls: reads=%v urls=%v", resolver.calls, resolver.urlCalls)
				}
			} else if resolver.callCount() != 3 || len(resolver.urlCalls) != 0 {
				t.Fatalf("byte mapping unexpectedly required URL hosting: reads=%v urls=%v", resolver.calls, resolver.urlCalls)
			}
		})
	}
}

func TestImageTemplateRejectsIncompatibleTransportBeforeAnyIO(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	for _, mode := range []string{"URL", "BASE64"} {
		t.Run(mode, func(t *testing.T) {
			tpl := editTemplate(t)
			if mode == "BASE64" {
				tpl = urlEditTemplate(t)
			}
			r := &templateURLResolver{resolverFixture: resolverFixture{objects: map[string][]byte{"art-first": []byte("first"), "art-second": []byte("second")}}}
			s := testSnapshot(editRequest(t))
			s.TemplateRevision = tpl.Revision()
			s.ProcessingPolicy.Media.ReferenceTransport = mode
			got := newTestExecutor(t, server.URL, tpl, r).Submit(context.Background(), s)
			if got.Disposition != provider.SubmissionNotSent || calls.Load() != 0 || r.callCount() != 0 || len(r.urlCalls) != 0 {
				t.Fatalf("incompatible override performed I/O: %+v reads=%v urls=%v", got, r.calls, r.urlCalls)
			}
		})
	}
}

func TestImageTemplateURLRequiresAuthorizedResolver(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	tpl := urlEditTemplate(t)
	for _, resolver := range []provider.InputResolver{
		&resolverFixture{},
		&templateURLResolver{fail: true},
		&templateURLResolver{resolverFixture: resolverFixture{objects: map[string][]byte{"art-first": []byte("a")}}, invalid: true},
	} {
		s := testSnapshot(editRequest(t))
		s.TemplateRevision = tpl.Revision()
		s.ProcessingPolicy.Media.ReferenceTransport = "AUTO"
		got := newTestExecutor(t, server.URL, tpl, resolver).Submit(context.Background(), s)
		if got.Disposition != provider.SubmissionNotSent || calls.Load() != 0 {
			t.Fatalf("unresolved URL reached supplier: %+v", got)
		}
	}
}

func TestImageTemplateRejectsAmbiguousReferenceEncoding(t *testing.T) {
	for _, mode := range []string{"neither", "both"} {
		d := editTemplate(t).Definition()
		fields := d.Submit.Body.object["images"].forEach.item.object
		if mode == "neither" {
			delete(fields, "data")
		} else {
			fields["url"] = jsonValue(t, `{"$ref":"image.input.url"}`)
		}
		if _, err := Compile(d); err == nil || !strings.Contains(err.Error(), "exactly one") {
			t.Fatalf("%s encoding mapping: %v", mode, err)
		}
	}
}

func TestHistoricalTemplateKeepsMappedBytesDespiteLegacyURLTarget(t *testing.T) {
	tpl := editTemplate(t)
	s := testSnapshot(editRequest(t))
	on := true
	s.ProcessingPolicy.Media.ReferenceConversion = &on
	s.ProcessingPolicy.Media.ReferenceFormat = "URL"
	r := &resolverFixture{objects: map[string][]byte{"art-first": []byte("a"), "art-second": []byte("b")}}
	ctx := newRenderContext(context.Background(), s, &Executor{template: tpl, inputResolver: r, maxInputBytes: 1024}, nil)
	_, include, err := tpl.definition.Submit.Body.eval(ctx)
	if err != nil || !include || r.callCount() != 2 {
		t.Fatalf("historical template mapping changed: include=%v err=%v reads=%v", include, err, r.calls)
	}
}

func TestURLImageTemplatePreviewUsesOnlyIllustrativeSampleURLs(t *testing.T) {
	r := editRequest(t)
	for i, sample := range previewassets.Samples() {
		r.ImageContract.Assets[i].Source.ArtifactID = sample.ArtifactID
		r.ImageContract.Assets[i].MediaType = sample.MediaType
		r.Inputs[i].ArtifactID = sample.ArtifactID
		r.Inputs[i].MediaType = sample.MediaType
	}
	raw, err := urlEditTemplate(t).PreviewImageRequest(r, "preview-model")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "https://preview.invalid/artifacts/preview-image-1.png") || strings.Contains(string(raw), "stored.example") {
		t.Fatalf("preview URL was not visibly illustrative: %s", raw)
	}
}
