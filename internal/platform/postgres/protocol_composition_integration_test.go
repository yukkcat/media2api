package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/oklog/ulid/v2"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	unifiedgenerated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	jsonimagein "github.com/yukkcat/media2api/internal/protocol/inbound/jsonimage"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	platformimagein "github.com/yukkcat/media2api/internal/protocol/inbound/platformimage"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	"github.com/yukkcat/media2api/internal/provider"
	providerhttp "github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	"github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestOpenAIClientComposesWithGeminiProvider(t *testing.T) {
	for _, tc := range []struct {
		name, size, ratio, tier, model string
		actualWidth, actualHeight      int
	}{
		{"square", "1024x1024", "1:1", "1K", "gemini-2.5-flash-image", 1024, 1024},
		{"approximate-landscape", "1536x1024", "3:2", "1K", "image-alias", 1264, 848},
		{"approximate-2k", "3072x2048", "3:2", "2K", "image-alias", 2528, 1696},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			allowApproximateGeometryFixture(t, fixture)
			imageBytes := compositionSizedPNG(t, tc.actualWidth, tc.actualHeight)
			providerRequest := make(chan capturedGeminiRequest, 1)
			providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var body geminiGenerateRequest
				decodeErr := json.NewDecoder(request.Body).Decode(&body)
				providerRequest <- capturedGeminiRequest{
					Method:         request.Method,
					Path:           request.URL.EscapedPath(),
					APIKey:         request.Header.Get("x-goog-api-key"),
					IdempotencyKey: request.Header.Get("Idempotency-Key"),
					Body:           body,
					DecodeErr:      decodeErr,
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("x-request-id", "gemini-request-1")
				_ = json.NewEncoder(writer).Encode(map[string]any{
					"candidates": []any{map[string]any{
						"content": map[string]any{
							"parts": []any{map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(imageBytes),
								},
							}},
						},
					}},
					"usageMetadata": map[string]any{
						"promptTokenCount":     3,
						"candidatesTokenCount": 7,
					},
				})
			}))
			defer providerServer.Close()

			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Intermediate Gemini size", CredentialName: "Test upstream credential", Protocol: "GEMINI", BaseURL: providerServer.URL, Secret: compositionGeminiAPIKey, UpstreamModel: tc.model, AdapterRevision: "gemini-native/v1"})
			run := runOpenAIClientComposition(
				t,
				fixture,
				keyring,
				"openai-gemini-composition-0001",
				tc.size,
				imageBytes,
			)
			assertCompositionExecution(t, run.Execution, "GEMINI")

			select {
			case captured := <-providerRequest:
				if captured.DecodeErr != nil {
					t.Fatalf("decode Gemini provider request: %v", captured.DecodeErr)
				}
				if captured.Method != http.MethodPost || captured.Path != "/v1beta/models/"+tc.model+":generateContent" ||
					captured.APIKey != compositionGeminiAPIKey || captured.IdempotencyKey == "" {
					t.Fatalf("Gemini provider request metadata = %+v", captured)
				}
				if len(captured.Body.Contents) != 1 || captured.Body.Contents[0].Role != "user" ||
					len(captured.Body.Contents[0].Parts) != 1 ||
					captured.Body.Contents[0].Parts[0].Text != "A red paper boat on a white table" ||
					captured.Body.GenerationConfig.CandidateCount != nil ||
					captured.Body.GenerationConfig.ImageConfig.AspectRatio != tc.ratio ||
					captured.Body.GenerationConfig.ImageConfig.ImageSize != tc.tier {
					t.Fatalf("Gemini provider request body = %+v", captured.Body)
				}
			case <-time.After(time.Second):
				t.Fatal("wait for Gemini provider request: timed out")
			}

			assertCompositionFacts(t, fixture, run.JobID, "GEMINI")
			assertIntermediateStored(t, fixture, run.JobID)
		})
	}
}

func TestPlatformImageClientComposesWithGeminiProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	selectPlatformImageCompositionKey(t, fixture)
	allowApproximateGeometryFixture(t, fixture)
	imageBytes := compositionSizedPNG(t, 1264, 848)
	providerRequest := make(chan capturedGeminiRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body geminiGenerateRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedGeminiRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			APIKey:         request.Header.Get("x-goog-api-key"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{
					"parts": []any{map[string]any{
						"inlineData": map[string]any{
							"mimeType": "image/png",
							"data":     base64.StdEncoding.EncodeToString(imageBytes),
						},
					}},
				},
			}},
		})
	}))
	defer providerServer.Close()

	keyring := seedGeminiCompositionRoute(t, fixture, providerServer.URL)
	run := runPlatformImageComposition(t, fixture, keyring, "platform-gemini-composition-0001", imageBytes)
	assertCompositionExecution(t, run.Execution, "GEMINI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode Gemini provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1beta/models/gemini-image-test:generateContent" ||
			captured.APIKey != compositionGeminiAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("Gemini provider request metadata = %+v", captured)
		}
		if len(captured.Body.Contents) != 1 || captured.Body.Contents[0].Role != "user" ||
			len(captured.Body.Contents[0].Parts) != 1 ||
			captured.Body.Contents[0].Parts[0].Text != "A platform paper boat" ||
			captured.Body.GenerationConfig.ImageConfig.AspectRatio != "3:2" ||
			captured.Body.GenerationConfig.ImageConfig.ImageSize != "1K" {
			t.Fatalf("Gemini provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for Gemini provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "GEMINI")
	assertIntermediateStored(t, fixture, run.JobID)
}

func TestPlatformImageClientComposesWithOpenAIProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	selectPlatformImageCompositionKey(t, fixture)
	allowApproximateGeometryFixture(t, fixture)
	// The platform request asks for JPEG. The Provider response uses matching
	// bytes so Artifact validation proves that output_format survives the
	// platform -> intermediate -> OpenAI projection.
	imageBytes := openAIFormatImage(t, "jpeg")
	providerRequest := make(chan capturedOpenAIRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body openAIImageGenerationRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedOpenAIRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			Authorization:  request.Header.Get("Authorization"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Request-ID", "openai-platform-request-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"b64_json":  base64.StdEncoding.EncodeToString(imageBytes),
				"mime_type": "image/jpeg",
			}},
		})
	}))
	defer providerServer.Close()

	// The fixture's default model deliberately allows only seed. Add the
	// platform's optional output encoding to the route capability contract so
	// the test exercises a permitted conversion instead of a capability reject.
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE model_revisions
SET capabilities = jsonb_set(capabilities, '{allowed_provider_options}', '["output_format"]'::jsonb)
WHERE tenant_id = $1`, fixture.tenantID); err != nil {
		t.Fatal(err)
	}
	keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
	run := runPlatformImageOpenAIComposition(t, fixture, keyring, "platform-openai-composition-0001", imageBytes)
	assertCompositionExecution(t, run.Execution, "OPENAI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode OpenAI provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1/images/generations" ||
			captured.Authorization != "Bearer "+compositionOpenAIAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("OpenAI provider request metadata = %+v", captured)
		}
		if captured.Body.Model != "openai-image-test" ||
			captured.Body.Prompt != "A platform paper boat" ||
			captured.Body.Count != 1 || captured.Body.Size != "1536x1024" ||
			captured.Body.OutputFormat != "jpeg" {
			t.Fatalf("OpenAI provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for OpenAI provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "OPENAI")
	assertIntermediateStored(t, fixture, run.JobID)
}

// The platform contract accepts references as either Data URLs or bare
// Base64. Both forms must become durable Input Artifacts before the OpenAI
// Provider projects the image edit to multipart form data.
func TestPlatformImageEditClientComposesWithOpenAIMultipartProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	selectPlatformImageCompositionKey(t, fixture)
	inputs := [][]byte{ingressPNG(t, 3, 2), ingressPNG(t, 4, 3)}
	output := compositionPNG(t)
	var submissions atomic.Int32
	captured := make(chan error, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		submissions.Add(1)
		select {
		case captured <- checkOpenAIMultipartEditUpstream(request, "OPENAI", inputs, nil):
		default:
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Request-ID", "openai-platform-edit-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"b64_json":  base64.StdEncoding.EncodeToString(output),
				"mime_type": "image/png",
			}},
		})
	}))
	defer upstream.Close()

	keyring := seedOpenAICompositionRoute(t, fixture, upstream.URL+"/v1")
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	api := httptest.NewServer(handler)
	defer api.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executed := make(chan compositionExecutionResult, 1)
	go func() { executed <- executeCompositionJob(ctx, fixture, engine, resolver) }()

	first := base64.StdEncoding.EncodeToString(inputs[0])
	second := base64.StdEncoding.EncodeToString(inputs[1])
	payload, err := json.Marshal(map[string]any{
		"model": "image-pro", "prompt": "Combine these reference images", "n": 1,
		"response_format": "b64_json",
		"reference_images": []any{
			"data:image/png;base64," + first,
			map[string]string{"b64_json": second, "mime_type": "image/png"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	doRequest := func() (string, []byte) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1/images/edits", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "platform-openai-edit-0001")
		response, err := api.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("platform OpenAI edit status = %d, body = %s", response.StatusCode, body)
		}
		jobID := response.Header.Get("X-Media2API-Job-ID")
		if jobID == "" || response.Header.Get("Idempotency-Replayed") != "" {
			t.Fatalf("platform OpenAI edit response headers = %v", response.Header)
		}
		assertOpenAIMultipartEditResult(t, body, output)
		return jobID, body
	}

	jobID, _ := doRequest()
	select {
	case result := <-executed:
		assertCompositionExecution(t, result, "OPENAI")
	case <-ctx.Done():
		t.Fatalf("wait for platform OpenAI edit execution: %v", ctx.Err())
	}
	select {
	case upstreamErr := <-captured:
		if upstreamErr != nil {
			t.Fatal(upstreamErr)
		}
	case <-ctx.Done():
		t.Fatal("no OpenAI edit Provider request observed")
	}

	storedInputs := openAIMultipartEditInputIDs(t, fixture, jobID, len(inputs), false)
	if submissions.Load() != 1 {
		t.Fatalf("OpenAI edit upstream submissions = %d, want 1", submissions.Load())
	}
	if len(storedInputs) != len(inputs) {
		t.Fatalf("stored Input Artifacts = %v, want %d", storedInputs, len(inputs))
	}
	assertCompositionFacts(t, fixture, jobID, "OPENAI")
	assertIntermediateStored(t, fixture, jobID)
}

func TestOpenAIClientComposesWithOpenAIProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionSizedPNG(t, 1024, 1024)
	providerRequest := make(chan capturedOpenAIRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body openAIImageGenerationRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedOpenAIRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			Authorization:  request.Header.Get("Authorization"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "openai-request-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"b64_json":       base64.StdEncoding.EncodeToString(imageBytes),
				"mime_type":      "image/png",
				"revised_prompt": "A red origami boat on a white table",
			}},
			"usage": map[string]any{
				"input_units":  3,
				"output_units": 7,
			},
		})
	}))
	defer providerServer.Close()

	keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
	run := runOpenAIClientComposition(
		t,
		fixture,
		keyring,
		"openai-openai-composition-0001",
		"1024x1024",
		imageBytes,
	)
	assertCompositionExecution(t, run.Execution, "OPENAI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode OpenAI provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1/images/generations" ||
			captured.Authorization != "Bearer "+compositionOpenAIAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("OpenAI provider request metadata = %+v", captured)
		}
		if captured.Body.Model != "openai-image-test" ||
			captured.Body.Prompt != "A red paper boat on a white table" ||
			captured.Body.Count != 1 || captured.Body.Size != "1024x1024" {
			t.Fatalf("OpenAI provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for OpenAI provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "OPENAI")
	assertIntermediateStored(t, fixture, run.JobID)
}

func TestGeminiClientComposesWithOpenAIProvider(t *testing.T) {
	for _, tc := range []struct{ name, ratio, size string }{
		{"omitted", "", ""}, {"approximate-landscape", "3:2", "1536x1024"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			allowApproximateGeometryFixture(t, fixture)
			imageBytes := compositionPNG(t)
			providerRequest := make(chan capturedOpenAIRequest, 1)
			providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var body openAIImageGenerationRequest
				decodeErr := json.NewDecoder(request.Body).Decode(&body)
				providerRequest <- capturedOpenAIRequest{
					Method:         request.Method,
					Path:           request.URL.EscapedPath(),
					Authorization:  request.Header.Get("Authorization"),
					IdempotencyKey: request.Header.Get("Idempotency-Key"),
					Body:           body,
					DecodeErr:      decodeErr,
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("x-request-id", "openai-request-gemini-client-1")
				_ = json.NewEncoder(writer).Encode(map[string]any{
					"data": []any{map[string]any{
						"b64_json":       base64.StdEncoding.EncodeToString(imageBytes),
						"mime_type":      "image/png",
						"revised_prompt": "A red origami boat on a white table",
					}},
					"usage": map[string]any{
						"input_tokens":  3,
						"output_tokens": 7, "total_tokens": 10,
					},
				})
			}))
			defer providerServer.Close()

			keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
			run := runGeminiClientComposition(
				t,
				fixture,
				keyring,
				"gemini-openai-composition-0001",
				tc.ratio,
				imageBytes,
				nil,
			)
			assertCompositionExecution(t, run.Execution, "OPENAI")

			select {
			case captured := <-providerRequest:
				if captured.DecodeErr != nil {
					t.Fatalf("decode OpenAI provider request: %v", captured.DecodeErr)
				}
				if captured.Method != http.MethodPost || captured.Path != "/v1/images/generations" ||
					captured.Authorization != "Bearer "+compositionOpenAIAPIKey || captured.IdempotencyKey == "" {
					t.Fatalf("OpenAI provider request metadata = %+v", captured)
				}
				if captured.Body.Model != "openai-image-test" ||
					captured.Body.Prompt != "A red paper boat on a white table" ||
					captured.Body.Count != 0 || captured.Body.Size != tc.size {
					t.Fatalf("OpenAI provider request body = %+v", captured.Body)
				}
			case <-time.After(time.Second):
				t.Fatal("wait for OpenAI provider request: timed out")
			}

			assertCompositionFacts(t, fixture, run.JobID, "OPENAI")
			assertIntermediateStored(t, fixture, run.JobID)
		})
	}
}
func TestGeminiClientComposesWithGeminiProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionPNG(t)
	nativeResponse := map[string]any{
		"responseId":   "gemini-native-response-1",
		"modelVersion": "gemini-image-test-001",
		"candidates": []any{map[string]any{
			"content": map[string]any{
				"parts": []any{
					map[string]any{"text": "A red origami boat on a white table"},
					map[string]any{
						"inlineData": map[string]any{
							"mimeType": "image/png",
							"data":     base64.StdEncoding.EncodeToString(imageBytes),
						},
						"thoughtSignature": "preserve-native-signature",
					},
				},
			},
			"finishReason": "STOP",
			"safetyRatings": []any{map[string]any{
				"category": "HARM_CATEGORY_DANGEROUS_CONTENT", "probability": "NEGLIGIBLE",
			}},
		}},
		// Omit totalTokenCount, content.role and candidate.index deliberately:
		// the same-protocol response must not fabricate fields absent upstream.
		"usageMetadata": map[string]any{"promptTokenCount": 3, "candidatesTokenCount": 7},
	}
	providerRequest := make(chan capturedGeminiRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body geminiGenerateRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedGeminiRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			APIKey:         request.Header.Get("x-goog-api-key"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "gemini-request-gemini-client-1")
		_ = json.NewEncoder(writer).Encode(nativeResponse)
	}))
	defer providerServer.Close()

	keyring := seedGeminiCompositionRoute(t, fixture, providerServer.URL)
	run := runGeminiClientComposition(
		t,
		fixture,
		keyring,
		"gemini-gemini-composition-0001",
		"1:1",
		imageBytes,
		nativeResponse,
	)
	assertCompositionExecution(t, run.Execution, "GEMINI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode Gemini provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1beta/models/gemini-image-test:generateContent" ||
			captured.APIKey != compositionGeminiAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("Gemini provider request metadata = %+v", captured)
		}
		if len(captured.Body.Contents) != 1 || captured.Body.Contents[0].Role != "user" ||
			len(captured.Body.Contents[0].Parts) != 1 ||
			captured.Body.Contents[0].Parts[0].Text != "A red paper boat on a white table" ||
			captured.Body.GenerationConfig.CandidateCount == nil || *captured.Body.GenerationConfig.CandidateCount != 1 ||
			captured.Body.GenerationConfig.ImageConfig.AspectRatio != "1:1" {
			t.Fatalf("Gemini provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for Gemini provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "GEMINI")
	assertIntermediateStored(t, fixture, run.JobID)
}

func TestUnifiedAsyncClientComposesWithOpenAIProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionPNG(t)
	providerRequest := make(chan capturedOpenAIRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body openAIImageGenerationRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedOpenAIRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			Authorization:  request.Header.Get("Authorization"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "openai-request-unified-client-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"b64_json":       base64.StdEncoding.EncodeToString(imageBytes),
				"mime_type":      "image/png",
				"revised_prompt": "A red origami boat on a white table",
			}},
			"usage": map[string]any{
				"input_units":  3,
				"output_units": 7,
			},
		})
	}))
	defer providerServer.Close()

	keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
	run := runUnifiedAsyncClientComposition(
		t,
		fixture,
		keyring,
		"unified-openai-composition-0001",
		imageBytes,
	)
	assertCompositionExecution(t, run.Execution, "OPENAI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode OpenAI provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1/images/generations" ||
			captured.Authorization != "Bearer "+compositionOpenAIAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("OpenAI provider request metadata = %+v", captured)
		}
		if captured.Body.Model != "openai-image-test" ||
			captured.Body.Prompt != "A red paper boat on a white table" ||
			captured.Body.Count != 1 || captured.Body.Size != "" {
			t.Fatalf("OpenAI provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for OpenAI provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "OPENAI")
}

func TestUnifiedAsyncClientComposesWithGeminiProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionPNG(t)
	providerRequest := make(chan capturedGeminiRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body geminiGenerateRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedGeminiRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			APIKey:         request.Header.Get("x-goog-api-key"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "gemini-request-unified-client-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{
					"parts": []any{map[string]any{
						"inlineData": map[string]any{
							"mimeType": "image/png",
							"data":     base64.StdEncoding.EncodeToString(imageBytes),
						},
					}},
				},
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount":     3,
				"candidatesTokenCount": 7,
			},
		})
	}))
	defer providerServer.Close()

	keyring := seedGeminiCompositionRoute(t, fixture, providerServer.URL)
	run := runUnifiedAsyncClientComposition(
		t,
		fixture,
		keyring,
		"unified-gemini-composition-0001",
		imageBytes,
	)
	assertCompositionExecution(t, run.Execution, "GEMINI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode Gemini provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1beta/models/gemini-image-test:generateContent" ||
			captured.APIKey != compositionGeminiAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("Gemini provider request metadata = %+v", captured)
		}
		if len(captured.Body.Contents) != 1 || captured.Body.Contents[0].Role != "user" ||
			len(captured.Body.Contents[0].Parts) != 1 ||
			captured.Body.Contents[0].Parts[0].Text != "A red paper boat on a white table" ||
			captured.Body.GenerationConfig.CandidateCount != nil ||
			captured.Body.GenerationConfig.ImageConfig.AspectRatio != "" {
			t.Fatalf("Gemini provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for Gemini provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "GEMINI")
}

func TestCustomClientComposesWithOpenAIProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionPNG(t)
	providerRequest := make(chan capturedOpenAIRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body openAIImageGenerationRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedOpenAIRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			Authorization:  request.Header.Get("Authorization"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "openai-request-custom-client-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"b64_json":  base64.StdEncoding.EncodeToString(imageBytes),
				"mime_type": "image/png",
			}},
			"usage": map[string]any{
				"input_units":  3,
				"output_units": 7,
			},
		})
	}))
	defer providerServer.Close()

	keyring := seedOpenAICompositionRoute(t, fixture, providerServer.URL+"/v1")
	template := customCompositionTemplate(t, "custom-openai-v1")
	run := runCustomClientComposition(t, fixture, keyring, template, "custom-openai-composition-0001", imageBytes)
	assertCompositionExecution(t, run.Execution, "OPENAI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode OpenAI provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1/images/generations" ||
			captured.Authorization != "Bearer "+compositionOpenAIAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("OpenAI provider request metadata = %+v", captured)
		}
		if captured.Body.Model != "openai-image-test" ||
			captured.Body.Prompt != "A custom template paper boat" || captured.Body.Count != 1 || captured.Body.Size != "" {
			t.Fatalf("OpenAI provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for OpenAI provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "OPENAI")
}

func TestCustomClientComposesWithGeminiProvider(t *testing.T) {
	fixture := newIntegrationFixture(t)
	imageBytes := compositionPNG(t)
	providerRequest := make(chan capturedGeminiRequest, 1)
	providerServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body geminiGenerateRequest
		decodeErr := json.NewDecoder(request.Body).Decode(&body)
		providerRequest <- capturedGeminiRequest{
			Method:         request.Method,
			Path:           request.URL.EscapedPath(),
			APIKey:         request.Header.Get("x-goog-api-key"),
			IdempotencyKey: request.Header.Get("Idempotency-Key"),
			Body:           body,
			DecodeErr:      decodeErr,
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-request-id", "gemini-request-custom-client-1")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{
					"parts": []any{map[string]any{
						"inlineData": map[string]any{
							"mimeType": "image/png",
							"data":     base64.StdEncoding.EncodeToString(imageBytes),
						},
					}},
				},
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount":     3,
				"candidatesTokenCount": 7,
			},
		})
	}))
	defer providerServer.Close()

	keyring := seedGeminiCompositionRoute(t, fixture, providerServer.URL)
	template := customCompositionTemplate(t, "custom-gemini-v1")
	run := runCustomClientComposition(t, fixture, keyring, template, "custom-gemini-composition-0001", imageBytes)
	assertCompositionExecution(t, run.Execution, "GEMINI")

	select {
	case captured := <-providerRequest:
		if captured.DecodeErr != nil {
			t.Fatalf("decode Gemini provider request: %v", captured.DecodeErr)
		}
		if captured.Method != http.MethodPost || captured.Path != "/v1beta/models/gemini-image-test:generateContent" ||
			captured.APIKey != compositionGeminiAPIKey || captured.IdempotencyKey == "" {
			t.Fatalf("Gemini provider request metadata = %+v", captured)
		}
		if len(captured.Body.Contents) != 1 || captured.Body.Contents[0].Role != "user" ||
			len(captured.Body.Contents[0].Parts) != 1 ||
			captured.Body.Contents[0].Parts[0].Text != "A custom template paper boat" ||
			captured.Body.GenerationConfig.CandidateCount == nil || *captured.Body.GenerationConfig.CandidateCount != 1 {
			t.Fatalf("Gemini provider request body = %+v", captured.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("wait for Gemini provider request: timed out")
	}

	assertCompositionFacts(t, fixture, run.JobID, "GEMINI")
}

func TestUnifiedAsyncReportsStrictCapabilityRejectionWithoutProviderCall(t *testing.T) {
	fixture := newIntegrationFixture(t)
	var providerCalls atomic.Int32
	providerServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer providerServer.Close()

	keyring := seedGeminiCompositionRoute(t, fixture, providerServer.URL)
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1/jobs",
		strings.NewReader(`{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"A precise square"},"output":{"count":1,"width":1024,"height":1024,"delivery":"base64"}}`),
	)
	if err != nil {
		t.Fatalf("create Unified Async capability request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "unified-gemini-capability-rejection-0001")
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("create Unified Async capability Job: %v", err)
	}
	createdBody, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil {
		t.Fatalf("read Unified Async capability response: %v", readErr)
	}
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("Unified Async create status = %d, body = %s", response.StatusCode, createdBody)
	}
	var created unifiedgenerated.Job
	if err := json.Unmarshal(createdBody, &created); err != nil {
		t.Fatalf("decode Unified Async capability Job: %v", err)
	}
	jobID, err := databaseID(created.Id, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	// Persisted jobs retain their original strict codec rules; only newly
	// admitted jobs may approximate exact pixels for Gemini.
	if _, err := fixture.pool.Exec(ctx, `UPDATE jobs
