package jsonimagein

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func dashScopeCall(h http.Handler, method, path, body string, async bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", "dashscope-test-001")
	if async {
		r.Header.Set("X-DashScope-Async", "enable")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDashScopeAdmissionQueryAndVerifiedResult(t *testing.T) {
	for _, v := range []codec.Vendor{codec.QwenNative, codec.Wan} {
		t.Run(string(v), func(t *testing.T) {
			store := &inlineStore{}
			h, f := imageHandler(t, v, []string{v.Protocol()}, Options{InputIngress: store})
			body, _ := json.Marshal(map[string]any{"model": "public", "input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"image": "data:image/png;base64," + previewassets.Samples()[0].Base64}, map[string]any{"text": "cat"}}}}}, "parameters": map[string]any{"n": 1, "seed": 0, "negative_prompt": "blur", "prompt_extend": false}})
			r := dashScopeCall(h, "POST", v.ClientPrefix()+codec.DashScopeAsyncPath, string(body), true)
			if r.Code != 200 || !strings.Contains(r.Body.String(), `"task_id":"job-image"`) || f.calls != 1 || f.releases != 0 || store.uploads != 1 {
				t.Fatalf("async admission: %d %s", r.Code, r.Body.String())
			}
			if f.command.ClientProtocol != Identity(v) || f.command.CanonicalRequest.ImageContract == nil || f.command.CanonicalRequest.Inputs[0].ArtifactID != "art-input" {
				t.Fatal("request bypassed IR/materialization")
			}
			f.current.Result.ImageContract.Extensions = []media.ImageExtension{{Namespace: v.ResultNamespace(), Version: codec.Version, Value: json.RawMessage(`{"fields":{"output":{"task_id":"private","task_status":"PENDING","future":false,"choices":[{"image":"https://private"}]}},"data":[{}]}`)}}
			query := v.ClientPrefix() + "/tasks/job-image"
			for status, want := range map[job.Status]string{job.StatusCreated: "PENDING", job.StatusQueued: "PENDING", job.StatusSucceeded: "SUCCEEDED", job.StatusFailed: "FAILED", job.StatusCanceled: "CANCELED", job.StatusReviewRequired: "UNKNOWN"} {
				f.current.Snapshot.Status = status
				r = dashScopeCall(h, "GET", query, "", false)
				if r.Code != 200 || !strings.Contains(r.Body.String(), `"task_status":"`+want+`"`) || strings.Contains(r.Body.String(), "private") {
					t.Fatalf("%s: %s", status, r.Body.String())
				}
				if status == job.StatusSucceeded && !strings.Contains(r.Body.String(), "https://host.example/art-output") {
					t.Fatal("missing verified URL")
				}
			}
			if f.calls != 1 || f.releases != 1 {
				t.Fatal("query resubmitted or leaked result lease")
			}
			h, f = imageHandler(t, v, []string{"OPENAI"}, Options{})
			for _, path := range []string{v.ClientPrefix() + codec.DashScopeAsyncPath, query} {
				r = dashScopeCall(h, "GET", path, "", false)
				if r.Code != 403 || f.calls != 0 {
					t.Fatal("Key format restriction bypassed")
				}
			}
		})
	}
}

func TestDashScopeRequiresCorrectAsyncEndpointAndHeader(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Wan, codec.QwenNative} {
		h, f := imageHandler(t, v, []string{v.Protocol()}, Options{})
		for _, tc := range []struct {
			path  string
			async bool
		}{{codec.DashScopeAsyncPath, false}, {codec.DashScopeSyncPath, true}} {
			r := dashScopeCall(h, "POST", v.ClientPrefix()+tc.path, `{}`, tc.async)
			if r.Code != 400 || f.calls != 0 {
				t.Fatal("ambiguous transport reached intake")
			}
		}
		r := dashScopeCall(h, "POST", v.ClientPrefix()+"/tasks/task", "", false)
		if r.Code != 405 || r.Header().Get("Allow") != "GET" {
			t.Fatal("wrong query method accepted")
		}
		body := `{"model":"public","input":{"messages":[{"role":"user","content":[{"text":"cat"}]}]},"parameters":{"n":1}}`
		r = dashScopeCall(h, "POST", v.ClientPrefix()+codec.DashScopeSyncPath, body, false)
		if r.Code != 200 || !strings.Contains(r.Body.String(), "host.example") || f.command.CanonicalRequest.Operation != media.OperationGenerate {
			t.Fatalf("sync text-to-image: %s", r.Body.String())
		}
	}
}
