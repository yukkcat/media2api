package jsonimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func structuredRequest(t *testing.T, v Vendor) media.Request {
	t.Helper()
	raw := map[Vendor]string{
		Wan:      `{"model":"public","input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"n":2,"size":"1536*1024","negative_prompt":"blur","seed":0,"watermark":false,"future":{"zero":0,"empty":null}}}`,
		Imagen:   `{"model":"public","instances":[{"prompt":"cat"}],"parameters":{"sampleCount":2,"aspectRatio":"3:2","sampleImageSize":"2K","negativePrompt":"blur","seed":0,"addWatermark":false,"future":{"zero":0,"empty":null}}}`,
		Ideogram: `{"model":"public","text_prompt":"cat","resolution":"1536x1024","enable_copyright_detection":false,"future":{"zero":0,"empty":null}}`,
	}[v]
	if v == QwenNative {
		raw = `{"model":"public","input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"n":2,"size":"1536*1024","negative_prompt":"blur","seed":0,"watermark":false,"future":{"zero":0,"empty":null}}}`
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	r, err := v.DecodeRequest(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStructuredProtocolsRoundTripAndCrossConvert(t *testing.T) {
	for _, v := range []Vendor{Wan, QwenNative, Imagen, Ideogram} {
		t.Run(string(v), func(t *testing.T) {
			r := structuredRequest(t, v)
			if r.ImageContract == nil || r.NativeRequest != nil || r.Prompt != "cat" {
				t.Fatal("did not enter IR")
			}
			before, _ := json.Marshal(r)
			for _, target := range Vendors() {
				s := provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: target.AdapterRevision(), UpstreamModelID: "supplier-model", Request: r}
				p, err := target.project(s)
				if err != nil {
					t.Fatal(target, err)
				}
				p.body = applyPassthrough(t, r, target, p.body)
				wire, _ := json.Marshal(p.body)
				if target == v {
					if !strings.Contains(string(wire), `"future":{"empty":null,"zero":0}`) && !strings.Contains(string(wire), `"future":{"zero":0,"empty":null}`) {
						t.Fatalf("lost options: %s", wire)
					}
					if !strings.Contains(string(wire), "false") {
						t.Fatal("lost explicit false")
					}
				} else if strings.Contains(string(wire), "future") {
					t.Fatal("foreign extension leaked")
				}
			}
			after, _ := json.Marshal(r)
			if !bytes.Equal(before, after) {
				t.Fatal("mutated frozen IR")
			}
		})
	}
}

func TestStructuredProvidersUseNativeHTTPAndNormalizeMedia(t *testing.T) {
	for _, v := range []Vendor{Wan, QwenNative, Imagen, Ideogram} {
		for _, source := range []string{"OPENAI", "GEMINI"} {
			t.Run(string(v)+"/"+source, func(t *testing.T) {
				count := 2
				if v == Imagen {
					count = 0
				}
				s := snapshot(t, v, source, count)
				png := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					w.Header().Set("Content-Type", "application/json")
					if v == Ideogram {
						if r.Header.Get("Api-Key") != "mock-key" || r.URL.Path != "/v1/unlisted-upstream-model/remix" {
							t.Error("incorrect Ideogram endpoint/auth")
						}
						if err := r.ParseMultipartForm(2 << 20); err != nil {
							t.Error(err)
							return
						}
						defer func() {
							if err := r.MultipartForm.RemoveAll(); err != nil {
								t.Errorf("close test resource: %v", err)
							}
						}()
						f, _, err := r.FormFile("image")
						if err != nil {
							t.Error(err)
							return
						}
						b, _ := io.ReadAll(f)
						_ = f.Close()
						if string(b) != "artifact-0" || r.FormValue("text_prompt") != "draw a lake" {
							t.Error("lost multipart prompt/image")
						}
						_, _ = io.WriteString(w, `{"created":"2026-09-27T00:00:00Z","data":[{"url":"https://cdn.example/generated.png","prompt":"revised","is_image_safe":true,"future":false}]}`)
						return
					}
					if r.Header.Get("Authorization") != "Bearer mock-key" {
						t.Error("missing bearer credential")
					}
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if v.DashScope() {
						if r.URL.Path != "/v1/services/aigc/multimodal-generation/generation" || !strings.Contains(string(body["input"]), "data:image/png;base64,") {
							t.Error("invalid Wan envelope")
						}
						_, _ = io.WriteString(w, `{"request_id":"mock-id","output":{"finished":true,"choices":[{"finish_reason":"stop","message":{"content":[{"type":"image","image":"https://cdn.example/generated.png","future":false}]}}]},"usage":{"image_count":1}}`)
					} else {
						if r.URL.Path != "/v1/models/unlisted-upstream-model:predict" || strings.Contains(string(body["instances"]), "model") {
							t.Error("invalid Imagen envelope")
						}
						_, _ = io.WriteString(w, `{"predictions":[{"bytesBase64Encoded":"`+png+`","mimeType":"image/png","future":false}]}`)
					}
				}))
				defer server.Close()
				resolver := &inputResolver{}
				e, err := New(Config{Vendor: v, BaseURL: server.URL + "/v1", APIKey: "mock-key", InputResolver: resolver})
				if err != nil {
					t.Fatal(err)
				}
				result := e.Submit(context.Background(), s)
				defer closeCompletion(result.Completion)
				if result.Disposition != provider.SubmissionCompleted {
					t.Fatalf("submission failed: %+v", result.Failure)
				}
				if calls != 1 || len(result.Completion.Outputs) != 1 {
					t.Fatal("invalid call/output count")
				}
				metadata, err := v.ResultMetadata(result.Completion.ImageExtensions, 1)
				if err != nil {
					t.Fatal(err)
				}
				if string(metadata.Data[0]["future"]) != "false" {
					t.Fatal("non-media result metadata lost")
				}
				b, _ := json.Marshal(metadata)
				if strings.Contains(string(b), "cdn.example") || strings.Contains(string(b), png) {
					t.Fatal("supplier media escaped into result extension")
				}
				wantInputs := count
				if v == Ideogram {
					wantInputs = 1
				}
				if len(resolver.ids) != wantInputs {
					t.Fatal("wrong number of materialized inputs")
				}
			})
		}
	}
}