SET canonical_request = jsonb_set(canonical_request, '{image_codec_revision}', '"image-codecs/0.2.0"'::jsonb)
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, jobID); err != nil {
		t.Fatalf("seed historical image codec: %v", err)
	}
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCapabilityRejectedJob(ctx, fixture, engine, resolver)
	}()

	select {
	case result := <-executionResult:
		if result.Err != nil || result.Protocol != "GEMINI" || result.Final.JobStatus != job.StatusFailed {
			t.Fatalf("capability execution = %+v", result)
		}
	case <-ctx.Done():
		t.Fatalf("wait for capability rejection: %v", ctx.Err())
	}

	query, err := http.NewRequestWithContext(ctx, http.MethodGet, apiServer.URL+"/v1/jobs/"+created.Id, nil)
	if err != nil {
		t.Fatalf("create Unified Async capability query: %v", err)
	}
	query.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	finalResponse, err := apiServer.Client().Do(query)
	if err != nil {
		t.Fatalf("query Unified Async capability Job: %v", err)
	}
	finalBody, readErr := io.ReadAll(finalResponse.Body)
	_ = finalResponse.Body.Close()
	if readErr != nil {
		t.Fatalf("read Unified Async capability Job: %v", readErr)
	}
	var finalJob unifiedgenerated.Job
	if err := json.Unmarshal(finalBody, &finalJob); err != nil {
		t.Fatalf("decode final capability Job: %v", err)
	}
	if finalResponse.StatusCode != http.StatusOK || finalJob.Status != unifiedgenerated.JobStatusFAILED ||
		finalJob.Error == nil || finalJob.Error.Code != provider.UnsupportedProviderCapabilityCode ||
		finalJob.Error.Param == nil || *finalJob.Error.Param != "output.width" || finalJob.Error.Retryable {
		t.Fatalf("final Unified Async capability Job = status:%d body:%s decoded:%+v", finalResponse.StatusCode, finalBody, finalJob)
	}
	if providerCalls.Load() != 0 {
		t.Fatalf("unsupported request reached Gemini %d times", providerCalls.Load())
	}
}

