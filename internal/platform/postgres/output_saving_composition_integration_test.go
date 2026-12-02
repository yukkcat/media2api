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

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/channelpolicy"
)

type savingTestCDN struct {
	data      []byte
	url       string
	downloads atomic.Int32
}

func (c *savingTestCDN) Open(_ context.Context, s string) (artifactfetch.Result, error) {
	if s != c.url {
		return artifactfetch.Result{}, fmt.Errorf("unknown test URL")
	}
	c.downloads.Add(1)
	return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(c.data)), MediaType: "image/png", ContentLength: int64(len(c.data))}, nil
}

func TestImageSavingEndToEnd(t *testing.T) {
	type savingCase struct {
		name, mode, responseMode, policy string
		requested, delivered             string
		inputs                           []string
		downloads, stored                int
	}
	cases := []savingCase{
		{name: "inherited on-demand returns upstream URL", requested: "url", delivered: "url", inputs: []string{"url"}, downloads: 0, stored: 0},
		{name: "mixed URL delivery preserves order", mode: "ON_DEMAND", requested: "url", delivered: "url", inputs: []string{"base64", "url"}, downloads: 0, stored: 1},
		{name: "mixed Base64 delivery preserves order", mode: "ON_DEMAND", requested: "b64_json", delivered: "b64_json", inputs: []string{"url", "base64"}, downloads: 1, stored: 1},
	}
	for _, rule := range []struct{ mode, policy, requested, delivered string }{
		{"NATIVE", "", "", "b64_json"}, {"NATIVE", "", "url", "url"}, {"NATIVE", "", "b64_json", "b64_json"},
		{"NATIVE", "FORCE_BASE64", "url", "url"},
		{"LOCAL", "REQUEST", "url", "url"}, {"LOCAL", "REQUEST", "b64_json", "b64_json"},
		{"LOCAL", "DEFAULT_URL", "", "url"}, {"LOCAL", "DEFAULT_URL", "b64_json", "b64_json"},
		{"LOCAL", "DEFAULT_BASE64", "", "b64_json"}, {"LOCAL", "DEFAULT_BASE64", "url", "url"},
		{"LOCAL", "FORCE_URL", "b64_json", "url"}, {"LOCAL", "FORCE_BASE64", "url", "b64_json"},
	} {
		for _, save := range []string{channelpolicy.SaveOnDemand, channelpolicy.SaveManaged} {
			for _, input := range []string{"url", "base64"} {
				tc := savingCase{
					name: fmt.Sprintf("%s_%s_client=%s_save=%s_input=%s", rule.mode, rule.policy, rule.requested, save, input),
					mode: save, responseMode: rule.mode, policy: rule.policy,
					requested: rule.requested, delivered: rule.delivered, inputs: []string{input},
				}
				if save == channelpolicy.SaveManaged || (input == "url") != (rule.delivered == "url") {
					tc.stored = 1
					if input == "url" {
						tc.downloads = 1
					}
				}
				cases = append(cases, tc)
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			_, bus := nativeDeliveryRedis(t, ctx)
			cdn := &savingTestCDN{data: compositionPNG(t), url: "https://cdn.example.test/output.png?signature=opaque-fixture"}
			data := make([]map[string]string, len(tc.inputs))
			for i, s := range tc.inputs {
				if s == "url" {
					data[i] = map[string]string{"url": cdn.url}
				} else {
					data[i] = map[string]string{"b64_json": base64.StdEncoding.EncodeToString(cdn.data)}
				}
			}
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"created": 1, "data": data})
			}))
			defer up.Close()
			hours := 2
			key := seedCompositionRoute(t, f, compositionRouteSeed{ChannelName: "policy test", CredentialName: "test", Protocol: "OPENAI", BaseURL: up.URL + "/v1", Secret: compositionOpenAIAPIKey, UpstreamModel: "gpt-image-1.5", AdapterRevision: "openai-images-v1", ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{OutputSaveMode: tc.mode, OutputRetentionHours: &hours, ResponseFormatMode: tc.responseMode, Delivery: tc.policy}}})
			h, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, f, key, 16, cdn, structuredImageSigner{}, bus)
			server := httptest.NewServer(h)
			defer server.Close()
			done := make(chan compositionExecutionResult, 1)
			go func() { done <- executeCompositionJob(ctx, f, engine, resolver) }()
			request := map[string]any{"model": "image-pro", "prompt": "test fixture", "n": len(data)}
			if tc.requested != "" {
				request["response_format"] = tc.requested
			}
			raw, _ := json.Marshal(request)
			req, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/v1/images/generations", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.clientToken)
			res, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case ex := <-done:
				assertCompositionExecution(t, ex, "OPENAI")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if res.StatusCode != 200 {
				t.Fatalf("HTTP %d: %s", res.StatusCode, body)
			}
			var out struct {
				Data []struct {
					URL string
					B64 []byte `json:"b64_json"`
				}
			}
			if err := json.Unmarshal(body, &out); err != nil || len(out.Data) != len(data) {
				t.Fatalf("response %s", body)
			}
			for i := range tc.inputs {
				switch {
				case tc.delivered == "url" && tc.inputs[i] == "url" && tc.mode != channelpolicy.SaveManaged:
					if out.Data[i].URL != cdn.url || out.Data[i].B64 != nil {
						t.Fatal("expected exact upstream URL without image persistence")
					}
				case tc.delivered == "b64_json":
					if !bytes.Equal(out.Data[i].B64, cdn.data) || out.Data[i].URL != "" {
						t.Fatal("expected the original bytes as Base64 only")
					}
				default:
					if !strings.HasPrefix(out.Data[i].URL, "https://stored.example/") || out.Data[i].B64 != nil {
						t.Fatal("expected a platform URL")
					}
				}
			}
			var stored, links int
			if err := f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM artifacts WHERE kind='OUTPUT'), (SELECT count(*) FROM public_image_links)`).Scan(&stored, &links); err != nil {
				t.Fatal(err)
			}
			if stored != tc.stored || links != 0 || int(cdn.downloads.Load()) != tc.downloads {
				t.Fatalf("stored=%d links=%d downloads=%d", stored, links, cdn.downloads.Load())
			}
			for _, sensitive := range []string{"signature=opaque-fixture", base64.StdEncoding.EncodeToString(cdn.data)} {
				var persisted int
				if err := f.pool.QueryRow(ctx, `SELECT
                  (SELECT count(*) FROM attempts WHERE strpos(completion::text, $1)>0) +
                  (SELECT count(*) FROM artifact_completion_handoffs WHERE strpos(document::text, $1)>0) +
                  (SELECT count(*) FROM public_image_links WHERE strpos(url, $1)>0) +
                  (SELECT count(*) FROM attempt_events WHERE strpos(payload::text, $1)>0)`, sensitive).Scan(&persisted); err != nil {
					t.Fatal(err)
				}
				if persisted != 0 {
					t.Fatalf("image source persisted in %d metadata records", persisted)
				}
			}
		})
	}
}
