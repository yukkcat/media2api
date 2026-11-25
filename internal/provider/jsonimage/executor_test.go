package jsonimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"reflect"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func snapshot(t *testing.T, v Vendor, ingress string, inputs int) provider.ExecutionSnapshot {
	t.Helper()
	r := media.Request{RequestID: "request-1", Kind: media.KindImage, Operation: media.OperationGenerate,
		PublicModelID: "public-model", Prompt: "draw a lake", CountExplicit: true, Output: media.OutputOptions{Count: 1}}
	if inputs > 0 {
		r.Operation = media.OperationEdit
	}
	parts := []any{map[string]any{"text": r.Prompt}}
	var bindings []media.ProtocolImageBinding
	for i := 0; i < inputs; i++ {
		r.Inputs = append(r.Inputs, media.ArtifactReference{ArtifactID: fmt.Sprintf("artifact-%d", i), MediaType: "image/png"})
		parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": ""}})
		bindings = append(bindings, media.ProtocolImageBinding{Pointer: fmt.Sprintf("/contents/0/parts/%d/inlineData/data", i+1), Index: i})
	}
	if ingress == "GEMINI" {
		body, err := json.Marshal(map[string]any{
			"contents":         []any{map[string]any{"role": "user", "parts": parts}},
			"generationConfig": map[string]any{"imageConfig": map[string]any{"aspectRatio": "3:2", "imageSize": "2K"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: body, Images: bindings}
	} else {
		r.Output.Width, r.Output.Height = 1536, 1024
	}
	if err := r.BindImageContract(ingress); err != nil {
		t.Fatal(err)
	}
	if r.ImageContract == nil {
		t.Fatal("fixture did not enter the image contract")
	}
	s := provider.ExecutionSnapshot{TenantID: "tenant-1", JobID: "job-1", AttemptID: "attempt-1", Protocol: "CUSTOM",
		ChannelID: "channel-1", CredentialID: "credential-1", UpstreamModelID: "unlisted-upstream-model",
		AdapterRevision: v.AdapterRevision(), ProviderIdempotencyKey: "attempt-key", Request: r}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

type trackedReader struct {
	io.Reader
	closed bool
}

func (r *trackedReader) Close() error { r.closed = true; return nil }

type inputResolver struct {
	ids     []string
	readers []*trackedReader
}

func (r *inputResolver) Open(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (provider.Input, error) {
	r.ids = append(r.ids, ref.ArtifactID)
	reader := &trackedReader{Reader: strings.NewReader(ref.ArtifactID)}
	r.readers = append(r.readers, reader)
	return provider.Input{Reader: reader, MediaType: "image/png"}, nil
}

func imageBytes(t *testing.T, format string) []byte {
	t.Helper()
	var b bytes.Buffer
	m := image.NewRGBA(image.Rect(0, 0, 3, 2))
	var err error
	if format == "jpeg" {
		err = jpeg.Encode(&b, m, nil)
	} else {
		err = png.Encode(&b, m)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func closeCompletion(c *provider.Completion) {
	if c == nil {
		return
	}
	for _, output := range c.Outputs {
		if output.Inline != nil {
			_ = output.Inline.Close()
		}
	}
}

func TestIngressToVendorHTTP(t *testing.T) {
	for _, v := range []Vendor{Qwen, Seedream, Grok} {
		for _, ingress := range []string{"OPENAI", "GEMINI"} {
			for _, count := range []int{0, 1, 2} {
				t.Run(fmt.Sprintf("%s/%s/inputs-%d", v, ingress, count), func(t *testing.T) {
					s := snapshot(t, v, ingress, count)
					before, _ := json.Marshal(s.Request)
					var received map[string]any
					calls := 0
					outputBytes := imageBytes(t, "png")
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls++
						path := "/prefix/v1/images/generations"
						if v == Grok && count > 0 {
							path = "/prefix/v1/images/edits"
						}
						if r.Method != http.MethodPost || r.URL.Path != path {
							t.Errorf("request: %s %s", r.Method, r.URL.Path)
						}
						if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Content-Type") != "application/json" {
							t.Error("missing auth or JSON content type")
						}
						if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
							t.Error(err)
						}
						w.Header().Set("X-Request-ID", "upstream-request")
						w.Header().Set("Content-Type", "application/json")
						if v == Qwen {
							_, _ = io.WriteString(w, `{"data":[{"url":"https://cdn.example/result.png","revised_prompt":"revised"}]}`)
						} else {
							_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(outputBytes), "mime_type": "image/jpeg", "revised_prompt": "revised"}}})
						}
					}))
					defer server.Close()
					resolver := &inputResolver{}
					e, err := New(Config{Vendor: v, BaseURL: server.URL + "/prefix/v1", APIKey: "test-key", InputResolver: resolver})
					if err != nil {
						t.Fatal(err)
					}
					result := e.Submit(context.Background(), s)
					defer closeCompletion(result.Completion)
					if err := result.Validate(); err != nil {
						t.Fatal(err)
					}
					if result.Disposition != provider.SubmissionCompleted {
						t.Fatalf("result: %+v, failure: %+v", result, result.Failure)
					}
					if calls != 1 {
						t.Fatalf("calls: %d", calls)
					}
					if received["model"] != s.UpstreamModelID || received["prompt"] != "draw a lake" {
						t.Fatalf("wire: %v", received)
					}
					if v == Seedream {
						if _, exists := received["n"]; exists || received["sequential_image_generation"] != nil || received["sequential_image_generation_options"] != nil {
							t.Fatalf("seedream count: %v", received)
						}
					} else if ingress == "OPENAI" && received["n"] != float64(1) {
						t.Fatalf("count: %v", received)
					}
					if v == Grok {
						resolution := "1k"
						if ingress == "GEMINI" {
							resolution = "2k"
						}
						if received["resolution"] != resolution {
							t.Fatalf("resolution: %v", received)
						}
						if count == 1 {
							if _, exists := received["aspect_ratio"]; exists {
								t.Fatal("single-image editing must use upstream's inferred ratio")
							}
						} else if received["aspect_ratio"] != "3:2" {
							t.Fatalf("ratio: %v", received)
						}
					} else {
						size := "1536x1024"
						if ingress == "GEMINI" {
							size = "3072x2048"
						}
						if received["size"] != size {
							t.Fatalf("size: %v", received)
						}
					}
					var images []string
					if count == 1 {
						if v == Grok {
							images = append(images, received["image"].(map[string]any)["url"].(string))
						} else {
							images = append(images, received["image"].(string))
						}
					} else if count > 1 {
						key := "image"
						if v == Grok {
							key = "images"
						}
						for _, item := range received[key].([]any) {
							if v == Grok {
								images = append(images, item.(map[string]any)["url"].(string))
							} else {
								images = append(images, item.(string))
							}
						}
					}
					if len(resolver.ids) != count || len(images) != count {
						t.Fatalf("input count: %v %v", resolver.ids, images)
					}
					for i := range images {
						id := fmt.Sprintf("artifact-%d", i)
						if resolver.ids[i] != id || images[i] != "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte(id)) || !resolver.readers[i].closed {
							t.Fatal("input order, bytes, or reader ownership changed")
						}
					}
					c := result.Completion
					if c.ProviderRequestID != "upstream-request" || c.RevisedPrompt != "revised" || len(c.Outputs) != 1 || c.Outputs[0].MediaType != "image/png" || c.NativeResponse != nil {
						t.Fatalf("completion: %+v", c)
					}
					if c.ImageTarget == nil || !c.ImageTarget.MatchesRoute("CUSTOM", v.AdapterRevision(), "", media.ImageCodecRevision) || c.ImageTarget.Output.Geometry != nil {
						t.Fatalf("target evidence: %+v", c.ImageTarget)
					}
					if v != Qwen {
						actual, err := io.ReadAll(c.Outputs[0].Inline)
						if err != nil || !bytes.Equal(actual, outputBytes) {
							t.Fatal("output image changed")
						}
					} else if received["response_format"] != "url" {
						t.Fatal("Qwen requires URL output")
					}
					after, _ := json.Marshal(s.Request)
					if !bytes.Equal(before, after) {
						t.Fatal("frozen request mutated")
					}
				})
			}
		}
	}
}

