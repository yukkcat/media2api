package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"reflect"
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
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	providerhttp "github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

// The native multipart entry point must persist input Artifacts and submit
// through the shared execution path for each accepted Client request.
func TestOpenAIEditComposesWithProviders(t *testing.T) {
	for _, config := range []struct{ protocol, wire string }{{"GEMINI", "multipart"}, {"OPENAI", "multipart"}, {"GEMINI", "json"}, {"OPENAI", "json"}} {
		protocol := config.protocol
		t.Run(protocol+"/"+config.wire, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			inputs := [][]byte{ingressPNG(t, 3, 2), ingressPNG(t, 4, 3)}
			var mask []byte
			if protocol == "OPENAI" {
				mask = ingressPNG(t, 3, 2)
			}
			output := compositionPNG(t)
			var submits atomic.Int32
			captured := make(chan error, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				submits.Add(1)
				err := checkOpenAIMultipartEditUpstream(r, protocol, inputs, mask)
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
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{
						"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(output)},
					}}}}},
					"usageMetadata": map[string]any{"promptTokenCount": 3, "candidatesTokenCount": 7},
				})
			}))
			defer upstream.Close()

			var keyring *secrets.Keyring
			if protocol == "OPENAI" {
				keyring = seedOpenAICompositionRoute(t, fixture, upstream.URL+"/v1")
			} else {
				keyring = seedGeminiCompositionRoute(t, fixture, upstream.URL)
			}
			handler, engine, resolver := newOpenAIMultipartEditRuntime(t, fixture, keyring)
			api := httptest.NewServer(handler)
			defer api.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			executed := make(chan compositionExecutionResult, 1)
			go func() { executed <- executeCompositionJob(ctx, fixture, engine, resolver) }()

			doRequest := func(images [][]byte, currentMask []byte) string {
				t.Helper()
				body, contentType := openAIMultipartEditBody(t, images, currentMask)
				if config.wire == "json" {
					refs := make([]map[string]string, len(images))
					for i, data := range images {
						refs[i] = map[string]string{"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)}
					}
					value := map[string]any{"model": "image-pro", "prompt": "Combine these reference images", "images": refs, "n": 1}
					if currentMask != nil {
						value["mask"] = map[string]string{"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(currentMask)}
					}
					var err error
					body, err = json.Marshal(value)
					if err != nil {
						t.Fatal(err)
					}
					contentType = "application/json"
				}
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1/images/edits", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
				request.Header.Set("Content-Type", contentType)
				request.Header.Set("Idempotency-Key", "openai-multipart-edit-"+protocol+"-0001")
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
					t.Fatalf("OpenAI multipart edit status = %d, want %d, body = %s", response.StatusCode, http.StatusOK, responseBody)
				}
				jobID := response.Header.Get("X-Media2API-Job-ID")
				if jobID == "" || response.Header.Get("Idempotency-Replayed") != "" {
					t.Fatalf("OpenAI multipart edit response headers = %v", response.Header)
				}
				assertOpenAIMultipartEditResult(t, responseBody, output)
				return jobID
			}
			jobID := doRequest(inputs, mask)
			select {
			case result := <-executed:
				assertCompositionExecution(t, result, protocol)
			case <-ctx.Done():
				t.Fatalf("wait for OpenAI multipart edit execution: %v", ctx.Err())
			}
			select {
			case err := <-captured:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatalf("no %s Provider request observed", protocol)
			}
			inputsBound := openAIMultipartEditInputIDs(t, fixture, jobID, len(inputs), mask != nil)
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
			if jobs != 1 || attempts != 1 || sessions != len(inputsBound) || inputArtifacts != len(inputsBound) {
				t.Fatalf("edit facts = jobs:%d attempts:%d sessions:%d inputs:%d", jobs, attempts, sessions, inputArtifacts)
			}
			assertCompositionFacts(t, fixture, jobID, protocol)
			assertIntermediateStored(t, fixture, jobID)
		})
	}
}

