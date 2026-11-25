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

func TestJimengProtocolsComposeThroughPersistedAsyncIR(t *testing.T) {
	for _, pair := range [][2]string{{"JIMENG", "JIMENG"}, {"JIMENG", "OPENAI"}, {"JIMENG", "GEMINI"}, {"OPENAI", "JIMENG"}, {"GEMINI", "JIMENG"}} {
		for _, edit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_to_%s/edit_%t", pair[0], pair[1], edit), func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				// This fixture explicitly allows native Jimeng groups; the shared
				// default model's operator-configured four-image quota stays intact.
				if _, err := fixture.pool.Exec(t.Context(), `UPDATE model_revisions SET capabilities=jsonb_set(capabilities, '{max_outputs}', '15') WHERE tenant_id=$1`, fixture.tenantID); err != nil {
					t.Fatal(err)
				}
				png := compositionPNG(t)
				encoded := base64.StdEncoding.EncodeToString(png)
				var submits, polls atomic.Int32
				captured := make(chan []byte, 1)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					wire, _ := io.ReadAll(r.Body)
					w.Header().Set("Content-Type", "application/json")
					if pair[1] == "JIMENG" {
						if !strings.HasPrefix(r.Header.Get("Authorization"), "HMAC-SHA256 Credential=mock-ak/") || r.Header.Get("X-Content-Sha256") == "" || r.URL.Query().Get("Version") != jsonimage.JimengVersion {
							t.Error("signing credentials or version missing")
						}
						var body map[string]any
						_ = json.Unmarshal(wire, &body)
						if body["req_key"] != "t2i_v40_jimeng" {
							t.Error("public model not mapped to supplier req_key")
						}
						if r.URL.Query().Get("Action") == jsonimage.JimengPollAction {
							if body["task_id"] != "remote-task-id" {
								t.Error("durable supplier task ID lost")
							}
							if polls.Add(1) == 1 {
								_, _ = io.WriteString(w, `{"code":10000,"data":{"status":"generating"}}`)
								return
							}
							_, _ = fmt.Fprintf(w, `{"code":10000,"data":{"status":"done","task_id":"remote-task-id","binary_data_base64":[%q],"future":false}}`, encoded)
							return
						}
						if r.URL.Query().Get("Action") != jsonimage.JimengSubmitAction {
							t.Error("unknown task action")
						}
						if edit && (!bytes.Contains(wire, []byte("https://stored.example/")) || bytes.Contains(wire, []byte("data:image"))) {
							t.Error("reference not converted to a platform signed URL")
						}
					}
					submits.Add(1)
					captured <- wire
					switch pair[1] {
					case "JIMENG":
						_, _ = io.WriteString(w, `{"code":10000,"data":{"task_id":"remote-task-id"}}`)
					case "GEMINI":
						_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, encoded)
					case "OPENAI":
						_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, encoded)
					}
				}))
				defer upstream.Close()
				protocol, adapter, secret, model := "CUSTOM", jsonimage.Jimeng.AdapterRevision(), `{"access_key_id":"mock-ak","secret_access_key":"mock-sk"}`, "t2i_v40_jimeng"
				if pair[1] != "JIMENG" {
					protocol, secret, model = pair[1], "mock-token", "private-model"
					adapter = "openai-images-v1"
					if protocol == "GEMINI" {
						adapter = "gemini-native/v1"
					}
				}
				convertReferences := true
				referenceFormat := "BASE64"
				if pair[1] == "JIMENG" {
					referenceFormat = "URL"
				}
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
					ChannelName: "Mock image task", CredentialName: "Mock signing credential", Protocol: protocol,
					AdapterRevision: adapter, BaseURL: upstream.URL, Secret: secret, UpstreamModel: model,
					ProcessingPolicy: channelpolicy.Policy{
						Request: channelpolicy.Request{Passthrough: true},
						Media:   channelpolicy.Media{ReferenceConversion: &convertReferences, ReferenceFormat: referenceFormat},
					},
				})
				handler, engine, resolver, _ := newCompositionRuntimeWithRemote(t, fixture, keyring, 16, nil, structuredImageSigner{})
				api := httptest.NewServer(handler)
				defer api.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				done := make(chan compositionExecutionResult, 1)
				go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
				path, body, auth := "", map[string]any{}, "Authorization"
				switch pair[0] {
				case "JIMENG":
					path = jsonimage.Jimeng.ClientPrefix() + "/?Action=" + jsonimage.JimengSubmitAction + "&Version=" + jsonimage.JimengVersion
					body = map[string]any{"req_key": "image-pro", "prompt": "A paper boat", "force_single": edit, "size": 4194304, "scale": 0, "future_option": false}
					if edit {
						body["image_urls"] = []string{"data:image/png;base64," + encoded}
					}
				case "OPENAI":
					path = "/v1/images/generations"
					body = map[string]any{"model": "image-pro", "prompt": "A paper boat", "n": 1, "response_format": "b64_json"}
					if edit {
						path = "/v1/images/edits"
						body["images"] = []any{map[string]string{"image_url": "data:image/png;base64," + encoded}}
					}
				case "GEMINI":
					path = "/v1beta/models/image-pro:generateContent"
					auth = "x-goog-api-key"
					parts := []any{map[string]any{"text": "A paper boat"}}
					if edit {
						parts = append(parts, map[string]any{"inlineData": map[string]string{"mimeType": "image/png", "data": encoded}})
					}
					body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}, "generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}}}
				}
				request := func(path string, body map[string]any) ([]byte, http.Header) {
					t.Helper()
					raw, _ := json.Marshal(body)
					r, err := http.NewRequestWithContext(ctx, "POST", api.URL+path, bytes.NewReader(raw))
					if err != nil {
						t.Fatal(err)
					}
					token := fixture.clientToken
					if auth == "Authorization" {
						token = "Bearer " + token
					}
					r.Header.Set(auth, token)
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Idempotency-Key", "jimeng-composition-001")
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
					if resp.StatusCode != 200 {
						t.Fatalf("status %d: %s", resp.StatusCode, wire)
					}
					return wire, resp.Header
				}
				first, headers := request(path, body)
				jobID := headers.Get("X-Media2API-Job-ID")
				if jobID == "" {
					t.Fatal("missing platform job ID")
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
				if pair[0] == "JIMENG" {
					if !bytes.Contains(first, []byte(jobID)) || bytes.Contains(first, []byte("remote-task-id")) {
						t.Fatal("native submission did not return platform task")
					}
					queryPath := jsonimage.Jimeng.ClientPrefix() + "/?Action=" + jsonimage.JimengPollAction + "&Version=" + jsonimage.JimengVersion
					first, _ = request(queryPath, map[string]any{"req_key": "image-pro", "task_id": jobID})
					if !bytes.Contains(first, []byte(encoded)) || !bytes.Contains(first, []byte(`"status":"done"`)) {
						t.Fatalf("native final result: %s", first)
					}
					urlResult, _ := request(queryPath, map[string]any{"req_key": "image-pro", "task_id": jobID, "req_json": `{"return_url":true}`})
					if !bytes.Contains(urlResult, []byte("https://stored.example/")) || bytes.Contains(urlResult, []byte(encoded)) {
						t.Fatal("query delivery format ignored")
					}
					notFound, _ := request(queryPath, map[string]any{"req_key": "other-model", "task_id": jobID})
					if !bytes.Contains(notFound, []byte(`"status":"not_found"`)) {
						t.Fatal("native query model isolation failed")
					}
				}
				assertIntermediateStored(t, fixture, jobID)
				if submits.Load() != 1 || (pair[1] == "JIMENG" && polls.Load() != 2) {
					t.Fatal("unexpected submit/poll count")
				}
				wire := <-captured
				if (pair[0] == "JIMENG" && pair[1] == "JIMENG") != bytes.Contains(wire, []byte("future_option")) {
					t.Fatal("same/foreign extension handling changed")
				}
				if pair[0] == "JIMENG" && pair[1] == "JIMENG" && !bytes.Contains(first, []byte(`"future":false`)) {
					t.Fatal("result extension lost in persistence")
				}
				if bytes.Contains(first, []byte("remote-task-id")) || bytes.Contains(first, []byte(upstream.URL)) {
					t.Fatal("raw supplier identity escaped in result")
				}
			})
		}
	}
}
