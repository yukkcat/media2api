package jsonimage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestAdditionalImageAPIsPersistAndConvertThroughIR(t *testing.T) {
	cases := map[Vendor]string{
		Flux:      `{"model":"public","prompt":"cat","width":1344,"height":896,"seed":0,"disable_pup":false,"output_format":"png","future":{"zero":0,"empty":null}}`,
		Stability: `{"model":"public","prompt":"cat","aspect_ratio":"3:2","negative_prompt":"blur","seed":0,"output_format":"webp","future":{"zero":0,"empty":null}}`,
		Hunyuan:   `{"model":"public","Prompt":"cat","Resolution":"1344:896","Num":2,"NegativePrompt":"blur","Seed":7,"Revise":0,"future":{"zero":0,"empty":null}}`,
		Zhipu:     `{"model":"public","prompt":"cat","size":"1344x896","quality":"hd","watermark_enabled":false,"future":{"zero":0,"empty":null}}`,
		MiniMax:   `{"model":"public","prompt":"cat","width":1344,"height":896,"n":2,"seed":0,"prompt_optimizer":false,"future":{"zero":0,"empty":null}}`,
	}
	for v, wire := range cases {
		t.Run(string(v), func(t *testing.T) {
			var body map[string]json.RawMessage
			_ = json.Unmarshal([]byte(wire), &body)
			r, err := v.DecodeRequest(body, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.NativeRequest != nil || r.ImageContract == nil || r.Prompt != "cat" {
				t.Fatal("request did not enter IR")
			}
			stored, _ := json.Marshal(r)
			var restored media.Request
			if err := json.Unmarshal(stored, &restored); err != nil {
				t.Fatal(err)
			}
			for _, target := range Vendors() {
				p, err := target.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: target.AdapterRevision(), UpstreamModelID: "mapped-model", Request: restored})
				if err != nil {
					t.Fatal(target, err)
				}
				p.body = applyPassthrough(t, restored, target, p.body)
				raw, _ := json.Marshal(p.body)
				if !bytes.Contains(raw, []byte("cat")) {
					t.Fatal("prompt lost", target)
				}
				if target == v {
					for field, value := range body {
						if field == "model" {
							continue
						}
						assertJSONValueEqual(t, field, p.body[field], value)
					}
				} else if bytes.Contains(raw, []byte(`"future"`)) {
					t.Fatal("foreign extension leaked", target)
				}
			}
			after, _ := json.Marshal(restored)
			if !bytes.Equal(stored, after) {
				t.Fatal("encoding mutated persisted request")
			}
		})
	}
}

