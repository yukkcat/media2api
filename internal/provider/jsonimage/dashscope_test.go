package jsonimage

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestDashScopeCommonFieldsDefaultsAndNativeOptions(t *testing.T) {
	for _, v := range []Vendor{QwenNative, Wan} {
		t.Run(string(v), func(t *testing.T) {
			var body map[string]json.RawMessage
			_ = json.Unmarshal([]byte(`{"model":"public","input":{"messages":[{"role":"user","content":[{"image":"https://input.example/a.png"},{"text":"cat"},{"image":"https://input.example/b.png"}]}]},"parameters":{"size":"1536*1024","negative_prompt":"blur","seed":0,"prompt_extend":false,"future":{"zero":0,"empty":null}}}`), &body)
			inputs := []media.ArtifactReference{{ArtifactID: "first", MediaType: "image/png"}, {ArtifactID: "second", MediaType: "image/png"}}
			r, err := v.DecodeRequest(body, inputs)
			if err != nil {
				t.Fatal(err)
			}
			wantCount := 1
			if v == Wan {
				wantCount = 4
			}
			if r.Output.Count != wantCount || r.ImageContract.Generation == nil || *r.ImageContract.Generation.NegativePrompt != "blur" || r.ImageContract.Generation.Seed.Value != "0" {
				t.Fatalf("lost common fields: %+v", r)
			}
			if r.ImageContract.Messages[0].Parts[0].BindingID != "image-0" || r.ImageContract.Messages[0].Parts[2].BindingID != "image-1" {
				t.Fatal("reference order changed")
			}
			before, _ := json.Marshal(r)
			for _, target := range []Vendor{v, Qwen, QwenNative, Wan, Imagen} {
				p, err := target.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: target.AdapterRevision(), UpstreamModelID: "unlisted-model", Request: r})
				if err != nil {
					t.Fatal(err)
				}
				target.bindImages(&p, []string{"data:image/png;base64,FIRST", "data:image/png;base64,SECOND"})
				raw, _ := json.Marshal(p.body)
				if !bytes.Contains(raw, []byte("blur")) {
					t.Fatal("negative prompt lost across protocol conversion", target)
				}
				if target == v {
					if !bytes.Contains(raw, []byte(`"prompt_extend":false`)) || !bytes.Contains(raw, []byte(`"size":"1536*1024"`)) || !bytes.Contains(raw, []byte(`"future"`)) || bytes.Contains(raw, []byte(`"n":`)) || bytes.Contains(raw, []byte("input.example")) {
						t.Fatalf("native fields not restored from IR: %s", raw)
					}
				} else if bytes.Contains(raw, []byte("future")) {
					t.Fatal("foreign options leaked")
				}
			}
			after, _ := json.Marshal(r)
			if !bytes.Equal(before, after) {
				t.Fatal("frozen IR mutated")
			}
		})
	}
}

func TestDashScopeAsyncHTTPAndRecovery(t *testing.T) {
	for _, v := range []Vendor{QwenNative, Wan} {
		for _, source := range []string{"OPENAI", "GEMINI"} {
			t.Run(string(v)+"/"+source, func(t *testing.T) {
				s := snapshot(t, v, source, 2)
				submits, polls := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "Bearer mock" || r.Header.Get("X-DashScope-SSE") != "" {
						t.Error("incorrect headers")
					}
					if r.Method == "POST" {
						submits++
						if r.URL.Path != "/api/v1"+DashScopeAsyncPath || r.Header.Get("X-DashScope-Async") != "enable" {
							t.Error("incorrect submit endpoint/header")
						}
						var body map[string]json.RawMessage
						_ = json.NewDecoder(r.Body).Decode(&body)
						refs, err := v.ImageReferences(body)
						if err != nil || len(refs) != 2 || optionString(body["model"]) != "unlisted-upstream-model" {
							t.Error("lost model/reference images")
						}
						_, _ = io.WriteString(w, `{"request_id":"submit-trace","output":{"task_id":"remote-task","task_status":"PENDING"}}`)
						return
					}
					polls++
					if r.URL.Path != "/api/v1/tasks/remote-task" || r.Header.Get("X-DashScope-Async") != "" {
						t.Error("incorrect query")
					}
					if polls == 1 {
						_, _ = io.WriteString(w, `{"output":{"task_id":"remote-task","task_status":"RUNNING"}}`)
						return
					}
					_, _ = io.WriteString(w, `{"request_id":"poll-trace","usage":{"output_image_count":1},"output":{"task_id":"remote-task","task_status":"SUCCEEDED","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"image":"https://cdn.example/result.png","future":false}]}}]}}`)
				}))
				defer server.Close()
				e, err := New(Config{Vendor: v, BaseURL: server.URL + "/api/v1", APIKey: "mock", Headers: http.Header{"X-Dashscope-Async": []string{"enable"}}, InputResolver: &inputResolver{}})
				if err != nil {
					t.Fatal(err)
				}
				accepted := e.Submit(t.Context(), s)
				if accepted.Validate() != nil || accepted.Disposition != provider.SubmissionAccepted {
					t.Fatalf("submit: %+v", accepted)
				}
				op := provider.OperationContext{Execution: s, Remote: *accepted.Remote}
				pending := e.Poll(t.Context(), op)
				if pending.Validate() != nil || pending.Disposition != provider.PollPending {
					t.Fatalf("poll: %+v", pending)
				}
				// A saved operation still polls when the current channel chooses sync.
				e.config.Headers.Del("X-DashScope-Async")
				completed := e.Poll(t.Context(), op)
				if completed.Validate() != nil || completed.Disposition != provider.PollCompleted {
					t.Fatalf("result: %+v", completed)
				}
				if len(completed.Completion.Outputs) != 1 || completed.Completion.Outputs[0].URL != "https://cdn.example/result.png" {
					t.Fatal("result missing")
				}
				raw, _ := json.Marshal(completed.Completion.ImageExtensions)
				if bytes.Contains(raw, []byte("remote-task")) || bytes.Contains(raw, []byte("cdn.example")) || !bytes.Contains(raw, []byte(`"future":false`)) {
					t.Fatal("unsafe/incomplete result metadata")
				}
				recovery := e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s, Remote: accepted.Remote})
				if recovery.Validate() != nil || submits != 1 || polls != 3 {
					t.Fatal("recovery must only query")
				}
				_ = e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s})
				if submits != 1 || polls != 3 {
					t.Fatal("unknown task was resubmitted")
				}
			})
		}
	}
}

