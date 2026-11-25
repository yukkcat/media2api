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
	"os"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	unifiedgenerated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
)

func TestAsyncOnDemandDeliveryHTTP(t *testing.T) {
	for _, source := range []string{"url", "base64"} {
		t.Run(source, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			redisClient, bus := nativeDeliveryRedis(t, ctx)
			cdn := &savingTestCDN{data: compositionPNG(t), url: "https://cdn.example.test/async.png?signature=async-private-fixture"}
			encoded := base64.StdEncoding.EncodeToString(cdn.data)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				output := map[string]string{"url": cdn.url}
				if source == "base64" {
					output = map[string]string{"b64_json": encoded}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"created": 1, "data": []any{output}})
			}))
			defer upstream.Close()
			hours := 2
			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
				ChannelName: "async on-demand", CredentialName: "async on-demand", Protocol: "OPENAI",
				BaseURL: upstream.URL + "/v1", Secret: compositionOpenAIAPIKey,
				UpstreamModel: "gpt-image-1.5", AdapterRevision: "openai-images-v1",
				ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{
					OutputSaveMode: channelpolicy.SaveOnDemand, OutputRetentionHours: &hours,
					ResponseFormatMode: "LOCAL", Delivery: "REQUEST",
				}},
			})
			handler, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, 16, cdn, structuredImageSigner{}, bus)
			server := httptest.NewServer(handler)
			defer server.Close()
			request := func(method, path, body string, expectedStatus int, value any) {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				response, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := response.Body.Close(); err != nil {
						t.Errorf("close response body: %v", err)
					}
				})
				raw, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != expectedStatus {
					t.Fatalf("%s %s: HTTP %d %s", method, path, response.StatusCode, raw)
				}
				if err := json.Unmarshal(raw, value); err != nil {
					t.Fatalf("decode %s: %v", path, err)
				}
			}
			var created unifiedgenerated.Job
			request(http.MethodPost, "/v1/jobs", `{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"draw one image"},"output":{"count":1,"delivery":"url"}}`, http.StatusAccepted, &created)
			if created.Id == "" || created.Status != unifiedgenerated.JobStatusQUEUED {
				t.Fatalf("unexpected accepted async job: %+v", created)
			}
			registration := "m2:transient-output:job:{" + strings.TrimPrefix(fixture.client.TenantID, "ten_") + ":" + strings.TrimPrefix(created.Id, "job_") + "}"
			if exists, err := redisClient.Exists(ctx, registration).Result(); err != nil || exists != 0 {
				t.Fatalf("async job registered transient output: count=%d err=%v", exists, err)
			}
			assertCompositionExecution(t, executeCompositionJob(ctx, fixture, engine, resolver), "OPENAI")
			var completed unifiedgenerated.Job
			request(http.MethodGet, "/v1/jobs/"+created.Id, "", http.StatusOK, &completed)
			if completed.Status != unifiedgenerated.JobStatusSUCCEEDED || completed.Result == nil || completed.Result.ArtifactCount != 1 {
				t.Fatalf("unexpected completed async job: %+v", completed)
			}
			var urls unifiedgenerated.ListJobArtifacts200JSONResponse
			request(http.MethodGet, "/v1/jobs/"+created.Id+"/artifacts", "", http.StatusOK, &urls)
			if len(urls.Data) != 1 || urls.Data[0].Url == nil || !strings.HasPrefix(*urls.Data[0].Url, "https://stored.example/") ||
				urls.Data[0].ContentStatus != unifiedgenerated.ArtifactContentStatusAVAILABLE || urls.Data[0].RetentionStatus == nil ||
				*urls.Data[0].RetentionStatus != unifiedgenerated.RETAINED || urls.Data[0].ExpiresAt == nil {
				t.Fatalf("async output was not retained in platform storage: %+v", urls)
			}
			remaining := time.Until(*urls.Data[0].ExpiresAt)
			if remaining < 119*time.Minute || remaining > 121*time.Minute {
				t.Fatalf("async output retention = %s, want 2 hours", remaining)
			}
			var inline unifiedgenerated.ListJobArtifacts200JSONResponse
			request(http.MethodGet, "/v1/jobs/"+created.Id+"/artifacts?projection=base64", "", http.StatusOK, &inline)
			if len(inline.Data) != 1 || inline.Data[0].B64Json == nil || !bytes.Equal(*inline.Data[0].B64Json, cdn.data) {
				t.Fatalf("async stored bytes cannot be read back: %+v", inline)
			}
			var stored, links, synchronous, persistedSources int
			if err := fixture.pool.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM artifacts WHERE kind='OUTPUT' AND content_status='AVAILABLE' AND retention_status='RETAINED'),
				(SELECT count(*) FROM public_image_links),
				(SELECT count(*) FROM jobs WHERE coalesce((canonical_request->>'synchronous_output')::boolean, false)),
				(SELECT count(*) FROM attempts WHERE strpos(completion::text, $1)>0 OR strpos(completion::text, $2)>0) +
				(SELECT count(*) FROM artifact_completion_handoffs WHERE strpos(document::text, $1)>0 OR strpos(document::text, $2)>0)`, encoded, cdn.url).Scan(&stored, &links, &synchronous, &persistedSources); err != nil {
				t.Fatal(err)
			}
			wantDownloads := int32(0)
			if source == "url" {
				wantDownloads = 1
			}
			if stored != 1 || links != 0 || synchronous != 0 || persistedSources != 0 || cdn.downloads.Load() != wantDownloads {
				t.Fatalf("async persistence: stored=%d links=%d synchronous=%d sources=%d downloads=%d", stored, links, synchronous, persistedSources, cdn.downloads.Load())
			}
		})
	}
}

func TestNativeDirectDeliveryHTTP(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, path string
		stream               bool
	}{
		{name: "Gemini synchronous", protocol: "GEMINI", path: "/v1beta/models/image-pro:generateContent"},
		{name: "Gemini SSE", protocol: "GEMINI", path: "/v1beta/models/image-pro:streamGenerateContent?alt=sse", stream: true},
		{name: "Gemini JSON stream", protocol: "GEMINI", path: "/v1beta/models/image-pro:streamGenerateContent", stream: true},
		{name: "OpenAI SSE", protocol: "OPENAI", path: "/v1/images/generations", stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			redisClient, bus := nativeDeliveryRedis(t, ctx)
			imageBytes := compositionPNG(t)
			encoded := base64.StdEncoding.EncodeToString(imageBytes)
			preview := base64.StdEncoding.EncodeToString([]byte("private intermediate preview must not be persisted"))
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.protocol == "OPENAI" {
					w.Header().Set("Content-Type", "text/event-stream")
					writeNativeDeliverySSE(w, "image_generation.partial_image", map[string]any{"type": "image_generation.partial_image", "partial_image_index": 0, "b64_json": preview})
					writeNativeDeliverySSE(w, "image_generation.completed", map[string]any{"type": "image_generation.completed", "created_at": 1234, "b64_json": encoded, "output_format": "png"})
					return
				}
				frame := map[string]any{"candidates": []any{map[string]any{
					"index": 0, "finishReason": "STOP", "content": map[string]any{"role": "model", "parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": encoded}}}},
				}}, "responseId": "native-direct-delivery", "usageMetadata": map[string]any{"promptTokenCount": 2, "candidatesTokenCount": 3}}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					writeNativeDeliverySSE(w, "", frame)
				} else {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(frame)
				}
			}))
			defer upstream.Close()
			seed := compositionRouteSeed{ChannelName: "native direct", CredentialName: "native direct", Protocol: tc.protocol, BaseURL: upstream.URL, Secret: compositionGeminiAPIKey, UpstreamModel: "gemini-image-test", AdapterRevision: "gemini-native/v1", ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{OutputSaveMode: channelpolicy.SaveOnDemand}}}
			if tc.protocol == "OPENAI" {
				seed.BaseURL += "/v1"
				seed.Secret, seed.UpstreamModel, seed.AdapterRevision = compositionOpenAIAPIKey, "gpt-image-1.5", "openai-images-v1"
			}
			keyring := seedCompositionRoute(t, fixture, seed)
			handler, engine, resolver, _ := newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, 16, nil, structuredImageSigner{}, bus)
			// Exercise the real progress persistence path: on-demand previews
			// must be suppressed before they can reach Redis streams.
			resolver.progressSink = bus
			server := httptest.NewServer(handler)
			defer server.Close()
			done := make(chan compositionExecutionResult, 1)
			go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
			body := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "draw one image"}}}}, "generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}}}
			if tc.protocol == "OPENAI" {
				body = map[string]any{"model": "image-pro", "prompt": "draw one image", "stream": true, "partial_images": 1}
			}
			raw, _ := json.Marshal(body)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+tc.path, bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+fixture.clientToken)
			req.Header.Set("x-goog-api-key", fixture.clientToken)
			response, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := response.Body.Close(); err != nil {
					t.Errorf("close response body: %v", err)
				}
			})
			responseBody, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-done:
				assertCompositionExecution(t, result, tc.protocol)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if response.StatusCode != http.StatusOK || !bytes.Contains(responseBody, []byte(encoded)) {
				t.Fatalf("native image delivery failed: HTTP %d %s", response.StatusCode, responseBody)
			}
			if tc.protocol == "OPENAI" && (!bytes.Contains(responseBody, []byte("image_generation.completed")) || bytes.Contains(responseBody, []byte(preview))) {
				t.Fatalf("unexpected OpenAI stream: %s", responseBody)
			}
			jobID := response.Header.Get("X-Media2API-Job-ID")
			if jobID == "" {
				t.Fatal("missing accepted Job identity")
			}
			var stored, links, persistedImages int
			if err := fixture.pool.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM artifacts WHERE kind='OUTPUT'),
				(SELECT count(*) FROM public_image_links),
				(SELECT count(*) FROM attempts WHERE strpos(completion::text, $1)>0 OR strpos(completion::text, $2)>0) +
				(SELECT count(*) FROM artifact_completion_handoffs WHERE strpos(document::text, $1)>0 OR strpos(document::text, $2)>0)`, encoded, preview).Scan(&stored, &links, &persistedImages); err != nil {
				t.Fatal(err)
			}
			if stored != 0 || links != 0 || persistedImages != 0 {
				t.Fatalf("direct native response persisted images: artifacts=%d links=%d payload records=%d", stored, links, persistedImages)
			}
			progress, err := bus.ReadProgress(ctx, fixture.client.TenantID, jobID, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(progress) != 0 {
				t.Fatalf("on-demand native stream persisted %d preview events", len(progress))
			}
			registration := "m2:transient-output:job:{" + strings.TrimPrefix(fixture.client.TenantID, "ten_") + ":" + strings.TrimPrefix(jobID, "job_") + "}"
			if exists, err := redisClient.Exists(ctx, registration).Result(); err != nil || exists != 0 {
				t.Fatalf("live output registration remained: count=%d err=%v", exists, err)
			}
		})
	}
}

func writeNativeDeliverySSE(w http.ResponseWriter, event string, value any) {
	raw, _ := json.Marshal(value)
	if event != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", event)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
}

func nativeDeliveryRedis(t *testing.T, ctx context.Context) (*goredis.Client, *redisplatform.ProgressStore) {
	t.Helper()
	url := os.Getenv("MEDIA2API_TEST_REDIS_URL")
	if url == "" {
		t.Skip("MEDIA2API_TEST_REDIS_URL is required for native direct delivery integration")
	}
	options, err := goredis.ParseURL(url)
	if err != nil {
		t.Fatal("invalid Redis test URL")
	}
	client := goredis.NewClient(options)
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("connect native delivery Redis: %v", err)
	}
	store, err := redisplatform.NewProgressStore(client, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return client, store
}
