package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	jsonimagein "github.com/yukkcat/media2api/internal/protocol/inbound/jsonimage"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestCurrentImageGapsComposeThroughPersistedIR(t *testing.T) {
	for _, sc := range []struct {
		source, target, operation  string
		callerAsync, supplierAsync bool
	}{
		{"minimax", "minimax", "", false, false}, {"minimax", "GEMINI", "", false, false}, {"OPENAI", "minimax", "", false, false},
		{"stability", "stability", "edit/inpaint", false, false}, {"stability", "GEMINI", "edit/inpaint", false, false}, {"OPENAI", "stability", "ultra", false, false},
		{"zhipu", "zhipu", "", true, true}, {"OPENAI", "zhipu", "", false, true}, {"zhipu", "OPENAI", "", true, false},
		{"stability", "stability", "edit/replace-background-and-relight", true, true},
	} {
		t.Run(sc.source+"_to_"+sc.target+"/"+sc.operation, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			png := compositionPNG(t)
			encoded := base64.StdEncoding.EncodeToString(png)
			dataURI := "data:image/png;base64," + encoded
			var submits, polls atomic.Int32
			var upstream *httptest.Server
			upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/output.png" {
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(png)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "GET" {
					if polls.Add(1) == 1 {
						if sc.target == "stability" {
							w.WriteHeader(202)
						}
						_, _ = io.WriteString(w, `{"task_status":"PROCESSING"}`)
						return
					}
				} else {
					submits.Add(1)
					wire, _ := io.ReadAll(r.Body)
					if sc.target == "stability" {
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
						fields := []string{"image"}
						if sc.operation == "edit/inpaint" {
							fields = append(fields, "mask")
						}
						if sc.operation == "edit/replace-background-and-relight" {
							fields = []string{"subject_image"}
						}
						for _, field := range fields {
							f, _, err := r.FormFile(field)
							if err != nil {
								t.Error(err)
								continue
							}
							b, _ := io.ReadAll(f)
							_ = f.Close()
							if !bytes.Equal(b, png) {
								t.Error("artifact bytes changed")
							}
						}
					} else if sc.target == "minimax" {
						if !bytes.Contains(wire, []byte("subject_reference")) || !bytes.Contains(wire, []byte(encoded)) {
							t.Error("reference image not reconstructed")
						}
					} else if sc.target == "GEMINI" {
						if !bytes.Contains(wire, []byte(encoded)) || bytes.Contains(wire, []byte(`"mask"`)) {
							t.Error("source or mask conversion wrong")
						}
					}
					if sc.supplierAsync {
						_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
						return
					}
				}
				switch sc.target {
				case "minimax":
					_, _ = fmt.Fprintf(w, `{"data":{"image_base64":[%q]},"base_resp":{"status_code":0}}`, encoded)
				case "stability":
					_, _ = fmt.Fprintf(w, `{"image":%q,"finish_reason":"SUCCESS","seed":0}`, encoded)
				case "zhipu":
					_, _ = fmt.Fprintf(w, `{"task_status":"SUCCESS","image_result":[{"url":%q}]}`, upstream.URL+"/output.png")
				case "GEMINI":
					_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, encoded)
				default:
					_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, encoded)
				}
			}))
			defer upstream.Close()
			vendor := map[string]jsonimage.Vendor{"minimax": jsonimage.MiniMax, "stability": jsonimage.Stability, "zhipu": jsonimage.Zhipu}
			protocol, revision, model, secret := "CUSTOM", vendor[sc.target].AdapterRevision(), "private-model", "mock-token"
			if sc.target == "GEMINI" {
				protocol, revision = "GEMINI", "gemini-native/v1"
			}
			if sc.target == "OPENAI" {
				protocol, revision = "OPENAI", "openai-images-v1"
			}
			if sc.target == "stability" {
				model = sc.operation
			}
			if sc.target == "zhipu" {
				secret = `{"api_key":"mock-token","headers":{"X-Media2API-Zhipu-Async":"enable"}}`
			}
			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Mock current images", CredentialName: "Mock credential", Protocol: protocol, AdapterRevision: revision, BaseURL: upstream.URL + "/v1", Secret: secret, UpstreamModel: model})
			fetcher := &structuredImageFetcher{url: upstream.URL + "/output.png", client: upstream.Client()}
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			_, bus := nativeDeliveryRedis(t, ctx)
			handler, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, 16, fetcher, structuredImageSigner{}, bus)
			api := httptest.NewServer(handler)
			defer api.Close()
			done := make(chan compositionExecutionResult, 1)
			go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
			path, body := "/v1/images/generations", map[string]any{"model": "image-pro", "prompt": "A paper boat", "n": 1, "response_format": "b64_json"}
			switch sc.source {
			case "minimax":
				path = jsonimage.MiniMax.ClientPrefix() + "/image_generation"
				body = map[string]any{"model": "image-pro", "prompt": "A paper boat", "subject_reference": []any{map[string]any{"type": "character", "image_file": dataURI}}, "response_format": "base64"}
			case "stability":
				path = jsonimage.Stability.ClientPrefix() + "/stable-image/" + sc.operation
				body = map[string]any{"image": dataURI, "mask": dataURI, "prompt": "A paper boat"}
				if sc.callerAsync {
					body = map[string]any{"subject_image": dataURI, "background_prompt": "A paper boat"}
				}
			case "zhipu":
				path = jsonimage.Zhipu.ClientPrefix() + jsonimage.ZhipuAsyncPath
				body = map[string]any{"model": "image-pro", "prompt": "A paper boat"}
			case "OPENAI":
				if sc.target != "zhipu" {
					path = "/v1/images/edits"
					body["images"] = []any{map[string]string{"image_url": dataURI}}
				}
			}
			raw, _ := json.Marshal(body)
			request := func(method, path string) ([]byte, http.Header, int) {
				t.Helper()
				var content io.Reader
				if method == "POST" {
					content = bytes.NewReader(raw)
				}
				r, _ := http.NewRequestWithContext(ctx, method, api.URL+path, content)
				r.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json")
				r.Header.Set("Idempotency-Key", "current-image-gap-001")
				r.Header.Set("X-Media2API-Model", "image-pro")
				resp, err := api.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := resp.Body.Close(); err != nil {
						t.Errorf("close test resource: %v", err)
					}
				}()
				data, _ := io.ReadAll(resp.Body)
				return data, resp.Header, resp.StatusCode
			}
			first, headers, status := request("POST", path)
			if status != 200 {
				select {
				case result := <-done:
					t.Fatalf("%d %s execution=%v", status, first, result.Err)
				default:
					t.Fatalf("%d %s", status, first)
				}
			}
			jobID := headers.Get("X-Media2API-Job-ID")
			if jobID == "" {
				t.Fatal("missing platform job ID")
			}
			select {
			case result := <-done:
				assertCompositionExecution(t, result, protocol)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if sc.callerAsync {
				query := jsonimage.Zhipu.ClientPrefix() + "/async-result/" + jobID
				if sc.source == "stability" {
					query = jsonimage.Stability.ClientPrefix() + "/results/" + jobID
				}
				first, _, status = request("GET", query)
				if status != 200 {
					t.Fatal(status, string(first))
				}
				repository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
				if err != nil {
					t.Fatal(err)
				}
				identity := jsonimagein.Identity(vendor[sc.source])
				other := fixture.client
				other.ClientKeyID = idPrefixClientKey + "_" + newRawULID()
				if _, err := repository.GetJob(ctx, other, identity, jobID); !errors.Is(err, jobcontrol.ErrNotFound) {
					t.Fatal("key isolation", err)
				}
				other = fixture.client
				other.TenantID = "ten_" + newRawULID()
				if _, err := repository.GetJob(ctx, other, identity, jobID); !errors.Is(err, jobcontrol.ErrNotFound) {
					t.Fatal("tenant isolation", err)
				}
			}
			assertCompositionImageDelivery(t, fixture, jobID, first, fetcher, encoded, sc.target == "zhipu", sc.source == "zhipu", sc.callerAsync)
			wantPolls := int32(0)
			if sc.supplierAsync {
				wantPolls = 2
			}
			if submits.Load() != 1 || polls.Load() != wantPolls {
				t.Fatal("duplicate submission or wrong polling")
			}
			assertIntermediateStored(t, fixture, jobID)
		})
	}
}
