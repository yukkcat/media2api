package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	providerhttp "github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

// This exercises the durable boundary, not just a decoder: inline bytes enter
// through the native Client protocol, become Job-bound Input Artifacts, and
// are reopened by the selected Provider through the real Input resolver.
func TestGeminiInlineEditComposesWithProvidersAndReplays(t *testing.T) {
	for _, protocol := range []string{"GEMINI", "OPENAI"} {
		t.Run(protocol, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			inputs := [][]byte{ingressPNG(t, 3, 2), ingressPNG(t, 4, 3)}
			output := compositionPNG(t)
			var nativeResponse map[string]any
			if protocol == "GEMINI" {
				// Keep this response sparse to verify that native replay does not
				// fabricate responseId, role, finishReason, index or totalTokenCount.
				nativeResponse = map[string]any{
					"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{
						"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(output)},
					}}}}},
					"usageMetadata": map[string]any{"promptTokenCount": 3, "candidatesTokenCount": 7},
				}
			}
			var submits atomic.Int32
			captured := make(chan error, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				submits.Add(1)
				err := checkGeminiInlineEditUpstream(r, protocol, inputs, "")
				select {
				case captured <- err:
				default:
				}
				w.Header().Set("Content-Type", "application/json")
				if protocol == "OPENAI" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data":  []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(output), "mime_type": "image/png"}},
						"usage": map[string]any{"input_units": 3, "output_units": 7},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(nativeResponse)
			}))
			defer upstream.Close()

			var keyring *secrets.Keyring
			if protocol == "OPENAI" {
				keyring = seedOpenAICompositionRoute(t, fixture, upstream.URL+"/v1")
			} else {
				keyring = seedGeminiCompositionRoute(t, fixture, upstream.URL)
			}
			handler, engine, resolver := newGeminiInlineEditRuntime(t, fixture, keyring)
			api := httptest.NewServer(handler)
			defer api.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			executed := make(chan compositionExecutionResult, 1)
			go func() { executed <- executeCompositionJob(ctx, fixture, engine, resolver) }()

			parts := []any{map[string]any{"text": "Combine these reference images"}}
			for _, input := range inputs {
				parts = append(parts, map[string]any{"inlineData": map[string]any{
					"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(input),
				}})
			}
			body, err := json.Marshal(map[string]any{
				"contents":         []any{map[string]any{"role": "user", "parts": parts}},
				"generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}, "candidateCount": 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			doRequest := func() string {
				t.Helper()
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1beta/models/image-pro:generateContent", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("x-goog-api-key", fixture.clientToken)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Idempotency-Key", "gemini-inline-edit-"+protocol+"-0001")
				response, err := api.Client().Do(request)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = response.Body.Close() }()
				responseBody, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != http.StatusOK {
					t.Fatalf("Gemini inline edit status = %d, body = %s", response.StatusCode, responseBody)
				}
				jobID := response.Header.Get("X-Media2API-Job-ID")
				if jobID == "" || response.Header.Get("Idempotency-Replayed") != "" {
					t.Fatalf("Gemini inline edit response headers = %v", response.Header)
				}
				assertGeminiInlineEditResult(t, responseBody, jobID, output, nativeResponse)
				return jobID
			}
			jobID := doRequest()
			select {
			case result := <-executed:
				assertCompositionExecution(t, result, protocol)
			case <-ctx.Done():
				t.Fatalf("wait for Gemini inline edit execution: %v", ctx.Err())
			}
			select {
			case err := <-captured:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatalf("no %s Provider request observed", protocol)
			}
			before := geminiInlineEditInputIDs(t, fixture, jobID)
			if submits.Load() != 1 {
				t.Fatalf("upstream submits = %d, want 1", submits.Load())
			}
			var jobs, attempts, sessions, inputArtifacts int
			if err := fixture.pool.QueryRow(ctx, `SELECT
                (SELECT count(*) FROM jobs WHERE tenant_id = $1),
                (SELECT count(*) FROM attempts WHERE tenant_id = $1),
                (SELECT count(*) FROM artifact_ingress_sessions WHERE tenant_id = $1),
                (SELECT count(*) FROM artifacts WHERE tenant_id = $1 AND kind = 'INPUT')`,
				fixture.tenantID).Scan(&jobs, &attempts, &sessions, &inputArtifacts); err != nil {
				t.Fatal(err)
			}
			if jobs != 1 || attempts != 1 || sessions != len(before) || inputArtifacts != len(before) {
				t.Fatalf("edit facts = jobs:%d attempts:%d sessions:%d inputs:%d", jobs, attempts, sessions, inputArtifacts)
			}
			assertCompositionFacts(t, fixture, jobID, protocol)
			assertIntermediateStored(t, fixture, jobID)
		})
	}
}

