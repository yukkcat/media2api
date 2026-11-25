package jsonimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func jimengCredentials() *provider.SigningCredentials {
	return &provider.SigningCredentials{AccessKeyID: "mock-access-key", SecretAccessKey: "mock-secret-key"}
}

func TestJimengSigningMatchesIndependentPythonVectors(t *testing.T) {
	// Fixed vectors from Python hashlib/hmac and urllib.parse.quote using the
	// official Volcengine signing recipe. Includes UTF-8, spaces and slashes.
	for token, signature := range map[string]string{
		"":              "4e5a654848e1ad3d05b67fc355f6f2fa42c10ad06ebf7d660f2cea510376ef66",
		"session-token": "02560908d11b3cc484f87213f516711e3d389b1b4317f3a1bc5b968145c1a60a",
	} {
		c := jimengCredentials()
		c.SessionToken = token
		h := http.Header{"Authorization": {"stale"}, "X-Security-Token": {"stale"}, "Host": {"wrong-host"}}
		err := signJimeng("https://visual.volcengineapi.com/?Version=2022-08-31&Action=CVSync2AsyncSubmitTask&Extra=hello+world%2F%2B%E4%B8%AD%E6%96%87", []byte(`{"req_key":"t2i_v40_jimeng","prompt":"cat","force_single":true}`), h, c, time.Date(2026, 9, 27, 9, 2, 3, 0, time.FixedZone("Shanghai", 8*3600)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(h.Get("Authorization"), "Signature="+signature) || !strings.Contains(h.Get("Authorization"), "Credential=mock-access-key/20260927/cn-north-1/cv/request") {
			t.Fatal("signature differs from independent vector")
		}
		if h.Get("X-Date") != "20260927T010203Z" || h.Get("X-Security-Token") != token || h.Get("Host") != "" {
			t.Fatal("invalid signed headers")
		}
	}
	for _, c := range []*provider.SigningCredentials{nil, {AccessKeyID: "ak"}, {SecretAccessKey: "sk"}, {AccessKeyID: "a/b", SecretAccessKey: "sk"}, {AccessKeyID: "ak", SecretAccessKey: "sk\n"}} {
		if _, err := New(Config{Vendor: Jimeng, Signing: c}); err == nil {
			t.Fatal("invalid signing configuration accepted")
		}
	}
}

func decodeJimengFixture(t *testing.T, raw string) media.Request {
	t.Helper()
	var b map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	r, err := Jimeng.DecodeRequest(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestJimengIRPreservesOptionsAndSeparatesAreaFromDimensions(t *testing.T) {
	for _, raw := range []string{
		`{"req_key":"public","prompt":"cat","width":1536,"height":1024,"size":4194304,"force_single":true,"seed":0,"scale":0,"future":{"flag":false,"empty":null}}`,
		`{"req_key":"public","prompt":"cat","size":4194304,"force_single":false,"scale":0.7}`,
		`{"req_key":"public","prompt":"cat"}`,
	} {
		r := decodeJimengFixture(t, raw)
		if r.ImageContract == nil || r.NativeRequest != nil {
			t.Fatal("bypassed IR")
		}
		before, _ := json.Marshal(r)
		p, err := Jimeng.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Jimeng.AdapterRevision(), UpstreamModelID: "t2i_v40_jimeng", Request: r})
		if err != nil {
			t.Fatal(err)
		}
		p.body = applyPassthrough(t, r, Jimeng, p.body)
		var expected map[string]any
		_ = json.Unmarshal([]byte(raw), &expected)
		expected["req_key"] = "t2i_v40_jimeng"
		want, _ := json.Marshal(expected)
		got, _ := json.Marshal(p.body)
		var actual map[string]any
		_ = json.Unmarshal(got, &actual)
		if !reflect.DeepEqual(expected, actual) || p.path != "/" {
			t.Fatalf("roundtrip: %s != %s", got, want)
		}
		if strings.Contains(raw, `"width"`) {
			if r.ImageContract.Output.Geometry.OriginalPixels.Width != 1536 || r.ImageContract.Output.Count.Mode != "exact" {
				t.Fatal("lost geometry/count")
			}
		} else {
			if r.ImageContract.Output.Count.Mode != "at_most" || *r.ImageContract.Output.Count.Value != 15 {
				t.Fatal("native group admission is not bounded")
			}
			if strings.Contains(raw, `"size"`) {
				g := r.ImageContract.Output.Geometry
				if g.Resolution.Value != "2K" || g.RatioLabel != nil || g.AspectRatio != nil || g.OriginalPixels != nil {
					t.Fatalf("area invented dimensions: %+v", g)
				}
			}
		}
		for _, target := range []Vendor{Qwen, Seedream, Grok, Wan, Imagen, Ideogram} {
			out, _, err := target.PreviewImageRequest(r, "other-model")
			if err != nil || bytes.Contains(out, []byte("future")) || bytes.Contains(out, []byte("scale")) {
				t.Fatalf("cross conversion: %s %s %v", target, out, err)
			}
		}
		after, _ := json.Marshal(r)
		if !bytes.Equal(before, after) {
			t.Fatal("mutated source IR")
		}
	}
}

type jimengInputURLs struct {
	inputResolver
	fail bool
}

func TestJimengUnimplementedDeliveryOptionsAreOmitted(t *testing.T) {
	r := decodeJimengFixture(t, `{"req_key":"public","prompt":"cat","force_single":true,"callback_url":"https://callback.example/","return_url":true,"logo_info":{"add_logo":true},"aigc_meta":{"future":0},"binary_data_base64":["unbound-input"]}`)
	p, err := Jimeng.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Jimeng.AdapterRevision(), UpstreamModelID: "t2i_v40_jimeng", Request: r})
	if err != nil {
		t.Fatalf("optional field blocked conversion: %v", err)
	}
	for _, field := range []string{"callback_url", "return_url", "logo_info", "aigc_meta", "binary_data_base64"} {
		if _, exists := p.body[field]; exists {
			t.Fatalf("unimplemented delivery option forwarded: %s", field)
		}
		if !strings.Contains(strings.Join(p.warnings, "\n"), "."+field) {
			t.Fatalf("omitted option lacks evidence: %s", field)
		}
	}
}

