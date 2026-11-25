package jsonimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

type creativeImageFetcher struct {
	data  []byte
	calls int
}

func TestRecraftEmptyStyleListUsesGenerationDefault(t *testing.T) {
	r, err := Recraft.DecodeRequest(map[string]json.RawMessage{"prompt": rawValue("p"), "style_reference_urls": rawValue([]string{})}, nil)
	if err != nil || r.PublicModelID != "recraftv4_1" {
		t.Fatal("empty styles changed the default model", r.PublicModelID, err)
	}
}

func TestFireflyPreviewKeepsExplicitModelID(t *testing.T) {
	r, err := Firefly.DecodePreview([]byte(`{"modelId":"caller-model","prompt":"p"}`), "default-model")
	if err != nil || r.PublicModelID != "caller-model" {
		t.Fatal("preview overwrote caller model", r.PublicModelID, err)
	}
}

func (f *creativeImageFetcher) Open(context.Context, string) (artifactfetch.Result, error) {
	f.calls++
	return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(f.data)), MediaType: "image/jpeg"}, nil
}

func TestFireflySuffixlessResultUsesActualBytes(t *testing.T) {
	png := imageBytes(t, "png")
	for _, sc := range []struct {
		name   string
		data   []byte
		limit  int64
		wantOK bool
	}{
		{"png", png, int64(len(png)), true},
		{"oversized", png, int64(len(png) - 1), false},
		{"not-image", []byte("not an image"), 1024, false},
	} {
		t.Run(sc.name, func(t *testing.T) {
			e, _ := New(Config{Vendor: Firefly, MaxOutputBytes: sc.limit})
			e.unknownImageFetcher = &creativeImageFetcher{data: sc.data}
			p, err := Firefly.project(snapshot(t, Firefly, "OPENAI", 0).Capability())
			if err != nil {
				t.Fatal(err)
			}
			completion, err := e.decode(httpx.Exchange{Body: []byte(`{"outputs":[{"image":{"url":"https://output.example/opaque-id?signature=secret"}}]}`)}, p, provider.ExecutionSnapshot{})
			if err != nil {
				t.Fatal(err)
			}
			defer closeFireflyCompletion(completion)
			err = e.resolveFireflyOutputTypes(t.Context(), completion, provider.ExecutionSnapshot{})
			if (err == nil) != sc.wantOK {
				t.Fatal(err)
			}
			if sc.wantOK {
				o := completion.Outputs[0]
				if o.MediaType != "image/png" || o.URL != "" || o.Kind != provider.OutputSourceInline {
					t.Fatal(o)
				}
				b, _ := io.ReadAll(o.Inline)
				if !bytes.Equal(b, png) {
					t.Fatal("bytes changed")
				}
			}
		})
	}
}

func TestFireflyPollPreservesOpaqueURLWithoutReadingImage(t *testing.T) {
	const link = "https://images.example.invalid/render?signature=opaque%2Fvalue"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/status/test-task" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "succeeded", "jobId": "test-task",
			"result": map[string]any{"outputs": []any{map[string]any{"image": map[string]string{"url": link}}}}})
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, format string
		wantReads    int
	}{
		{"return link", "NONE", 0}, {"local JPEG conversion needs bytes", "JPEG", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := New(Config{Vendor: Firefly, BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			fetcher := &creativeImageFetcher{data: imageBytes(t, "png")}
			e.unknownImageFetcher = fetcher
			s := snapshot(t, Firefly, "OPENAI", 0)
			s.DirectImageURL = true
			s.ProcessingPolicy.Media.OutputFormat = tc.format
			out := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: provider.RemoteOperation{ID: "test-task"}})
			if out.Disposition != provider.PollCompleted || len(out.Completion.Outputs) != 1 {
				t.Fatalf("poll: %+v", out)
			}
			defer closeFireflyCompletion(out.Completion)
			image := out.Completion.Outputs[0]
			if fetcher.calls != tc.wantReads || (tc.wantReads == 0 && (image.URL != link || image.MediaType != "image/unknown")) ||
				(tc.wantReads == 1 && (image.Inline == nil || image.MediaType != "image/png")) {
				t.Fatalf("poll output = %+v, fetches = %d", image, fetcher.calls)
			}
		})
	}
}

