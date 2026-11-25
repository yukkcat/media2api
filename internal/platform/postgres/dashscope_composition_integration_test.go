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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	jsonimagein "github.com/yukkcat/media2api/internal/protocol/inbound/jsonimage"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

// Caller transport and supplier transport are independent. Exercise the real
// intake, credential resolver, persisted remote task, artifacts and replay.
func TestDashScopeProtocolsComposeThroughPersistedAsyncIR(t *testing.T) {
	for _, v := range []jsonimage.Vendor{jsonimage.QwenNative, jsonimage.Wan} {
		for _, scenario := range []struct {
			source                     string
			clientAsync, supplierAsync bool
		}{
			{string(v), false, true}, {string(v), true, false}, {string(v), true, true},
			{"OPENAI", false, true}, {"GEMINI", false, true},
		} {
			t.Run(fmt.Sprintf("%s_to_%s/clientAsync_%t/supplierAsync_%t", scenario.source, v, scenario.clientAsync, scenario.supplierAsync), func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				png := compositionPNG(t)
				var submits, polls atomic.Int32
				var upstream *httptest.Server
				upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/output.png" {
						w.Header().Set("Content-Type", "image/png")
						_, _ = w.Write(png)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if r.Header.Get("Authorization") != "Bearer mock-token" {
						t.Error("credential JSON was not resolved")
					}
					out := map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": []any{map[string]any{"image": upstream.URL + "/output.png", "future": false}}}}}}
					if r.Method == "GET" {
						if !scenario.supplierAsync || r.URL.Path != "/api/v1/tasks/remote-task" || r.Header.Get("X-DashScope-Async") != "" {
							t.Error("incorrect poll path or headers")
						}
						if polls.Add(1) == 1 {
							_, _ = io.WriteString(w, `{"output":{"task_id":"remote-task","task_status":"RUNNING"}}`)
							return
						}
						out["task_id"], out["task_status"] = "remote-task", "SUCCEEDED"
					} else {
						submits.Add(1)
						wire, _ := io.ReadAll(r.Body)
						if !bytes.Contains(wire, []byte(`"model":"private-model"`)) || !bytes.Contains(wire, []byte("A paper boat")) {
							t.Error("model or prompt lost")
						}
						if (scenario.source == string(v)) != bytes.Contains(wire, []byte(`"future_option":false`)) {
							t.Error("same-protocol extension preservation failed")
						}
						path, header := jsonimage.DashScopeSyncPath, ""
						if scenario.supplierAsync {
							path, header = jsonimage.DashScopeAsyncPath, "enable"
						}
						if r.URL.Path != "/api/v1"+path || r.Header.Get("X-DashScope-Async") != header {
							t.Error("caller transport leaked into supplier transport")
						}
						if scenario.supplierAsync {
							_, _ = io.WriteString(w, `{"output":{"task_id":"remote-task","task_status":"PENDING"}}`)
							return
						}
						if v == jsonimage.Wan {
							out["finished"] = true
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"output": out, "usage": map[string]int{"output_image_count": 1}})
				}))
				defer upstream.Close()
				secret := "mock-token"
				if scenario.supplierAsync {
					secret = `{"api_key":"mock-token","headers":{"X-DashScope-Async":"enable"}}`
				}
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Mock DashScope", CredentialName: "Mock credential", Protocol: "CUSTOM", AdapterRevision: v.AdapterRevision(), BaseURL: upstream.URL + "/api/v1", Secret: secret, UpstreamModel: "private-model"})
				fetcher := &structuredImageFetcher{url: upstream.URL + "/output.png", client: upstream.Client()}
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				_, bus := nativeDeliveryRedis(t, ctx)
				handler, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, 16, fetcher, structuredImageSigner{}, bus)
				api := httptest.NewServer(handler)
				defer api.Close()
				done := make(chan compositionExecutionResult, 1)
				go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
				path := v.ClientPrefix() + jsonimage.DashScopeSyncPath
				body := `{"model":"image-pro","input":{"messages":[{"role":"user","content":[{"text":"A paper boat"}]}]},"parameters":{"n":1,"seed":0,"future_option":false}}`
				if scenario.clientAsync {
					path = v.ClientPrefix() + jsonimage.DashScopeAsyncPath
				}
				if scenario.source == "OPENAI" {
					path, body = "/v1/images/generations", `{"model":"image-pro","prompt":"A paper boat","n":1,"response_format":"b64_json"}`
				}
				if scenario.source == "GEMINI" {
					path, body = "/v1beta/models/image-pro:generateContent", `{"contents":[{"role":"user","parts":[{"text":"A paper boat"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`
				}
				request := func(method, path string) ([]byte, http.Header, int) {
					t.Helper()
					content := ""
					if method == "POST" {
						content = body
					}
					r, err := http.NewRequestWithContext(ctx, method, api.URL+path, strings.NewReader(content))
					if err != nil {
						t.Fatal(err)
					}
					r.Header.Set("Authorization", "Bearer "+fixture.clientToken)
					if scenario.source == "GEMINI" {
						r.Header.Set("x-goog-api-key", fixture.clientToken)
					}
					if method == "POST" {
						r.Header.Set("Content-Type", "application/json")
						r.Header.Set("Idempotency-Key", "dashscope-composition-001")
						if scenario.clientAsync {
							r.Header.Set("X-DashScope-Async", "enable")
						}
					}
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
				first, headers, status := request("POST", path)
				if status != 200 {
					t.Fatalf("submit status=%d body=%s", status, first)
				}
				jobID := headers.Get("X-Media2API-Job-ID")
				if jobID == "" {
					t.Fatal("missing platform task ID")
				}
				if jobID == "" {
					t.Fatal("missing platform job ID")
				}
				select {
				case result := <-done:
					assertCompositionExecution(t, result, "CUSTOM")
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if scenario.clientAsync {
					if !bytes.Contains(first, []byte(jobID)) {
						t.Fatal("task acknowledgement missing")
					}
					first, _, status = request("GET", v.ClientPrefix()+"/tasks/"+jobID)
					if status != 200 || !bytes.Contains(first, []byte(`"task_status":"SUCCEEDED"`)) || !bytes.Contains(first, []byte(`"future":false`)) {
						t.Fatalf("invalid query response %d: %s", status, first)
					}
					other := jsonimage.Wan
					if v == other {
						other = jsonimage.QwenNative
					}
					if _, _, status := request("GET", other.ClientPrefix()+"/tasks/"+jobID); status != 404 {
						t.Fatal("wrong protocol could query job")
					}
					repository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
					if err != nil {
						t.Fatal(err)
					}
					identity := jsonimagein.Identity(v)
					if _, err := repository.GetJob(ctx, fixture.client, identity, jobID); err != nil {
						t.Fatal(err)
					}
					otherKey, otherTenant := fixture.client, fixture.client
					otherKey.ClientKeyID = idPrefixClientKey + "_" + newRawULID()
					otherTenant.TenantID = "ten_" + newRawULID()
					if _, err := repository.GetJob(ctx, otherKey, identity, jobID); !errors.Is(err, jobcontrol.ErrNotFound) {
						t.Fatalf("key isolation failed: %v", err)
					}
					if _, err := repository.GetJob(ctx, otherTenant, identity, jobID); !errors.Is(err, jobcontrol.ErrNotFound) {
						t.Fatalf("tenant isolation failed: %v", err)
					}
				}
				assertIntermediateStored(t, fixture, jobID)
				wantPolls := int32(0)
				if scenario.supplierAsync {
					wantPolls = 2
				}
				assertCompositionImageDelivery(t, fixture, jobID, first, fetcher, base64.StdEncoding.EncodeToString(png), true, scenario.source == string(v), scenario.clientAsync)
				if submits.Load() != 1 || polls.Load() != wantPolls {
					t.Fatal("duplicate submit/poll")
				}
			})
		}
	}
}
