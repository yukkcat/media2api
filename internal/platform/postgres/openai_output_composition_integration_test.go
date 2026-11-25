package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
)

// This is a real PostgreSQL/Local Object Store composition with an HTTP test
// provider. Official-shaped responses deliberately omit the relay mime_type
// and input_units/output_units fields. It is not live vendor acceptance.
func TestOpenAIOutputFormatsPersistAndReplay(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		t.Run(format, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			imageBytes := openAIFormatImage(t, format)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			// Configure the isolated public model before any Job freezes it.
			_, err := fixture.pool.Exec(ctx, `UPDATE model_revisions
SET capabilities = jsonb_set(capabilities, '{allowed_provider_options}', '["output_format"]'::jsonb)
WHERE tenant_id = $1`, fixture.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			var submissions atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				submissions.Add(1)
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" ||
					body["model"] != "gpt-image-1.5" || body["output_format"] != format || body["n"] != float64(1) {
					t.Errorf("upstream request = %s %s, body=%+v", r.Method, r.URL.Path, body)
				}
				if _, exists := body["response_format"]; exists {
					t.Error("client delivery preference leaked into GPT Image request")
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-ID", "openai-format-"+format)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"created": 1,
					"data":    []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes)}},
					"usage": map[string]any{
						"input_tokens": 13, "output_tokens": 21, "total_tokens": 34,
						"input_tokens_details": map[string]int{"text_tokens": 13, "image_tokens": 0},
					},
				})
			}))
			defer upstream.Close()
			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
				ChannelName: "Image format fixture", CredentialName: "Test upstream credential",
				Protocol: "OPENAI", BaseURL: upstream.URL + "/v1", Secret: compositionOpenAIAPIKey,
				UpstreamModel: "gpt-image-1.5", AdapterRevision: "openai-images-v1",
			})
			handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
			api := httptest.NewServer(handler)
			defer api.Close()
			done := make(chan compositionExecutionResult, 1)
			go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()

			payload, err := json.Marshal(map[string]any{
				"model": "image-pro", "prompt": "A red paper boat", "n": 1,
				"response_format": "b64_json", "output_format": format,
			})
			if err != nil {
				t.Fatal(err)
			}
			var publicJobID string
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1/images/generations", bytes.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "openai-format-request-"+format)
			response, err := api.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, readErr := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if readErr != nil || response.StatusCode != http.StatusOK {
				t.Fatalf("response status=%d, error=%v, body=%s", response.StatusCode, readErr, body)
			}
			if response.Header.Get("Idempotency-Replayed") != "" {
				t.Fatalf("unexpected Idempotency-Replayed header: %q", response.Header.Get("Idempotency-Replayed"))
			}
			publicJobID = response.Header.Get("X-Media2API-Job-ID")
			var rendered struct {
				Data []struct {
					Base64 []byte `json:"b64_json"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &rendered); err != nil || len(rendered.Data) != 1 || !bytes.Equal(rendered.Data[0].Base64, imageBytes) {
				t.Fatalf("delivered image differs from upstream, decode error=%v", err)
			}
			select {
			case execution := <-done:
				assertCompositionExecution(t, execution, "OPENAI")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if submissions.Load() != 1 {
				t.Fatalf("upstream submissions = %d, want one", submissions.Load())
			}
			assertCompositionFacts(t, fixture, publicJobID, "OPENAI")
			jobID, err := databaseID(publicJobID, idPrefixJob)
			if err != nil {
				t.Fatal(err)
			}
			var encodedCompletion []byte
			if err := fixture.pool.QueryRow(ctx, `SELECT completion FROM attempts WHERE tenant_id = $1 AND job_id = $2`, fixture.tenantID, jobID).Scan(&encodedCompletion); err != nil {
				t.Fatal(err)
			}
			var durable durableCompletionDocument
			if err := json.Unmarshal(encodedCompletion, &durable); err != nil {
				t.Fatal(err)
			}
			if durable.Result == nil || durable.Result.Usage != (media.Usage{}) ||
				len(durable.Result.Artifacts) != 1 || durable.Result.Artifacts[0].MediaType != "image/"+format ||
				durable.Result.ProviderRequestID != "openai-format-"+format {
				t.Fatalf("durable result lost format/usage/request ID: %+v", durable.Result)
			}
			if usage := durable.Result.TokenUsage; usage == nil || usage.InputTokens == nil || *usage.InputTokens != 13 || usage.OutputTokens == nil || *usage.OutputTokens != 21 || usage.TotalTokens == nil || *usage.TotalTokens != 34 {
				t.Fatalf("durable result lost explicit token usage: %+v", usage)
			}
			if len(durable.Result.UsageMeasurements) != 1 || durable.Result.UsageMeasurements[0] != (media.UsageMeasurement{Unit: "image", Quantity: 1}) {
				t.Fatalf("token metadata changed image cost units: %+v", durable.Result.UsageMeasurements)
			}
			operatorRepository, err := NewOperatorRepository(fixture.pool)
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := controlplane.NewCatalog(operatorRepository)
			if err != nil {
				t.Fatal(err)
			}
			usageLogs, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: fixture.client.TenantID, Limit: 10}})
			if err != nil || len(usageLogs.Data) != 1 || usageLogs.Data[0].InputTokens == nil || *usageLogs.Data[0].InputTokens != "13" || usageLogs.Data[0].OutputTokens == nil || *usageLogs.Data[0].OutputTokens != "21" {
				t.Fatalf("usage log lost upstream token counts: page=%+v error=%v", usageLogs, err)
			}
		})
	}
}

func openAIFormatImage(t *testing.T, format string) []byte {
	t.Helper()
	switch format {
	case "png":
		return compositionPNG(t)
	case "jpeg":
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 4, 2)), nil); err != nil {
			t.Fatal(err)
		}
		return encoded.Bytes()
	case "webp":
		// 4x2 red lossless WebP, encoded by FFmpeg/libwebp.
		decoded, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ9Y/+ByKi/wEA")
		if err != nil {
			t.Fatal(err)
		}
		return decoded
	default:
		t.Fatalf("unknown fixture format: %s", format)
		return nil
	}
}