func checkGeminiInlineEditUpstream(r *http.Request, protocol string, inputs [][]byte, expectedCount string) error {
	if r.Method != http.MethodPost || r.Header.Get("Idempotency-Key") == "" {
		return fmt.Errorf("%s edit Provider request lacks POST/idempotency key", protocol)
	}
	if protocol == "OPENAI" {
		if r.URL.Path != "/v1/images/edits" || r.Header.Get("Authorization") != "Bearer "+compositionOpenAIAPIKey {
			return fmt.Errorf("OpenAI edit Provider path or credential mismatch")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			return fmt.Errorf("parse OpenAI edit multipart: %w", err)
		}
		defer func() { _ = r.MultipartForm.RemoveAll() }()
		if r.FormValue("model") != "openai-image-test" || r.FormValue("prompt") != "Combine these reference images" || r.FormValue("n") != expectedCount {
			return fmt.Errorf("OpenAI edit Provider fields = %v", r.MultipartForm.Value)
		}
		files := r.MultipartForm.File["image"]
		if len(files) != len(inputs) {
			return fmt.Errorf("OpenAI edit received %d inputs, want %d", len(files), len(inputs))
		}
		for index, file := range files {
			reader, err := file.Open()
			if err != nil {
				return err
			}
			body, err := io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				return fmt.Errorf("read OpenAI edit input %d: %w", index, err)
			}
			if !bytes.Equal(body, inputs[index]) {
				return fmt.Errorf("OpenAI edit input %d bytes changed", index)
			}
		}
		return nil
	}
	if r.URL.Path != "/v1beta/models/gemini-image-test:generateContent" || r.Header.Get("x-goog-api-key") != compositionGeminiAPIKey {
		return fmt.Errorf("Gemini edit Provider path or credential mismatch")
	}
	var body struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text       string `json:"text"`
				InlineData struct {
					MIMEType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return err
	}
	if len(body.Contents) != 1 || body.Contents[0].Role != "user" || len(body.Contents[0].Parts) != len(inputs)+1 || body.Contents[0].Parts[0].Text != "Combine these reference images" {
		return fmt.Errorf("Gemini edit Provider content = %+v", body)
	}
	for index, input := range inputs {
		inline := body.Contents[0].Parts[index+1].InlineData
		decoded, err := base64.StdEncoding.DecodeString(inline.Data)
		if err != nil {
			return fmt.Errorf("decode Gemini edit input %d: %w", index, err)
		}
		if inline.MIMEType != "image/png" || !bytes.Equal(decoded, input) {
			return fmt.Errorf("Gemini edit input %d MIME/bytes changed", index)
		}
	}
	return nil
}

