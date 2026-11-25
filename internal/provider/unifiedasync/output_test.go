package unifiedasync

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestCompletionAcceptsExternalURLAndUpstreamForcedBase64(t *testing.T) {
	const original = "https://cdn.example.test/output?signature=keep%2Fthis#view"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/jobs/id/artifacts" || r.URL.Query().Get("projection") != "url" {
			t.Errorf("unexpected artifact request %s", r.URL)
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[{"kind":"output","content_status":"EXTERNAL","url":"`+original+`"},{"kind":"output","content_status":"AVAILABLE","b64_json":"YWJj"}]}`)
	}))
	defer up.Close()
	executor, err := New(Config{BaseURL: up.URL})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := provider.ExecutionSnapshot{Request: media.Request{Kind: media.KindImage, RequestedDelivery: "URL"}}
	completion, _, err := executor.getCompletion(t.Context(), snapshot, "id", "")
	if err != nil || len(completion.Outputs) != 2 {
		t.Fatalf("completion = %v, err = %v", completion, err)
	}
	if out := completion.Outputs[0]; out.Kind != provider.OutputSourceRemoteURL || out.URL != original {
		t.Fatal("external URL was changed")
	}
	out := completion.Outputs[1]
	if out.Kind != provider.OutputSourceInline || out.Inline == nil {
		t.Fatal("missing inline output")
	}
	defer func() { _ = out.Inline.Close() }()
	if body, err := io.ReadAll(out.Inline); err != nil || string(body) != "abc" {
		t.Fatalf("inline bytes = %q, err = %v", body, err)
	}
}

func TestAsyncSupplierImageDeliveryAndReturnedShape(t *testing.T) {
	const link = "https://cdn.example.test/output?signature=keep%2Fthis#view"
	for _, tc := range []struct {
		name, mode, request, wire, upstreamURL, inline string
		direct, wantURL                                bool
	}{
		{"omission follows upstream", "NATIVE", "", "", link, "", false, true},
		{"native URL prefers exact link over bytes", "NATIVE", "URL", "url", link, "invalid", true, true},
		{"native Base64 prefers already available bytes", "NATIVE", "BASE64", "base64", link, "YWJj", false, false},
		{"upstream forced URL despite Base64 request", "NATIVE", "BASE64", "base64", link, "", false, true},
		{"upstream forced Base64 despite URL request", "NATIVE", "URL", "url", "", "YWJj", true, false},
		{"invalid link falls back to available bytes", "NATIVE", "URL", "url", "file:///invalid", "YWJj", true, false},
		{"local URL never sent upstream", "LOCAL", "URL", "", link, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/jobs/id/artifacts" || r.URL.Query().Get("projection") != tc.wire || r.URL.Query().Has("projection") != (tc.wire != "") {
					t.Errorf("unexpected artifact request %s", r.URL)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"kind": "output", "content_status": "AVAILABLE", "url": tc.upstreamURL, "b64_json": tc.inline}}})
			}))
			defer up.Close()
			executor, err := New(Config{BaseURL: up.URL})
			if err != nil {
				t.Fatal(err)
			}
			snapshot := provider.ExecutionSnapshot{Request: media.Request{Kind: media.KindImage, RequestedDelivery: tc.request}, DirectImageURL: tc.direct, ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{ResponseFormatMode: tc.mode}}}
			req, err := executor.createRequestBody(t.Context(), snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if got, present := req["output"].(map[string]any)["delivery"]; present != (tc.wire != "") || present && got != tc.wire {
				t.Fatalf("create output.delivery = %v (present=%t), want %q", got, present, tc.wire)
			}
			completion, _, err := executor.getCompletion(t.Context(), snapshot, "id", "")
			if err != nil || len(completion.Outputs) != 1 {
				t.Fatalf("completion=%+v err=%v", completion, err)
			}
			out := completion.Outputs[0]
			if tc.wantURL {
				if out.Kind != provider.OutputSourceRemoteURL || out.URL != link {
					t.Fatal("missing original URL")
				}
			} else {
				if out.Kind != provider.OutputSourceInline || out.Inline == nil {
					t.Fatal("missing inline output")
				}
				defer func() { _ = out.Inline.Close() }()
				if b, err := io.ReadAll(out.Inline); err != nil || string(b) != "abc" {
					t.Fatalf("unexpected inline output %q: %v", b, err)
				}
			}
		})
	}
}