func TestJSONImageChoosesRequiredRepresentationWhenSupplierSendsBoth(t *testing.T) {
	e, err := New(Config{Vendor: Recraft})
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://images.example.invalid/render.png?sig=abc%2F"
	encoded := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
	response := httpx.Exchange{Body: rawValue(map[string]any{"data": []any{map[string]string{"url": link, "b64_json": encoded, "mime_type": "image/png"}}})}
	for _, tc := range []struct {
		name    string
		direct  bool
		format  string
		wantURL bool
	}{
		{"direct URL", true, "NONE", true}, {"keep inline", false, "NONE", false}, {"transcode inline", true, "JPEG", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t, Recraft, "OPENAI", 0)
			s.DirectImageURL = tc.direct
			s.ProcessingPolicy.Media.OutputFormat = tc.format
			out, err := e.decode(response, projection{}, s)
			if err != nil {
				t.Fatal(err)
			}
			defer closeFireflyCompletion(out)
			item := out.Outputs[0]
			if (item.URL == link) != tc.wantURL || (item.Inline == nil) != tc.wantURL {
				t.Fatalf("unexpected output: %+v", item)
			}
		})
	}
}

func TestCreativeRoundTripPreservesNativeFieldsWithoutImageLocations(t *testing.T) {
	for _, v := range []Vendor{Recraft, Firefly} {
		t.Run(string(v), func(t *testing.T) {
			body := map[string]json.RawMessage{"model": rawValue("public"), "prompt": rawValue("portrait"), "size": rawValue("3:2"), "random_seed": rawValue(0), "n": rawValue(1), "future": rawValue(false), "style_reference_urls": rawValue([]string{"https://input.example/private.png"})}
			if v == Firefly {
				body = map[string]json.RawMessage{"modelId": rawValue("public"), "prompt": rawValue("portrait"), "aspectRatio": rawValue("3:2"), "resolutionLevel": rawValue("2.4MP"), "seeds": rawValue([]int{0}), "numVariations": rawValue(1), "future": rawValue(false), "referenceBlobs": rawValue([]any{map[string]any{"source": map[string]string{"url": "https://input.example/private.png"}, "usage": "general", "future": false}})}
			}
			r, err := v.DecodeRequest(body, []media.ArtifactReference{{ArtifactID: "stored", MediaType: "image/png"}})
			if err != nil {
				t.Fatal(err)
			}
			stored, _ := json.Marshal(r)
			if bytes.Contains(stored, []byte("private.png")) {
				t.Fatal("transport media persisted")
			}
			var restored media.Request
			if err = json.Unmarshal(stored, &restored); err != nil {
				t.Fatal(err)
			}
			if restored.ImageContract.Generation.Seed.Value != "0" || restored.ImageContract.Output.Geometry == nil {
				t.Fatal("common fields missing")
			}
			for _, target := range []Vendor{v, Seedream} {
				p, err := target.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: target.AdapterRevision(), UpstreamModelID: "upstream", Request: restored})
				if err != nil {
					t.Fatal(err)
				}
				target.bindImages(&p, []string{"transport-image"})
				p.body = applyPassthrough(t, restored, target, p.body)
				wire, _ := json.Marshal(p.body)
				if target == v {
					if !bytes.Contains(wire, []byte(`"future":false`)) || !bytes.Contains(wire, []byte("transport-image")) {
						t.Fatal(string(wire))
					}
				} else if bytes.Contains(wire, []byte("future")) || bytes.Contains(wire, []byte("style_reference")) || bytes.Contains(wire, []byte("referenceBlobs")) {
					t.Fatal("native option leaked", string(wire))
				}
			}
		})
	}
}

func TestCreativeGeometryUsesMegapixelsAndPreservesNativeValues(t *testing.T) {
	s := snapshot(t, Firefly, "OPENAI", 0)
	p, err := Firefly.project(s.Capability())
	if err != nil {
		t.Fatal(err)
	}
	if p.body["aspectRatio"] != "3:2" || p.body["resolutionLevel"] != "1MP" {
		t.Fatal(p.body)
	}
	r, err := Firefly.DecodeRequest(map[string]json.RawMessage{"modelId": rawValue("public"), "prompt": rawValue("p"), "resolutionLevel": rawValue("2.4MP"), "aspectRatio": rawValue("4:3"), "numVariations": rawValue(999)}, nil)
	if err != nil {
		t.Fatal("supplier ranges must not be checked", err)
	}
	g := r.ImageContract.Output.Geometry
	if g == nil || g.OriginalPixels == nil || g.OriginalPixels.Width*g.OriginalPixels.Height < 2390000 || g.OriginalPixels.Width*g.OriginalPixels.Height > 2410000 {
		t.Fatal("MP was confused with edge length", g)
	}
	s.Request = r
	p, err = Firefly.project(s.Capability())
	if err != nil {
		t.Fatal(err)
	}
	if optionString(p.body["resolutionLevel"]) != "2.4MP" {
		t.Fatal("same protocol changed resolution")
	}
}

