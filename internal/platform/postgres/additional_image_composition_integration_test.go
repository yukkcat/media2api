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

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

// Exercise both format selections independently, including a synchronous
// caller waiting on an asynchronous supplier and the reverse arrangement.
func TestAdditionalImageProtocolsComposeThroughPersistedIR(t *testing.T) {
	for _, v := range []jsonimage.Vendor{jsonimage.Flux, jsonimage.Stability, jsonimage.Hunyuan, jsonimage.Zhipu, jsonimage.MiniMax} {
		for _, pair := range [][2]string{{string(v), string(v)}, {string(v), "OPENAI"}, {string(v), "GEMINI"}, {"OPENAI", string(v)}, {"GEMINI", string(v)}} {
			t.Run(pair[0]+"_to_"+pair[1], func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				png := compositionPNG(t)
				encoded := base64.StdEncoding.EncodeToString(png)
				var submits, polls atomic.Int32
				var upstream *httptest.Server
				upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/output.png" {
						w.Header().Set("Content-Type", "image/png")
						_, _ = w.Write(png)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					poll := r.Method == "GET" || r.Header.Get("X-TC-Action") == jsonimage.HunyuanPollAction
					if pair[1] == string(jsonimage.Flux) {
						if r.Header.Get("X-Key") != "mock-token" {
							t.Error("FLUX credential missing")
						}
					} else if pair[1] == string(jsonimage.Hunyuan) {
						if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=example-id/") {
							t.Error("Hunyuan credential not signed")
						}
					} else if pair[1] != "GEMINI" && r.Header.Get("Authorization") != "Bearer mock-token" {
						t.Error("provider credential missing")
					}
					if poll {
						if polls.Add(1) == 1 {
							if v == jsonimage.Flux {
								_, _ = io.WriteString(w, `{"id":"remote-task","status":"Generating"}`)
							} else {
								_, _ = io.WriteString(w, `{"Response":{"JobStatusCode":"2"}}`)
							}
							return
						}
					} else {
						submits.Add(1)
						wire, _ := io.ReadAll(r.Body)
						if !bytes.Contains(wire, []byte("A paper boat")) {
							t.Error("prompt missing")
						}
						if (pair[0] == pair[1]) != bytes.Contains(wire, []byte("future_option")) {
							t.Error("source options crossed protocol namespace")
						}
						if pair[1] == string(jsonimage.Stability) {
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
							if r.FormValue("prompt") != "A paper boat" || r.URL.Path != "/v1/stable-image/generate/core" {
								t.Error("wrong Stability multipart/path")
							}
						}
						if pair[1] == string(jsonimage.Flux) {
							_ = json.NewEncoder(w).Encode(map[string]string{"id": "remote-task", "polling_url": upstream.URL + "/v1/get_result?id=remote-task"})
							return
						}
						if pair[1] == string(jsonimage.Hunyuan) {
							_, _ = io.WriteString(w, `{"Response":{"JobId":"remote-task"}}`)
							return
						}
					}
					switch pair[1] {
					case string(jsonimage.Flux):
						_, _ = fmt.Fprintf(w, `{"id":"remote-task","status":"Ready","result":{"sample":%q},"future":false}`, upstream.URL+"/output.png")
					case string(jsonimage.Hunyuan):
						_, _ = fmt.Fprintf(w, `{"Response":{"JobStatusCode":"5","ResultImage":[%q],"ResultDetails":["Success"],"future":false}}`, upstream.URL+"/output.png")
					case string(jsonimage.Stability):
						_, _ = fmt.Fprintf(w, `{"image":%q,"finish_reason":"SUCCESS","seed":0,"future":false}`, encoded)
					case string(jsonimage.Zhipu):
						_, _ = fmt.Fprintf(w, `{"data":[{"url":%q}],"future":false}`, upstream.URL+"/output.png")
					case string(jsonimage.MiniMax):
						_, _ = fmt.Fprintf(w, `{"data":{"image_base64":[%q]},"base_resp":{"status_code":0},"future":false}`, encoded)
					case "GEMINI":
						_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, encoded)
					default:
						_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, encoded)
					}
				}))
				defer upstream.Close()
				protocol, revision, secret, model := "CUSTOM", v.AdapterRevision(), "mock-token", "private-model"
				if pair[1] == "OPENAI" {
					protocol, revision = "OPENAI", "openai-images-v1"
				}
				if pair[1] == "GEMINI" {
					protocol, revision = "GEMINI", "gemini-native/v1"
				}
				if pair[1] == string(jsonimage.Hunyuan) {
					secret = `{"access_key_id":"example-id","secret_access_key":"example-secret"}`
				}
				if pair[1] == string(jsonimage.Stability) {
					model = "core"
				}
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
					ChannelName: "Mock official images", CredentialName: "Mock credential", Protocol: protocol,
					AdapterRevision: revision, BaseURL: upstream.URL + "/v1", Secret: secret, UpstreamModel: model,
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
				path, body := v.ClientPrefix()+"/images/generations", `{"model":"image-pro","prompt":"A paper boat","future_option":false}`
				switch pair[0] {
				case string(jsonimage.Flux):
					path = v.ClientPrefix() + "/image-pro"
				case string(jsonimage.Stability):
					path = v.ClientPrefix() + "/stable-image/generate/image-pro"
				case string(jsonimage.Hunyuan):
					path, body = v.ClientPrefix()+"/models/image-pro", `{"Prompt":"A paper boat","Num":1,"future_option":false}`
				case string(jsonimage.MiniMax):
					path = v.ClientPrefix() + "/image_generation"
				case "OPENAI":
					path, body = "/v1/images/generations", `{"model":"image-pro","prompt":"A paper boat","n":1,"response_format":"b64_json"}`
				case "GEMINI":
					path, body = "/v1beta/models/image-pro:generateContent", `{"contents":[{"role":"user","parts":[{"text":"A paper boat"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`
				}
				request := func(method, path, body, action string) ([]byte, http.Header, int) {
					t.Helper()
					r, err := http.NewRequestWithContext(ctx, method, api.URL+path, strings.NewReader(body))
					if err != nil {
						t.Fatal(err)
					}
					r.Header.Set("Authorization", "Bearer "+fixture.clientToken)
					r.Header.Set("x-goog-api-key", fixture.clientToken)
					r.Header.Set("X-Key", fixture.clientToken)
					r.Header.Set("Accept", "application/json")
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("X-TC-Action", action)
					r.Header.Set("X-TC-Version", jsonimage.HunyuanVersion)
					r.Header.Set("Idempotency-Key", "additional-composition-001")
					resp, err := api.Client().Do(r)
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := resp.Body.Close(); err != nil {
							t.Errorf("close test resource: %v", err)
						}
					}()
					wire, _ := io.ReadAll(resp.Body)
					return wire, resp.Header, resp.StatusCode
				}
				first, headers, status := request("POST", path, body, jsonimage.HunyuanSubmitAction)
				if status != 200 {
					select {
					case result := <-done:
						t.Fatalf("intake %d %s execution=%v", status, first, result.Err)
					default:
						t.Fatalf("intake %d %s", status, first)
					}
				}
				jobID := headers.Get("X-Media2API-Job-ID")
				if jobID == "" {
					t.Fatal("missing platform job")
				}
				if jobID == "" {
					t.Fatal("missing platform job ID")
				}
				select {
				case result := <-done:
					assertCompositionExecution(t, result, protocol)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if pair[0] == string(jsonimage.Flux) {
					first, _, status = request("GET", v.ClientPrefix()+"/get_result?id="+jobID, "", "")
				}
				if pair[0] == string(jsonimage.Hunyuan) {
					first, _, status = request("POST", path, fmt.Sprintf(`{"JobId":%q}`, jobID), jsonimage.HunyuanPollAction)
				}
				if status != 200 {
					t.Fatalf("result status %d: %s", status, first)
				}
				upstreamURL := pair[1] == string(jsonimage.Flux) || pair[1] == string(jsonimage.Hunyuan) || pair[1] == string(jsonimage.Zhipu)
				clientURL := pair[0] == string(jsonimage.Flux) || pair[0] == string(jsonimage.Hunyuan) || pair[0] == string(jsonimage.Zhipu) || pair[0] == string(jsonimage.MiniMax)
				callerAsync := pair[0] == string(jsonimage.Flux) || pair[0] == string(jsonimage.Hunyuan)
				assertCompositionImageDelivery(t, fixture, jobID, first, fetcher, encoded, upstreamURL, clientURL, callerAsync)
				if pair[0] == pair[1] && !bytes.Contains(first, []byte(`"future":false`)) {
					t.Fatal("same format metadata lost")
				}
				wantPolls := int32(0)
				if pair[1] == string(jsonimage.Flux) || pair[1] == string(jsonimage.Hunyuan) {
					wantPolls = 2
				}
				if submits.Load() != 1 || polls.Load() != wantPolls {
					t.Fatal("duplicate upstream work")
				}
				assertIntermediateStored(t, fixture, jobID)
			})
		}
	}
}