const (
	compositionGeminiAPIKey = "gemini-composition-secret"
	compositionOpenAIAPIKey = "openai-composition-secret"
)

type geminiGenerateRequest struct {
	Contents []struct {
		Role  string `json:"role"`
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"contents"`
	GenerationConfig struct {
		ResponseModalities []string `json:"responseModalities"`
		CandidateCount     *int     `json:"candidateCount"`
		ImageConfig        struct {
			AspectRatio string `json:"aspectRatio"`
			ImageSize   string `json:"imageSize"`
		} `json:"imageConfig"`
	} `json:"generationConfig"`
}

type capturedGeminiRequest struct {
	Method         string
	Path           string
	APIKey         string
	IdempotencyKey string
	Body           geminiGenerateRequest
	DecodeErr      error
}

type openAIImageGenerationRequest struct {
	Model        string `json:"model"`
	Prompt       string `json:"prompt"`
	Count        int    `json:"n"`
	Size         string `json:"size"`
	OutputFormat string `json:"output_format"`
}

type capturedOpenAIRequest struct {
	Method         string
	Path           string
	Authorization  string
	IdempotencyKey string
	Body           openAIImageGenerationRequest
	DecodeErr      error
}

type compositionExecutionResult struct {
	Protocol string
	Final    execution.FinalizeResult
	Err      error
}

type compositionClientRun struct {
	JobID     string
	Execution compositionExecutionResult
}

func runOpenAIClientComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	idempotencyKey string,
	size string,
	expectedImage []byte,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	requestBody := map[string]any{
		"model": "image-pro", "prompt": "A red paper boat on a white table", "n": 1, "response_format": "b64_json",
	}
	if size != "" {
		requestBody["size"] = size
	}
	encodedRequest, err := json.Marshal(requestBody)
	if err != nil {
		t.Fatalf("encode OpenAI Images request: %v", err)
	}
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1/images/generations",
		bytes.NewReader(encodedRequest),
	)
	if err != nil {
		t.Fatalf("create OpenAI Images request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute OpenAI Images request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read OpenAI Images response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		select {
		case result := <-executionResult:
			t.Fatalf("OpenAI Images status = %d, body = %s, execution error = %v", response.StatusCode, responseBody, result.Err)
		default:
			t.Fatalf("OpenAI Images status = %d, body = %s", response.StatusCode, responseBody)
		}
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	if jobID == "" {
		t.Fatal("OpenAI response omitted the durable Job ID")
	}
	var openAIResponse struct {
		Created int64 `json:"created"`
		Data    []struct {
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(responseBody, &openAIResponse); err != nil {
		t.Fatalf("decode OpenAI Images response: %v", err)
	}
	if openAIResponse.Created < 1 || len(openAIResponse.Data) != 1 ||
		openAIResponse.Data[0].Base64 != base64.StdEncoding.EncodeToString(expectedImage) {
		t.Fatalf("OpenAI Images response = %+v", openAIResponse)
	}

	select {
	case result := <-executionResult:
		return compositionClientRun{JobID: jobID, Execution: result}
	case <-ctx.Done():
		t.Fatalf("wait for composition execution: %v", ctx.Err())
		return compositionClientRun{}
	}
}

func runPlatformImageComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	idempotencyKey string,
	expectedImage []byte,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	// Send conflicting geometry controls deliberately. The platform contract
	// promises that explicit pixels win and the provider should receive the
	// derived 3:2 / 1K Gemini controls.
	requestBody := map[string]any{
		"model":           "image-pro",
		"prompt":          "A platform paper boat",
		"n":               1,
		"size":            "1536x1024",
		"aspect_ratio":    "1:1",
		"image_size":      "2K",
		"response_format": "b64_json",
		"output_format":   "png",
	}
	encodedRequest, err := json.Marshal(requestBody)
	if err != nil {
		t.Fatalf("encode platform image request: %v", err)
	}
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1/images/generations",
		bytes.NewReader(encodedRequest),
	)
	if err != nil {
		t.Fatalf("create platform image request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute platform image request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read platform image response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		select {
		case result := <-executionResult:
			t.Fatalf("platform image status = %d, body = %s, execution error = %v", response.StatusCode, responseBody, result.Err)
		default:
			t.Fatalf("platform image status = %d, body = %s", response.StatusCode, responseBody)
		}
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	if jobID == "" {
		t.Fatalf("platform image response headers = %v", response.Header)
	}
	var platformResponse struct {
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Data    []struct {
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(responseBody, &platformResponse); err != nil {
		t.Fatalf("decode platform image response: %v", err)
	}
	if platformResponse.Created < 1 || platformResponse.Model != "image-pro" || len(platformResponse.Data) != 1 ||
		platformResponse.Data[0].Base64 != base64.StdEncoding.EncodeToString(expectedImage) {
		t.Fatalf("platform image response = %+v", platformResponse)
	}

	select {
	case result := <-executionResult:
		return compositionClientRun{JobID: jobID, Execution: result}
	case <-ctx.Done():
		t.Fatalf("wait for platform image composition execution: %v", ctx.Err())
		return compositionClientRun{}
	}
}

func runPlatformImageOpenAIComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	idempotencyKey string,
	expectedImage []byte,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	requestBody, err := json.Marshal(map[string]any{
		"model": "image-pro", "prompt": "A platform paper boat", "n": 1,
		"size": "1536x1024", "response_format": "b64_json", "output_format": "jpeg",
	})
	if err != nil {
		t.Fatalf("encode platform OpenAI image request: %v", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, apiServer.URL+"/v1/images/generations", bytes.NewReader(requestBody))
	if err != nil {
		t.Fatalf("create platform OpenAI image request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute platform OpenAI image request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read platform OpenAI image response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		select {
		case result := <-executionResult:
			t.Fatalf("platform OpenAI image status = %d, body = %s, execution error = %v", response.StatusCode, responseBody, result.Err)
		default:
			t.Fatalf("platform OpenAI image status = %d, body = %s", response.StatusCode, responseBody)
		}
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	if jobID == "" {
		t.Fatalf("platform OpenAI image response headers = %v", response.Header)
	}
	var platformResponse struct {
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Data    []struct {
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(responseBody, &platformResponse); err != nil {
		t.Fatalf("decode platform OpenAI image response: %v", err)
	}
	if platformResponse.Created < 1 || platformResponse.Model != "image-pro" || len(platformResponse.Data) != 1 ||
		platformResponse.Data[0].Base64 != base64.StdEncoding.EncodeToString(expectedImage) {
		t.Fatalf("platform OpenAI image response = %+v", platformResponse)
	}

	select {
	case result := <-executionResult:
		return compositionClientRun{JobID: jobID, Execution: result}
	case <-ctx.Done():
		t.Fatalf("wait for platform OpenAI composition execution: %v", ctx.Err())
		return compositionClientRun{}
	}
}

func runGeminiClientComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	idempotencyKey string,
	aspectRatio string,
	expectedImage []byte,
	expectedNativeResponse map[string]any,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	generationConfig := map[string]any{
		"responseModalities": []string{"TEXT", "IMAGE"},
		"candidateCount":     1,
	}
	if aspectRatio != "" {
		generationConfig["imageConfig"] = map[string]any{"aspectRatio": aspectRatio}
	}
	requestBody, err := json.Marshal(map[string]any{
		"contents": []any{map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": "A red paper boat on a white table"}},
		}},
		"generationConfig": generationConfig,
	})
	if err != nil {
		t.Fatalf("encode Gemini client request: %v", err)
	}
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1beta/models/image-pro:generateContent",
		bytes.NewReader(requestBody),
	)
	if err != nil {
		t.Fatalf("create Gemini generateContent request: %v", err)
	}
	request.Header.Set("x-goog-api-key", fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute Gemini generateContent request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read Gemini generateContent response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Gemini generateContent status = %d, body = %s", response.StatusCode, responseBody)
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	if jobID == "" {
		t.Fatal("Gemini response omitted the durable Job ID")
	}
	if expectedNativeResponse != nil {
		assertGeminiNativeCompositionResponse(t, responseBody, expectedNativeResponse)
	} else {
		assertGeminiProjectedCompositionResponse(t, responseBody, jobID, expectedImage)
	}

	select {
	case result := <-executionResult:
		return compositionClientRun{JobID: jobID, Execution: result}
	case <-ctx.Done():
		t.Fatalf("wait for composition execution: %v", ctx.Err())
		return compositionClientRun{}
	}
}

func assertGeminiNativeCompositionResponse(t *testing.T, body []byte, expected map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	var actualDocument, expectedDocument any
	for _, document := range []struct {
		body  []byte
		value *any
	}{{body, &actualDocument}, {encoded, &expectedDocument}} {
		decoder := json.NewDecoder(bytes.NewReader(document.body))
		decoder.UseNumber()
		if err := decoder.Decode(document.value); err != nil {
			t.Fatalf("decode Gemini native response: %v", err)
		}
	}
	if !reflect.DeepEqual(actualDocument, expectedDocument) {
		t.Fatalf("Gemini native response changed upstream fields or Artifact bytes:\n got %s\nwant %s", body, encoded)
	}
}

func assertGeminiProjectedCompositionResponse(t *testing.T, responseBody []byte, jobID string, expectedImage []byte) {
	t.Helper()
	var geminiResponse struct {
		ResponseID string `json:"responseId"`
		Candidates []struct {
			Content struct {
				Role  string `json:"role"`
				Parts []struct {
					InlineData struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
			Index        int    `json:"index"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
			TotalTokenCount      int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(responseBody, &geminiResponse); err != nil {
		t.Fatalf("decode Gemini generateContent response: %v", err)
	}
	if geminiResponse.ResponseID != jobID || len(geminiResponse.Candidates) != 1 {
		t.Fatalf("Gemini generateContent response = %+v", geminiResponse)
	}
	candidate := geminiResponse.Candidates[0]
	if candidate.Content.Role != "model" || candidate.FinishReason != "STOP" || candidate.Index != 0 ||
		len(candidate.Content.Parts) < 1 || candidate.Content.Parts[0].InlineData.MIMEType != "image/png" ||
		candidate.Content.Parts[0].InlineData.Data != base64.StdEncoding.EncodeToString(expectedImage) ||
		geminiResponse.UsageMetadata.PromptTokenCount != 3 ||
		geminiResponse.UsageMetadata.CandidatesTokenCount != 7 ||
		geminiResponse.UsageMetadata.TotalTokenCount != 10 {
		t.Fatalf("Gemini generateContent response = %+v", geminiResponse)
	}
}

func runUnifiedAsyncClientComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	idempotencyKey string,
	expectedImage []byte,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1/jobs",
		strings.NewReader(`{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"A red paper boat on a white table"},"output":{"count":1,"delivery":"base64"}}`),
	)
	if err != nil {
		t.Fatalf("create Unified Async request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute Unified Async request: %v", err)
	}
	responseBody, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil {
		t.Fatalf("read Unified Async response: %v", readErr)
	}
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("Unified Async status = %d, body = %s", response.StatusCode, responseBody)
	}
	var created unifiedgenerated.Job
	if err := json.Unmarshal(responseBody, &created); err != nil {
		t.Fatalf("decode Unified Async create response: %v", err)
	}
	if created.Id == "" || created.Status != unifiedgenerated.JobStatusQUEUED ||
		response.Header.Get("Location") != "/v1/jobs/"+created.Id {
		t.Fatalf("Unified Async create response = %+v, headers = %v", created, response.Header)
	}

	var executionRun compositionExecutionResult
	select {
	case executionRun = <-executionResult:
	case <-ctx.Done():
		t.Fatalf("wait for composition execution: %v", ctx.Err())
	}
	if executionRun.Err != nil {
		return compositionClientRun{JobID: created.Id, Execution: executionRun}
	}

	finalRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, apiServer.URL+"/v1/jobs/"+created.Id, nil)
	if err != nil {
		t.Fatalf("create Unified Async Job query: %v", err)
	}
	finalRequest.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	finalResponse, err := apiServer.Client().Do(finalRequest)
	if err != nil {
		t.Fatalf("execute Unified Async Job query: %v", err)
	}
	finalBody, readErr := io.ReadAll(finalResponse.Body)
	_ = finalResponse.Body.Close()
	if readErr != nil {
		t.Fatalf("read Unified Async Job response: %v", readErr)
	}
	if finalResponse.StatusCode != http.StatusOK {
		t.Fatalf("Unified Async Job status = %d, body = %s", finalResponse.StatusCode, finalBody)
	}
	var finalJob unifiedgenerated.Job
	if err := json.Unmarshal(finalBody, &finalJob); err != nil {
		t.Fatalf("decode Unified Async Job response: %v", err)
	}
	if finalJob.Id != created.Id || finalJob.Status != unifiedgenerated.JobStatusSUCCEEDED ||
		finalJob.Result == nil || finalJob.Result.ArtifactCount != 1 || len(finalJob.Result.Artifacts) != 1 {
		t.Fatalf("Unified Async final Job = %+v", finalJob)
	}

	artifactRequest, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		apiServer.URL+"/v1/jobs/"+created.Id+"/artifacts",
		nil,
	)
	if err != nil {
		t.Fatalf("create Unified Async Artifact query: %v", err)
	}
	artifactRequest.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	artifactResponse, err := apiServer.Client().Do(artifactRequest)
	if err != nil {
		t.Fatalf("execute Unified Async Artifact query: %v", err)
	}
	artifactBody, readErr := io.ReadAll(artifactResponse.Body)
	_ = artifactResponse.Body.Close()
	if readErr != nil {
		t.Fatalf("read Unified Async Artifact response: %v", readErr)
	}
	if artifactResponse.StatusCode != http.StatusOK {
		t.Fatalf("Unified Async Artifact status = %d, body = %s", artifactResponse.StatusCode, artifactBody)
	}
	var artifacts unifiedgenerated.ListJobArtifacts200JSONResponse
	if err := json.Unmarshal(artifactBody, &artifacts); err != nil {
		t.Fatalf("decode Unified Async Artifact response: %v", err)
	}
	if artifacts.Object != "list" || len(artifacts.Data) != 1 || artifacts.Data[0].B64Json == nil ||
		!bytes.Equal(*artifacts.Data[0].B64Json, expectedImage) {
		t.Fatalf("Unified Async Artifact response = %+v", artifacts)
	}

	return compositionClientRun{JobID: created.Id, Execution: executionRun}
}

