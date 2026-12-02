package postgres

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

// Remote output is deliberately restricted to one in-process mock server.
type structuredImageFetcher struct {
	url    string
	client *http.Client
	calls  atomic.Int32
}

type structuredImageSigner struct{}

func (structuredImageSigner) PresignGet(_ context.Context, key string, _ time.Duration) (artifact.SignedURL, error) {
	return artifact.SignedURL{URL: "https://stored.example/" + key, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (f *structuredImageFetcher) Open(ctx context.Context, location string) (artifactfetch.Result, error) {
	if location != f.url {
		return artifactfetch.Result{}, fmt.Errorf("unexpected mock output URL")
	}
	r, err := http.NewRequestWithContext(ctx, "GET", location, nil)
	if err != nil {
		return artifactfetch.Result{}, err
	}
	// The artifact fetcher owns and closes the response body after reading it.
	response, err := f.client.Do(r) //nolint:bodyclose
	if err != nil {
		return artifactfetch.Result{}, err
	}
	f.calls.Add(1)
	return artifactfetch.Result{Body: response.Body, MediaType: response.Header.Get("Content-Type"), ContentLength: response.ContentLength}, nil
}

// Check delivery and storage independently of whether the supplier uses polling.
// Only the caller's asynchronous contract requires every output to be retained.
func assertCompositionImageDelivery(t *testing.T, fixture integrationFixture, jobID string, body []byte, f *structuredImageFetcher, encoded string, upstreamURL, clientURL, callerAsync bool) {
	t.Helper()
	wantManaged := callerAsync || upstreamURL != clientURL
	wantReads := int32(0)
	if upstreamURL && wantManaged {
		wantReads = 1
	}
	if got := f.calls.Load(); got != wantReads {
		t.Fatalf("supplier image reads = %d, want %d", got, wantReads)
	}
	var response any
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	var direct, stored, inline bool
	origin := strings.TrimSuffix(f.url, "/output.png")
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for _, child := range value {
				visit(child)
			}
		case []any:
			for _, child := range value {
				visit(child)
			}
		case string:
			switch {
			case value == f.url:
				direct = true
			case strings.Contains(value, origin), strings.Contains(value, "remote-task"):
				t.Fatalf("unexpected supplier URL or task identifier: %q", value)
			case strings.HasPrefix(value, "https://stored.example/"):
				stored = true
			case value == encoded, value == "data:image/png;base64,"+encoded:
				inline = true
			}
		}
	}
	visit(response)
	if direct != (!wantManaged && clientURL) || stored != (wantManaged && clientURL) || inline != !clientURL {
		t.Fatalf("unexpected image representation: direct=%t stored=%t inline=%t, supplierURL=%t callerURL=%t callerAsync=%t: %s", direct, stored, inline, upstreamURL, clientURL, callerAsync, body)
	}
	var outputs, links, sourcePayloads int
	var synchronous bool
	if err := fixture.pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM artifacts WHERE job_id=$1 AND kind='OUTPUT' AND content_status='AVAILABLE' AND retention_status='RETAINED'),
		(SELECT count(*) FROM public_image_links WHERE job_id=$1),
		coalesce((canonical_request->>'synchronous_output')::boolean, false),
		(SELECT count(*) FROM attempts WHERE job_id=$1 AND (strpos(completion::text, $2)>0 OR strpos(completion::text, $3)>0)) +
		(SELECT count(*) FROM artifact_completion_handoffs WHERE job_id=$1 AND (strpos(document::text, $2)>0 OR strpos(document::text, $3)>0))
		FROM jobs WHERE id=$1`, strings.TrimPrefix(jobID, "job_"), f.url, encoded).Scan(&outputs, &links, &synchronous, &sourcePayloads); err != nil {
		t.Fatal(err)
	}
	wantOutputs := 0
	if wantManaged {
		wantOutputs = 1
	}
	if outputs != wantOutputs || links != 0 || synchronous == callerAsync || sourcePayloads != 0 {
		t.Fatalf("delivery storage mismatch: outputs=%d want=%d links=%d synchronous=%t callerAsync=%t sourcePayloads=%d", outputs, wantOutputs, links, synchronous, callerAsync, sourcePayloads)
	}
}

// New client and channel formats use the same persisted lifecycle as OpenAI
// and Gemini. Test URL ingestion, inline output, multipart inputs, and replay.
func TestStructuredImageProtocolsComposeThroughPersistedIR(t *testing.T) {
	for _, v := range []jsonimage.Vendor{jsonimage.QwenNative, jsonimage.Wan, jsonimage.Imagen, jsonimage.Ideogram} {
		for _, pair := range [][2]string{{string(v), string(v)}, {string(v), "OPENAI"}, {string(v), "GEMINI"}, {"OPENAI", string(v)}, {"GEMINI", string(v)}} {
			t.Run(pair[0]+"_to_"+pair[1], func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				png := compositionPNG(t)
				encoded := base64.StdEncoding.EncodeToString(png)
				dataURI := "data:image/png;base64," + encoded
				var calls atomic.Int32
				captured := make(chan []byte, 2)
				var upstream *httptest.Server
				upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/output.png" {
						w.Header().Set("Content-Type", "image/png")
						_, _ = w.Write(png)
						return
					}
					calls.Add(1)
					wire, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					captured <- wire
					if pair[1] == string(jsonimage.Ideogram) {
						if r.Header.Get("Api-Key") != "mock-upstream-secret" || !strings.HasSuffix(r.URL.Path, "/remix") {
							t.Error("Ideogram path/auth lost")
						}
						r.Body = io.NopCloser(bytes.NewReader(wire))
						if err := r.ParseMultipartForm(1 << 20); err != nil {
							t.Error(err)
							return
						}
						defer func() {
							if err := r.MultipartForm.RemoveAll(); err != nil {
								t.Errorf("close test resource: %v", err)
							}
						}()
						file, _, err := r.FormFile("image")
						if err != nil {
							t.Error(err)
							return
						}
						content, _ := io.ReadAll(file)
						_ = file.Close()
						if !bytes.Equal(content, png) || r.FormValue("text_prompt") != "A paper boat" {
							t.Error("multipart input changed")
						}
					}
					w.Header().Set("Content-Type", "application/json")
					switch pair[1] {
					case string(jsonimage.Wan), string(jsonimage.QwenNative):
						if !bytes.Contains(wire, []byte(dataURI)) {
							t.Error("Wan input artifact lost")
						}
						_, _ = fmt.Fprintf(w, `{"request_id":"mock","output":{"finished":true,"choices":[{"finish_reason":"stop","message":{"content":[{"type":"image","image":%q,"future":false}]}}]}}`, upstream.URL+"/output.png")
					case string(jsonimage.Imagen):
						if !strings.HasSuffix(r.URL.Path, "/models/private-model:predict") {
							t.Error("Imagen model path lost")
						}
						_, _ = fmt.Fprintf(w, `{"predictions":[{"bytesBase64Encoded":%q,"mimeType":"image/png","future":false}]}`, encoded)
					case string(jsonimage.Ideogram):
						_, _ = fmt.Fprintf(w, `{"created":"2026-09-27T00:00:00Z","data":[{"url":%q,"is_image_safe":true,"future":false}]}`, upstream.URL+"/output.png")
					case "GEMINI":
						_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, encoded)
					default:
						_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, encoded)
					}
				}))
				defer upstream.Close()
				protocol, adapter := "CUSTOM", v.AdapterRevision()
				if pair[1] == "OPENAI" {
					protocol, adapter = "OPENAI", "openai-images-v1"
				}
				if pair[1] == "GEMINI" {
					protocol, adapter = "GEMINI", "gemini-native/v1"
				}
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
					ChannelName: "Mock structured images", CredentialName: "Mock token", Protocol: protocol,
					AdapterRevision: adapter, BaseURL: upstream.URL + "/v1", Secret: "mock-upstream-secret", UpstreamModel: "private-model",
					ProcessingPolicy: channelpolicy.Policy{Request: channelpolicy.Request{Passthrough: true}},
				})
				fetcher := &structuredImageFetcher{url: upstream.URL + "/output.png", client: upstream.Client()}
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				_, bus := nativeDeliveryRedis(t, ctx)
				handler, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, 16, fetcher, structuredImageSigner{}, bus)
				api := httptest.NewServer(handler)
				defer api.Close()
				done := make(chan compositionExecutionResult, 1)
				go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
				body, path, auth := "", "", "Authorization"
				reference := v != jsonimage.Imagen
				switch pair[0] {
				case string(jsonimage.Wan), string(jsonimage.QwenNative):
					path = v.ClientPrefix() + "/services/aigc/multimodal-generation/generation"
					body = fmt.Sprintf(`{"model":"image-pro","input":{"messages":[{"role":"user","content":[{"text":"A paper boat"},{"image":%q}]}]},"parameters":{"n":1,"watermark":false,"future_option":{"zero":0,"empty":null}}}`, dataURI)
				case string(jsonimage.Imagen):
					path = v.ClientPrefix() + "/models/image-pro:predict"
					body = `{"instances":[{"prompt":"A paper boat"}],"parameters":{"sampleCount":1,"addWatermark":false,"future_option":{"zero":0,"empty":null}}}`
				case string(jsonimage.Ideogram):
					path, auth = v.ClientPrefix()+"/image-pro/remix", "Api-Key"
					body = fmt.Sprintf(`{"text_prompt":"A paper boat","image":%q,"enable_copyright_detection":false,"future_option":{"zero":0,"empty":null}}`, dataURI)
				case "OPENAI":
					path = "/v1/images/generations"
					body = `{"model":"image-pro","prompt":"A paper boat","n":1}`
					if reference {
						path = "/v1/images/edits"
						body = fmt.Sprintf(`{"model":"image-pro","prompt":"A paper boat","n":1,"images":[{"image_url":%q}]}`, dataURI)
					}
				case "GEMINI":
					auth = "x-goog-api-key"
					path = "/v1beta/models/image-pro:generateContent"
					parts := []any{map[string]any{"text": "A paper boat"}}
					if reference {
						parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": encoded}})
					}
					b, _ := json.Marshal(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}, "generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}}})
					body = string(b)
				}
				var first []byte
				var jobID string
				r, err := http.NewRequestWithContext(ctx, "POST", api.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				token := fixture.clientToken
				if auth == "Authorization" {
					token = "Bearer " + token
				}
				r.Header.Set(auth, token)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Idempotency-Key", "structured-composition-001")
				response, err := api.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				first, _ = io.ReadAll(response.Body)
				_ = response.Body.Close()
				if response.StatusCode != 200 {
					select {
					case execution := <-done:
						t.Fatalf("status=%d body=%s execution=%v", response.StatusCode, first, execution.Err)
					default:
						t.Fatalf("status=%d body=%s", response.StatusCode, first)
					}
				}
				jobID = response.Header.Get("X-Media2API-Job-ID")
				if jobID == "" || response.Header.Get("Idempotency-Replayed") != "" {
					t.Fatalf("unexpected Job ID or replay header: %v", response.Header)
				}
				select {
				case result := <-done:
					assertCompositionExecution(t, result, protocol)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				assertIntermediateStored(t, fixture, jobID)
				if calls.Load() != 1 {
					t.Fatal("duplicate upstream submission")
				}
				hasURL := func(protocol string) bool {
					return protocol == string(jsonimage.Wan) || protocol == string(jsonimage.QwenNative) || protocol == string(jsonimage.Ideogram)
				}
				assertCompositionImageDelivery(t, fixture, jobID, first, fetcher, encoded, hasURL(pair[1]), hasURL(pair[0]), false)
				wire := <-captured
				if pair[0] == pair[1] {
					if !bytes.Contains(wire, []byte("future_option")) || !bytes.Contains(first, []byte(`"future":false`)) {
						t.Fatal("same protocol extension lost through persistence")
					}
				} else if bytes.Contains(wire, []byte("future_option")) {
					t.Fatal("foreign option leaked")
				}
			})
		}
	}
}
