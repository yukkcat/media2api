package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

// Exercise vendor client formats through real database admission, routing,
// provider execution, artifact persistence, rendering and idempotent replay.
// Every upstream is an in-process HTTP fixture; no supplier account is used.
func TestVendorImageClientsComposeThroughPersistedIR(t *testing.T) {
	for _, vendor := range []jsonimage.Vendor{jsonimage.Qwen, jsonimage.Seedream, jsonimage.Grok, jsonimage.Flux} {
		for _, target := range []string{"same", "OPENAI", "GEMINI"} {
			if vendor == jsonimage.Flux && target != "OPENAI" {
				continue
			}
			t.Run(string(vendor)+"/"+target, func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				png := base64.StdEncoding.EncodeToString(compositionPNG(t))
				var calls atomic.Int32
				captured := make(chan map[string]json.RawMessage, 1)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if target == "OPENAI" && (r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer mock-upstream-secret" || r.Header.Get("X-Key") != "") {
						t.Error("request did not use the configured OpenAI channel path and credential")
					}
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					select {
					case captured <- body:
					default:
					}
					w.Header().Set("Content-Type", "application/json")
					if target == "GEMINI" {
						_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"`+png+`"}}]}}]}`)
					} else {
						_, _ = io.WriteString(w, `{"model":"private-upstream-model","data":[{"b64_json":"`+png+`","future":false}],"usage":{"images":1}}`)
					}
				}))
				defer upstream.Close()
				protocol, adapter, base := "CUSTOM", vendor.AdapterRevision(), upstream.URL
				if target == "OPENAI" {
					protocol, adapter, base = "OPENAI", "openai-images-v1", upstream.URL+"/v1"
				}
				if target == "GEMINI" {
					protocol, adapter = "GEMINI", "gemini-native/v1"
				}
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
					ChannelName: "Mock images", CredentialName: "Mock credential", Protocol: protocol,
					AdapterRevision: adapter, BaseURL: base, Secret: "mock-upstream-secret", UpstreamModel: "private-upstream-model",
					ProcessingPolicy: channelpolicy.Policy{Request: channelpolicy.Request{Passthrough: true}},
				})
				handler, engine, resolver, _ := newCompositionRuntimeWithRemote(t, fixture, keyring, 16, nil, structuredImageSigner{})
				api := httptest.NewServer(handler)
				defer api.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				done := make(chan compositionExecutionResult, 1)
				go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
				path := vendor.ClientPrefix() + "/images/generations"
				body := `{"model":"image-pro","prompt":"A paper boat","response_format":"b64_json","future_option":{"enabled":false,"zero":0,"empty":null}}`
				if vendor == jsonimage.Flux {
					path = vendor.ClientPrefix() + "/image-pro"
					body = `{"height":1024,"output_format":"png","prompt":"A paper boat","width":1024}`
				}
				var jobID string
				var first []byte
				r, err := http.NewRequestWithContext(ctx, "POST", api.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				if vendor == jsonimage.Flux {
					r.Header.Set("X-Key", fixture.clientToken)
				} else {
					r.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				}
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Idempotency-Key", "vendor-ir-composition-001")
				response, err := api.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				first, err = io.ReadAll(response.Body)
				_ = response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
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
				case execution := <-done:
					assertCompositionExecution(t, execution, protocol)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				assertIntermediateStored(t, fixture, jobID)
				if calls.Load() != 1 {
					t.Fatalf("provider calls=%d", calls.Load())
				}
				request := <-captured
				if target == "same" {
					var option map[string]any
					_ = json.Unmarshal(request["future_option"], &option)
					if len(option) != 3 || option["enabled"] != false || option["zero"] != float64(0) || option["empty"] != nil {
						t.Fatalf("lost vendor options: %s", request["future_option"])
					}
				} else if _, present := request["future_option"]; present {
					t.Fatal("foreign extension sent upstream")
				}
				if target != "GEMINI" && string(request["model"]) != `"private-upstream-model"` {
					t.Fatal("model mapping lost")
				}
				if vendor == jsonimage.Flux {
					if string(request["prompt"]) != `"A paper boat"` || string(request["size"]) != `"1024x1024"` {
						t.Fatalf("FLUX request was not converted to the OpenAI Images shape: %s", request)
					}
					if _, present := request["width"]; present {
						t.Fatal("FLUX width leaked into the OpenAI request")
					}
					if _, present := request["height"]; present {
						t.Fatal("FLUX height leaked into the OpenAI request")
					}
				}
				if vendor == jsonimage.Flux {
					var task struct {
						ID         string `json:"id"`
						PollingURL string `json:"polling_url"`
					}
					if err := json.Unmarshal(first, &task); err != nil || task.ID != jobID || task.PollingURL != api.URL+"/protocols/flux/v1/get_result?id="+jobID {
						t.Fatalf("FLUX task response = %s, err=%v", first, err)
					}
					poll, err := http.NewRequestWithContext(ctx, http.MethodGet, task.PollingURL, nil)
					if err != nil {
						t.Fatal(err)
					}
					poll.Header.Set("X-Key", fixture.clientToken)
					response, err := api.Client().Do(poll)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = response.Body.Close() }()
					var result struct {
						ID     string `json:"id"`
						Status string `json:"status"`
						Result struct {
							Sample string `json:"sample"`
						} `json:"result"`
					}
					if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.StatusCode != http.StatusOK || result.ID != jobID || result.Status != "Ready" || !strings.HasPrefix(result.Result.Sample, "https://stored.example/") {
						t.Fatalf("FLUX result was not rendered from the persisted image: status=%d result=%+v error=%v", response.StatusCode, result, err)
					}
					if calls.Load() != 1 {
						t.Fatal("FLUX polling submitted a second generation")
					}
					return
				}
				var rendered struct {
					Model string                       `json:"model"`
					Data  []map[string]json.RawMessage `json:"data"`
				}
				if err := json.Unmarshal(first, &rendered); err != nil {
					t.Fatal(err)
				}
				if len(rendered.Data) != 1 || string(rendered.Data[0]["b64_json"]) != `"`+png+`"` {
					t.Fatal("verified artifact was not rendered")
				}
				if rendered.Model != "" && rendered.Model != "image-pro" {
					t.Fatal("leaked supplier model")
				}
				if target == "same" && string(rendered.Data[0]["future"]) != "false" {
					t.Fatal("result extension lost in persistence")
				}
				if target != "same" {
					if _, ok := rendered.Data[0]["future"]; ok {
						t.Fatal("foreign result metadata escaped")
					}
				}
			})
		}
	}
}