func TestStructuredDocumentExamplesDecodeUsingProductionCode(t *testing.T) {
	for _, v := range []Vendor{Wan, QwenNative, Imagen, Ideogram} {
		for _, client := range []bool{false, true} {
			doc := v.structuredDocumentation(client)
			if err := doc.Validate(); err != nil {
				t.Fatal(v, err)
			}
			for _, example := range doc.Examples {
				body := example.Request.Body.Payload
				if body == nil {
					body = example.Request.Body.Fields
				}
				raw, _ := json.Marshal(body)
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(raw, &fields)
				fields["model"] = rawValue("public")
				if len(example.Request.Body.Files) > 0 {
					fields["image"] = rawValue("https://images.example/reference.png")
				}
				refs, err := v.ImageReferences(fields)
				if err != nil {
					t.Fatal(err)
				}
				inputs := make([]media.ArtifactReference, len(refs))
				for i := range inputs {
					inputs[i] = media.ArtifactReference{ArtifactID: "input", MediaType: "image/png"}
				}
				if _, err = v.DecodeRequest(fields, inputs); err != nil {
					t.Fatal(v, example.ID, err)
				}
			}
		}
	}
}

func TestStructuredIncompleteAndUnsupportedTransport(t *testing.T) {
	for _, tc := range []struct {
		v   Vendor
		raw string
	}{
		{Wan, `{"output":{"finished":false,"choices":[]}}`},
		{Wan, `{"code":"bad_request","output":{"finished":true}}`},
		{Imagen, `{"predictions":[{"raiFilteredReason":"filtered"}]}`},
		{Ideogram, `{"data":[{"is_image_safe":false,"url":null}]}`},
	} {
		if _, err := tc.v.normalizeResponse([]byte(tc.raw)); err == nil {
			t.Fatal("accepted failed/incomplete response", tc.v)
		}
	}
	r := structuredRequest(t, Wan)
	s := provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Wan.AdapterRevision(), UpstreamModelID: "supplier", Request: r}
	p, err := Wan.project(s)
	if err != nil {
		t.Fatal(err)
	}
	got := p.body["parameters"].(map[string]any)
	if !reflect.DeepEqual(got["seed"], json.RawMessage("0")) {
		t.Fatal("zero seed lost")
	}
}