func TestImageAPIGeometryAndSeedSemantics(t *testing.T) {
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"model":"public","prompt":"cat","width":2048,"height":1024,"aspect_ratio":"3:2"}`), &body)
	r, err := MiniMax.DecodeRequest(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.ImageContract.Output.Geometry.RatioLabel.Value != "3:2" || r.ImageContract.Output.Geometry.OriginalPixels != nil {
		t.Fatal("MiniMax aspect ratio did not take precedence")
	}
	for _, v := range []Vendor{Flux, Hunyuan, Zhipu, MiniMax, Stability} {
		p, err := v.project(snapshot(t, v, "OPENAI", 0).Capability())
		if err != nil {
			t.Fatal(err)
		}
		switch v {
		case Flux, MiniMax:
			if p.body["width"] != int64(1536) || p.body["height"] != int64(1024) {
				t.Fatal("original pixels changed", p.body)
			}
		case Hunyuan:
			if p.body["Resolution"] != "1536:1024" {
				t.Fatal(p.body)
			}
		case Zhipu:
			if p.body["size"] != "1536x1024" {
				t.Fatal(p.body)
			}
		case Stability:
			if p.body["aspect_ratio"] != "3:2" || p.body["resolution"] != nil || !strings.Contains(strings.Join(p.warnings, " "), "output.geometry.resolution") {
				t.Fatal("resolution falsely represented", p)
			}
		}
	}
	_ = json.Unmarshal([]byte(`{"model":"public","prompt":"cat","seed":0}`), &body)
	r, err = Stability.DecodeRequest(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.ImageContract.Generation.Seed.Mode != "auto" {
		t.Fatal("Stability seed zero is random")
	}
}

func TestAdditionalSynchronousImageWireAndStoredMetadata(t *testing.T) {
	for _, v := range []Vendor{Stability, Zhipu, MiniMax} {
		t.Run(string(v), func(t *testing.T) {
			png := imageBytes(t, "png")
			encoded := base64.StdEncoding.EncodeToString(png)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Accept") != "application/json" {
					t.Error("auth or JSON delivery lost")
				}
				w.Header().Set("Content-Type", "application/json")
				switch v {
				case Stability:
					if r.URL.Path != "/stable-image/generate/core" {
						t.Error(r.URL.Path)
					}
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
						return
					}
					defer func() {
						if err := r.MultipartForm.RemoveAll(); err != nil {
							t.Errorf("close test resource: %v", err)
						}
					}()
					if r.FormValue("prompt") != "draw a lake" || r.FormValue("aspect_ratio") != "3:2" || r.FormValue("model") != "" {
						t.Error("bad native multipart", r.Form)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"image": encoded, "finish_reason": "SUCCESS", "seed": 0})
				case MiniMax:
					if r.URL.Path != "/image_generation" {
						t.Error(r.URL.Path)
					}
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["response_format"] != "base64" || body["model"] != "mapped" {
						t.Error(body)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"image_base64": []string{encoded}}, "base_resp": map[string]int{"status_code": 0}, "future": false})
				case Zhipu:
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["n"] != nil || body["response_format"] != nil || body["model"] != "mapped" {
						t.Error("OpenAI-only fields leaked", body)
					}
					_, _ = io.WriteString(w, `{"data":[{"url":"https://result.example/image.png"}],"content_filter":[]}`)
				}
			}))
			defer server.Close()
			e, err := New(Config{Vendor: v, BaseURL: server.URL, APIKey: "test-key"})
			if err != nil {
				t.Fatal(err)
			}
			s := snapshot(t, v, "OPENAI", 0)
			s.UpstreamModelID = "mapped"
			if v == Stability {
				s.UpstreamModelID = "core"
			}
			result := e.Submit(t.Context(), s)
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Disposition != provider.SubmissionCompleted {
				t.Fatalf("%+v", result)
			}
			defer closeCompletion(result.Completion)
			if v != Zhipu {
				data, _ := io.ReadAll(result.Completion.Outputs[0].Inline)
				if !bytes.Equal(data, png) {
					t.Fatal("image bytes changed")
				}
			}
			metadata, _ := json.Marshal(result.Completion.ImageExtensions)
			if bytes.Contains(metadata, []byte(encoded)) || bytes.Contains(metadata, []byte("result.example")) {
				t.Fatal("wire media leaked into result extension")
			}
		})
	}
}

func TestStabilityContentFilteredImageIsCompletedAndPreserved(t *testing.T) {
	png := imageBytes(t, "png")
	encoded := base64.StdEncoding.EncodeToString(png)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"image":         encoded,
			"finish_reason": "CONTENT_FILTERED",
			"seed":          7,
		})
	}))
	defer server.Close()
	e, err := New(Config{Vendor: Stability, BaseURL: server.URL, APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	result := e.Submit(t.Context(), snapshot(t, Stability, "OPENAI", 0))
	if result.Validate() != nil || result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
		t.Fatalf("result = %+v", result)
	}
	defer closeCompletion(result.Completion)
	if len(result.Completion.Outputs) != 1 || !strings.Contains(strings.Join(result.Completion.Warnings, "\n"), "CONTENT_FILTERED") {
		t.Fatalf("completion = %+v", result.Completion)
	}
	metadata, err := Stability.ResultMetadata(result.Completion.ImageExtensions, 1)
	if err != nil {
		t.Fatal(err)
	}
	if optionString(metadata.Fields["finish_reason"]) != "CONTENT_FILTERED" {
		t.Fatalf("finish_reason was not retained: %v", metadata.Fields)
	}
	native := Stability.NativeResponse(metadata.Fields, metadata.Data)
	if optionString(native["finish_reason"]) != "CONTENT_FILTERED" {
		t.Fatalf("native finish_reason was rewritten: %v", native)
	}
}

func TestStabilityContentModeration403IsNotAuthenticationFailure(t *testing.T) {
	for _, test := range []struct {
		name  string
		body  string
		class provider.FailureClass
	}{
		{name: "moderation", body: `{"name":"content_moderation","message":"blocked"}`, class: provider.FailureInvalidRequest},
		{name: "credential", body: `{"name":"invalid_api_key","message":"bad key"}`, class: provider.FailureAuthentication},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			e, err := New(Config{Vendor: Stability, BaseURL: server.URL, APIKey: "test-key"})
			if err != nil {
				t.Fatal(err)
			}
			result := e.Submit(t.Context(), snapshot(t, Stability, "OPENAI", 0))
			if result.Disposition != provider.SubmissionRejected || result.Failure == nil || result.Failure.Class != test.class {
				t.Fatalf("result = %+v", result)
			}
			if test.name == "moderation" && result.Failure.Code != "stability_content_moderation" {
				t.Fatalf("moderation failure = %+v", result.Failure)
			}
		})
	}
}

func TestImageTaskPersistencePollingAndRecovery(t *testing.T) {
	for _, v := range []Vendor{Flux, Hunyuan} {
		t.Run(string(v), func(t *testing.T) {
			submits, polls := 0, 0
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				poll := r.Method == "GET" || r.Header.Get("X-TC-Action") == HunyuanPollAction
				if v == Flux && r.Header.Get("X-Key") != "test-key" {
					t.Error("missing FLUX auth")
				}
				if v == Hunyuan && (!strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=") || r.Header.Get("X-TC-Version") != HunyuanVersion || r.Header.Get("X-TC-Region") != "ap-guangzhou") {
					t.Error("invalid Hunyuan signing headers")
				}
				if !poll {
					submits++
					if v == Flux {
						_ = json.NewEncoder(w).Encode(fluxTaskReference{ID: "remote-id", URL: server.URL + "/get_result?id=remote-id"})
					} else {
						_, _ = io.WriteString(w, `{"Response":{"JobId":"remote-id","RequestId":"request-id"}}`)
					}
					return
				}
				polls++
				if polls == 1 {
					if v == Flux {
						_, _ = io.WriteString(w, `{"id":"remote-id","status":"Generating"}`)
					} else {
						_, _ = io.WriteString(w, `{"Response":{"JobStatusCode":"2"}}`)
					}
					return
				}
				if v == Flux {
					_, _ = io.WriteString(w, `{"id":"remote-id","status":"Ready","result":{"sample":"https://result.example/a.png","seed":42},"future":false}`)
				} else {
					_, _ = io.WriteString(w, `{"Response":{"JobStatusCode":"5","ResultImage":["https://result.example/a.png"],"ResultDetails":["Success"],"RevisedPrompt":["a cup"],"future":false}}`)
				}
			}))
			defer server.Close()
			e, err := New(Config{Vendor: v, BaseURL: server.URL, APIKey: "test-key", Signing: &provider.SigningCredentials{AccessKeyID: "example-id", SecretAccessKey: "example-secret"}, Now: func() time.Time { return time.Unix(1551113065, 0) }})
			if err != nil {
				t.Fatal(err)
			}
			s := snapshot(t, v, "OPENAI", 0)
			submitted := e.Submit(t.Context(), s)
			if submitted.Validate() != nil || submitted.Disposition != provider.SubmissionAccepted {
				t.Fatalf("submit %+v", submitted)
			}
			stored, _ := json.Marshal(submitted.Remote)
			var remote provider.RemoteOperation
			_ = json.Unmarshal(stored, &remote)
			op := provider.OperationContext{Execution: s, Remote: remote}
			if p := e.Poll(t.Context(), op); p.Disposition != provider.PollPending || p.Validate() != nil {
				t.Fatalf("pending %+v", p)
			}
			p := e.Poll(t.Context(), op)
			if p.Disposition != provider.PollCompleted || p.Validate() != nil {
				t.Fatalf("completed %+v", p)
			}
			defer closeCompletion(p.Completion)
			metadata, _ := json.Marshal(p.Completion.ImageExtensions)
			if bytes.Contains(metadata, []byte("result.example")) || bytes.Contains(metadata, []byte("remote-id")) || !bytes.Contains(metadata, []byte(`"future":false`)) {
				t.Fatal("unsafe result metadata", string(metadata))
			}
			r := e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s, Remote: &remote})
			defer closeCompletion(r.Completion)
			if r.Validate() != nil || submits != 1 || polls != 3 {
				t.Fatal("recovery resubmitted")
			}
			_ = e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s})
			if submits != 1 {
				t.Fatal("blind resubmission")
			}
		})
	}
}

func TestFluxPollingDestinationAndIdentityValidation(t *testing.T) {
	e, _ := New(Config{Vendor: Flux, APIKey: "test-key"})
	for _, address := range []string{"https://api.eu1.bfl.ai/v1/get_result?id=task", "https://api.bfl.ai/v1/get_result?id=task"} {
		if err := e.validateFluxReference(fluxTaskReference{ID: "task", URL: address}); err != nil {
			t.Fatal(err)
		}
	}
	for _, address := range []string{"https://evil.example/v1/get_result?id=task", "https://api.bfl.ai.evil.example/v1/get_result?id=task", "http://api.bfl.ai/v1/get_result?id=task", "https://api.bfl.ai/v1/get_result?id=other", "https://api.bfl.ai/v1/get_result?id=task&id=other", "https://user@api.bfl.ai/v1/get_result?id=task", "https://api.bfl.ai/other?id=task"} {
		if e.validateFluxReference(fluxTaskReference{ID: "task", URL: address}) == nil {
			t.Fatal("unsafe polling address", address)
		}
	}
}

func TestFluxLostSubmissionAndUnknownTaskNeverResubmit(t *testing.T) {
	for _, v := range []Vendor{Flux, Hunyuan} {
		t.Run(string(v), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{}`) }))
			defer server.Close()
			e, _ := New(Config{Vendor: v, BaseURL: server.URL, Signing: &provider.SigningCredentials{AccessKeyID: "id", SecretAccessKey: "secret"}})
			r := e.Submit(t.Context(), snapshot(t, v, "OPENAI", 0))
			if r.Disposition != provider.SubmissionAmbiguous || r.Validate() != nil {
				t.Fatal("missing task identity must not be retried", r)
			}
		})
	}
}