func assertCompositionExecution(t *testing.T, result compositionExecutionResult, expectedProtocol string) {
	t.Helper()
	if result.Err != nil {
		t.Fatalf("execute composition Job: %v", result.Err)
	}
	if result.Protocol != expectedProtocol || result.Final.JobStatus != job.StatusSucceeded {
		t.Fatalf("composition execution result = %+v", result)
	}
}

func seedGeminiCompositionRoute(t *testing.T, fixture integrationFixture, baseURL string) *secrets.Keyring {
	t.Helper()
	return seedCompositionRoute(t, fixture, compositionRouteSeed{
		ChannelName:     "Gemini Composition Channel",
		CredentialName:  "Gemini Composition Credential",
		Protocol:        "GEMINI",
		BaseURL:         baseURL,
		Secret:          compositionGeminiAPIKey,
		UpstreamModel:   "gemini-image-test",
		AdapterRevision: "gemini-native/v1",
	})
}

func seedOpenAICompositionRoute(t *testing.T, fixture integrationFixture, baseURL string) *secrets.Keyring {
	t.Helper()
	return seedCompositionRoute(t, fixture, compositionRouteSeed{
		ChannelName:     "OpenAI Composition Channel",
		CredentialName:  "OpenAI Composition Credential",
		Protocol:        "OPENAI",
		BaseURL:         baseURL,
		Secret:          compositionOpenAIAPIKey,
		UpstreamModel:   "openai-image-test",
		AdapterRevision: "openai-images-v1",
	})
}