func (r *jimengInputURLs) URL(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (string, error) {
	if r.fail {
		return "", errors.New("input unavailable")
	}
	r.ids = append(r.ids, ref.ArtifactID)
	return "https://stored.example/" + ref.ArtifactID + "?signed=mock", nil
}

func TestJimengAsyncSubmitPollAndReconcile(t *testing.T) {
	for _, source := range []string{"OPENAI", "GEMINI"} {
		t.Run(source, func(t *testing.T) {
			s := snapshot(t, Jimeng, source, 2)
			s.ProcessingPolicy.Request = channelpolicy.Request{
				BodyEnabled:    true,
				BodyOverrides:  map[string]json.RawMessage{"channel_hint": json.RawMessage(`"submit-only"`)},
				HeadersEnabled: true,
				Headers:        map[string]string{"X-Channel-Hint": "submit-only"},
			}
			before, _ := json.Marshal(s.Request)
			png := imageBytes(t, "png")
			submits, polls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				digest := sha256.Sum256(raw)
				if r.URL.Path != "/" || r.URL.Query().Get("Version") != JimengVersion || r.Method != "POST" || r.Header.Get("X-Content-Sha256") != hex.EncodeToString(digest[:]) || !strings.HasPrefix(r.Header.Get("Authorization"), "HMAC-SHA256 ") {
					t.Error("invalid signed HTTP request")
				}
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				if body["req_key"] != s.UpstreamModelID || body["model"] != nil || bytes.Contains(raw, []byte("mock-secret")) {
					t.Error("invalid public/private model or secret handling")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Query().Get("Action") {
				case JimengSubmitAction:
					submits++
					if body["channel_hint"] != "submit-only" || r.Header.Get("X-Channel-Hint") != "submit-only" {
						t.Error("Submit rules were not applied before signing")
					}
					if body["prompt"] != "draw a lake" || body["force_single"] != true || body["width"] == nil || !bytes.Contains(raw, []byte("https://stored.example/artifact-1?")) {
						t.Error("lost prompt/geometry/signed reference")
					}
					_, _ = io.WriteString(w, `{"code":10000,"request_id":"submit-request","data":{"task_id":"remote-task"}}`)
				case JimengPollAction:
					polls++
					if body["channel_hint"] != nil || r.Header.Get("X-Channel-Hint") != "" {
						t.Error("Submit rules leaked into Poll or Reconcile")
					}
					if body["task_id"] != "remote-task" || body["req_json"] != `{"return_url":false}` {
						t.Error("poll lost remote context")
					}
					if polls == 1 {
						_, _ = io.WriteString(w, `{"code":10000,"data":{"status":"generating"}}`)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 10000, "request_id": "poll-request", "data": map[string]any{"status": "done", "task_id": "private-remote-task", "binary_data_base64": []string{base64.StdEncoding.EncodeToString(png)}, "image_urls": []string{"https://provider.example/private.png"}, "future": false}})
				default:
					t.Error("wrong Action")
				}
			}))
			defer server.Close()
			inputs := &jimengInputURLs{}
			e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials(), InputResolver: inputs})
			if err != nil {
				t.Fatal(err)
			}
			submitted := e.Submit(t.Context(), s)
			if err := submitted.Validate(); err != nil {
				t.Fatal(err)
			}
			if submitted.Disposition != provider.SubmissionAccepted || submitted.Remote.ID != "remote-task" {
				t.Fatalf("submit: %+v", submitted)
			}
			op := provider.OperationContext{Execution: s, Remote: *submitted.Remote}
			pending := e.Poll(t.Context(), op)
			if pending.Validate() != nil || pending.Disposition != provider.PollPending || pending.RetryAfter <= 0 {
				t.Fatalf("pending: %+v", pending)
			}
			result := e.Poll(t.Context(), op)
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			defer closeCompletion(result.Completion)
			if result.Disposition != provider.PollCompleted || len(result.Completion.Outputs) != 1 {
				t.Fatalf("poll: %+v", result)
			}
			data, err := io.ReadAll(result.Completion.Outputs[0].Inline)
			if err != nil || !bytes.Equal(data, png) {
				t.Fatal("result bytes changed")
			}
			metadata, _ := json.Marshal(result.Completion.ImageExtensions)
			if bytes.Contains(metadata, []byte("private")) || !bytes.Contains(metadata, []byte(`"future":false`)) {
				t.Fatal("result metadata retained transport data or lost native fields")
			}
			recovery := e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s, Remote: submitted.Remote})
			defer closeCompletion(recovery.Completion)
			if recovery.Validate() != nil || submits != 1 || polls != 3 {
				t.Fatal("reconcile did not use polling only")
			}
			_ = e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s})
			if submits != 1 || polls != 3 {
				t.Fatal("unknown task was resubmitted")
			}
			after, _ := json.Marshal(s.Request)
			if !bytes.Equal(before, after) || len(inputs.ids) != 2 {
				t.Fatal("input binding/lifecycle changed")
			}
			inputs.fail = true
			if e.Submit(t.Context(), s).Disposition != provider.SubmissionNotSent || submits != 1 {
				t.Fatal("unavailable reference reached upstream")
			}
		})
	}
}