func TestDashScopePollFailuresAndUncertainSubmit(t *testing.T) {
	for _, tc := range []struct {
		body string
		want provider.PollDisposition
	}{
		{`{"output":{"task_id":"remote","task_status":"FAILED","code":"InvalidParameter"}}`, provider.PollFailed},
		{`{"output":{"task_id":"remote","task_status":"CANCELED"}}`, provider.PollFailed},
		{`{"output":{"task_id":"remote","task_status":"UNKNOWN"}}`, provider.PollAmbiguous},
		{`{"output":{"task_id":"wrong","task_status":"RUNNING"}}`, provider.PollAmbiguous},
		{`{"output":{"task_id":"remote","task_status":"SUCCEEDED","choices":[]}}`, provider.PollAmbiguous},
		{`{"output":{"task_id":"remote","task_status":"SUCCEEDED","choices":[{"finish_reason":"length","message":{"content":[{"image":"https://cdn.example/img.png"}]}}]}}`, provider.PollAmbiguous},
	} {
		t.Run(tc.body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			defer server.Close()
			e, _ := New(Config{Vendor: QwenNative, BaseURL: server.URL})
			s := snapshot(t, QwenNative, "OPENAI", 0)
			result := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: provider.RemoteOperation{ID: "remote"}})
			if result.Validate() != nil || result.Disposition != tc.want {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
	for _, body := range []string{`{}`, `{"output":{"task_status":"PENDING"}}`, `{"output":{"task_id":"../escape","task_status":"PENDING"}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
		e, _ := New(Config{Vendor: QwenNative, BaseURL: server.URL, Headers: http.Header{"X-Dashscope-Async": []string{"enable"}}})
		result := e.Submit(t.Context(), snapshot(t, QwenNative, "OPENAI", 0))
		server.Close()
		if result.Validate() != nil || result.Disposition != provider.SubmissionAmbiguous {
			t.Fatal("uncertain submission treated as rejected")
		}
	}
}

func TestDashScopeCancellationIsExplicitlyUnsupported(t *testing.T) {
	for _, v := range []Vendor{QwenNative, Wan} {
		t.Run(string(v), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				t.Errorf("Cancel must not call an undocumented DashScope endpoint: %s %s", r.Method, r.URL.Path)
			}))
			defer server.Close()
			e, err := New(Config{Vendor: v, BaseURL: server.URL, APIKey: "mock"})
			if err != nil {
				t.Fatal(err)
			}
			result := e.Cancel(t.Context(), provider.OperationContext{
				Execution: snapshot(t, v, "OPENAI", 0),
				Remote:    provider.RemoteOperation{ID: "remote-task"},
			})
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Disposition != provider.CancellationNotSupported || calls != 0 {
				t.Fatalf("cancellation result = %+v, calls = %d; want not_supported and no HTTP request", result, calls)
			}
		})
	}
}

func TestQwenNativeSynchronousResultWithoutWanFinished(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DashScopeSyncPath || r.Header.Get("X-DashScope-Async") != "" {
			t.Error("incorrect synchronous endpoint")
		}
		_, _ = io.WriteString(w, `{"output":{"choices":[{"finish_reason":"stop","message":{"content":[{"image":"https://cdn.example/img.png"}]}}]},"usage":{"output_image_count":1}}`)
	}))
	defer server.Close()
	e, _ := New(Config{Vendor: QwenNative, BaseURL: server.URL})
	result := e.Submit(t.Context(), snapshot(t, QwenNative, "OPENAI", 0))
	if result.Validate() != nil || result.Disposition != provider.SubmissionCompleted {
		t.Fatalf("Qwen does not require output.finished: %+v", result)
	}
	for _, v := range []Vendor{QwenNative, Wan} {
		d := v.dashScopeDocumentation(true)
		if d.Validate() != nil || len(d.Operations) != 4 {
			t.Fatal("incomplete native documentation")
		}
		if !strings.Contains(d.Operations[3].Fields[0].Value, "GET ") {
			t.Fatal("incorrect query method")
		}
	}
}