func selectPlatformImageCompositionKey(t *testing.T, fixture integrationFixture) {
	t.Helper()
	clientKeyID, err := databaseID(fixture.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `
UPDATE client_keys
SET protocol_mode = 'SELECTED', allowed_protocols = ARRAY['MEDIA2API']
WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, clientKeyID); err != nil {
		t.Fatalf("select platform image protocol for composition key: %v", err)
	}
}

type compositionRouteSeed struct {
	ChannelName      string
	CredentialName   string
	Protocol         string
	BaseURL          string
	Secret           string
	UpstreamModel    string
	AdapterRevision  string
	TemplateRevision string
	ProcessingPolicy channelpolicy.Policy
}

func seedCompositionRoute(t *testing.T, fixture integrationFixture, seed compositionRouteSeed) *secrets.Keyring {
	t.Helper()
	ctx := context.Background()
	channelID := newRawULID()
	credentialID := newRawULID()
	var modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
SELECT active_revision_id
FROM public_models
WHERE tenant_id = $1 AND public_id = 'image-pro'`, fixture.tenantID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load composition Model Revision: %v", err)
	}
	masterKey := bytes.Repeat([]byte{0x42}, secrets.AES256KeySize)
	keyring, err := secrets.NewSingleKeyring("v1", masterKey)
	if err != nil {
		t.Fatalf("build composition provider keyring: %v", err)
	}
	envelope, err := keyring.Seal(
		"v1",
		[]byte(seed.Secret),
		credentialAssociatedData(fixture.tenantID, channelID, credentialID),
	)
	if err != nil {
		t.Fatalf("seal composition Provider Credential: %v", err)
	}
	processingPolicy, err := json.Marshal(seed.ProcessingPolicy)
	if err != nil {
		t.Fatalf("encode composition processing policy: %v", err)
	}
	statements := []struct {
		SQL  string
		Args []any
	}{
		{
			SQL: `INSERT INTO channels (
    id, tenant_id, name, protocol, base_url, max_remote_operations, processing_policy
) VALUES ($1, $2, $3, $4, $5, 16, $6)`,
			Args: []any{channelID, fixture.tenantID, seed.ChannelName, seed.Protocol, seed.BaseURL, processingPolicy},
		},
		{
			SQL:  `INSERT INTO provider_credentials (id, tenant_id, channel_id, name, secret_envelope, key_version) VALUES ($1, $2, $3, $4, $5, 'v1')`,
			Args: []any{credentialID, fixture.tenantID, channelID, seed.CredentialName, envelope},
		},
		{
			SQL: `INSERT INTO model_revision_routes (tenant_id, model_revision_id, route_priority, channel_id, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, 0, $3, $4, $5, $6)`,
			Args: []any{
				fixture.tenantID,
				modelRevisionID,
				channelID,
				seed.UpstreamModel,
				seed.AdapterRevision,
				seed.TemplateRevision,
			},
		},
	}
	for _, statement := range statements {
		if _, err := fixture.pool.Exec(ctx, statement.SQL, statement.Args...); err != nil {
			t.Fatalf("seed %s composition route: %v", seed.Protocol, err)
		}
	}
	return keyring
}

func newCompositionRuntime(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	customTemplates ...*customin.Template,
) (http.Handler, *execution.Module, *ProviderResolver) {
	return newCompositionRuntimeWithAdmission(t, fixture, keyring, 16, customTemplates...)
}

// newCompositionRuntimeWithAdmission keeps the normal composition fixtures'
// deliberately small non-queueing HTTP bound while allowing a test that is
// specifically measuring concurrent idempotency convergence to admit its
// entire coordinated request wave. The caller still owns the test's request
// count and must not use this helper as a production capacity recommendation.
func newCompositionRuntimeWithAdmission(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	admissionLimit int,
	customTemplates ...*customin.Template,
) (http.Handler, *execution.Module, *ProviderResolver) {
	handler, engine, resolver, _ := newCompositionRuntimeWithInputs(t, fixture, keyring, admissionLimit, customTemplates...)
	return handler, engine, resolver
}

func newCompositionRuntimeWithInputs(t *testing.T, fixture integrationFixture, keyring *secrets.Keyring, admissionLimit int, customTemplates ...*customin.Template) (http.Handler, *execution.Module, *ProviderResolver, *artifactingress.Module) {
	return newCompositionRuntimeWithRemote(t, fixture, keyring, admissionLimit, nil, nil, customTemplates...)
}

func newCompositionRuntimeWithRemote(t *testing.T, fixture integrationFixture, keyring *secrets.Keyring, admissionLimit int, remote artifactapp.RemoteFetcher, signer artifactapp.URLSigner, customTemplates ...*customin.Template) (http.Handler, *execution.Module, *ProviderResolver, *artifactingress.Module) {
	return newCompositionRuntimeWithRemoteAndTransient(t, fixture, keyring, admissionLimit, remote, signer, nil, customTemplates...)
}

type compositionTransientOutputs interface {
	provider.TransientOutputPublisher
	provider.TransientOutputSubscriber
}