func TestOptionalFieldsProjectIndependently(t *testing.T) {
	for _, v := range []Vendor{Qwen, Seedream, Grok} {
		t.Run(string(v), func(t *testing.T) {
			s := snapshot(t, v, "OPENAI", 0)
			c := s.Request.ImageContract
			negative, mime, background := "no fog", "image/png", "transparent"
			c.Generation = &ic.Generation{NegativePrompt: &negative, Seed: &ic.Seed{Mode: "fixed", Value: "9007199254740993"}, Quality: &ic.ProfileValue{Profile: "openai.images.quality", Version: "1.0.0", Value: "high"}}
			c.Output.MediaType, c.Output.Background = &mime, &background
			count := 3
			c.Output.Count = ic.Count{Mode: "at_most", Value: &count}
			c.Provenance = nil
			before := c.Clone()
			if err := s.Validate(); err != nil {
				t.Fatal(err)
			}
			if !v.PlanSubmission(s.Capability()).IsLossless() {
				t.Fatal("optional controls blocked conversion")
			}
			p, err := v.project(s.Capability())
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"n", "quality", "background"} {
				if _, exists := p.body[field]; exists {
					t.Fatalf("unexpected field %s", field)
				}
			}
			if p.target.Output.Count.Mode != "auto" || len(p.warnings) == 0 {
				t.Fatal("omissions not recorded")
			}
			if v == Qwen && p.body["negative_prompt"] != negative {
				t.Fatal("negative prompt lost")
			}
			if v != Grok && p.body["seed"] != json.Number("9007199254740993") {
				t.Fatal("seed lost precision")
			}
			if v == Seedream && (p.body["output_format"] != "png" || p.target.Output.MediaType == nil) {
				t.Fatal("output format missing")
			}
			if !reflect.DeepEqual(before, *c) {
				t.Fatal("source IR mutated")
			}
		})
	}
}