func TestMiniMaxBusinessRejectionsAndAmbiguousFailure(t *testing.T) {
	for _, code := range []int{1002, 1004, 1008, 1026, 2013, 2049, 1000} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"base_resp": map[string]any{"status_code": code}})
			}))
			defer server.Close()
			e, _ := New(Config{Vendor: MiniMax, BaseURL: server.URL})
			r := e.Submit(t.Context(), snapshot(t, MiniMax, "OPENAI", 0))
			want := provider.SubmissionRejected
			if code == 1000 {
				want = provider.SubmissionAmbiguous
			}
			if r.Validate() != nil || r.Disposition != want {
				t.Fatalf("unexpected disposition: %+v", r)
			}
			if code == 1002 && (r.Failure.Class != provider.FailureRateLimited || r.Failure.Retry != provider.RetryNewAttemptAny) {
				t.Fatal("known rate limit cannot route retry")
			}
		})
	}
}

func TestAdditionalImageMetadataCannotReplaceArtifactsOrTaskIdentity(t *testing.T) {
	for _, v := range []Vendor{Flux, Hunyuan, Stability, MiniMax} {
		fields := map[string]json.RawMessage{"id": rawValue("supplier-task"), "JobId": rawValue("supplier-task"), "polling_url": rawValue("https://supplier.example/poll"), "result": rawValue(map[string]string{"sample": "https://supplier.example/stale.png"}), "image": rawValue("stale-base64"), "ResultImage": rawValue([]string{"https://supplier.example/stale.png"})}
		// Inject only that protocol's transport fields as a corrupt saved extension.
		switch v {
		case Flux:
			delete(fields, "JobId")
			delete(fields, "image")
			delete(fields, "ResultImage")
		case Hunyuan:
			delete(fields, "id")
			delete(fields, "polling_url")
			delete(fields, "result")
			delete(fields, "image")
		case Stability:
			fields = map[string]json.RawMessage{"image": rawValue("stale-base64")}
		case MiniMax:
			fields = map[string]json.RawMessage{"data": rawValue(map[string]any{"image_urls": []string{"https://supplier.example/stale.png"}})}
		}
		out := v.nativeImageAPIResponse(fields, []map[string]json.RawMessage{{"url": rawValue("https://stored.example/verified.png"), "b64_json": rawValue("verified-base64")}})
		raw, _ := json.Marshal(out)
		if bytes.Contains(raw, []byte("supplier")) || bytes.Contains(raw, []byte("stale")) {
			t.Fatal(v, string(raw))
		}
	}
}

func TestFluxStoredInputSlotsCannotOverwriteControlFields(t *testing.T) {
	for _, fields := range [][]string{{"prompt"}, {"input_image", "input_image"}} {
		s := snapshot(t, Flux, "OPENAI", 0)
		s.Request.ImageContract.Extensions = []ic.Extension{{Namespace: Flux.Namespace(), Version: Version, Value: rawValue(imageAPIOptions{ImageFields: fields})}}
		if _, err := Flux.project(s.Capability()); err == nil {
			t.Fatal("invalid slot mapping accepted", fields)
		}
	}
}