func newCompositionRuntimeWithRemoteAndTransient(t *testing.T, fixture integrationFixture, keyring *secrets.Keyring, admissionLimit int, remote artifactapp.RemoteFetcher, signer artifactapp.URLSigner, transient compositionTransientOutputs, customTemplates ...*customin.Template) (http.Handler, *execution.Module, *ProviderResolver, *artifactingress.Module) {
	t.Helper()
	if len(customTemplates) > 1 {
		t.Fatalf("newCompositionRuntime accepts at most one custom Client Template")
	}
	// Windows and WSL/PostgreSQL may have slightly different wall clocks.
	// Anchor the runtime to the same clock that seeded fixture.module, then
	// advance monotonically instead of allowing updated_at < created_at.
	localStart := time.Now()
	var databaseNow time.Time
	if err := fixture.pool.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&databaseNow); err != nil {
		t.Fatal(err)
	}
	source := compositionClock{databaseNow: databaseNow, localStart: localStart}
	objects, err := objectstorelocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("build composition Object Store: %v", err)
	}
	inputValidator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{MaxPixels: 2_000_000, MaxDimension: 4096})
	if err != nil {
		t.Fatal(err)
	}
	ingressRepository, err := NewArtifactIngressRepository(fixture.pool, ArtifactIngressRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ingress, err := artifactingress.NewModule(ingressRepository, objects, inputValidator, idgen.NewULIDGenerator(source), source, artifactingress.Config{StoreName: "local", RawMaxBytes: 1 << 20, Base64MaxBytes: 1 << 20, SessionTTL: time.Hour, ArtifactRetention: 24 * time.Hour, PersistenceTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	inputResolver, err := NewInputArtifactResolver(fixture.pool, InputArtifactResolverConfig{URLSigner: signer, StoreName: "local", Store: objects, MaxBytes: 1 << 20, Clock: source})
	if err != nil {
		t.Fatal(err)
	}
	jobRepository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
	if err != nil {
		t.Fatalf("build composition Job Control Repository: %v", err)
	}
	jobModule, err := jobcontrol.NewModule(
		jobRepository,
		objects,
		idgen.NewULIDGenerator(source),
		source,
		jobcontrol.Config{ObjectStoreName: "local", URLSigner: signer},
	)
	if err != nil {
		t.Fatalf("build composition Job Control Module: %v", err)
	}
	waiter, err := nativebridge.New(jobModule, nativebridge.Config{
		MaxConcurrentWaiters: 2,
		Timeout:              10 * time.Second,
		MinimumPollInterval:  5 * time.Millisecond,
		MaximumPollInterval:  50 * time.Millisecond,
		TransientOutputs:     transient,
	})
	if err != nil {
		t.Fatalf("build composition Native Bridge: %v", err)
	}
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatalf("build composition Client Key Authenticator: %v", err)
	}
	admission, err := clienthttp.NewAdmission(admissionLimit)
	if err != nil {
		t.Fatalf("build composition Client Protocol admission: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	openAIHandler, err := openaiin.NewHandler(
		fixture.module,
		jobModule,
		waiter,
		authenticator,
		logger,
		openaiin.HandlerOptions{InputIngress: ingress, MaxConcurrentRequests: admissionLimit, MaxRequestBodyBytes: 1 << 20, Admission: admission},
	)
	if err != nil {
		t.Fatalf("build composition OpenAI Client Adapter: %v", err)
	}
	geminiHandler, err := geminiin.NewHandler(
		fixture.module,
		jobModule,
		waiter,
		authenticator,
		logger,
		geminiin.HandlerOptions{InputIngress: ingress, MaxConcurrentRequests: admissionLimit, MaxRequestBodyBytes: 1 << 20, Admission: admission},
	)
	if err != nil {
		t.Fatalf("build composition Gemini Client Adapter: %v", err)
	}
	platformImageHandler, err := platformimagein.NewHandler(
		fixture.module,
		jobModule,
		waiter,
		authenticator,
		logger,
		platformimagein.Options{InputIngress: ingress, MaxBodyBytes: 1 << 20, Admission: admission},
	)
	if err != nil {
		t.Fatalf("build composition Platform Image Client Adapter: %v", err)
	}
	unifiedAsyncHandler, err := unifiedasyncin.NewHandler(
		fixture.module,
		jobModule,
		authenticator,
		logger,
		unifiedasyncin.HandlerOptions{MaxConcurrentRequests: admissionLimit, Admission: admission},
	)
	if err != nil {
		t.Fatalf("build composition Unified Async Client Adapter: %v", err)
	}
	clientProtocols := http.NewServeMux()
	clientProtocols.Handle("/v1/images/", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// Match production dispatch: only a key explicitly restricted to the
		// platform image protocol selects it on the shared OpenAI image paths.
		// The chosen adapter performs its own authentication and authorization.
		values := request.Header.Values("Authorization")
		if len(values) == 1 {
			parts := strings.Fields(values[0])
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && parts[1] != "" {
				principal, authErr := authenticator.Authenticate(request.Context(), parts[1])
				if authErr == nil && principal.Validate() == nil && principal.ProtocolMode == "SELECTED" &&
					principal.ProtocolAllowed("MEDIA2API") && !principal.ProtocolAllowed("OPENAI") {
					platformImageHandler.ServeHTTP(writer, request)
					return
				}
			}
		}
		openAIHandler.ServeHTTP(writer, request)
	}))
	clientProtocols.Handle("/v1beta/models/", geminiHandler)
	for _, vendor := range jsonimage.Vendors() {
		handler, err := jsonimagein.NewHandler(vendor, fixture.module, jobModule, waiter, authenticator, logger, jsonimagein.Options{Admission: admission, InputIngress: ingress, MaxBodyBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		clientProtocols.Handle(vendor.ClientPrefix()+"/", handler)
	}
	if len(customTemplates) == 1 {
		definition, definitionErr := customTemplates[0].DefinitionJSON()
		if definitionErr != nil {
			t.Fatal(definitionErr)
		}
		checksum, checksumErr := customTemplates[0].Checksum()
		if checksumErr != nil {
			t.Fatal(checksumErr)
		}
		if _, err := fixture.pool.Exec(context.Background(), `
			INSERT INTO client_protocol_templates (revision, definition, checksum_sha256)
			VALUES ($1, $2, $3)`, customTemplates[0].Revision(), definition, checksum[:]); err != nil {
			t.Fatalf("publish composition Client Template: %v", err)
		}
	}
	{
		loader, catalogErr := NewClientProtocolTemplateRepository(fixture.pool)
		if catalogErr != nil {
			t.Fatal(catalogErr)
		}
		var catalog *customin.MemoryCatalog
		if len(customTemplates) == 1 {
			catalog, catalogErr = customin.NewMemoryCatalog(customTemplates[0])
		} else {
			catalog, catalogErr = loader.LoadCatalog(t.Context())
		}
		if catalogErr != nil {
			t.Fatalf("build composition Client Template catalog: %v", catalogErr)
		}
		customHandler, customErr := customin.NewHandler(
			fixture.module,
			jobModule,
			waiter,
			catalog,
			authenticator,
			logger,
			customin.HandlerOptions{MaxConcurrentRequests: admissionLimit, MaxRequestBodyBytes: 1 << 20, Admission: admission},
		)
		if customErr != nil {
			t.Fatalf("build composition Custom Client Adapter: %v", customErr)
		}
		clientProtocols.Handle("/v1/custom/", customHandler)
	}
	clientProtocols.Handle("/", unifiedAsyncHandler)

	providerLoader, err := NewProtocolTemplateRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	providerCatalog, err := providerLoader.LoadCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	executionRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{Catalog: providerCatalog})
	if err != nil {
		t.Fatalf("build composition Execution Repository: %v", err)
	}
	artifactRepository, err := NewArtifactRepository(fixture.pool, ArtifactRepositoryConfig{})
	if err != nil {
		t.Fatalf("build composition Artifact Repository: %v", err)
	}
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{
		MaxPixels:    8_000_000, // Include the 2K geometry lifecycle cases.
		MaxDimension: 4096,
	})
	if err != nil {
		t.Fatalf("build composition Artifact validator: %v", err)
	}
	processor, err := artifactapp.NewProcessor(
		artifactRepository,
		objects,
		remote,
		validator,
		idgen.NewULIDGenerator(source),
		source,
		artifactapp.ProcessorConfig{
			StoreName:          "local",
			MaxObjectBytes:     1 << 20,
			PersistenceTimeout: 2 * time.Second,
			TransientOutputs:   transient,
		},
	)
	if err != nil {
		t.Fatalf("build composition Artifact Processor: %v", err)
	}
	engine, err := execution.NewModule(
		executionRepository,
		idgen.NewULIDGenerator(source),
		source,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(processor),
	)
	if err != nil {
		t.Fatalf("build composition Execution Module: %v", err)
	}
	providerClient, err := providerhttp.New(providerhttp.Config{
		Timeout:          5 * time.Second,
		MaxRequestBytes:  1 << 20,
		MaxResponseBytes: 1 << 20,
		UserAgent:        "media2api/composition-test",
	})
	if err != nil {
		t.Fatalf("build composition Provider HTTP client: %v", err)
	}
	resolver, err := NewProviderResolver(fixture.pool, ProviderResolverConfig{
		InputResolver:  inputResolver,
		Catalog:        providerCatalog,
		Keyring:        keyring,
		HTTP:           providerClient,
		MaxInputBytes:  1 << 20,
		MaxOutputBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("build composition Provider Resolver: %v", err)
	}
	return clientProtocols, engine, resolver, ingress
}

func customCompositionTemplate(t *testing.T, revision string) *customin.Template {
	t.Helper()
	template, err := customin.Compile(customin.Definition{
		Revision: revision,
		Mode:     customin.ModeSync,
		Request: customin.RequestMapping{
			Kind: media.KindImage, Operation: media.OperationGenerate,
			ModelPath: "model", PromptPath: "prompt_text", CountPath: "count", DeliveryPath: "delivery",
		},
		Response: customin.ResponseMapping{
			Projection: customin.ProjectionBase64,
			Accepted:   json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}}`),
			Pending:    json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}}`),
			Succeeded: json.RawMessage(`{
                "id":{"$ref":"job.id"},
                "status":{"$ref":"job.status"},
                "images":{"$for_each":{"path":"job.result.artifacts","item":{"base64":{"$ref":"artifact.base64"},"media_type":{"$ref":"artifact.media_type"}}}}
            }`),
			Failed:   json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"},"error":{"$ref":"error.message"}}`),
			Canceled: json.RawMessage(`{"id":{"$ref":"job.id"},"status":{"$ref":"job.status"}}`),
		},
	})
	if err != nil {
		t.Fatalf("compile composition Client Template: %v", err)
	}
	return template
}

func runCustomClientComposition(
	t *testing.T,
	fixture integrationFixture,
	keyring *secrets.Keyring,
	template *customin.Template,
	idempotencyKey string,
	expectedImage []byte,
) compositionClientRun {
	t.Helper()
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring, template)
	apiServer := httptest.NewServer(handler)
	defer apiServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executionResult := make(chan compositionExecutionResult, 1)
	go func() {
		executionResult <- executeCompositionJob(ctx, fixture, engine, resolver)
	}()

	requestBody := map[string]any{
		"model": "image-pro", "prompt_text": "A custom template paper boat", "count": 1, "delivery": "base64",
	}
	encodedRequest, err := json.Marshal(requestBody)
	if err != nil {
		t.Fatalf("encode custom Client Template request: %v", err)
	}
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		apiServer.URL+"/v1/custom/"+template.Revision()+"/jobs",
		bytes.NewReader(encodedRequest),
	)
	if err != nil {
		t.Fatalf("create custom Client Template request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := apiServer.Client().Do(request)
	if err != nil {
		t.Fatalf("execute custom Client Template request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read custom Client Template response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("custom Client Template status = %d, body = %s", response.StatusCode, responseBody)
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	if jobID == "" || response.Header.Get("Location") != "/v1/custom/"+template.Revision()+"/jobs/"+jobID {
		t.Fatalf("custom Client Template response headers = %v", response.Header)
	}
	var rendered struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Images []struct {
			Base64    string `json:"base64"`
			MediaType string `json:"media_type"`
		} `json:"images"`
	}
	if err := json.Unmarshal(responseBody, &rendered); err != nil {
		t.Fatalf("decode custom Client Template response: %v", err)
	}
	if rendered.ID != jobID || rendered.Status != string(job.StatusSucceeded) || len(rendered.Images) != 1 ||
		rendered.Images[0].Base64 != base64.StdEncoding.EncodeToString(expectedImage) || rendered.Images[0].MediaType != "image/png" {
		t.Fatalf("custom Client Template response = %+v", rendered)
	}

	select {
	case result := <-executionResult:
		return compositionClientRun{JobID: jobID, Execution: result}
	case <-ctx.Done():
		t.Fatalf("wait for custom composition execution: %v", ctx.Err())
		return compositionClientRun{}
	}
}

func executeCompositionJob(
	ctx context.Context,
	fixture integrationFixture,
	engine *execution.Module,
	resolver provider.ExecutorResolver,
) compositionExecutionResult {
	work, err := waitForCompositionWork(ctx, fixture)
	if err != nil {
		return compositionExecutionResult{Err: err}
	}
	plan, err := engine.Prepare(ctx, work)
	if err != nil {
		return compositionExecutionResult{Err: err}
	}
	executionSnapshot, err := plan.ProviderExecution()
	if err != nil {
		return compositionExecutionResult{Err: err}
	}
	executor, err := provider.ResolveExecutor(ctx, resolver, provider.ResolutionRequest{
		Purpose:   provider.ResolutionSubmit,
		Execution: executionSnapshot,
	})
	if err != nil {
		return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Err: err}
	}
	permits := newIntegrationPermitStore()
	submitted, err := engine.Submit(ctx, plan, executor, permits)
	if err != nil {
		return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Err: err}
	}
	// Exercise the production async lifecycle for task-based suppliers. Resolve
	// from the persisted plan on every action, as a later worker would. In
	// particular, honor the durable NextActionAt instead of issuing a tight
	// polling loop that a real worker would never run.
	pollPlan := submitted.Persistent.Plan
	polls := 0
	for submitted.Completion == nil && polls < 12 {
		if pollPlan.Action == execution.PlanTransfer {
			transferred, transferErr := engine.Transfer(ctx, pollPlan, permits)
			if transferErr != nil {
				return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Err: transferErr}
			}
			submitted.Completion = &transferred
			pollPlan = transferred.Plan
			continue
		}
		if pollPlan.Action != execution.PlanPoll {
			break
		}
		if pollPlan.Attempt != nil && !pollPlan.Attempt.NextActionAt.IsZero() {
			wait := time.Until(pollPlan.Attempt.NextActionAt)
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Err: ctx.Err()}
				case <-timer.C:
				}
			}
		}
		operation, snapshotErr := pollPlan.ProviderOperation()
		if snapshotErr != nil {
			return compositionExecutionResult{Err: snapshotErr}
		}
		pollExecutor, resolveErr := provider.ResolveExecutor(ctx, resolver, provider.ResolutionRequest{Purpose: provider.ResolutionPoll, Execution: operation.Execution})
		if resolveErr != nil {
			return compositionExecutionResult{Err: resolveErr}
		}
		polled, pollErr := engine.Poll(ctx, pollPlan, pollExecutor, permits)
		if pollErr != nil {
			return compositionExecutionResult{Err: pollErr}
		}
		submitted.Completion, pollPlan = polled.Completion, polled.Persistent.Plan
		polls++
	}
	if submitted.Completion == nil {
		jobID, attemptID, jobStatus, attemptStatus, nextAction, remote, failure := "", "", "", "", "", "", ""
		if pollPlan.Attempt != nil {
			attemptID, attemptStatus = pollPlan.Attempt.ID, string(pollPlan.Attempt.Status)
			nextAction = pollPlan.Attempt.NextActionAt.UTC().Format(time.RFC3339Nano)
			remote = pollPlan.Attempt.RemoteOperationID
			if f := pollPlan.Attempt.Failure; f != nil {
				failure = f.Code + ": " + f.Message
			}
		}
		jobID, jobStatus = pollPlan.Job.ID, string(pollPlan.Job.Status)
		return compositionExecutionResult{
			Protocol: plan.Attempt.Route.Protocol,
			Err:      fmt.Errorf("provider composition did not reach durable Artifact completion: action=%s polls=%d job=%s/%s attempt=%s/%s remote=%s next_action_at=%s failure=%s", pollPlan.Action, polls, jobID, jobStatus, attemptID, attemptStatus, remote, nextAction, failure),
		}
	}
	finalized, err := engine.Finalize(ctx, submitted.Completion.Plan)
	return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Final: finalized, Err: err}
}