func TestGeometryComponentsProjectIndependently(t *testing.T) {
	for _, v := range []Vendor{Qwen, Seedream, Grok} {
		for _, test := range []struct {
			name, ratio, resolution, size, grokRatio, grokResolution string
		}{
			{"unknown ratio", "17:13", "2K", "2048x2048", "", "2k"},
			{"unknown resolution", "3:2", "future-tier", "1536x1024", "3:2", ""},
			{"both unknown", "17:13", "future-tier", "", "", ""},
		} {
			t.Run(string(v)+"/"+test.name, func(t *testing.T) {
				s := snapshot(t, v, "GEMINI", 0)
				s.Request.ImageContract.Provenance = nil
				s.Request.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained",
					RatioLabel: &ic.ProfileValue{Profile: "google.gemini.image-config", Version: "1.0.0", Value: test.ratio},
					Resolution: &ic.ProfileValue{Profile: "google.gemini.image-config", Version: "1.0.0", Value: test.resolution}}
				if !v.PlanSubmission(s.Capability()).IsLossless() {
					t.Fatal("unknown optional geometry blocked conversion")
				}
				p, err := v.project(s.Capability())
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{"size": test.size}
				if v == Grok {
					want = map[string]string{"aspect_ratio": test.grokRatio, "resolution": test.grokResolution}
				}
				for field, value := range want {
					actual, exists := p.body[field]
					if (value == "" && exists) || (value != "" && actual != value) {
						t.Fatalf("%s: got %v, want %q", field, actual, value)
					}
				}
				if len(p.warnings) == 0 || s.Request.ImageContract.Output.Geometry.RatioLabel.Value != test.ratio {
					t.Fatal("missing omission evidence or mutated source")
				}
			})
		}
	}
}

