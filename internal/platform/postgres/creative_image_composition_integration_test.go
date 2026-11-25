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

func TestCreativeImagesComposeThroughPersistedIR(t *testing.T) {
	for _, sc := range []struct {
		source, target             string
		callerAsync, supplierAsync bool
	}{
		{"recraft", "recraft", false, false}, {"recraft", "GEMINI", false, false}, {"OPENAI", "recraft", false, false},
		{"firefly", "firefly", true, true}, {"OPENAI", "firefly", false, true}, {"firefly", "OPENAI", true, false},
		{"recraft", "firefly", false, true}, {"firefly", "recraft", true, false},
	} {
		t.Run(sc.source+"_to_"+sc.target, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			png := compositionPNG(t)
			encoded := base64.StdEncoding.EncodeToString(png)
			dataURI := "data:image/png;base64," + encoded
			var submits, polls, uploads atomic.Int32
			var upstream *httptest.Server
			upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/output.png" {
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(png)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if sc.target == "firefly" && r.URL.Path == "/v1/v2/storage/image" {
					uploads.Add(1)
					b, _ := io.ReadAll(r.Body)
					if !bytes.Equal(b, png) {
						t.Error("upload bytes changed")
					}
					if _, err := io.WriteString(w, `{"images":[{"id":"supplier-upload"}]}`); err != nil {
						t.Errorf("write test response: %v", err)
					}
					return
				}
				if sc.target == "firefly" && (r.Header.Get("Authorization") != "Bearer mock-token" || r.Header.Get("x-api-key") != "adobe-client") {
					t.Error("Firefly credentials missing")
				}
				if r.Method == "GET" {
					if polls.Add(1) == 1 {
						if sc.target == "firefly" {
							if _, err := io.WriteString(w, `{"status":"running","jobId":"remote-task"}`); err != nil {
								t.Errorf("write test response: %v", err)
							}
						} else {
							_, _ = io.WriteString(w, `{"task_status":"PROCESSING"}`)
						}
						return
					}
				} else {
					submits.Add(1)
					wire, _ := io.ReadAll(r.Body)
					switch sc.target {
					case "recraft":
						if r.URL.Path != "/v1/images/imageToImage" || !bytes.Contains(wire, []byte(encoded)) || !bytes.Contains(wire, []byte("image_url")) {
							t.Error("Recraft missing artifact input", string(wire))
						}
					case "firefly":
						if r.URL.Path != "/v1"+jsonimage.FireflyGeneratePath || !bytes.Contains(wire, []byte(`"uploadId":"supplier-upload"`)) {
							t.Error("Firefly missing uploaded artifact", string(wire))
						}
					case "GEMINI":
						if !bytes.Contains(wire, []byte(encoded)) || bytes.Contains(wire, []byte(`"mask"`)) {
							t.Error("source or mask conversion wrong")
						}
					}
					if sc.supplierAsync {
						if sc.target == "firefly" {
							if _, err := fmt.Fprintf(w, `{"links":{"result":{"href":%q}}}`, upstream.URL+"/v1/v3/status/remote-task"); err != nil {
								t.Errorf("write test response: %v", err)
							}
						} else {
							_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
						}
						return
					}
				}
				switch sc.target {
				case "firefly":
					if _, err := fmt.Fprintf(w, `{"status":"succeeded","jobId":"remote-task","result":{"outputs":[{"seed":7,"image":{"url":%q}}]}}`, upstream.URL+"/output.png"); err != nil {
						t.Errorf("write test response: %v", err)
					}
				case "GEMINI":
					_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, encoded)
				default:
					_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, encoded)
				}
			}))
			defer upstream.Close()
			vendor := map[string]jsonimage.Vendor{"recraft": jsonimage.Recraft, "firefly": jsonimage.Firefly}
			protocol, revision, model, secret := "CUSTOM", vendor[sc.target].AdapterRevision(), "private-model", "mock-token"
			if sc.target == "GEMINI" {
				protocol, revision = "GEMINI", "gemini-native/v1"
			}
			if sc.target == "OPENAI" {
				protocol, revision = "OPENAI", "openai-images-v1"
			}
			if sc.target == "firefly" {
				secret = `{"api_key":"mock-token","headers":{"x-api-key":"adobe-client"}}`
			}
			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Mock creative images", CredentialName: "Mock credential", Protocol: protocol, AdapterRevision: revision, BaseURL: upstream.URL + "/v1", Secret: secret, UpstreamModel: model})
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
			case "recraft":
				path = jsonimage.Recraft.ClientPrefix() + "/images/imageToImage"
				body = map[string]any{"model": "image-pro", "prompt": "A paper boat", "image_url": dataURI, "strength": 0.3, "response_format": "b64_json"}
			case "firefly":
				uploadRequest, _ := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+jsonimage.Firefly.ClientPrefix()+"/v2/storage/image", bytes.NewReader(png))
				uploadRequest.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				uploadRequest.Header.Set("Content-Type", "image/png")
				uploadRequest.Header.Set("Idempotency-Key", "creative-upload-001")
				uploadResponse, err := api.Client().Do(uploadRequest)
				if err != nil {
					t.Fatal(err)
				}
				var upload struct {
					Images []struct {
						ID string `json:"id"`
					} `json:"images"`
				}
				err = json.NewDecoder(uploadResponse.Body).Decode(&upload)
				_ = uploadResponse.Body.Close()
				if err != nil || uploadResponse.StatusCode != 200 || len(upload.Images) != 1 || upload.Images[0].ID == "" {
					t.Fatal("platform Firefly upload failed", uploadResponse.StatusCode, err)
				}
				path = jsonimage.Firefly.ClientPrefix() + jsonimage.FireflyGeneratePath
				body = map[string]any{"modelId": "image-pro", "prompt": "A paper boat", "referenceBlobs": []any{map[string]any{"source": map[string]string{"uploadId": upload.Images[0].ID}, "usage": "general"}}}
			case "OPENAI":
				path = "/v1/images/edits"
				body["images"] = []any{map[string]string{"image_url": dataURI}}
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
				r.Header.Set("x-model-version", "image5")
				r.Header.Set("Idempotency-Key", "creative-image-001")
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
				query := jsonimage.Firefly.ClientPrefix() + "/v3/status/" + jobID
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
			assertCompositionImageDelivery(t, fixture, jobID, first, fetcher, encoded, sc.target == "firefly", sc.source == "firefly", sc.callerAsync)
			wantPolls := int32(0)
			if sc.supplierAsync {
				wantPolls = 2
			}
			if submits.Load() != 1 || polls.Load() != wantPolls {
				t.Fatal("duplicate submission or wrong polling")
			}
			if sc.target == "firefly" && uploads.Load() != 1 {
				t.Fatal("wrong upload count", uploads.Load())
			}
			assertIntermediateStored(t, fixture, jobID)
		})
	}
}