func executeCapabilityRejectedJob(
	ctx context.Context,
	fixture integrationFixture,
	engine *execution.Module,
	_ provider.ExecutorResolver,
) compositionExecutionResult {
	work, err := waitForCompositionWork(ctx, fixture)
	if err != nil {
		return compositionExecutionResult{Err: err}
	}
	plan, err := engine.Prepare(ctx, work)
	if err != nil {
		return compositionExecutionResult{Err: err}
	}
	if plan.Action != execution.PlanFinalize || plan.Attempt == nil || plan.Attempt.Status != attempt.StatusRejected {
		return compositionExecutionResult{
			Err: errors.New("Prepare did not persist a local capability rejection"),
		}
	}
	finalized, err := engine.Finalize(ctx, plan)
	return compositionExecutionResult{Protocol: plan.Attempt.Route.Protocol, Final: finalized, Err: err}
}

func waitForCompositionWork(ctx context.Context, fixture integrationFixture) (scheduling.WorkItem, error) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var payload []byte
		err := fixture.pool.QueryRow(ctx, `
SELECT payload
FROM outbox_events
WHERE tenant_id = $1 AND action = 'EXECUTE'
ORDER BY created_at, id
LIMIT 1`, fixture.tenantID).Scan(&payload)
		if err == nil {
			return scheduling.DecodeWorkItem(payload)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return scheduling.WorkItem{}, err
		}
		select {
		case <-ctx.Done():
			return scheduling.WorkItem{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func assertCompositionFacts(
	t *testing.T,
	fixture integrationFixture,
	publicJobID string,
	expectedProtocol string,
) {
	t.Helper()
	jobID, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		t.Fatalf("decode composition Job ID: %v", err)
	}
	var (
		jobStatus       string
		attemptProtocol string
		attemptStatus   string
		artifactStatus  string
		artifactCount   int
	)
	err = fixture.pool.QueryRow(context.Background(), `SELECT j.status,
    a.protocol,
    a.status,
    ar.content_status,
    (SELECT count(*) FROM attempt_output_artifacts aoa
     WHERE aoa.tenant_id = j.tenant_id AND aoa.job_id = j.id)
FROM jobs j
JOIN attempts a ON a.tenant_id = j.tenant_id AND a.job_id = j.id
JOIN attempt_output_artifacts aoa
  ON aoa.tenant_id = a.tenant_id AND aoa.job_id = a.job_id AND aoa.attempt_id = a.id
JOIN artifacts ar ON ar.tenant_id = aoa.tenant_id AND ar.id = aoa.artifact_id
WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus, &attemptProtocol, &attemptStatus, &artifactStatus, &artifactCount)
	if err != nil {
		t.Fatalf("load composition durable facts: %v", err)
	}
	if jobStatus != "SUCCEEDED" || attemptProtocol != expectedProtocol || attemptStatus != "SUCCEEDED" ||
		artifactStatus != "AVAILABLE" || artifactCount != 1 {
		t.Fatalf(
			"composition facts = job:%s attempt:%s/%s artifact:%s count:%d",
			jobStatus,
			attemptProtocol,
			attemptStatus,
			artifactStatus,
			artifactCount,
		)
	}

}

func compositionPNG(t *testing.T) []byte {
	t.Helper()
	return compositionSizedPNG(t, 2, 2)
}

func compositionSizedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewNRGBA(image.Rect(0, 0, width, height))
	canvas.Set(0, 0, color.NRGBA{R: 0xe6, G: 0x39, B: 0x46, A: 0xff})
	canvas.Set(1, 0, color.NRGBA{R: 0xf1, G: 0xfa, B: 0xee, A: 0xff})
	canvas.Set(0, 1, color.NRGBA{R: 0xa8, G: 0xda, B: 0xdc, A: 0xff})
	canvas.Set(1, 1, color.NRGBA{R: 0x45, G: 0x7b, B: 0x9d, A: 0xff})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, canvas); err != nil {
		t.Fatalf("encode composition PNG: %v", err)
	}
	return encoded.Bytes()
}

func newRawULID() string {
	return ulid.Make().String()
}

func assertIntermediateStored(t *testing.T, fixture integrationFixture, publicJobID string) {
	t.Helper()
	id, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	var request, completion []byte
	if err = fixture.pool.QueryRow(context.Background(), `SELECT j.canonical_request,a.completion FROM jobs j JOIN attempts a ON a.tenant_id=j.tenant_id AND a.job_id=j.id WHERE j.tenant_id=$1 AND j.id=$2`, fixture.tenantID, id).Scan(&request, &completion); err != nil {
		t.Fatal(err)
	}
	var doc canonicalRequestDocument
	var result durableCompletionDocument
	if err = json.Unmarshal(request, &doc); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(completion, &result); err != nil {
		t.Fatal(err)
	}
	if doc.ImageContract == nil || doc.ImageCodecRevision != media.ImageCodecRevision || result.Result == nil || result.Result.ImageContract == nil {
		t.Fatalf("real execution bypassed intermediate contract: request=%s completion=%s", request, completion)
	}
	if err = media.ValidateImageRequest(*doc.ImageContract); err != nil {
		t.Fatal(err)
	}
	if err = media.ValidateImageResult(*result.Result.ImageContract); err != nil {
		t.Fatal(err)
	}
}

type compositionClock struct{ databaseNow, localStart time.Time }

func (c compositionClock) Now() time.Time { return c.databaseNow.Add(time.Since(c.localStart)).UTC() }

// Change only this test's isolated model policy, leaving production admission
// restrictions and other fixtures intact.
func allowApproximateGeometryFixture(t *testing.T, fixture integrationFixture) {
	t.Helper()
	_, err := fixture.pool.Exec(t.Context(), `UPDATE model_revisions SET capabilities = capabilities || '{"max_width":4096,"max_height":4096,"allowed_aspect_ratios":["1:1","3:2","16:9"]}'::jsonb WHERE tenant_id = $1`, fixture.tenantID)
	if err != nil {
		t.Fatal(err)
	}
}