func TestFireflyUploadsArtifactsThenPersistsOnlyTaskIdentity(t *testing.T) {
	var uploads, submits, polls int
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("x-api-key") != "client-id" {
			t.Error("missing Adobe credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/storage/image":
			uploads++
			b, _ := io.ReadAll(r.Body)
			if string(b) != "artifact-0" || r.Header.Get("Content-Type") != "image/png" {
				t.Error("upload is not resolved artifact bytes")
			}
			if _, err := io.WriteString(w, `{"images":[{"id":"supplier-upload"}]}`); err != nil {
				t.Errorf("write test response: %v", err)
			}
		case FireflyGeneratePath:
			submits++
			b, _ := io.ReadAll(r.Body)
			if !bytes.Contains(b, []byte(`"uploadId":"supplier-upload"`)) || bytes.Contains(b, []byte("data:image")) || r.Header.Get("x-model-version") != "image5" {
				t.Error("invalid Firefly body", string(b))
			}
			if _, err := fmt.Fprintf(w, `{"links":{"result":{"href":%q}},"progress":0}`, upstream.URL+"/v3/status/urn:firefly:remote"); err != nil {
				t.Errorf("write test response: %v", err)
			}
		case "/v3/status/urn:firefly:remote":
			polls++
			if polls == 1 {
				if _, err := io.WriteString(w, `{"status":"running","jobId":"urn:firefly:remote"}`); err != nil {
					t.Errorf("write test response: %v", err)
				}
			} else {
				if _, err := fmt.Fprintf(w, `{"status":"succeeded","jobId":"urn:firefly:remote","result":{"altText":"a lake","outputs":[{"seed":0,"image":{"url":%q}}]}}`, upstream.URL+"/output.png"); err != nil {
					t.Errorf("write test response: %v", err)
				}
			}
		default:
			t.Error("unexpected endpoint", r.URL.Path)
		}
	}))
	defer upstream.Close()
	e, err := New(Config{Vendor: Firefly, BaseURL: upstream.URL, APIKey: "token", Headers: http.Header{"X-Api-Key": []string{"client-id"}}, InputResolver: &inputResolver{}})
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot(t, Firefly, "OPENAI", 1)
	result := e.Submit(t.Context(), s)
	if result.Disposition != provider.SubmissionAccepted || result.Remote == nil {
		t.Fatalf("submit: %+v", result)
	}
	stored, _ := json.Marshal(result.Remote)
	if bytes.Contains(stored, []byte("supplier-upload")) || bytes.Contains(stored, []byte(upstream.URL)) {
		t.Fatal("transport location persisted")
	}
	op := provider.OperationContext{Execution: s, Remote: *result.Remote}
	if result := e.Poll(t.Context(), op); result.Disposition != provider.PollPending {
		t.Fatal(result)
	}
	resultPoll := e.Poll(t.Context(), op)
	if resultPoll.Disposition != provider.PollCompleted || len(resultPoll.Completion.Outputs) != 1 || resultPoll.Completion.Outputs[0].MediaType != "image/png" {
		t.Fatal(resultPoll)
	}
	meta, _ := json.Marshal(resultPoll.Completion.ImageExtensions)
	if bytes.Contains(meta, []byte(upstream.URL)) {
		t.Fatal("supplier URL hidden in extensions")
	}
	if uploads != 1 || submits != 1 || polls != 2 {
		t.Fatal("unexpected call counts")
	}
}

func TestFireflyRejectsForeignStatusLinksAndKeepsUncertainty(t *testing.T) {
	e, _ := New(Config{Vendor: Firefly, BaseURL: "https://adobe.example"})
	for _, href := range []string{"https://evil.example/v3/status/task", "https://adobe.example/v3/status/a/b", "https://adobe.example/v3/status/a?token=secret"} {
		x := httpx.Exchange{Body: rawValue(map[string]any{"links": map[string]any{"result": map[string]string{"href": href}}})}
		if got := e.acceptFirefly(x); got.Disposition != provider.SubmissionAmbiguous {
			t.Fatal(got)
		}
	}
}

func TestRecraftUsesCurrentImageToImageWire(t *testing.T) {
	png := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/images/imageToImage" || body["strength"] != 0.5 || body["response_format"] != "b64_json" || !strings.HasPrefix(optionString(body["image_url"]), "data:image/png;base64,") || body["image"] != nil {
			t.Error("wrong Recraft request", r.URL.Path, body)
		}
		if _, err := fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, png); err != nil {
			t.Errorf("write test response: %v", err)
		}
	}))
	defer server.Close()
	e, _ := New(Config{Vendor: Recraft, BaseURL: server.URL, InputResolver: &inputResolver{}})
	result := e.Submit(t.Context(), snapshot(t, Recraft, "OPENAI", 1))
	if result.Disposition != provider.SubmissionCompleted {
		t.Fatal(result)
	}
	defer func() {
		if err := result.Completion.Outputs[0].Inline.Close(); err != nil {
			t.Errorf("close test resource: %v", err)
		}
	}()
}