func openAIMultipartEditBody(t *testing.T, inputs [][]byte, mask []byte) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	writeImage := func(name, filename string, data []byte) {
		t.Helper()
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, name, filename))
		header.Set("Content-Type", "image/png")
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	// Files precede the model to exercise field-order-independent parsing.
	for index, input := range inputs {
		writeImage("image[]", fmt.Sprintf("reference-%d.png", index), input)
	}
	if mask != nil {
		writeImage("mask", "mask.png", mask)
	}
	for _, field := range [][2]string{
		{"model", "image-pro"},
		{"prompt", "Combine these reference images"},
		{"n", "1"},
		{"response_format", "b64_json"},
	} {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func checkOpenAIMultipartEditUpstream(r *http.Request, protocol string, inputs [][]byte, mask []byte) error {
	// Reuse the existing cross-protocol image order/bytes assertion. The OpenAI
	// request is small enough that ParseMultipartForm retains files in memory.
	if err := checkGeminiInlineEditUpstream(r, protocol, inputs, "1"); err != nil {
		return err
	}
	if protocol != "OPENAI" {
		return nil
	}
	files := r.MultipartForm.File["mask"]
	if mask == nil {
		if len(files) != 0 {
			return fmt.Errorf("OpenAI edit received %d masks, want none", len(files))
		}
		return nil
	}
	if len(files) != 1 {
		return fmt.Errorf("OpenAI edit received %d masks, want 1", len(files))
	}
	reader, err := files[0].Open()
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	body, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if !bytes.Equal(body, mask) {
		return fmt.Errorf("OpenAI edit mask bytes changed")
	}
	return nil
}

func assertOpenAIMultipartEditResult(t *testing.T, body, output []byte) {
	t.Helper()
	var result struct {
		Created int64 `json:"created"`
		Data    []struct {
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.Created <= 0 || len(result.Data) != 1 || result.Data[0].Base64 != base64.StdEncoding.EncodeToString(output) {
		t.Fatalf("OpenAI multipart edit output is not the stored Provider image: %s", body)
	}
}

func openAIMultipartEditInputIDs(t *testing.T, fixture integrationFixture, publicJobID string, inputCount int, hasMask bool) []string {
	t.Helper()
	jobID, err := databaseID(publicJobID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	var encoded []byte
	var inputIDs, maskIDs []string
	if err := fixture.pool.QueryRow(context.Background(), `SELECT canonical_request,
        ARRAY(SELECT artifact_id::text FROM job_input_artifacts WHERE tenant_id = $1 AND job_id = $2 AND role = 'INPUT' ORDER BY position),
        ARRAY(SELECT artifact_id::text FROM job_input_artifacts WHERE tenant_id = $1 AND job_id = $2 AND role = 'MASK' ORDER BY position)
        FROM jobs WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, jobID).Scan(&encoded, &inputIDs, &maskIDs); err != nil {
		t.Fatal(err)
	}
	var canonical canonicalRequestDocument
	if err := json.Unmarshal(encoded, &canonical); err != nil {
		t.Fatal(err)
	}
	if canonical.Operation != media.OperationEdit || len(canonical.Inputs) != inputCount || !reflect.DeepEqual(canonical.Inputs, inputIDs) {
		t.Fatalf("durable multipart edit request/input bindings = %s / %v", encoded, inputIDs)
	}
	if hasMask {
		if canonical.Mask == nil || len(maskIDs) != 1 || *canonical.Mask != maskIDs[0] {
			t.Fatalf("durable multipart edit mask/binding = %s / %v", encoded, maskIDs)
		}
	} else if canonical.Mask != nil || len(maskIDs) != 0 {
		t.Fatalf("unexpected mask in multipart edit request/binding = %s / %v", encoded, maskIDs)
	}
	return append(inputIDs, maskIDs...)
}

func newOpenAIMultipartEditRuntime(t *testing.T, fixture integrationFixture, keyring *secrets.Keyring) (http.Handler, *execution.Module, *ProviderResolver) {
	t.Helper()
	// Share the database-anchored Intake clock with the execution runtime.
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
	handler, err := openaiin.NewHandler(fixture.module, controller, waiter, authenticator,
		slog.New(slog.NewTextHandler(io.Discard, nil)), openaiin.HandlerOptions{
			MaxConcurrentRequests: 4, MaxRequestBodyBytes: 1 << 20, InputIngress: ingress,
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