func assertGeminiInlineEditResult(t *testing.T, body []byte, jobID string, output []byte, expectedNativeResponse map[string]any) {
	t.Helper()
	if expectedNativeResponse != nil {
		assertGeminiNativeCompositionResponse(t, body, expectedNativeResponse)
		return
	}
	var result struct {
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
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.ResponseID != jobID || len(result.Candidates) != 1 || result.Candidates[0].FinishReason != "STOP" ||
		result.Candidates[0].Content.Role != "model" || len(result.Candidates[0].Content.Parts) != 1 {
		t.Fatalf("Gemini inline edit result = %s", body)
	}
	inline := result.Candidates[0].Content.Parts[0].InlineData
	if inline.MIMEType != "image/png" || inline.Data != base64.StdEncoding.EncodeToString(output) {
		t.Fatalf("Gemini inline edit output is not the stored Provider image: %s", body)
	}
}

func geminiInlineEditInputIDs(t *testing.T, fixture integrationFixture, publicJobID string) []string {
	t.Helper()
	jobID, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	var encoded []byte
	var boundIDs []string
	if err := fixture.pool.QueryRow(context.Background(), `SELECT canonical_request,
        ARRAY(SELECT artifact_id::text FROM job_input_artifacts WHERE tenant_id = $1 AND job_id = $2 ORDER BY position)
        FROM jobs WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, jobID).Scan(&encoded, &boundIDs); err != nil {
		t.Fatal(err)
	}
	var canonical canonicalRequestDocument
	if err := json.Unmarshal(encoded, &canonical); err != nil {
		t.Fatal(err)
	}
	if canonical.Operation != media.OperationEdit || len(canonical.Inputs) != 2 || len(boundIDs) != 2 {
		t.Fatalf("durable inline edit request/bindings = %s / %v", encoded, boundIDs)
	}
	ids := make([]string, len(boundIDs))
	for index, artifactID := range canonical.Inputs {
		if artifactID != boundIDs[index] {
			t.Fatalf("canonical input %d has no matching Job binding: %s / %s", index, artifactID, boundIDs[index])
		}
		ids[index] = artifactID
	}
	return ids
}

func newGeminiInlineEditRuntime(t *testing.T, fixture integrationFixture, keyring *secrets.Keyring) (http.Handler, *execution.Module, *ProviderResolver) {
	t.Helper()
	// Match the database-anchored Intake clock so Job state timestamps cannot
	// precede acceptance when PostgreSQL runs under a different host clock.
	source := fixture.clock
	ids := idgen.NewULIDGenerator(source)
	objects, err := objectstorelocal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{MaxPixels: 1_000_000, MaxDimension: 4096})
	if err != nil {
		t.Fatal(err)
	}
	ingressRepository, err := NewArtifactIngressRepository(fixture.pool, ArtifactIngressRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ingress, err := artifactingress.NewModule(ingressRepository, objects, validator, ids, source, artifactingress.Config{
		StoreName: "local", RawMaxBytes: 1 << 20, Base64MaxBytes: 1 << 20,
		SessionTTL: time.Hour, ArtifactRetention: 24 * time.Hour, PersistenceTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	jobRepository, err := NewJobControlRepository(fixture.pool, JobControlRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	controller, err := jobcontrol.NewModule(jobRepository, objects, ids, source, jobcontrol.Config{ObjectStoreName: "local"})
	if err != nil {
		t.Fatal(err)
	}
	waiter, err := nativebridge.New(controller, nativebridge.Config{
		MaxConcurrentWaiters: 2, Timeout: 10 * time.Second,
		MinimumPollInterval: 5 * time.Millisecond, MaximumPollInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := geminiin.NewHandler(fixture.module, controller, waiter, authenticator,
		slog.New(slog.NewTextHandler(io.Discard, nil)), geminiin.HandlerOptions{
			MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20,
			InputIngress: ingress, MaxInlineArtifactBytes: 1 << 18, MaxInlineTotalBytes: 1 << 19,
		})
	if err != nil {
		t.Fatal(err)
	}
	executionRepository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	artifactRepository, err := NewArtifactRepository(fixture.pool, ArtifactRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	processor, err := artifactapp.NewProcessor(artifactRepository, objects, nil, validator, ids, source, artifactapp.ProcessorConfig{
		StoreName: "local", MaxObjectBytes: 1 << 20, PersistenceTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := execution.NewModule(executionRepository, ids, source, execution.DefaultModuleConfig(), execution.WithCompletionProcessor(processor))
	if err != nil {
		t.Fatal(err)
	}
	inputResolver, err := NewInputArtifactResolver(fixture.pool, InputArtifactResolverConfig{StoreName: "local", Store: objects, MaxBytes: 1 << 20, Clock: source})
	if err != nil {
		t.Fatal(err)
	}
	client, err := providerhttp.New(providerhttp.Config{Timeout: 5 * time.Second, MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := NewProviderResolver(fixture.pool, ProviderResolverConfig{
		Keyring: keyring, HTTP: client, InputResolver: inputResolver, MaxInputBytes: 1 << 20, MaxOutputBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, engine, resolver
}