func TestInvalidOrStreamingRequestNeverSent(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer server.Close()
	e, err := New(Config{Vendor: Grok, BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*provider.ExecutionSnapshot){
		func(s *provider.ExecutionSnapshot) { s.AdapterRevision = Qwen.AdapterRevision() },
		func(s *provider.ExecutionSnapshot) { s.Request.ImageContract = nil; s.Request.ImageCodecRevision = "" },
		func(s *provider.ExecutionSnapshot) { s.Request.NativeRequest.Stream = true },
		func(s *provider.ExecutionSnapshot) { s.TemplateRevision = "some-template" },
	} {
		s := snapshot(t, Grok, "GEMINI", 0)
		change(&s)
		result := e.Submit(context.Background(), s)
		if result.Disposition != provider.SubmissionNotSent {
			t.Fatalf("result: %+v", result)
		}
	}
	if calls != 0 {
		t.Fatalf("HTTP calls: %d", calls)
	}
}

func TestInputLimitClosesReaderBeforeHTTP(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer server.Close()
	resolver := &inputResolver{}
	e, err := New(Config{Vendor: Qwen, BaseURL: server.URL, InputResolver: resolver, MaxInputBytes: 15})
	if err != nil {
		t.Fatal(err)
	}
	result := e.Submit(context.Background(), snapshot(t, Qwen, "OPENAI", 2))
	if result.Disposition != provider.SubmissionNotSent || calls != 0 || len(resolver.readers) != 2 {
		t.Fatalf("result: %+v calls: %d", result, calls)
	}
	for _, reader := range resolver.readers {
		if !reader.closed {
			t.Fatal("input reader leaked")
		}
	}
}

func TestResponsesAndFailuresAreNotReplayed(t *testing.T) {
	pngData := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
	jpegData := base64.StdEncoding.EncodeToString(imageBytes(t, "jpeg"))
	for _, test := range []struct {
		name   string
		status int
		body   string
		limit  int64
		want   provider.SubmissionDisposition
		class  provider.FailureClass
	}{
		{"jpeg", 200, `{"data":[{"b64_json":"` + jpegData + `"}]}`, 0, provider.SubmissionCompleted, ""},
		{"malformed", 200, `{`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"no images", 200, `{"data":[]}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"invalid base64", 200, `{"data":[{"b64_json":"invalid!"}]}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"not image", 200, `{"data":[{"b64_json":"AQID"}]}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"oversize aggregate", 200, `{"data":[{"b64_json":"` + pngData + `"},{"b64_json":"` + pngData + `"}]}`, int64(len(imageBytes(t, "png"))) + 1, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"output error", 200, `{"data":[{"b64_json":"` + pngData + `"},{"error":{"message":"failed"}}]}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"auth", 401, `{}`, 0, provider.SubmissionRejected, provider.FailureAuthentication},
		{"business error", 200, `{"error":{"code":"invalid_size","message":"Unsupported resolution"}}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
		{"rate limited", 429, `{}`, 0, provider.SubmissionRejected, provider.FailureRateLimited},
		{"invalid", 422, `{}`, 0, provider.SubmissionRejected, provider.FailureInvalidRequest},
		{"server", 500, `{}`, 0, provider.SubmissionAmbiguous, provider.FailureProvider},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			client, err := httpx.New(httpx.Config{MaxResponseBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			e, err := New(Config{Vendor: Grok, BaseURL: server.URL, MaxOutputBytes: test.limit, HTTP: client})
			if err != nil {
				t.Fatal(err)
			}
			result := e.Submit(context.Background(), snapshot(t, Grok, "OPENAI", 0))
			defer closeCompletion(result.Completion)
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Disposition != test.want || calls != 1 {
				t.Fatalf("result: %+v calls: %d", result, calls)
			}
			if test.class != "" && (result.Failure == nil || result.Failure.Class != test.class) {
				t.Fatalf("failure: %+v", result.Failure)
			}
			if test.status == 429 && result.Failure.Retry != provider.RetryNewAttemptAny {
				t.Fatal("429 not retryable")
			}
			if test.name == "business error" && (result.Failure.PublicMessage != "invalid_size: Unsupported resolution" || result.Failure.PublicStatus != 502) {
				t.Fatalf("upstream business error was lost: %+v", result.Failure)
			}
			if test.want == provider.SubmissionAmbiguous && result.Failure.Retry != provider.RetryReconcile {
				t.Fatal("uncertain exchange can replay")
			}
			if test.want == provider.SubmissionCompleted && result.Completion.Outputs[0].MediaType != "image/jpeg" {
				t.Fatal("actual JPEG MIME lost")
			}
		})
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportEvidence(t *testing.T) {
	for _, wrote := range []bool{false, true} {
		calls := 0
		client, err := httpx.New(httpx.Config{Client: &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			calls++
			if wrote {
				httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{})
			}
			return nil, errors.New("transport failed")
		})}})
		if err != nil {
			t.Fatal(err)
		}
		e, err := New(Config{Vendor: Grok, BaseURL: "https://example.test/v1", HTTP: client})
		if err != nil {
			t.Fatal(err)
		}
		result := e.Submit(context.Background(), snapshot(t, Grok, "OPENAI", 0))
		if err := result.Validate(); err != nil {
			t.Fatal(err)
		}
		want := provider.SubmissionNotSent
		if wrote {
			want = provider.SubmissionAmbiguous
		}
		if result.Disposition != want || calls != 1 {
			t.Fatalf("result: %+v", result)
		}
		if !wrote && result.Failure.Class != provider.FailureTransport {
			t.Fatal("connection failure classified as an invalid request")
		}
	}
}