func TestJimengPollErrorsDoNotCompleteOrResubmit(t *testing.T) {
	for _, tc := range []struct {
		body string
		want provider.PollDisposition
	}{
		{`{"code":10000,"data":{"status":"expired"}}`, provider.PollAmbiguous},
		{`{"code":10000,"data":{"status":"not_found"}}`, provider.PollAmbiguous},
		{`{"code":10000,"data":{"status":"future"}}`, provider.PollAmbiguous},
		{`{"code":10000,"data":{"status":"done"}}`, provider.PollAmbiguous},
		{`{"code":50411,"data":null}`, provider.PollFailed},
		{`{"code":99999,"data":{"status":"done","image_urls":["https://cdn.example/result.png"]}}`, provider.PollAmbiguous},
		{`{"code":10000,"data":{"status":"in_queue"}}`, provider.PollPending},
	} {
		t.Run(tc.body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("Action") != JimengPollAction {
					t.Error("unexpected submit")
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials()})
			if err != nil {
				t.Fatal(err)
			}
			result := e.Poll(t.Context(), provider.OperationContext{Execution: snapshot(t, Jimeng, "OPENAI", 0), Remote: provider.RemoteOperation{ID: "remote"}})
			if result.Validate() != nil || result.Disposition != tc.want {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
}

func TestJimengCancellationIsExplicitlyUnsupported(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Errorf("Cancel must not call an undocumented Jimeng endpoint: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials()})
	if err != nil {
		t.Fatal(err)
	}
	result := e.Cancel(t.Context(), provider.OperationContext{
		Execution: snapshot(t, Jimeng, "OPENAI", 0),
		Remote:    provider.RemoteOperation{ID: "remote-task"},
	})
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if result.Disposition != provider.CancellationNotSupported || calls != 0 {
		t.Fatalf("cancellation result = %+v, calls = %d; want not_supported and no HTTP request", result, calls)
	}
}

func TestJimengSubmitLostTaskIDIsAmbiguous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"code":10000,"data":{}}`) }))
	defer server.Close()
	e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials()})
	if err != nil {
		t.Fatal(err)
	}
	r := e.Submit(t.Context(), snapshot(t, Jimeng, "OPENAI", 0))
	if r.Validate() != nil || r.Disposition != provider.SubmissionAmbiguous {
		t.Fatal("lost task ID treated as rejection")
	}
}

func TestJimengDocumentationDescribesBothTaskOperations(t *testing.T) {
	for _, client := range []bool{false, true} {
		d := jimengDocumentation(client)
		if err := d.Validate(); err != nil {
			t.Fatal(err)
		}
		if len(d.Examples) != 3 || len(d.Operations) != 2 {
			t.Fatal("incomplete documentation")
		}
		for _, ex := range d.Examples {
			action := JimengSubmitAction
			if ex.ID == "poll" {
				action = JimengPollAction
			}
			if !strings.Contains(ex.Request.Endpoint, "Action="+action+"&Version="+JimengVersion) {
				t.Fatal("incorrect task endpoint")
			}
			if client != strings.HasPrefix(ex.Request.Headers["Authorization"], "Bearer ") {
				t.Fatal("mixed platform/upstream authentication")
			}
		}
	}
}
