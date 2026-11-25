package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

func TestPublishedImageEditTemplatesComposeAndReplay(t *testing.T) {
	for _, pair := range [][2]string{{"OPENAI", "CUSTOM"}, {"GEMINI", "CUSTOM"}, {"CUSTOM", "CUSTOM"}, {"CUSTOM", "OPENAI"}, {"CUSTOM", "GEMINI"}} {
		t.Run(pair[0]+"_to_"+pair[1], func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			publishImageExamplePair(t, fixture, "edit-")
			inputs := [][]byte{ingressPNG(t, 3, 2), ingressPNG(t, 4, 3)}
			count := 1
			if pair[0] == "CUSTOM" && pair[1] == "CUSTOM" {
				count = 2
			}
			output := compositionPNG(t)
			encoded := base64.StdEncoding.EncodeToString(output)
			var calls atomic.Int32
			supplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if pair[1] == "CUSTOM" {
					var body struct {
						Model  string `json:"model_name"`
						Prompt string `json:"description"`
						Count  *int   `json:"amount"`
						Images []struct {
							Data string `json:"data"`
							MIME string `json:"mime"`
							Role string `json:"role"`
						} `json:"images"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					validCount := body.Count != nil && *body.Count == count
					if pair[0] == "GEMINI" {
						validCount = body.Count == nil
					}
					if r.URL.Path != "/images/edit" || body.Model != "mock-image-model" || body.Prompt != "Combine these reference images" || !validCount || len(body.Images) != 2 {
						t.Errorf("incorrect custom request: %+v", body)
					}
					for i, entry := range body.Images {
						role := "source"
						if pair[0] == "CUSTOM" && i == 1 {
							role = "reference"
						}
						if i >= len(inputs) || entry.Data != base64.StdEncoding.EncodeToString(inputs[i]) || entry.MIME != "image/png" || entry.Role != role {
							t.Errorf("changed input %d: %+v", i, entry)
						}
					}
				} else if err := checkGeminiInlineEditUpstream(r, pair[1], inputs, "1"); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				switch pair[1] {
				case "CUSTOM":
					data := make([]any, count)
					for i := range data {
						data[i] = map[string]any{"value": encoded, "mime": "image/png"}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"request_id": "mock-edit-123", "revised_prompt": "Combined reference images", "data": data})
				case "OPENAI":
					_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": encoded}}})
				case "GEMINI":
					_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": encoded}}}}}}})
				}
			}))
			defer supplier.Close()
			var keyring *secrets.Keyring
			switch pair[1] {
			case "CUSTOM":
				keyring = seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Image edit template", CredentialName: "Mock only", Protocol: "CUSTOM", BaseURL: supplier.URL, Secret: "mock-only", UpstreamModel: "mock-image-model", AdapterRevision: "custom-json/v1", TemplateRevision: "image-edit-v1"})
			case "OPENAI":
				keyring = seedOpenAICompositionRoute(t, fixture, supplier.URL+"/v1")
			case "GEMINI":
				keyring = seedGeminiCompositionRoute(t, fixture, supplier.URL)
			}
			handler, engine, resolver, ingress := newCompositionRuntimeWithInputs(t, fixture, keyring, 4)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			path, contentType := "/v1/images/edits", "application/json"
			var body []byte
			switch pair[0] {
			case "OPENAI":
				body, contentType = openAIMultipartEditBody(t, inputs, nil)
			case "GEMINI":
				path = "/v1beta/models/image-pro:generateContent"
				parts := []any{map[string]any{"text": "Combine these reference images"}}
				for _, data := range inputs {
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(data)}})
				}
				body, _ = json.Marshal(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}})
			case "CUSTOM":
				path = "/v1/custom/image-edit-v1/jobs"
				images := []any{}
				for i, data := range inputs {
					created, err := ingress.CreateSession(ctx, fixture.client, artifactingress.CreateCommand{IdempotencyScope: "/v1/artifacts/ingress", IdempotencyKey: fmt.Sprintf("template-edit-input-%d", i), Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: "image/png"})
					if err != nil {
						t.Fatal(err)
					}
					completed, err := ingress.Upload(ctx, fixture.client, artifactingress.UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(data)})
					if err != nil {
						t.Fatal(err)
					}
					role := "source"
					if pair[1] == "CUSTOM" && i == 1 {
						role = "reference"
					}
					images = append(images, map[string]any{"artifact_id": completed.ArtifactID, "media_type": "image/png", "role": role})
				}
				body, _ = json.Marshal(map[string]any{"model": "image-pro", "description": "Combine these reference images", "amount": count, "images": images})
			}
			executed := make(chan compositionExecutionResult, 1)
			go func() { executed <- executeCompositionJob(ctx, fixture, engine, resolver) }()
			doRequest := func() string {
				t.Helper()
				r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)).WithContext(ctx)
				r.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				r.Header.Set("x-goog-api-key", fixture.clientToken)
				r.Header.Set("Content-Type", contentType)
				r.Header.Set("Idempotency-Key", "published-edit-replay")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != 200 || !strings.Contains(w.Body.String(), encoded) {
					t.Fatalf("response=%d %s", w.Code, w.Body)
				}
				if pair[0] == "CUSTOM" {
					var result map[string]any
					if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					if result["outcome"] != "complete" || len(result["groups"].([]any)) != count || len(result["images"].([]any)) != count {
						t.Fatalf("result mapping: %s", w.Body)
					}
					if pair[1] == "CUSTOM" && result["request_id"] != "mock-edit-123" {
						t.Fatalf("lost provider ID: %s", w.Body)
					}
				}
				return w.Header().Get("X-Media2API-Job-ID")
			}
			jobID := doRequest()
			select {
			case result := <-executed:
				assertCompositionExecution(t, result, pair[1])
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			assertIntermediateStored(t, fixture, jobID)
			geminiInlineEditInputIDs(t, fixture, jobID)
			if calls.Load() != 1 {
				t.Fatalf("supplier called %d times", calls.Load())
			}
		})
	}
}
